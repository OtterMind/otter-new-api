package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/MoeForge/moego/ojson"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"
)

// TaskPollingAdaptor 定义轮询所需的最小适配器接口，避免 service -> relay 的循环依赖
type TaskPollingAdaptor interface {
	Init(info *relaycommon.RelayInfo)
	FetchTask(baseURL string, key string, task *model.Task, proxy string) (*http.Response, error)
	ParseTaskResult(task *model.Task, resp *http.Response, body []byte) (*relaycommon.TaskInfo, error)
	// AdjustBillingOnComplete 在任务到达终态（成功/失败）时由轮询循环调用。
	// 返回正数触发差额结算（补扣/退还），返回 0 保持预扣费金额不变。
	AdjustBillingOnComplete(task *model.Task, taskResult *relaycommon.TaskInfo) int
}

type BatchTaskPollingAdaptor interface {
	TaskPollingAdaptor
	FetchMode() string
	FetchBatchTasks(baseURL, key string, tasks []*model.Task, proxy string) (*http.Response, error)
	ParseBatchResult(tasks []*model.Task, resp *http.Response, body []byte) (map[string]*BatchTaskResult, error)
}

const (
	pollClassOK           = "ok"
	pollClassOtherClient  = "other_client"
	pollClassNotFound     = "not_found"
	pollClassAuth         = "auth"
	pollClassTransient    = "transient"
	pollClassUnrecognized = "unrecognized"
	pollClassHookError    = "hook_error"
	pollClassTransport    = "transport_error"
)

type BatchTaskResult struct {
	TaskInfo   relaycommon.TaskInfo
	Action     string
	SubmitTime int64
	StartTime  int64
	FinishTime int64
	Data       any
}

// GetTaskAdaptorFunc 由 main 包注入，用于获取指定平台的任务适配器。
// 打破 service -> relay -> relay/channel -> service 的循环依赖。
var GetTaskAdaptorFunc func(platform constant.TaskPlatform) TaskPollingAdaptor

// ReportTaskFunc is injected by main: it hands a task that reached its final
// state to the request plugins' report hooks (requestplugin.ReportTask).
var ReportTaskFunc func(task *model.Task)

// reportFinalTask reports a task once, after its final state is stored and
// settled. A task no instance may report costs nothing.
func reportFinalTask(task *model.Task) {
	if ReportTaskFunc != nil && task.PrivateData.RequestPlugins != nil {
		ReportTaskFunc(task)
	}
}

// reportFailedTasks reports tasks failed in one bulk update with reason.
func reportFailedTasks(tasks []*model.Task, reason string) {
	now := time.Now().Unix()
	for _, task := range tasks {
		if task == nil || task.PrivateData.RequestPlugins == nil {
			continue
		}
		task.Status, task.Progress, task.FailReason = model.TaskStatusFailure, "100%", reason
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		reportFinalTask(task)
	}
}

// sweepTimedOutTasks 在主轮询之前独立清理超时任务。
// 每次最多处理 100 条，剩余的下个周期继续处理。
// 使用 per-task CAS (UpdateWithStatus) 防止覆盖被正常轮询已推进的任务。
func sweepTimedOutTasks(ctx context.Context) {
	if constant.TaskTimeoutMinutes <= 0 {
		return
	}
	cutoff := time.Now().Unix() - int64(constant.TaskTimeoutMinutes)*60
	tasks := model.GetTimedOutUnfinishedTasks(cutoff, 100)
	if len(tasks) == 0 {
		return
	}

	reason := "Task timed out"
	legacyReason := "Task timed out (a task left by the old system is not refunded; contact the administrator)"
	now := time.Now().Unix()
	timedOutCount := 0

	for _, task := range tasks {
		if task.PrivateData.ReconcileState == "manual_review" || task.PrivateData.ReconcileState == "pending" {
			// Tasks under independent reconciliation/manual review are handled by the
			// reconciliation workflow, never auto-timed-out by the normal sweep.
			continue
		}
		isLegacy := task.SubmitTime > 0 && task.SubmitTime < model.TaskRefundLegacyCutoff

		oldStatus := task.Status
		task.Status = model.TaskStatusFailure
		task.Progress = "100%"
		task.FinishTime = now
		if isLegacy {
			task.FailReason = legacyReason
			// 旧系统任务明确不退款，随终态 CAS 一并清掉 quota，
			// 避免留下可再次退款的计费状态。
			task.Quota = 0
		} else {
			task.FailReason = reason
		}

		if shouldUseTransactionalTaskBilling(task) {
			won, err := FinalizeTaskTerminalTransactional(ctx, nil, task, oldStatus, nil, task.FailReason)
			if err != nil {
				logger.LogError(ctx, common.LogText("sweepTimedOutTasks transactional finalize error for task %s: %v", task.TaskID, err))
				continue
			}
			if !won {
				logger.LogInfo(ctx, common.LogText("sweepTimedOutTasks: task %s already transitioned, skip", task.TaskID))
				continue
			}
			timedOutCount++
			continue
		}

		won, err := task.UpdateWithStatus(oldStatus)
		if err != nil {
			logger.LogError(ctx, common.LogText("sweepTimedOutTasks CAS update error for task %s: %v", task.TaskID, err))
			continue
		}
		if !won {
			logger.LogInfo(ctx, common.LogText("sweepTimedOutTasks: task %s already transitioned, skip", task.TaskID))
			continue
		}
		timedOutCount++
		if !isLegacy && task.Quota != 0 {
			RefundTaskQuota(ctx, task, reason)
		}
		reportFinalTask(task)
	}

	if timedOutCount > 0 {
		logger.LogInfo(ctx, common.LogText("sweepTimedOutTasks: timed out %d tasks", timedOutCount))
	}
}

// TaskPollSummary is the result recorded on an async_task_poll system task row,
// summarizing one polling pass.
type TaskPollSummary struct {
	UnfinishedTasks  int `json:"unfinished_tasks"`
	PlatformsScanned int `json:"platforms_scanned"`
	NullTasksFailed  int `json:"null_tasks_failed"`
}

// RunTaskPollingOnce performs one async-task (Suno/video) polling pass
// synchronously. It honors ctx cancellation (the system-task runner cancels it
// when the lease is lost) and, when report is non-nil, reports progress as
// (processedPlatforms, totalPlatforms). It returns immediately if the task
// adaptor factory has not been wired yet, to avoid a nil call during startup.
func RunTaskPollingOnce(ctx context.Context, report func(processed, total int)) TaskPollSummary {
	summary := TaskPollSummary{}
	if GetTaskAdaptorFunc == nil {
		return summary
	}
	if ctx == nil {
		ctx = context.Background()
	}

	common.SysLog(common.LogText("task progress polling started"))
	sweepTimedOutTasks(ctx)
	allTasks := model.GetUnfinishedPollableSyncTasks(constant.TaskQueryLimit)
	summary.UnfinishedTasks = len(allTasks)
	platformTask := make(map[constant.TaskPlatform][]*model.Task)
	for _, t := range allTasks {
		platformTask[t.Platform] = append(platformTask[t.Platform], t)
	}

	totalPlatforms := len(platformTask)
	processedPlatforms := 0
	for platform, tasks := range platformTask {
		if ctx.Err() != nil {
			break
		}
		if report != nil {
			report(processedPlatforms, totalPlatforms)
		}
		processedPlatforms++
		if len(tasks) == 0 {
			continue
		}
		summary.PlatformsScanned++
		var validTasks []*model.Task
		nullTaskIds := make([]int64, 0)
		var nullTasks []*model.Task
		for _, task := range tasks {
			upstreamID := task.GetUpstreamTaskID()
			if upstreamID == "" {
				if isPooledTask(task) || task.OperationID != "" {
					// Never blindly bulk-fail tracked/pooled tasks with missing upstream ID;
					// escalate to manual review instead.
					markTasksManualReview(ctx, []*model.Task{task})
					continue
				}
				// 统计失败的未完成任务
				nullTaskIds = append(nullTaskIds, task.ID)
				nullTasks = append(nullTasks, task)
				continue
			}
			validTasks = append(validTasks, task)
		}
		if len(nullTaskIds) > 0 {
			summary.NullTasksFailed += len(nullTaskIds)
			err := model.TaskBulkUpdateByID(nullTaskIds, map[string]any{
				"status":   "FAILURE",
				"progress": "100%",
			})
			if err != nil {
				logger.LogError(ctx, common.LogText("Fix null task_id task error: %v", err))
			} else {
				logger.LogInfo(ctx, common.LogText("Fix null task_id task success: %v", nullTaskIds))
				reportFailedTasks(nullTasks, "")
			}
		}
		if len(validTasks) == 0 {
			continue
		}

		// Partition BEFORE building any upstream_task_id map so two accounts or
		// credential versions sharing the same upstream ID never overwrite each other.
		dispatchPartitionedPlatformUpdate(ctx, platform, validTasks)
	}
	if report != nil && ctx.Err() == nil {
		report(totalPlatforms, totalPlatforms)
	}
	common.SysLog(common.LogText("task progress polling finished"))
	return summary
}

type taskPollPartitionKey struct {
	channelID           int
	platform            constant.TaskPlatform
	credentialVersionID int64
	account             string
}

func taskPartitionKey(task *model.Task) taskPollPartitionKey {
	account := task.PrivateData.CredentialAccount
	if task.PrivateData.CredentialAccountRef != "" {
		account = task.PrivateData.CredentialAccountRef
	}
	return taskPollPartitionKey{
		channelID:           task.ChannelId,
		platform:            task.Platform,
		credentialVersionID: task.CredentialVersionID,
		account:             account,
	}
}

func isPooledTask(task *model.Task) bool {
	if task == nil {
		return false
	}
	return task.CredentialVersionID > 0 || task.PrivateData.CredentialPoolID > 0
}

func dispatchPartitionedPlatformUpdate(ctx context.Context, platform constant.TaskPlatform, tasks []*model.Task) {
	if ctx == nil {
		ctx = context.Background()
	}
	if platform == constant.TaskPlatformMidjourney || len(tasks) == 0 {
		return
	}
	adaptor := GetTaskAdaptorFunc(platform)
	if adaptor == nil {
		return
	}

	var keys []taskPollPartitionKey
	partitions := make(map[taskPollPartitionKey][]*model.Task)
	for _, task := range tasks {
		if task == nil || task.PrivateData.ReconcileState == "manual_review" {
			continue
		}
		pk := taskPartitionKey(task)
		if _, exists := partitions[pk]; !exists {
			keys = append(keys, pk)
		}
		partitions[pk] = append(partitions[pk], task)
	}

	if batchAdaptor, ok := adaptor.(BatchTaskPollingAdaptor); ok && batchAdaptor.FetchMode() == "batch" {
		for _, pk := range keys {
			if ctx.Err() != nil {
				return
			}
			if err := updateBatchPartition(ctx, batchAdaptor, pk, partitions[pk]); err != nil {
				logger.LogError(ctx, common.LogText("channel #%d version=%d failed to update batch tasks: %s", pk.channelID, pk.credentialVersionID, err.Error()))
			}
		}
		return
	}

	// Single-task polling: group partitions by channelID for channel-level concurrency
	// while keeping every task struct intact without flattening by upstream_task_id.
	byChannel := make(map[int][]*model.Task)
	for _, pk := range keys {
		byChannel[pk.channelID] = append(byChannel[pk.channelID], partitions[pk]...)
	}
	channelIDs := make([]int, 0, len(byChannel))
	for chID := range byChannel {
		channelIDs = append(channelIDs, chID)
	}
	sort.Ints(channelIDs)

	var wg sync.WaitGroup
	for _, channelID := range channelIDs {
		chTasks := byChannel[channelID]
		if len(chTasks) == 0 {
			continue
		}
		wg.Add(1)
		gopool.Go(func() {
			defer wg.Done()
			if err := updateVideoChannelTasks(ctx, platform, channelID, chTasks); err != nil {
				logger.LogError(ctx, common.LogText("Channel #%d failed to update video async tasks: %s", channelID, err.Error()))
			}
		})
	}
	wg.Wait()
}

func updateBatchPartition(ctx context.Context, adaptor BatchTaskPollingAdaptor, pk taskPollPartitionKey, tasks []*model.Task) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(tasks) == 0 {
		return nil
	}
	ch, err := model.CacheGetChannel(pk.channelID)
	if err != nil {
		common.SysLog(common.LogText("CacheGetChannel: %v", err))
		failLegacyChannelLookupTasks(tasks)
		return err
	}
	proxy := ch.GetSetting().Proxy
	baseURL := ch.GetBaseURL()
	if baseURL == "" {
		baseURL = constant.GetChannelBaseURL(ch.Type)
	}
	key, selected, credErr := ResolveTaskCredential(ch, tasks[0])
	if credErr != nil {
		logger.LogWarn(ctx, common.LogText("batch task credential resolution failed channel_id=%d version_id=%d tasks=%d: %v",
			ch.Id, pk.credentialVersionID, len(tasks), credErr))
		if errors.Is(credErr, ErrCredentialVersionRevoked) || errors.Is(credErr, ErrPooledTaskMissingVersion) {
			markTasksManualReview(ctx, tasks)
		}
		return credErr
	}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:     ch.Type,
			ChannelId:       ch.Id,
			ChannelBaseUrl:  baseURL,
			ApiKey:          key,
			ChannelSetting:  ch.GetSetting(),
			HeadersOverride: ch.GetHeaderOverride(),
		},
	}
	if selected != nil {
		info.CredentialPoolID = selected.PoolID
		info.CredentialSlotID = selected.SlotID
		info.CredentialVersionID = selected.VersionID
		info.CredentialAccountRef = selected.AccountRef
	}
	adaptor.Init(info)

	// Guard against duplicate upstream IDs even within the same partition by
	// splitting colliding rows into separate sub-batches.
	subBatches := splitNonCollidingUpstreamBatches(tasks)
	var errs []error
	for _, sub := range subBatches {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := pollTaskBatch(ctx, adaptor, pk.channelID, baseURL, key, proxy, sub); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func splitNonCollidingUpstreamBatches(tasks []*model.Task) [][]*model.Task {
	var batches [][]*model.Task
	var seenSets []map[string]struct{}
	for _, task := range tasks {
		if task == nil {
			continue
		}
		uid := task.GetUpstreamTaskID()
		placed := false
		for i := range batches {
			if _, dup := seenSets[i][uid]; !dup {
				batches[i] = append(batches[i], task)
				seenSets[i][uid] = struct{}{}
				placed = true
				break
			}
		}
		if !placed {
			batches = append(batches, []*model.Task{task})
			seenSets = append(seenSets, map[string]struct{}{uid: {}})
		}
	}
	return batches
}

func failLegacyChannelLookupTasks(tasks []*model.Task) {
	var legacyIDs []int64
	var legacyTasks []*model.Task
	for _, t := range tasks {
		if t == nil {
			continue
		}
		// Never blindly fail/refund pooled or reliability-tracked tasks on a DB/cache channel lookup error.
		if isPooledTask(t) || t.OperationID != "" {
			continue
		}
		legacyIDs = append(legacyIDs, t.ID)
		legacyTasks = append(legacyTasks, t)
	}
	if len(legacyIDs) == 0 {
		return
	}
	if err := model.TaskBulkUpdateByID(legacyIDs, map[string]any{
		"fail_reason": "Failed to get the channel information. Please contact the administrator",
		"status":      "FAILURE",
		"progress":    "100%",
	}); err != nil {
		common.SysLog(common.LogText("UpdateTask error: %v", err))
	} else {
		reportFailedTasks(legacyTasks, "Failed to get the channel information. Please contact the administrator")
	}
}

func updateVideoChannelTasks(ctx context.Context, platform constant.TaskPlatform, channelId int, tasks []*model.Task) error {
	logger.LogInfo(ctx, common.LogText("Channel #%d pending video tasks: %d", channelId, len(tasks)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(tasks) == 0 {
		return nil
	}
	ch, err := model.CacheGetChannel(channelId)
	if err != nil {
		failLegacyChannelLookupTasks(tasks)
		return fmt.Errorf("CacheGetChannel failed: %w", err)
	}
	adaptor := GetTaskAdaptorFunc(platform)
	if adaptor == nil {
		return fmt.Errorf("video adaptor not found")
	}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:     ch.Type,
			ChannelId:       ch.Id,
			ChannelBaseUrl:  ch.GetBaseURL(),
			ChannelSetting:  ch.GetSetting(),
			HeadersOverride: ch.GetHeaderOverride(),
		},
	}
	if !ch.IsPooled() || !common.CredentialPoolEnabled {
		info.ApiKey = ch.Key
	}
	adaptor.Init(info)
	disablePollingSleep := ch.GetOtherSettings().DisableTaskPollingSleep
	for i, task := range tasks {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := updateVideoSingleTaskModel(ctx, adaptor, ch, task); err != nil {
			logger.LogError(ctx, common.LogText("Failed to update video task %s: %s", task.TaskID, err.Error()))
		}
		if disablePollingSleep || i == len(tasks)-1 {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1 * time.Second):
		}
	}
	return nil
}

// DispatchPlatformUpdate 按平台分发轮询更新
func DispatchPlatformUpdate(ctx context.Context, platform constant.TaskPlatform, taskChannelM map[int][]string, taskM map[string]*model.Task) {
	if ctx == nil {
		ctx = context.Background()
	}
	if platform == constant.TaskPlatformMidjourney {
		// MJ 轮询由其自身处理，这里预留入口
		return
	}
	adaptor := GetTaskAdaptorFunc(platform)
	if batchAdaptor, ok := adaptor.(BatchTaskPollingAdaptor); ok && batchAdaptor.FetchMode() == "batch" {
		if err := UpdateBatchTasks(ctx, batchAdaptor, taskChannelM, taskM); err != nil {
			common.SysLog(common.LogText("UpdateBatchTasks fail: %s", err))
		}
		return
	}
	if err := UpdateVideoTasks(ctx, platform, taskChannelM, taskM); err != nil {
		common.SysLog(common.LogText("UpdateVideoTasks fail: %s", err))
	}
}

func UpdateBatchTasks(ctx context.Context, adaptor BatchTaskPollingAdaptor, taskChannelM map[int][]string, taskM map[string]*model.Task) error {
	for channelId, taskIds := range taskChannelM {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := updateBatchTasks(ctx, adaptor, channelId, taskIds, taskM)
		if err != nil {
			logger.LogError(ctx, common.LogText("channel #%d failed to update async tasks: %s", channelId, err.Error()))
		}
	}
	return nil
}

func updateBatchTasks(ctx context.Context, adaptor BatchTaskPollingAdaptor, channelId int, taskIds []string, taskM map[string]*model.Task) error {
	logger.LogInfo(ctx, common.LogText("channel #%d has %d unfinished tasks", channelId, len(taskIds)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(taskIds) == 0 {
		return nil
	}
	ch, err := model.CacheGetChannel(channelId)
	if err != nil {
		common.SysLog(common.LogText("CacheGetChannel: %v", err))
		// Collect DB primary key IDs for bulk update (taskIds are upstream IDs, not task_id column values)
		var failedIDs []int64
		for _, upstreamID := range taskIds {
			if t, ok := taskM[upstreamID]; ok {
				failedIDs = append(failedIDs, t.ID)
			}
		}
		err = model.TaskBulkUpdateByID(failedIDs, map[string]any{
			"fail_reason": "Failed to get the channel information. Please contact the administrator",
			"status":      "FAILURE",
			"progress":    "100%",
		})
		if err != nil {
			common.SysLog(common.LogText("UpdateSunoTask error: %v", err))
		} else {
			reportFailedTasks(bulkFailedTasks(taskIds, taskM), "Failed to get the channel information. Please contact the administrator")
		}
		return err
	}
	proxy := ch.GetSetting().Proxy
	baseURL := ch.GetBaseURL()
	if baseURL == "" {
		baseURL = constant.GetChannelBaseURL(ch.Type)
	}
	tasks := make([]*model.Task, 0, len(taskIds))
	for _, upstreamID := range taskIds {
		if task := taskM[upstreamID]; task != nil {
			tasks = append(tasks, task)
		}
	}
	// A batch query carries one credential, so group at minimum by channel,
	// platform/protocol, credential account, and credential version.
	type batchGroupKey struct {
		channelID           int
		platform            constant.TaskPlatform
		account             string
		credentialVersionID int64
	}
	var groupKeys []batchGroupKey
	batches := make(map[batchGroupKey][]*model.Task)
	for _, task := range tasks {
		if task.PrivateData.ReconcileState == "manual_review" {
			continue
		}
		account := task.PrivateData.CredentialAccount
		if task.PrivateData.CredentialAccountRef != "" {
			account = task.PrivateData.CredentialAccountRef
		}
		gk := batchGroupKey{
			channelID:           ch.Id,
			platform:            task.Platform,
			account:             account,
			credentialVersionID: task.CredentialVersionID,
		}
		if _, ok := batches[gk]; !ok {
			groupKeys = append(groupKeys, gk)
		}
		batches[gk] = append(batches[gk], task)
	}
	var errs []error
	for _, gk := range groupKeys {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		groupTasks := batches[gk]
		if len(groupTasks) == 0 {
			continue
		}
		key, selected, credErr := ResolveTaskCredential(ch, groupTasks[0])
		if credErr != nil {
			logger.LogWarn(ctx, common.LogText("batch task credential resolution failed channel_id=%d version_id=%d tasks=%d: %v",
				ch.Id, gk.credentialVersionID, len(groupTasks), credErr))
			if errors.Is(credErr, ErrCredentialVersionRevoked) || errors.Is(credErr, ErrPooledTaskMissingVersion) {
				markTasksManualReview(ctx, groupTasks)
			}
			errs = append(errs, credErr)
			continue
		}
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:     ch.Type,
				ChannelId:       ch.Id,
				ChannelBaseUrl:  baseURL,
				ApiKey:          key,
				ChannelSetting:  ch.GetSetting(),
				HeadersOverride: ch.GetHeaderOverride(),
			},
		}
		if selected != nil {
			info.CredentialPoolID = selected.PoolID
			info.CredentialSlotID = selected.SlotID
			info.CredentialVersionID = selected.VersionID
			info.CredentialAccountRef = selected.AccountRef
		}
		adaptor.Init(info)
		if err := pollTaskBatch(ctx, adaptor, channelId, baseURL, key, proxy, groupTasks); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// pollTaskBatch sends one batch query for tasks and applies the results it
// returns for them.
func pollTaskBatch(ctx context.Context, adaptor BatchTaskPollingAdaptor, channelId int, baseURL, key, proxy string, tasks []*model.Task) error {
	resp, err := adaptor.FetchBatchTasks(baseURL, key, tasks, proxy)
	if err != nil {
		common.SysLog(common.LogText("Get Task Do req error: %v", err))
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassTransport, 0, err.Error())
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		common.SysLog(common.LogText("Get Suno Task parse body error: %v", err))
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassTransport, resp.StatusCode, err.Error())
	}
	switch classifyPollHTTP(resp.StatusCode) {
	case pollClassNotFound:
		var legacyNotFound []*model.Task
		var pooledNotFound []*model.Task
		for _, task := range tasks {
			if task == nil {
				continue
			}
			logger.LogWarn(ctx, common.LogText("task %s poll %s (failures=%d, http=%d): %s", task.TaskID, pollClassNotFound, task.PrivateData.PollFailures, resp.StatusCode, unrecognizedPollDetail("", responseBody)))
			if isPooledTask(task) {
				pooledNotFound = append(pooledNotFound, task)
			} else {
				legacyNotFound = append(legacyNotFound, task)
			}
		}
		var err1, err2 error
		if len(pooledNotFound) > 0 {
			// Batch 404 on pooled credentials is ambiguous (e.g. account/endpoint mismatch);
			// never blindly auto-refund the entire batch.
			err1 = recordPollFailureForTasks(ctx, adaptor, pooledNotFound, pollClassNotFound, resp.StatusCode, unrecognizedPollDetail("", responseBody))
		}
		if len(legacyNotFound) > 0 {
			err2 = failTasksFromPoll(ctx, adaptor, legacyNotFound, "Upstream task not found")
		}
		return errors.Join(err1, err2)
	case pollClassAuth:
		logger.LogWarn(ctx, common.LogText("task poll auth failure channel_id=%d http=%d", channelId, resp.StatusCode))
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassAuth, resp.StatusCode, "")
	case pollClassTransient:
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassTransient, resp.StatusCode, "")
	}
	responseItems, err := adaptor.ParseBatchResult(tasks, resp, responseBody)
	if err != nil {
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassHookError, resp.StatusCode, err.Error())
	}
	batch := make(map[string]*model.Task, len(tasks))
	for _, task := range tasks {
		batch[task.GetUpstreamTaskID()] = task
	}
	for upstreamID, responseItem := range responseItems {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		task := batch[upstreamID]
		if task == nil {
			logger.LogWarn(ctx, common.LogText("Batch task response ignored: unknown task_id=%s", upstreamID))
			continue
		}
		snap := task.Snapshot()
		httpClass := classifyPollHTTP(resp.StatusCode)
		parsedStatus := model.TaskStatus(responseItem.TaskInfo.Status)
		if parsedStatus == model.TaskStatusUnknown || parsedStatus == "" || !knownPollStatus(parsedStatus) {
			if err := recordPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, resp.StatusCode, responseItem.TaskInfo.Reason); err != nil {
				common.SysLog(common.LogText("UpdateSunoTask task error: %s", err.Error()))
			}
			continue
		}
		if httpClass == pollClassOtherClient && isNonTerminalPollStatus(parsedStatus) {
			if err := recordPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, resp.StatusCode, responseItem.TaskInfo.Reason); err != nil {
				common.SysLog(common.LogText("UpdateSunoTask task error: %s", err.Error()))
			}
			continue
		}
		if isNonTerminalPollStatus(parsedStatus) {
			task.PrivateData.PollFailures = 0
		}
		if len(responseItem.TaskInfo.PluginState) > 0 {
			task.PrivateData.PluginState = responseItem.TaskInfo.PluginState
		}
		task.Status = lo.If(parsedStatus != "", parsedStatus).Else(task.Status)
		task.FailReason = lo.If(responseItem.TaskInfo.Reason != "", responseItem.TaskInfo.Reason).Else(task.FailReason)
		task.SubmitTime = lo.If(responseItem.SubmitTime != 0, responseItem.SubmitTime).Else(task.SubmitTime)
		task.StartTime = lo.If(responseItem.StartTime != 0, responseItem.StartTime).Else(task.StartTime)
		task.FinishTime = lo.If(responseItem.FinishTime != 0, responseItem.FinishTime).Else(task.FinishTime)
		if responseItem.TaskInfo.Progress != "" {
			task.Progress = responseItem.TaskInfo.Progress
		}
		if responseItem.TaskInfo.Reason != "" || task.Status == model.TaskStatusFailure {
			logger.LogInfo(ctx, common.LogText("%s failed: %s", task.TaskID, task.FailReason))
			task.Status = model.TaskStatusFailure
			task.Progress = "100%"
		}
		if responseItem.TaskInfo.Status == model.TaskStatusSuccess {
			task.Progress = "100%"
		}
		if responseItem.Data != nil {
			task.SetData(responseItem.Data)
		} else if task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure {
			logger.LogWarn(ctx, common.LogText(
				"Batch task %s reached terminal status without data; preserving existing task data",
				task.TaskID,
			))
		}
		if responseItem.TaskInfo.Url != "" {
			task.PrivateData.ResultURL = responseItem.TaskInfo.Url
		}

		isDone := task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
		terminalTransition := isDone && snap.Status != task.Status
		if terminalTransition && shouldUseTransactionalTaskBilling(task) {
			won, updateErr := FinalizeTaskTerminalTransactional(ctx, adaptor, task, snap.Status, &responseItem.TaskInfo, task.FailReason)
			if updateErr != nil {
				common.SysLog(common.LogText("UpdateSunoTask transactional finalize error: %s", updateErr.Error()))
				continue
			}
			if !won {
				logger.LogWarn(ctx, common.LogText("Batch task %s already transitioned by another process, skip billing", task.TaskID))
			}
			continue
		}
		won, updateErr := task.UpdateWithStatus(snap.Status)
		if updateErr != nil {
			common.SysLog(common.LogText("UpdateSunoTask task error: %s", updateErr.Error()))
			continue
		}
		if !won {
			logger.LogWarn(ctx, common.LogText("Batch task %s already transitioned by another process, skip billing", task.TaskID))
			continue
		}
		if terminalTransition {
			finalizeTerminalTask(ctx, adaptor, task, &responseItem.TaskInfo)
		}
	}
	return nil
}

// UpdateVideoTasks 按渠道更新所有视频任务
func UpdateVideoTasks(ctx context.Context, platform constant.TaskPlatform, taskChannelM map[int][]string, taskM map[string]*model.Task) error {
	channelIDs := make([]int, 0, len(taskChannelM))
	for channelID := range taskChannelM {
		channelIDs = append(channelIDs, channelID)
	}
	sort.Ints(channelIDs)

	var wg sync.WaitGroup
	for _, channelId := range channelIDs {
		taskIds := taskChannelM[channelId]
		if len(taskIds) == 0 {
			continue
		}
		taskIds = append([]string(nil), taskIds...)

		wg.Add(1)
		gopool.Go(func() {
			defer wg.Done()
			if err := updateVideoTasks(ctx, platform, channelId, taskIds, taskM); err != nil {
				logger.LogError(ctx, common.LogText("Channel #%d failed to update video async tasks: %s", channelId, err.Error()))
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

func updateVideoTasks(ctx context.Context, platform constant.TaskPlatform, channelId int, taskIds []string, taskM map[string]*model.Task) error {
	logger.LogInfo(ctx, common.LogText("Channel #%d pending video tasks: %d", channelId, len(taskIds)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(taskIds) == 0 {
		return nil
	}
	cacheGetChannel, err := model.CacheGetChannel(channelId)
	if err != nil {
		var affected []*model.Task
		for _, upstreamID := range taskIds {
			if t, ok := taskM[upstreamID]; ok && t != nil {
				affected = append(affected, t)
			}
		}
		failLegacyChannelLookupTasks(affected)
		return fmt.Errorf("CacheGetChannel failed: %w", err)
	}
	adaptor := GetTaskAdaptorFunc(platform)
	if adaptor == nil {
		return fmt.Errorf("video adaptor not found")
	}
	info := &relaycommon.RelayInfo{}
	info.ChannelMeta = &relaycommon.ChannelMeta{
		ChannelType:     cacheGetChannel.Type,
		ChannelId:       cacheGetChannel.Id,
		ChannelBaseUrl:  cacheGetChannel.GetBaseURL(),
		ChannelSetting:  cacheGetChannel.GetSetting(),
		HeadersOverride: cacheGetChannel.GetHeaderOverride(),
	}
	if !cacheGetChannel.IsPooled() || !common.CredentialPoolEnabled {
		info.ApiKey = cacheGetChannel.Key
	}
	adaptor.Init(info)
	disablePollingSleep := cacheGetChannel.GetOtherSettings().DisableTaskPollingSleep
	for i, taskId := range taskIds {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := updateVideoSingleTask(ctx, adaptor, cacheGetChannel, taskId, taskM); err != nil {
			logger.LogError(ctx, common.LogText("Failed to update video task %s: %s", taskId, err.Error()))
		}
		if disablePollingSleep || i == len(taskIds)-1 {
			continue
		}

		// sleep 1 second between tasks for this channel only.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1 * time.Second):
		}
	}
	return nil
}

func updateVideoSingleTask(ctx context.Context, adaptor TaskPollingAdaptor, ch *model.Channel, taskId string, taskM map[string]*model.Task) error {
	task := taskM[taskId]
	if task == nil {
		logger.LogError(ctx, common.LogText("Task %s not found in taskM", taskId))
		return fmt.Errorf("task %s not found", taskId)
	}
	return updateVideoSingleTaskModel(ctx, adaptor, ch, task)
}

func updateVideoSingleTaskModel(ctx context.Context, adaptor TaskPollingAdaptor, ch *model.Channel, task *model.Task) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if task == nil {
		return errors.New("task is nil")
	}
	taskId := task.GetUpstreamTaskID()
	baseURL := constant.GetChannelBaseURL(ch.Type)
	if ch.GetBaseURL() != "" {
		baseURL = ch.GetBaseURL()
	}
	proxy := ch.GetSetting().Proxy
	if task.PrivateData.ReconcileState == "manual_review" {
		return nil
	}
	key, selected, credErr := ResolveTaskCredential(ch, task)
	if credErr != nil {
		logger.LogWarn(ctx, common.LogText("task %s credential resolution failed channel_id=%d version_id=%d: %v",
			task.TaskID, ch.Id, task.CredentialVersionID, credErr))
		if errors.Is(credErr, ErrCredentialVersionRevoked) || errors.Is(credErr, ErrPooledTaskMissingVersion) {
			markTasksManualReview(ctx, []*model.Task{task})
		}
		return credErr
	}
	if selected != nil {
		adaptor.Init(&relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:          ch.Type,
				ChannelId:            ch.Id,
				ChannelBaseUrl:       baseURL,
				ApiKey:               key,
				CredentialPoolID:     selected.PoolID,
				CredentialSlotID:     selected.SlotID,
				CredentialVersionID:  selected.VersionID,
				CredentialAccountRef: selected.AccountRef,
				ChannelSetting:       ch.GetSetting(),
				HeadersOverride:      ch.GetHeaderOverride(),
			},
		})
	}
	snap := task.Snapshot()
	resp, err := adaptor.FetchTask(baseURL, key, task, proxy)
	if err != nil {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassTransport, 0, err.Error())
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassTransport, resp.StatusCode, err.Error())
	}

	logger.LogDebug(ctx, "updateVideoSingleTask response: %s", responseBody)

	switch classifyPollHTTP(resp.StatusCode) {
	case pollClassNotFound:
		logger.LogWarn(ctx, common.LogText("task %s poll %s (failures=%d, http=%d): %s", task.TaskID, pollClassNotFound, task.PrivateData.PollFailures, resp.StatusCode, unrecognizedPollDetail("", responseBody)))
		if isPooledTask(task) {
			// Ambiguous 404 on a pooled task must not trigger blind auto-refund;
			// escalate after threshold to manual review.
			return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassNotFound, resp.StatusCode, unrecognizedPollDetail("", responseBody))
		}
		return failTaskFromPoll(ctx, adaptor, task, snap.Status, "Upstream task not found")
	case pollClassAuth:
		logger.LogWarn(ctx, common.LogText("task poll auth failure channel_id=%d task=%s http=%d", ch.Id, task.TaskID, resp.StatusCode))
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassAuth, resp.StatusCode, "")
	case pollClassTransient:
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassTransient, resp.StatusCode, "")
	}

	taskResult := &relaycommon.TaskInfo{}
	// try parse as New API response format
	var responseItems taskdto.TaskResponse[model.Task]
	if err = common.Unmarshal(responseBody, &responseItems); err == nil && responseItems.IsSuccess() {
		logger.LogDebug(ctx, "updateVideoSingleTask parsed as new api response format: %+v", responseItems)
		t := responseItems.Data
		taskResult.TaskID = t.TaskID
		taskResult.Status = string(t.Status)
		taskResult.Url = t.GetResultURL()
		taskResult.Progress = t.Progress
		taskResult.Reason = t.FailReason
		task.Data = t.Data
	} else if taskResult, err = adaptor.ParseTaskResult(task, resp, responseBody); err != nil {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassHookError, resp.StatusCode, err.Error())
	}

	logger.LogDebug(ctx, "updateVideoSingleTask taskResult: %+v", taskResult)

	parsedStatus := model.TaskStatus(taskResult.Status)
	if parsedStatus == model.TaskStatusUnknown || parsedStatus == "" || !knownPollStatus(parsedStatus) {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, resp.StatusCode, unrecognizedPollDetail(taskResult.Reason, responseBody))
	}
	if classifyPollHTTP(resp.StatusCode) == pollClassOtherClient && isNonTerminalPollStatus(parsedStatus) {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, resp.StatusCode, unrecognizedPollDetail(taskResult.Reason, responseBody))
	}

	task.Data = redactVideoResponseBody(responseBody)
	if len(taskResult.PluginState) > 0 {
		task.PrivateData.PluginState = taskResult.PluginState
	}
	if isNonTerminalPollStatus(parsedStatus) {
		task.PrivateData.PollFailures = 0
	}

	now := time.Now().Unix()
	shouldFinalizeBilling := false

	task.Status = parsedStatus
	switch parsedStatus {
	case model.TaskStatusSubmitted:
		task.Progress = taskcommon.ProgressSubmitted
	case model.TaskStatusQueued:
		task.Progress = taskcommon.ProgressQueued
	case model.TaskStatusInProgress:
		task.Progress = taskcommon.ProgressInProgress
		if task.StartTime == 0 {
			task.StartTime = now
		}
	case model.TaskStatusSuccess:
		task.Progress = taskcommon.ProgressComplete
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		if strings.HasPrefix(taskResult.Url, "data:") {
			// data: URI (e.g. Vertex base64 encoded video) — keep in Data, not in ResultURL
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		} else if taskResult.Url != "" {
			// Direct upstream URL (e.g. Kling, Ali, Doubao, etc.)
			task.PrivateData.ResultURL = taskResult.Url
		} else {
			// No URL from adaptor — construct proxy URL using public task ID
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		}
		shouldFinalizeBilling = true
	case model.TaskStatusFailure:
		logger.LogJson(ctx, common.LogText("Task %s failed", taskId), task)
		task.Status = model.TaskStatusFailure
		task.Progress = taskcommon.ProgressComplete
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		task.FailReason = taskResult.Reason
		logger.LogInfo(ctx, common.LogText("Task %s failed: %s", task.TaskID, task.FailReason))
		taskResult.Progress = taskcommon.ProgressComplete
		shouldFinalizeBilling = true
	}
	if taskResult.Progress != "" {
		task.Progress = taskResult.Progress
	}

	isDone := task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
	if isDone && snap.Status != task.Status {
		if shouldUseTransactionalTaskBilling(task) {
			won, err := FinalizeTaskTerminalTransactional(ctx, adaptor, task, snap.Status, taskResult, task.FailReason)
			if err != nil {
				logger.LogError(ctx, common.LogText("Transactional finalize failed for task %s: %s", task.TaskID, err.Error()))
			} else if !won {
				logger.LogWarn(ctx, common.LogText("Task %s CAS lost or disposition already settled, skip billing", task.TaskID))
			}
			return nil
		}
		won, err := task.UpdateWithStatus(snap.Status)
		if err != nil {
			logger.LogError(ctx, common.LogText("UpdateWithStatus failed for task %s: %s", task.TaskID, err.Error()))
			shouldFinalizeBilling = false
		} else if !won {
			logger.LogWarn(ctx, common.LogText("Task %s CAS lost or no-op update, skip billing", task.TaskID))
			shouldFinalizeBilling = false
		}
	} else if !snap.Equal(task.Snapshot()) {
		if _, err := task.UpdateWithStatus(snap.Status); err != nil {
			logger.LogError(ctx, common.LogText("Failed to update task %s: %s", task.TaskID, err.Error()))
		}
	} else {
		// No changes, skip update
		logger.LogDebug(ctx, "No update needed for task %s", task.TaskID)
	}

	if shouldFinalizeBilling {
		finalizeTerminalTask(ctx, adaptor, task, taskResult)
	}

	return nil
}

func shouldUseTransactionalTaskBilling(task *model.Task) bool {
	if task == nil {
		return false
	}
	return common.CredentialPoolTaskReliabilityEnabled || task.CredentialVersionID > 0 || task.OperationID != ""
}

func markTasksManualReview(ctx context.Context, tasks []*model.Task) {
	for _, task := range tasks {
		if task == nil || task.PrivateData.ReconcileState == "manual_review" {
			continue
		}
		fromStatus := task.Status
		task.PrivateData.ReconcileState = "manual_review"
		if _, err := task.UpdateWithStatus(fromStatus); err != nil {
			logger.LogWarn(ctx, common.LogText("failed to flag task %s for manual review: %v", task.TaskID, err))
			continue
		}
		if task.OperationID != "" {
			if err := model.UpdateTaskSubmissionFields(task.OperationID, map[string]any{
				"state": model.TaskSubmissionStateManualReview,
			}); err != nil {
				logger.LogWarn(ctx, common.LogText("failed to sync manual_review submission for task %s: %v", task.TaskID, err))
			}
		}
	}
}

// finalizeTerminalTask 终态统一收尾（状态 CAS 赢家调用，恰好一次）：采样 + 结算 + 失败兜底退款。
func finalizeTerminalTask(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, taskResult *relaycommon.TaskInfo) {
	perfmetrics.RecordTaskResult(task, taskResult)
	billingSettled := settleTaskBillingOnComplete(ctx, adaptor, task, taskResult)
	if task.Status == model.TaskStatusFailure && !billingSettled && task.Quota != 0 {
		RefundTaskQuota(ctx, task, task.FailReason)
	}
	reportFinalTask(task)
}

// bulkFailedTasks are the tasks of upstream ids a bulk update failed.
func bulkFailedTasks(upstreamIDs []string, tasks map[string]*model.Task) []*model.Task {
	failed := make([]*model.Task, 0, len(upstreamIDs))
	for _, upstreamID := range upstreamIDs {
		failed = append(failed, tasks[upstreamID])
	}
	return failed
}

func redactVideoResponseBody(body []byte) []byte {
	// Only the redacted members change; the rest keeps the upstream bytes.
	if !ojson.ValidBytes(body) || !ojson.GetBytesNoCopy(body, "@this").IsObject() {
		return body
	}
	doc := ojson.NewDoc(body)
	if resp := ojson.GetBytesNoCopy(body, "response"); resp.IsObject() {
		_ = doc.Delete("response.bytesBase64Encoded")
		if video := resp.Get("video"); video.Type == ojson.String {
			_ = doc.Set("response.video", truncateBase64(video.Str))
		}
		if videos := resp.Get("videos"); videos.IsArray() {
			for i, video := range videos.Array() {
				if video.IsObject() {
					_ = doc.Delete(fmt.Sprintf("response.videos.%d.bytesBase64Encoded", i))
				}
			}
		}
	}
	if steps := ojson.GetBytesNoCopy(body, "steps"); steps.IsArray() {
		for i, step := range steps.Array() {
			parts := step.Get("content")
			if !parts.IsArray() {
				continue
			}
			for j, part := range parts.Array() {
				if part.Get("type").String() == "video" {
					_ = doc.Delete(fmt.Sprintf("steps.%d.content.%d.data", i, j))
				}
			}
		}
	}
	return doc.Bytes()
}

func truncateBase64(s string) string {
	const maxKeep = 256
	if len(s) <= maxKeep {
		return s
	}
	return s[:maxKeep] + "..."
}

// settleTaskBillingOnComplete 任务完成时的统一计费调整。
// 返回 true 表示用量结算路径已接管最终计费；失败任务仅在返回 false 时补做全额退款。
// 优先级：1. tiered snapshot → 2. adaptor 调整 → 3. token 重算。
//
// 表达式求值失败会保留预扣额度，因此也视为已接管，避免错误全退。
func settleTaskBillingOnComplete(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, taskResult *relaycommon.TaskInfo) bool {
	if bc := task.PrivateData.BillingContext; bc != nil && bc.TieredSnapshot != nil {
		// 用量表达式结算只适用于成功任务；失败任务由调用方全额退款。
		if task.Status == model.TaskStatusFailure {
			return false
		}
		result, usageFacts, err := EvaluateTaskCompletionUsage(bc.TieredSnapshot, taskResult.UsageFacts)
		if err != nil {
			logger.LogWarn(ctx, common.LogText("task %s expression settlement failed, keeping the pre-consumed quota: %v", task.TaskID, err))
			return true
		}
		if result.Clamp != nil {
			logger.LogWarn(ctx, common.LogText("task %s expression settlement quota was clamped: %+v", task.TaskID, result.Clamp))
		}
		bc.TieredSnapshot.UsageFacts = usageFacts
		bc.TieredSnapshot.EstimatedTier = result.MatchedTier
		RecalculateTaskQuota(ctx, task, result.ActualQuotaAfterGroup, common.NewMessage("Settled by the task usage expression"), result.Clamp)
		return true
	}
	// 按次计费的成功任务保持预扣；失败任务由调用方全额退款。
	if bc := task.PrivateData.BillingContext; bc != nil && bc.PerCallBilling {
		logger.LogInfo(ctx, common.LogText("task %s is billed per request, skipping difference settlement", task.TaskID))
		return false
	}
	// 优先让 adaptor 决定最终额度。
	if actualQuota := adaptor.AdjustBillingOnComplete(task, taskResult); actualQuota > 0 {
		RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("Adjusted by the channel adaptor"))
		return true
	}
	// 回退到 token 重算。
	tokens := taskResult.TotalTokens
	if tokens == 0 && taskResult.CompletionTokens > 0 {
		tokens = taskResult.CompletionTokens
	}
	if tokens > 0 {
		return RecalculateTaskQuotaByTokens(ctx, task, tokens)
	}
	return false
}

func classifyPollHTTP(statusCode int) string {
	switch {
	case statusCode >= 200 && statusCode < 300:
		return pollClassOK
	case statusCode == http.StatusNotFound || statusCode == http.StatusGone:
		return pollClassNotFound
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		return pollClassAuth
	case statusCode == http.StatusTooManyRequests || statusCode >= 500:
		return pollClassTransient
	case statusCode >= 400 && statusCode < 500:
		return pollClassOtherClient
	default:
		return pollClassTransient
	}
}

func knownPollStatus(status model.TaskStatus) bool {
	switch status {
	case model.TaskStatusNotStart, model.TaskStatusSubmitted, model.TaskStatusQueued, model.TaskStatusInProgress, model.TaskStatusSuccess, model.TaskStatusFailure:
		return true
	default:
		return false
	}
}

func isNonTerminalPollStatus(status model.TaskStatus) bool {
	switch status {
	case model.TaskStatusNotStart, model.TaskStatusSubmitted, model.TaskStatusQueued, model.TaskStatusInProgress:
		return true
	default:
		return false
	}
}

// unrecognizedPollDetail pairs the plugin's reason with a bounded copy of the
// upstream body so the WARN line is enough to diagnose a parser gap.
func unrecognizedPollDetail(reason string, body []byte) string {
	const maxBodyChars = 512
	redacted := string(redactVideoResponseBody(body))
	if len(redacted) > maxBodyChars {
		redacted = redacted[:maxBodyChars] + "…"
	}
	if strings.TrimSpace(reason) == "" {
		return "body=" + redacted
	}
	return reason + "; body=" + redacted
}

func recordPollFailure(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, fromStatus model.TaskStatus, class string, statusCode int, detail string) error {
	task.PrivateData.PollFailures++
	// For pooled tasks, ambiguous poll failures (auth/404/transient/transport/
	// unrecognized/hook errors) must never trigger blind automatic refunds.
	// Escalate to manual_review once consecutive failures reach the alert/give-up cutoff.
	if isPooledTask(task) {
		alertCutoff := max(common.CredentialPoolReconcileAlertThreshold, 1)
		escalate := (constant.TaskPollMaxFailures > 0 && task.PrivateData.PollFailures >= constant.TaskPollMaxFailures) ||
			((class == pollClassAuth || class == pollClassNotFound) && task.PrivateData.PollFailures >= alertCutoff)
		if escalate || task.PrivateData.PollFailures >= alertCutoff || class == pollClassUnrecognized || class == pollClassHookError {
			logger.LogWarn(ctx, common.LogText("pooled task %s poll %s (failures=%d, http=%d, escalate=%t): %s",
				task.TaskID, class, task.PrivateData.PollFailures, statusCode, escalate, detail))
		}
		if escalate {
			task.PrivateData.ReconcileState = "manual_review"
		}
		if _, err := task.UpdateWithStatus(fromStatus); err != nil {
			return err
		}
		if escalate && task.OperationID != "" {
			if err := model.UpdateTaskSubmissionFields(task.OperationID, map[string]any{
				"state":      model.TaskSubmissionStateManualReview,
				"last_error": fmt.Sprintf("poll_%s_http_%d", class, statusCode),
			}); err != nil {
				logger.LogWarn(ctx, common.LogText("failed to sync manual_review submission for task %s: %v", task.TaskID, err))
			}
		}
		return nil
	}

	// TASK_POLL_MAX_FAILURES <= 0 disables the consecutive-failure cutoff, matching
	// TASK_TIMEOUT_MINUTES semantics; the 72h sweep (TASK_TIMEOUT_MINUTES default
	// 4320) remains the only backstop.
	giveUp := constant.TaskPollMaxFailures > 0 && task.PrivateData.PollFailures >= constant.TaskPollMaxFailures
	if giveUp || class == pollClassUnrecognized || class == pollClassHookError {
		// The redacted body is intentionally not persisted to Task.Data on these
		// paths, and the fail reason of a task that is given up is a fixed
		// sentence, so the WARN line is the only operator-visible copy of the
		// class, the status and what the plugin could not interpret.
		logger.LogWarn(ctx, common.LogText("task %s poll %s (failures=%d, http=%d): %s", task.TaskID, class, task.PrivateData.PollFailures, statusCode, detail))
	}
	if giveUp {
		return failTaskFromPoll(ctx, adaptor, task, fromStatus, "Failed to query the upstream task status")
	}
	if _, err := task.UpdateWithStatus(fromStatus); err != nil {
		return err
	}
	return nil
}

func recordPollFailureForTasks(ctx context.Context, adaptor TaskPollingAdaptor, tasks []*model.Task, class string, statusCode int, detail string) error {
	var firstErr error
	for _, task := range tasks {
		if task == nil {
			continue
		}
		if err := recordPollFailure(ctx, adaptor, task, task.Status, class, statusCode, detail); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func failTaskFromPoll(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, fromStatus model.TaskStatus, reason string) error {
	now := time.Now().Unix()
	task.Status = model.TaskStatusFailure
	task.Progress = taskcommon.ProgressComplete
	if task.FinishTime == 0 {
		task.FinishTime = now
	}
	task.FailReason = reason
	if shouldUseTransactionalTaskBilling(task) {
		_, err := FinalizeTaskTerminalTransactional(ctx, adaptor, task, fromStatus, relaycommon.FailTaskInfo(reason), reason)
		return err
	}
	won, err := task.UpdateWithStatus(fromStatus)
	if err != nil {
		return err
	}
	if !won {
		return nil
	}
	finalizeTerminalTask(ctx, adaptor, task, relaycommon.FailTaskInfo(reason))
	return nil
}

func failTasksFromPoll(ctx context.Context, adaptor TaskPollingAdaptor, tasks []*model.Task, reason string) error {
	var firstErr error
	for _, task := range tasks {
		if task == nil {
			continue
		}
		if err := failTaskFromPoll(ctx, adaptor, task, task.Status, reason); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
