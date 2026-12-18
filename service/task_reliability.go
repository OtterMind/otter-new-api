package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const (
	// TaskSubmissionStaleOrphanSeconds is the staleness threshold after which a
	// prepared, dispatched, or unpersisted accepted submission is reclaimed by
	// the independent reconciliation worker.
	TaskSubmissionStaleOrphanSeconds int64 = 300
)

// TaskReliabilityActive reports whether durable pre-outbound submission
// journaling, reconciliation, and transactional final billing are active for info.
func TaskReliabilityActive(info *relaycommon.RelayInfo) bool {
	if common.CredentialPoolTaskReliabilityEnabled {
		return true
	}
	if common.CredentialPoolEnabled && info != nil && info.ChannelMeta != nil && info.CredentialVersionID > 0 {
		return true
	}
	return false
}

// ExtractClientIdempotencyKey reads an optional client idempotency key from
// request headers. Missing or blank headers return nil.
func ExtractClientIdempotencyKey(c *gin.Context) (*string, error) {
	if c == nil || c.Request == nil {
		return nil, nil
	}
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if key == "" {
		key = strings.TrimSpace(c.GetHeader("X-Idempotency-Key"))
	}
	if key == "" {
		return nil, nil
	}
	if len(key) > 128 || strings.ContainsAny(key, "\r\n\x00") {
		return nil, errors.New("invalid Idempotency-Key header")
	}
	return &key, nil
}

// ComputeTaskRequestDigest hashes normalized request metadata and payload into
// a SHA-256 hex digest without persisting raw media or secrets.
func ComputeTaskRequestDigest(c *gin.Context, modelName, action string) string {
	h := sha256.New()
	if c != nil && c.Request != nil {
		_, _ = io.WriteString(h, c.Request.Method)
		_, _ = io.WriteString(h, "\n")
		if c.Request.URL != nil {
			_, _ = io.WriteString(h, common.NormalizeRelayPath(c.Request.URL.Path))
		}
		_, _ = io.WriteString(h, "\n")
	}
	_, _ = io.WriteString(h, strings.TrimSpace(modelName))
	_, _ = io.WriteString(h, "\n")
	_, _ = io.WriteString(h, strings.TrimSpace(action))
	_, _ = io.WriteString(h, "\n")
	if c != nil {
		if storage, err := common.GetBodyStorage(c); err == nil && storage != nil {
			if raw, readErr := storage.Bytes(); readErr == nil {
				_, _ = h.Write(raw)
			}
			_, _ = storage.Seek(0, io.SeekStart)
			c.Request.Body = io.NopCloser(storage)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func buildTaskBillingSnapshotJSON(info *relaycommon.RelayInfo) string {
	if info == nil {
		return ""
	}
	var discount *float64
	if info.PriceData.HasUserModelDiscount {
		d := info.PriceData.UserModelDiscount
		discount = &d
	}
	bc := &model.TaskBillingContext{
		ModelPrice:          info.PriceData.ModelPrice,
		GroupRatio:          info.PriceData.GroupRatioInfo.GroupRatio,
		UserModelDiscount:   discount,
		ModelDiscountSource: info.PriceData.ModelDiscountSource,
		DiscountGroup:       info.PriceData.DiscountGroup,
		ModelRatio:          info.PriceData.ModelRatio,
		OtherRatios:         info.PriceData.OtherRatios(),
		OriginModelName:     info.OriginModelName,
		PerCallBilling:      common.StringsContains(constant.TaskPricePatches, info.OriginModelName) || info.PriceData.UsePrice,
		TieredSnapshot:      info.TieredBillingSnapshot,
	}
	b, err := common.Marshal(bc)
	if err != nil {
		return ""
	}
	return string(b)
}

// ClaimTaskSubmissionIdempotency claims an optional client Idempotency-Key and
// creates a pre-billing `prepared` submission journal row BEFORE PreConsumeBilling
// runs. When an existing submission already produced a durable Task, that Task is
// returned immediately so the caller skips billing and upstream dispatch cleanly.
func ClaimTaskSubmissionIdempotency(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	platform constant.TaskPlatform,
) (*model.TaskSubmission, *model.Task, *taskdto.TaskError) {
	if info == nil || info.ChannelMeta == nil {
		return nil, nil, TaskErrorWrapperLocal(errors.New("relay channel metadata missing"), "task_prepare_failed", http.StatusInternalServerError)
	}
	idempKey, err := ExtractClientIdempotencyKey(c)
	if err != nil {
		return nil, nil, TaskErrorWrapperLocal(err, "invalid_idempotency_key", http.StatusBadRequest)
	}
	digest := ComputeTaskRequestDigest(c, info.OriginModelName, info.Action)
	endpoint := ""
	if c != nil && c.Request != nil && c.Request.URL != nil {
		endpoint = common.NormalizeRelayPath(c.Request.URL.Path)
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	// Always allocate a fresh operation ID per new submission attempt so retries
	// after a definite pre-send refusal never collide with a rejected journal row.
	operationID := model.GenerateTaskOperationID()
	freezeSeconds := int64(common.CredentialPoolReconcileFreezeMinutes) * 60
	if freezeSeconds <= 0 {
		freezeSeconds = 72 * 3600
	}
	now := common.GetTimestamp()
	attempt := max(info.RetryIndex+1, 1)

	sub := &model.TaskSubmission{
		OperationID:          operationID,
		UserID:               info.UserId,
		Endpoint:             endpoint,
		IdempotencyKey:       idempKey,
		RequestDigest:        digest,
		ChannelID:            info.ChannelId,
		Platform:             string(platform),
		ModelName:            info.OriginModelName,
		CredentialPoolID:     info.CredentialPoolID,
		CredentialSlotID:     info.CredentialSlotID,
		CredentialVersionID:  info.CredentialVersionID,
		CredentialAccountRef: info.CredentialAccountRef,
		Attempt:              attempt,
		State:                model.TaskSubmissionStatePrepared,
		PublicTaskID:         info.PublicTaskID,
		TokenID:              info.TokenId,
		Group:                info.UsingGroup,
		PreConsumedQuota:     0,
		BillingSnapshotJSON:  buildTaskBillingSnapshotJSON(info),
		FreezeDeadlineAt:     now + freezeSeconds,
	}

	stored, reused, err := model.LookupOrCreateTaskSubmission(sub)
	if err != nil {
		if errors.Is(err, model.ErrIdempotencyPayloadConflict) {
			taskErr := TaskErrorWrapperLocal(err, "idempotency_key_conflict", http.StatusConflict)
			taskErr.NoRetry = true
			return nil, nil, taskErr
		}
		taskErr := TaskErrorWrapperLocal(fmt.Errorf("failed to persist task submission journal: %w", err), "task_journal_failed", http.StatusInternalServerError)
		taskErr.NoRetry = true
		return nil, nil, taskErr
	}

	if reused {
		info.TaskRelayInfo.OperationID = stored.OperationID
		if c != nil {
			common.SetContextKey(c, constant.ContextKeyTaskOperationID, stored.OperationID)
		}
		if stored.PublicTaskID != "" {
			if existingTask, exists, lookupErr := model.GetByTaskId(info.UserId, stored.PublicTaskID); lookupErr == nil && exists && existingTask != nil {
				return stored, existingTask, nil
			}
		}
		if stored.State == model.TaskSubmissionStateRejected {
			taskErr := TaskErrorWrapperLocal(
				errors.New("request with this Idempotency-Key was previously rejected"),
				"idempotency_previously_rejected",
				http.StatusConflict,
			)
			taskErr.NoRetry = true
			return stored, nil, taskErr
		}
		// Existing idempotent submission has not produced a persisted task yet.
		taskErr := TaskErrorWrapperLocal(
			fmt.Errorf("request with this Idempotency-Key is already being processed (state=%s)", stored.State),
			"idempotency_in_progress",
			http.StatusConflict,
		)
		taskErr.NoRetry = true
		return stored, nil, taskErr
	}

	info.TaskRelayInfo.OperationID = stored.OperationID
	if c != nil {
		common.SetContextKey(c, constant.ContextKeyTaskOperationID, stored.OperationID)
		common.SetContextKey(c, constant.ContextKeyTaskRequestDigest, digest)
	}
	return stored, nil, nil
}

// sanitizeSubmissionErrorCode restricts persisted task_submissions.last_error
// to short machine codes so raw upstream error bodies, URLs, or credentials are
// never stored or exposed on idempotent replay.
func sanitizeSubmissionErrorCode(code string) string {
	code = strings.TrimSpace(code)
	if code == "" || len(code) > 64 {
		return "submission_error"
	}
	for i := range len(code) {
		ch := code[i]
		valid := (ch >= 'a' && ch <= 'z') ||
			(ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') ||
			ch == '_' || ch == '-' || ch == '.' || ch == ':'
		if !valid {
			return "submission_error"
		}
	}
	return code
}

// PreConsumeJournaledTaskBilling performs the FIRST pre-consumption for a
// journaled task submission atomically inside a single primary-DB transaction
// (token debit + wallet OR subscription debit + task_submissions funding
// metadata update). Source selection, quota guards, unlimited tokens, and
// playground semantics match NewBillingSession / PreConsumeBilling.
func PreConsumeJournaledTaskBilling(
	c *gin.Context,
	operationID string,
	preConsumedQuota int,
	relayInfo *relaycommon.RelayInfo,
) *types.NewAPIError {
	if relayInfo == nil {
		return types.NewError(errors.New("relayInfo is nil"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	if relayInfo.QuotaClamp != nil {
		return types.NewErrorWithStatusCode(
			relayInfo.QuotaClamp,
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if preConsumedQuota < 0 {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("pre-consume quota cannot be negative: %d", preConsumedQuota),
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if relayInfo.Billing != nil {
		return PreConsumeBilling(c, preConsumedQuota, relayInfo)
	}

	relayInfo.ForcePreConsume = true
	pref := common.NormalizeBillingPreference(relayInfo.UserSetting.BillingPreference)
	snapshotJSON := buildTaskBillingSnapshotJSON(relayInfo)

	baseParams := func(source string, quota int, requestID string) model.JournaledTaskPreConsumeParams {
		p := model.JournaledTaskPreConsumeParams{
			OperationID:         operationID,
			UserID:              relayInfo.UserId,
			TokenID:             relayInfo.TokenId,
			TokenKey:            relayInfo.TokenKey,
			TokenUnlimited:      relayInfo.TokenUnlimited,
			IsPlayground:        relayInfo.IsPlayground,
			BillingSource:       source,
			Quota:               quota,
			RequestID:           requestID,
			BillingModelName:    relayInfo.GetBillingModelName(),
			Group:               relayInfo.UsingGroup,
			PublicTaskID:        relayInfo.PublicTaskID,
			BillingSnapshotJSON: snapshotJSON,
		}
		if relayInfo.ChannelMeta != nil {
			p.ChannelID = relayInfo.ChannelId
			p.CredentialPoolID = relayInfo.CredentialPoolID
			p.CredentialSlotID = relayInfo.CredentialSlotID
			p.CredentialVersionID = relayInfo.CredentialVersionID
			p.CredentialAccountRef = relayInfo.CredentialAccountRef
		}
		return p
	}

	mapTokenInsufficientErr := func() *types.NewAPIError {
		remainQuota := 0
		if token, tokenErr := model.GetTokenByKey(relayInfo.TokenKey, false); tokenErr == nil && token != nil {
			remainQuota = token.RemainQuota
		}
		err := fmt.Errorf("token quota is not enough, token remain quota: %s, need quota: %s",
			logger.FormatQuota(remainQuota), logger.FormatQuota(preConsumedQuota))
		return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden,
			types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}

	tryWallet := func() (*BillingSession, *types.NewAPIError) {
		userQuota, err := model.GetUserQuota(relayInfo.UserId, false)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if userQuota <= 0 {
			return nil, types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgQuotaUserInsufficient, map[string]any{"Remaining": logger.FormatQuota(userQuota)})),
				types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
				types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		if userQuota-preConsumedQuota < 0 {
			return nil, types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgQuotaPreConsumeInsufficient, map[string]any{"Remaining": logger.FormatQuota(userQuota), "Required": logger.FormatQuota(preConsumedQuota)})),
				types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
				types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		relayInfo.UserQuota = userQuota

		res, err := model.PreConsumeJournaledTaskReservation(baseParams(BillingSourceWallet, preConsumedQuota, ""))
		if err != nil {
			if errors.Is(err, model.ErrJournaledTokenQuotaInsufficient) {
				return nil, mapTokenInsufficientErr()
			}
			if errors.Is(err, model.ErrJournaledWalletQuotaInsufficient) {
				latestQuota, qErr := model.GetUserQuota(relayInfo.UserId, false)
				if qErr != nil {
					latestQuota = 0
				}
				return nil, types.NewErrorWithStatusCode(
					errors.New(i18n.T(c, i18n.MsgQuotaUserInsufficient, map[string]any{"Remaining": logger.FormatQuota(latestQuota)})),
					types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
					types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
			}
			return nil, types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}

		session := &BillingSession{
			relayInfo:        relayInfo,
			funding:          &WalletFunding{userId: relayInfo.UserId, consumed: res.EffectiveQuota},
			preConsumedQuota: res.EffectiveQuota,
			tokenConsumed:    res.TokenConsumed,
			lang:             i18n.StatedLang(c),
		}
		session.syncRelayInfo()
		return session, nil
	}

	trySubscription := func() (*BillingSession, *types.NewAPIError) {
		subConsume := max(preConsumedQuota, 1)
		reqID := strings.TrimSpace(relayInfo.RequestId)
		if reqID == "" {
			reqID = operationID
		}
		res, err := model.PreConsumeJournaledTaskReservation(baseParams(BillingSourceSubscription, subConsume, reqID))
		if err != nil {
			if errors.Is(err, model.ErrJournaledTokenQuotaInsufficient) {
				return nil, mapTokenInsufficientErr()
			}
			errMsg := err.Error()
			if strings.Contains(errMsg, "no active subscription") || strings.Contains(errMsg, "subscription quota insufficient") {
				return nil, types.NewErrorWithStatusCode(
					errors.New(i18n.T(c, i18n.MsgQuotaSubscriptionInsufficient, map[string]any{"Error": errMsg})),
					types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
					types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
			}
			return nil, types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}

		subFunding := &SubscriptionFunding{
			requestId:       reqID,
			userId:          relayInfo.UserId,
			modelName:       relayInfo.GetBillingModelName(),
			amount:          int64(subConsume),
			subscriptionId:  res.SubscriptionRes.UserSubscriptionId,
			preConsumed:     res.SubscriptionRes.PreConsumed,
			AmountTotal:     res.SubscriptionRes.AmountTotal,
			AmountUsedAfter: res.SubscriptionRes.AmountUsedAfter,
		}
		if planInfo, planErr := model.GetSubscriptionPlanInfoByUserSubscriptionId(subFunding.subscriptionId); planErr == nil && planInfo != nil {
			subFunding.PlanId = planInfo.PlanId
			subFunding.PlanTitle = planInfo.PlanTitle
		}
		session := &BillingSession{
			relayInfo:        relayInfo,
			funding:          subFunding,
			preConsumedQuota: res.EffectiveQuota,
			tokenConsumed:    res.TokenConsumed,
			lang:             i18n.StatedLang(c),
		}
		session.syncRelayInfo()
		return session, nil
	}

	var session *BillingSession
	var apiErr *types.NewAPIError
	switch pref {
	case "subscription_only":
		session, apiErr = trySubscription()
	case "wallet_only":
		session, apiErr = tryWallet()
	case "wallet_first":
		session, apiErr = tryWallet()
		if apiErr != nil && apiErr.GetErrorCode() == types.ErrorCodeInsufficientUserQuota {
			session, apiErr = trySubscription()
		}
	case "subscription_first":
		fallthrough
	default:
		hasSub, subCheckErr := model.HasActiveUserSubscription(relayInfo.UserId)
		if subCheckErr != nil {
			return types.NewError(subCheckErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if !hasSub {
			session, apiErr = tryWallet()
		} else {
			session, apiErr = trySubscription()
			if apiErr != nil && apiErr.GetErrorCode() == types.ErrorCodeInsufficientUserQuota {
				allowOverflow, overflowErr := model.UserActiveSubscriptionsAllowWalletOverflow(relayInfo.UserId)
				if overflowErr != nil {
					return types.NewError(overflowErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
				}
				if allowOverflow {
					session, apiErr = tryWallet()
				}
			}
		}
	}
	if apiErr != nil {
		return apiErr
	}
	relayInfo.Billing = session
	return nil
}

// RejectJournaledTaskSubmission atomically rejects a pre-dispatch or definitely
// rejected journaled submission and refunds any reserved quota via the unique
// final_disposition key. It always marks BillingSession as externally handled
// so deferred BillingSession.Refund never races or double-refunds on DB errors.
func RejectJournaledTaskSubmission(info *relaycommon.RelayInfo, operationID, safeReason string) error {
	if info != nil && info.Billing != nil {
		if bs, ok := info.Billing.(*BillingSession); ok {
			bs.MarkRefundedExternally()
		}
	}
	if operationID == "" {
		return nil
	}
	reqID := operationID
	tokenKey := ""
	isPlayground := false
	if info != nil {
		if strings.TrimSpace(info.RequestId) != "" {
			reqID = strings.TrimSpace(info.RequestId)
		}
		tokenKey = info.TokenKey
		isPlayground = info.IsPlayground
	}
	_, _, err := model.RejectAndRefundTaskSubmission(
		operationID,
		reqID,
		tokenKey,
		isPlayground,
		sanitizeSubmissionErrorCode(safeReason),
	)
	return err
}

// RecordTaskSubmissionPreConsumed records the actual funding reservation and
// billing snapshot onto the prepared submission row (used only on non-initial
// retry updates when BillingSession already existed).
func RecordTaskSubmissionPreConsumed(operationID string, info *relaycommon.RelayInfo, actualPreConsumedQuota int) error {
	if operationID == "" {
		return nil
	}
	updates := map[string]any{
		"pre_consumed_quota": max(actualPreConsumedQuota, 0),
	}
	if info != nil {
		updates["billing_source"] = info.BillingSource
		updates["subscription_id"] = info.SubscriptionId
		updates["token_id"] = info.TokenId
		updates["group"] = info.UsingGroup
		updates["public_task_id"] = info.PublicTaskID
		updates["billing_snapshot_json"] = buildTaskBillingSnapshotJSON(info)
		if info.ChannelMeta != nil {
			updates["channel_id"] = info.ChannelId
			updates["credential_pool_id"] = info.CredentialPoolID
			updates["credential_slot_id"] = info.CredentialSlotID
			updates["credential_version_id"] = info.CredentialVersionID
			updates["credential_account_ref"] = info.CredentialAccountRef
		}
	}
	return model.UpdateTaskSubmissionFields(operationID, updates)
}

// MarkTaskSubmissionDispatched transitions an unleased prepared submission row
// to `dispatched` immediately before sending the HTTP request upstream.
func MarkTaskSubmissionDispatched(operationID, publicTaskID string, actualPreConsumedQuota int) error {
	if operationID == "" {
		return nil
	}
	updated, err := model.MarkTaskSubmissionDispatchedConditional(operationID, publicTaskID, actualPreConsumedQuota)
	if err != nil {
		return err
	}
	if !updated {
		return model.ErrSubmissionLeaseLost
	}
	return nil
}

func MarkTaskSubmissionRejected(operationID, reason string) error {
	if operationID == "" {
		return nil
	}
	return model.UpdateTaskSubmissionFields(operationID, map[string]any{
		"state":      model.TaskSubmissionStateRejected,
		"last_error": sanitizeSubmissionErrorCode(reason),
	})
}

func MarkTaskSubmissionAccepted(operationID, publicTaskID, provider, accountRef, upstreamTaskID string, actualPreConsumedQuota int) error {
	if operationID == "" {
		return nil
	}
	return model.UpdateTaskSubmissionFields(operationID, map[string]any{
		"state":                 model.TaskSubmissionStateAccepted,
		"public_task_id":        publicTaskID,
		"upstream_task_id":      upstreamTaskID,
		"upstream_identity_key": model.BuildUpstreamIdentityKey(provider, accountRef, upstreamTaskID),
		"pre_consumed_quota":    max(actualPreConsumedQuota, 0),
	})
}

// UpdateTaskSubmissionQuota syncs the journal's recorded pre_consumed_quota
// after an incremental Reserve or post-insert SettleBilling changes the charged amount.
func UpdateTaskSubmissionQuota(operationID string, actualQuota int) error {
	if operationID == "" {
		return nil
	}
	return model.UpdateTaskSubmissionFields(operationID, map[string]any{
		"pre_consumed_quota": max(actualQuota, 0),
	})
}

func MarkTaskSubmissionUnknown(operationID, publicTaskID, provider, accountRef, upstreamTaskID, reason string) error {
	if operationID == "" {
		return nil
	}
	now := common.GetTimestamp()
	updates := map[string]any{
		"state":             model.TaskSubmissionStateUnknownReconcile,
		"first_unknown_at":  now,
		"next_reconcile_at": now + 30,
		"last_error":        sanitizeSubmissionErrorCode(reason),
	}
	if publicTaskID != "" {
		updates["public_task_id"] = publicTaskID
	}
	if upstreamTaskID != "" {
		updates["upstream_task_id"] = upstreamTaskID
		updates["upstream_identity_key"] = model.BuildUpstreamIdentityKey(provider, accountRef, upstreamTaskID)
	}
	return model.UpdateTaskSubmissionFields(operationID, updates)
}

// IsSubmissionUnknownHTTPStatus reports whether an upstream HTTP status code
// after dispatch leaves external acceptance uncertain (e.g. 5xx, 408, 499) and
// therefore must enter reconciliation instead of definite rejection/refund.
func IsSubmissionUnknownHTTPStatus(statusCode int) bool {
	return statusCode >= http.StatusInternalServerError ||
		statusCode == http.StatusRequestTimeout ||
		statusCode == 499
}

// IsSubmissionUnknownOutcomeError reports whether an error during upstream
// submission leaves the external execution state uncertain (e.g. network drop,
// timeout, EOF, or 2xx parse failure) rather than a definite pre-send refusal.
func IsSubmissionUnknownOutcomeError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrCredentialPoolOriginDenied) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	msg := strings.ToLower(err.Error())
	// Definite pre-accept dial failures can be rejected safely.
	if containsAny(msg, "connection refused", "no such host", "network is unreachable") {
		return false
	}
	return true
}

// FinalizeTaskTerminalTransactional atomically commits a task's terminal state
// together with its single unique final_disposition billing event (and DB quota
// adjustments when direct DB mode applies), then updates caches/logs outside
// the main-DB transaction so log failures never cause duplicate billing.
func FinalizeTaskTerminalTransactional(
	ctx context.Context,
	adaptor TaskPollingAdaptor,
	task *model.Task,
	fromStatus model.TaskStatus,
	taskResult *relaycommon.TaskInfo,
	failReason string,
) (bool, error) {
	if task == nil {
		return false, nil
	}
	preConsumed := task.Quota
	finalQuota, disposition, reasonMsg, clamps := computeFinalTaskSettlement(ctx, adaptor, task, taskResult, failReason)
	delta := finalQuota - preConsumed

	operationID := task.OperationID
	if operationID == "" {
		operationID = "task:" + task.TaskID
	}
	event := &model.TaskBillingEvent{
		OperationID:      operationID,
		Stage:            model.TaskBillingEventStageFinalDisposition,
		Disposition:      disposition,
		TaskID:           task.TaskID,
		UserID:           task.UserId,
		TokenID:          task.PrivateData.TokenId,
		ChannelID:        task.ChannelId,
		Group:            task.Group,
		ModelName:        taskModelName(task),
		BillingSource:    task.PrivateData.BillingSource,
		SubscriptionID:   task.PrivateData.SubscriptionId,
		PreConsumedQuota: preConsumed,
		FinalQuota:       finalQuota,
		QuotaDelta:       delta,
		Reason:           reasonMsg.Error(),
		NodeName:         task.PrivateData.NodeName,
	}

	applyDirectInTx := !common.BatchUpdateEnabled
	won, storedEvent, err := model.TransitionTaskAndRecordFinalBilling(task, fromStatus, event, applyDirectInTx)
	if err != nil {
		return false, err
	}
	if !won {
		return false, nil
	}
	if storedEvent != nil && storedEvent.State == model.TaskBillingEventStateApplied {
		task.Quota = finalQuota
		postCommitTaskBillingEventEffects(ctx, task, storedEvent, reasonMsg, clamps...)
	}
	if taskResult != nil {
		perfmetrics.RecordTaskResult(task, taskResult)
	}
	reportFinalTask(task)
	return true, nil
}

func computeFinalTaskSettlement(
	ctx context.Context,
	adaptor TaskPollingAdaptor,
	task *model.Task,
	taskResult *relaycommon.TaskInfo,
	failReason string,
) (finalQuota int, disposition string, reasonMsg *common.Message, clamps []*common.QuotaClamp) {
	preConsumed := task.Quota
	if task.Status == model.TaskStatusFailure {
		if preConsumed == 0 {
			return 0, model.TaskBillingDispositionNoop, common.NewMessage("No quota to refund"), nil
		}
		if failReason == "" {
			failReason = task.FailReason
		}
		return 0, model.TaskBillingDispositionRefund, common.NewMessage("Task failed: {{reason}}", map[string]any{"reason": failReason}), nil
	}

	// Success settlement preserves the exact priority chain of settleTaskBillingOnComplete:
	// 1. tiered snapshot -> 2. per-call -> 3. adaptor adjustment -> 4. token recalculation.
	if bc := task.PrivateData.BillingContext; bc != nil && bc.TieredSnapshot != nil {
		if taskResult != nil {
			result, usageFacts, err := EvaluateTaskCompletionUsage(bc.TieredSnapshot, taskResult.UsageFacts)
			if err != nil {
				logger.LogWarn(ctx, common.LogText("task %s expression settlement failed, keeping the pre-consumed quota: %v", task.TaskID, err))
				return preConsumed, model.TaskBillingDispositionSettle, common.NewMessage("Kept pre-consumed quota after expression evaluation fallback"), nil
			}
			bc.TieredSnapshot.UsageFacts = usageFacts
			bc.TieredSnapshot.EstimatedTier = result.MatchedTier
			if result.Clamp != nil {
				clamps = append(clamps, result.Clamp)
			}
			return result.ActualQuotaAfterGroup, model.TaskBillingDispositionSettle, common.NewMessage("Settled by the task usage expression"), clamps
		}
		return preConsumed, model.TaskBillingDispositionSettle, common.NewMessage("Settled with pre-consumed quota"), nil
	}
	if bc := task.PrivateData.BillingContext; bc != nil && bc.PerCallBilling {
		return preConsumed, model.TaskBillingDispositionSettle, common.NewMessage("Billed per request"), nil
	}
	if adaptor != nil && taskResult != nil {
		if actualQuota := adaptor.AdjustBillingOnComplete(task, taskResult); actualQuota > 0 {
			return actualQuota, model.TaskBillingDispositionSettle, common.NewMessage("Adjusted by the channel adaptor"), nil
		}
	}
	if taskResult != nil {
		tokens := taskResult.TotalTokens
		if tokens == 0 && taskResult.CompletionTokens > 0 {
			tokens = taskResult.CompletionTokens
		}
		if tokens > 0 {
			if actualQuota, reason, clamp, ok := evaluateTokenRecalculationQuota(task, tokens); ok {
				if clamp != nil {
					clamps = append(clamps, clamp)
				}
				return actualQuota, model.TaskBillingDispositionSettle, reason, clamps
			}
		}
	}
	return preConsumed, model.TaskBillingDispositionSettle, common.NewMessage("Settled with pre-consumed quota"), nil
}

func postCommitTaskBillingEventEffects(
	ctx context.Context,
	task *model.Task,
	event *model.TaskBillingEvent,
	reasonMsg *common.Message,
	clamps ...*common.QuotaClamp,
) {
	_, _ = applyPostCommitTaskBillingEventEffects(ctx, task, event, reasonMsg, true, clamps...)
}

func applyPostCommitTaskBillingEventEffects(
	ctx context.Context,
	task *model.Task,
	event *model.TaskBillingEvent,
	reasonMsg *common.Message,
	syncCaches bool,
	clamps ...*common.QuotaClamp,
) (bool, error) {
	if event == nil {
		return false, nil
	}
	if syncCaches {
		var tokenKey string
		if event.TokenID > 0 {
			tokenKey = resolveTokenKey(ctx, event.TokenID, event.TaskID)
		}
		model.SyncTaskBillingEventCaches(event, tokenKey)
	}

	if event.LogRecorded {
		return false, nil
	}
	backoff := min(int64(30)*(1<<min(max(event.AttemptCount, 0), 5)), 900)
	if event.QuotaDelta == 0 {
		if err := model.MarkTaskBillingEventLogRecorded(event.ID); err != nil {
			_ = model.RecordTaskBillingEventRetryFailure(event.ID, err.Error(), backoff)
			event.LogRecorded = false
			logger.LogWarn(ctx, common.LogText("credential_pool_billing alert=log_mark_failed event_id=%d operation_id=%s error=%v",
				event.ID, event.OperationID, err))
			return false, err
		}
		event.LogRecorded = true
		return true, nil
	}
	if reasonMsg == nil {
		reasonMsg = common.NewMessage(event.Reason)
	}
	var other *model.LogOther
	if task != nil {
		other = taskBillingOther(task)
	} else {
		other = model.NewLogOther()
		other.SetPublic("is_task", true)
	}
	if event.TaskID != "" {
		other.SetPublic("task_id", event.TaskID)
	}
	other.SetPublic("operation_id", event.OperationID)
	other.SetPublic("pre_consumed_quota", event.PreConsumedQuota)
	other.SetPublic("actual_quota", event.FinalQuota)
	for _, clamp := range clamps {
		attachQuotaSaturationToOther(other, clamp)
	}
	logType := model.LogTypeConsume
	logQuota := event.QuotaDelta
	if event.QuotaDelta < 0 {
		logType = model.LogTypeRefund
		logQuota = -event.QuotaDelta
	}
	if err := model.RecordTaskBillingLogWithError(model.RecordTaskBillingLogParams{
		UserId:    event.UserID,
		LogType:   logType,
		Content:   []*common.Message{reasonMsg},
		ChannelId: event.ChannelID,
		ModelName: event.ModelName,
		Quota:     logQuota,
		TokenId:   event.TokenID,
		Group:     event.Group,
		Other:     other,
		NodeName:  event.NodeName,
	}); err != nil {
		_ = model.RecordTaskBillingEventRetryFailure(event.ID, err.Error(), backoff)
		event.LogRecorded = false
		logger.LogWarn(ctx, common.LogText("credential_pool_billing alert=log_record_failed event_id=%d operation_id=%s attempts=%d error=%v",
			event.ID, event.OperationID, event.AttemptCount+1, err))
		return false, err
	}
	if err := model.MarkTaskBillingEventLogRecorded(event.ID); err != nil {
		_ = model.RecordTaskBillingEventRetryFailure(event.ID, err.Error(), backoff)
		event.LogRecorded = false
		logger.LogWarn(ctx, common.LogText("credential_pool_billing alert=log_mark_failed event_id=%d operation_id=%s error=%v",
			event.ID, event.OperationID, err))
		return false, err
	}
	event.LogRecorded = true
	return true, nil
}

// TaskBillingReplaySummary summarizes one billing replay pass.
type TaskBillingReplaySummary struct {
	Scanned int `json:"scanned"`
	Applied int `json:"applied"`
	Logged  int `json:"logged"`
	Failed  int `json:"failed"`
}

// RunTaskBillingReplayOnce replays any pending TaskBillingEvent rows (e.g.
// after a crash between terminal state commit and ledger/log completion).
func RunTaskBillingReplayOnce(ctx context.Context, report func(processed, total int)) TaskBillingReplaySummary {
	summary := TaskBillingReplaySummary{}
	if ctx == nil {
		ctx = context.Background()
	}
	events, err := model.ListDueTaskBillingEvents(100)
	if err != nil {
		logger.LogError(ctx, common.LogText("credential_pool_billing alert=replay_query_failed error=%v", err))
		return summary
	}
	summary.Scanned = len(events)
	for i, event := range events {
		if ctx.Err() != nil {
			break
		}
		if report != nil {
			report(i, len(events))
		}
		current := event
		appliedNow := false
		if current.State == model.TaskBillingEventStatePending {
			applied, didApply, applyErr := model.ApplyPendingTaskBillingEventTx(current.ID)
			if applyErr != nil {
				summary.Failed++
				backoff := min(int64(30)*(1<<min(max(current.AttemptCount, 0), 5)), 900)
				_ = model.RecordTaskBillingEventRetryFailure(current.ID, applyErr.Error(), backoff)
				logger.LogError(ctx, common.LogText("credential_pool_billing alert=replay_failed event_id=%d operation_id=%s attempts=%d error=%v",
					current.ID, current.OperationID, current.AttemptCount+1, applyErr))
				continue
			}
			current = applied
			appliedNow = didApply
			if appliedNow {
				summary.Applied++
			}
		}
		if current != nil && current.State == model.TaskBillingEventStateApplied && (!current.LogRecorded || appliedNow) {
			var task *model.Task
			if !current.LogRecorded && current.TaskID != "" {
				if t, exists, lookupErr := model.GetByTaskId(current.UserID, current.TaskID); lookupErr == nil && exists {
					task = t
				}
			}
			logged, logErr := applyPostCommitTaskBillingEventEffects(ctx, task, current, common.NewMessage(current.Reason), appliedNow)
			if logErr != nil {
				summary.Failed++
			} else if logged {
				summary.Logged++
			}
		}
	}
	if report != nil && ctx.Err() == nil {
		report(len(events), len(events))
	}
	return summary
}

// TaskReconcileSummary summarizes one independent reconciliation pass.
type TaskReconcileSummary struct {
	Claimed         int `json:"claimed"`
	Recovered       int `json:"recovered"`
	RefundedExpired int `json:"refunded_expired"`
	ManualEscalated int `json:"manual_escalated"`
	Rescheduled     int `json:"rescheduled"`
}

// RunTaskReconciliationOnce processes unknown-outcome submissions, due
// freeze-expired manual_review submissions, and stale prepared/dispatched/
// unpersisted-accepted orphans in a queue isolated from normal polling cutoffs.
func RunTaskReconciliationOnce(ctx context.Context, report func(processed, total int)) TaskReconcileSummary {
	summary := TaskReconcileSummary{}
	if ctx == nil {
		ctx = context.Background()
	}
	owner := common.NodeName
	if owner == "" {
		owner = "node"
	}
	submissions, err := model.ClaimReconcilableTaskSubmissions(owner, 60, TaskSubmissionStaleOrphanSeconds, 50)
	if err != nil {
		logger.LogError(ctx, common.LogText("credential_pool_reconcile alert=claim_failed error=%v", err))
		return summary
	}
	summary.Claimed = len(submissions)
	now := common.GetTimestamp()

	for i, sub := range submissions {
		if ctx.Err() != nil {
			break
		}
		if report != nil {
			report(i, len(submissions))
		}
		outcome := reconcileOneSubmission(ctx, sub, owner, now)
		switch outcome {
		case "recovered":
			summary.Recovered++
		case "refunded_expired":
			summary.RefundedExpired++
		case "manual_escalated":
			summary.ManualEscalated++
		case "lease_lost":
			// Another worker took over after lease expiry; do not count as rescheduled.
		default:
			summary.Rescheduled++
		}
	}
	if report != nil && ctx.Err() == nil {
		report(len(submissions), len(submissions))
	}
	return summary
}

func reconcileOneSubmission(ctx context.Context, sub *model.TaskSubmission, owner string, now int64) string {
	if sub == nil {
		return "rescheduled"
	}

	// 1. Check if a durable Task row already exists for this submission.
	if sub.PublicTaskID != "" {
		if existing, exists, err := model.GetByTaskId(sub.UserID, sub.PublicTaskID); err == nil && exists && existing != nil {
			return reconcileSubmissionWithExistingTask(ctx, sub, existing, owner, now)
		}
	}

	// 2. Stale pre-dispatch `prepared` orphan: never reached upstream, so release
	// any pre-consumed reservation cleanly without upstream cost risk or
	// decrementing unincremented usage counters.
	if sub.State == model.TaskSubmissionStatePrepared {
		if sub.PreConsumedQuota > 0 {
			event := buildOrphanRefundBillingEvent(sub, "Pre-dispatch task submission expired before upstream call")
			created, stored, err := model.ReleaseOrphanSubmissionReservationWithLease(
				sub.OperationID,
				owner,
				now,
				event,
				model.TaskSubmissionStateRefunded,
				false,
				sub.ReconcileAttempts+1,
				"stale prepared orphan released before upstream dispatch",
				!common.BatchUpdateEnabled,
			)
			if errors.Is(err, model.ErrSubmissionLeaseLost) {
				return "lease_lost"
			}
			if err != nil {
				logger.LogError(ctx, common.LogText("credential_pool_reconcile alert=prepared_refund_failed operation_id=%s error=%v", sub.OperationID, err))
				return rescheduleSubmissionWithLease(sub, owner, sub.ReconcileAttempts+1, now, "prepared_refund_failed", false)
			}
			if created && stored != nil && stored.State == model.TaskBillingEventStateApplied {
				postCommitTaskBillingEventEffects(ctx, nil, stored, common.NewMessage(stored.Reason))
			}
			return "refunded_expired"
		}
		updated, err := model.UpdateTaskSubmissionWithLease(sub.OperationID, owner, now, map[string]any{
			"state":       model.TaskSubmissionStateRejected,
			"lease_owner": "",
			"lease_until": int64(0),
			"last_error":  "stale prepared submission expired before billing or dispatch",
		})
		if err != nil || !updated {
			return "lease_lost"
		}
		return "recovered"
	}

	// 3. Stale `dispatched` or unpersisted `accepted` orphan: promote into the
	// unknown-outcome reconciliation flow using its original timestamp.
	promotedFromOrphan := false
	if sub.State == model.TaskSubmissionStateDispatched || sub.State == model.TaskSubmissionStateAccepted {
		promotedFromOrphan = true
		if sub.FirstUnknownAt == 0 {
			if sub.UpdatedAt > 0 {
				sub.FirstUnknownAt = sub.UpdatedAt
			} else {
				sub.FirstUnknownAt = now
			}
		}
	}

	// 4. Freeze-deadline-expired `manual_review` submission: release the customer
	// reservation via the unique final_disposition event and flag upstream cost risk.
	if sub.State == model.TaskSubmissionStateManualReview {
		if sub.FreezeDeadlineAt > 0 && now >= sub.FreezeDeadlineAt {
			return releaseExpiredOrphanSubmission(ctx, sub, owner, sub.ReconcileAttempts+1, now)
		}
		updated, err := model.UpdateTaskSubmissionWithLease(sub.OperationID, owner, now, map[string]any{
			"lease_owner": "",
			"lease_until": int64(0),
		})
		if err != nil || !updated {
			return "lease_lost"
		}
		return "rescheduled"
	}

	// 5. If we have an upstream_task_id and adaptor, probe upstream using ONLY
	// the original bound credential and recover atomically under lease.
	if sub.UpstreamTaskID != "" && GetTaskAdaptorFunc != nil {
		outcome := probeAndRecoverSubmissionWithLease(ctx, sub, owner, now)
		if outcome == "recovered" || outcome == "lease_lost" {
			return outcome
		}
	}

	attempts := sub.ReconcileAttempts + 1
	alertThreshold := max(common.CredentialPoolReconcileAlertThreshold, 1)
	if attempts >= alertThreshold {
		logger.LogWarn(ctx, common.LogText(
			"credential_pool_reconcile alert=reconcile_failures operation_id=%s channel_id=%d version_id=%d attempts=%d age_s=%d",
			sub.OperationID, sub.ChannelID, sub.CredentialVersionID, attempts, max(now-sub.FirstUnknownAt, 0),
		))
	}

	// 6. Freeze deadline reached with no deliverable result: release customer
	// reservation via unique final_disposition and record upstream cost risk.
	if sub.FreezeDeadlineAt > 0 && now >= sub.FreezeDeadlineAt {
		return releaseExpiredOrphanSubmission(ctx, sub, owner, attempts, now)
	}

	// 7. Escalate to manual review after configured manual window (default 15m).
	manualAfter := int64(common.CredentialPoolReconcileManualMinutes) * 60
	if manualAfter > 0 && sub.FirstUnknownAt > 0 && now-sub.FirstUnknownAt >= manualAfter {
		updates := map[string]any{
			"state":              model.TaskSubmissionStateManualReview,
			"reconcile_attempts": attempts,
			"first_unknown_at":   sub.FirstUnknownAt,
			"lease_owner":        "",
			"lease_until":        int64(0),
		}
		updated, err := model.UpdateTaskSubmissionWithLease(sub.OperationID, owner, now, updates)
		if err != nil || !updated {
			return "lease_lost"
		}
		logger.LogWarn(ctx, common.LogText(
			"credential_pool_reconcile alert=manual_review_required operation_id=%s channel_id=%d version_id=%d attempts=%d",
			sub.OperationID, sub.ChannelID, sub.CredentialVersionID, attempts,
		))
		return "manual_escalated"
	}

	return rescheduleSubmissionWithLease(sub, owner, attempts, now, "", promotedFromOrphan)
}

func reconcileSubmissionWithExistingTask(
	ctx context.Context,
	sub *model.TaskSubmission,
	existing *model.Task,
	owner string,
	now int64,
) string {
	switch existing.Status {
	case model.TaskStatusSuccess:
		updated, err := model.UpdateTaskSubmissionWithLease(sub.OperationID, owner, now, map[string]any{
			"state":       model.TaskSubmissionStateCompleted,
			"lease_owner": "",
			"lease_until": int64(0),
		})
		if err != nil || !updated {
			return "lease_lost"
		}
		return "recovered"
	case model.TaskStatusFailure:
		updated, err := model.UpdateTaskSubmissionWithLease(sub.OperationID, owner, now, map[string]any{
			"state":       model.TaskSubmissionStateRefunded,
			"lease_owner": "",
			"lease_until": int64(0),
		})
		if err != nil || !updated {
			return "lease_lost"
		}
		return "recovered"
	}

	if existing.PrivateData.ReconcileState == "manual_review" {
		if sub.FreezeDeadlineAt > 0 && now >= sub.FreezeDeadlineAt {
			fromStatus := existing.Status
			existing.Status = model.TaskStatusFailure
			existing.Progress = taskcommon.ProgressComplete
			existing.FinishTime = now
			existing.FailReason = "Reconciliation freeze window expired without deliverable result"
			won, err := FinalizeTaskTerminalTransactional(ctx, nil, existing, fromStatus, nil, existing.FailReason)
			if err != nil {
				logger.LogError(ctx, common.LogText("credential_pool_reconcile alert=manual_task_expiry_refund_failed operation_id=%s task_id=%s error=%v", sub.OperationID, existing.TaskID, err))
				return rescheduleSubmissionWithLease(sub, owner, sub.ReconcileAttempts+1, now, "manual_task_expiry_refund_failed", false)
			}
			if won {
				_ = model.UpdateTaskSubmissionFields(sub.OperationID, map[string]any{
					"state":              model.TaskSubmissionStateManualReview,
					"upstream_cost_risk": true,
					"reconcile_attempts": sub.ReconcileAttempts + 1,
					"lease_owner":        "",
					"lease_until":        int64(0),
					"last_error":         "freeze window expired; customer reservation released and upstream cost risk recorded",
				})
				logger.LogWarn(ctx, common.LogText(
					"credential_pool_reconcile alert=upstream_cost_risk operation_id=%s task_id=%s channel_id=%d version_id=%d",
					sub.OperationID, existing.TaskID, sub.ChannelID, sub.CredentialVersionID,
				))
				return "refunded_expired"
			}
			// Lost race to another transition; release lease cleanly.
			_, _ = model.UpdateTaskSubmissionWithLease(sub.OperationID, owner, now, map[string]any{
				"lease_owner": "",
				"lease_until": int64(0),
			})
			return "recovered"
		}
		updated, err := model.UpdateTaskSubmissionWithLease(sub.OperationID, owner, now, map[string]any{
			"state":       model.TaskSubmissionStateManualReview,
			"lease_owner": "",
			"lease_until": int64(0),
		})
		if err != nil || !updated {
			return "lease_lost"
		}
		return "rescheduled"
	}

	// Non-terminal task is actively owned by the normal poller.
	updated, err := model.UpdateTaskSubmissionWithLease(sub.OperationID, owner, now, map[string]any{
		"state":       model.TaskSubmissionStateAccepted,
		"lease_owner": "",
		"lease_until": int64(0),
	})
	if err != nil || !updated {
		return "lease_lost"
	}
	return "recovered"
}

func buildOrphanRefundBillingEvent(sub *model.TaskSubmission, reason string) *model.TaskBillingEvent {
	if sub == nil || sub.PreConsumedQuota <= 0 {
		return nil
	}
	return &model.TaskBillingEvent{
		OperationID:      sub.OperationID,
		Stage:            model.TaskBillingEventStageFinalDisposition,
		Disposition:      model.TaskBillingDispositionRefund,
		TaskID:           sub.PublicTaskID,
		UserID:           sub.UserID,
		TokenID:          sub.TokenID,
		ChannelID:        sub.ChannelID,
		Group:            sub.Group,
		ModelName:        sub.ModelName,
		BillingSource:    sub.BillingSource,
		SubscriptionID:   sub.SubscriptionID,
		PreConsumedQuota: sub.PreConsumedQuota,
		FinalQuota:       0,
		QuotaDelta:       -sub.PreConsumedQuota,
		Reason:           reason,
		NodeName:         common.NodeName,
	}
}

func releaseExpiredOrphanSubmission(ctx context.Context, sub *model.TaskSubmission, owner string, attempts int, now int64) string {
	event := buildOrphanRefundBillingEvent(sub, "Reconciliation freeze window expired without deliverable result")
	created, stored, err := model.ReleaseOrphanSubmissionReservationWithLease(
		sub.OperationID,
		owner,
		now,
		event,
		model.TaskSubmissionStateManualReview,
		true,
		attempts,
		"freeze window expired; customer reservation released and upstream cost risk recorded",
		!common.BatchUpdateEnabled,
	)
	if errors.Is(err, model.ErrSubmissionLeaseLost) {
		return "lease_lost"
	}
	if err != nil {
		logger.LogError(ctx, common.LogText("credential_pool_reconcile alert=expiry_refund_failed operation_id=%s error=%v", sub.OperationID, err))
		return rescheduleSubmissionWithLease(sub, owner, attempts, now, "expiry_refund_failed", false)
	}
	if created && stored != nil && stored.State == model.TaskBillingEventStateApplied {
		postCommitTaskBillingEventEffects(ctx, nil, stored, common.NewMessage(stored.Reason))
	}
	logger.LogWarn(ctx, common.LogText(
		"credential_pool_reconcile alert=upstream_cost_risk operation_id=%s channel_id=%d version_id=%d refunded_quota=%d",
		sub.OperationID, sub.ChannelID, sub.CredentialVersionID, sub.PreConsumedQuota,
	))
	return "refunded_expired"
}

func rescheduleSubmissionWithLease(sub *model.TaskSubmission, owner string, attempts int, now int64, errMsg string, promoteUnknown bool) string {
	backoff := min(int64(30)*(1<<min(attempts-1, 4)), 300)
	updates := map[string]any{
		"reconcile_attempts": attempts,
		"next_reconcile_at":  now + backoff,
		"lease_owner":        "",
		"lease_until":        int64(0),
	}
	if promoteUnknown {
		updates["state"] = model.TaskSubmissionStateUnknownReconcile
		if sub.FirstUnknownAt > 0 {
			updates["first_unknown_at"] = sub.FirstUnknownAt
		} else {
			updates["first_unknown_at"] = now
		}
	}
	if errMsg != "" {
		updates["last_error"] = sanitizeSubmissionErrorCode(errMsg)
	}
	updated, err := model.UpdateTaskSubmissionWithLease(sub.OperationID, owner, now, updates)
	if err != nil || !updated {
		return "lease_lost"
	}
	return "rescheduled"
}

func probeAndRecoverSubmissionWithLease(ctx context.Context, sub *model.TaskSubmission, owner string, now int64) string {
	adaptor := GetTaskAdaptorFunc(constant.TaskPlatform(sub.Platform))
	if adaptor == nil {
		return "unrecovered"
	}
	ch, err := model.CacheGetChannel(sub.ChannelID)
	if err != nil || ch == nil {
		return "unrecovered"
	}

	var key string
	if sub.CredentialVersionID > 0 {
		selected, credErr := ResolveCredentialVersionByID(ch, sub.CredentialVersionID)
		if credErr != nil {
			return "unrecovered"
		}
		key = selected.Secret
	} else if ch.IsPooled() {
		// Never fall back to channel.Key for pooled submissions.
		return "unrecovered"
	} else {
		key = ch.Key
	}

	baseURL := channelEffectiveBaseURL(ch)
	proxy := ch.GetSetting().Proxy
	adaptor.Init(&relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:         ch.Type,
			ChannelId:           ch.Id,
			ChannelBaseUrl:      baseURL,
			ApiKey:              key,
			CredentialPoolID:    sub.CredentialPoolID,
			CredentialSlotID:    sub.CredentialSlotID,
			CredentialVersionID: sub.CredentialVersionID,
			ChannelSetting:      ch.GetSetting(),
			HeadersOverride:     ch.GetHeaderOverride(),
		},
	})

	var billingCtx *model.TaskBillingContext
	if strings.TrimSpace(sub.BillingSnapshotJSON) != "" {
		var parsed model.TaskBillingContext
		if common.UnmarshalJsonStr(sub.BillingSnapshotJSON, &parsed) == nil {
			billingCtx = &parsed
		}
	}
	publicTaskID := sub.PublicTaskID
	if publicTaskID == "" {
		publicTaskID = model.GenerateTaskID()
	}
	probeTask := &model.Task{
		TaskID:              publicTaskID,
		Platform:            constant.TaskPlatform(sub.Platform),
		UserId:              sub.UserID,
		Group:               sub.Group,
		ChannelId:           sub.ChannelID,
		CredentialVersionID: sub.CredentialVersionID,
		OperationID:         sub.OperationID,
		Quota:               sub.PreConsumedQuota,
		Status:              model.TaskStatusSubmitted,
		Progress:            taskcommon.ProgressSubmitted,
		SubmitTime:          sub.CreatedAt,
		Properties:          model.Properties{OriginModelName: sub.ModelName},
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID:       sub.UpstreamTaskID,
			BillingSource:        sub.BillingSource,
			SubscriptionId:       sub.SubscriptionID,
			TokenId:              sub.TokenID,
			NodeName:             common.NodeName,
			BillingContext:       billingCtx,
			CredentialPoolID:     sub.CredentialPoolID,
			CredentialSlotID:     sub.CredentialSlotID,
			CredentialAccountRef: sub.CredentialAccountRef,
		},
	}

	resp, err := adaptor.FetchTask(baseURL, key, probeTask, proxy)
	if err != nil || resp == nil {
		return "unrecovered"
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(resp.Body)
	if readErr != nil || resp.StatusCode/100 != 2 {
		return "unrecovered"
	}
	taskInfo, parseErr := adaptor.ParseTaskResult(probeTask, resp, body)
	if parseErr != nil || taskInfo == nil {
		return "unrecovered"
	}
	status := model.TaskStatus(taskInfo.Status)
	if !knownPollStatus(status) {
		return "unrecovered"
	}

	probeTask.Data = redactVideoResponseBody(body)
	var finalEvent *model.TaskBillingEvent
	var reasonMsg *common.Message
	var clamps []*common.QuotaClamp

	if status == model.TaskStatusSuccess || status == model.TaskStatusFailure {
		probeTask.Status = status
		probeTask.Progress = taskcommon.ProgressComplete
		probeTask.FinishTime = now
		if status == model.TaskStatusSuccess {
			if taskInfo.Url != "" && !strings.HasPrefix(taskInfo.Url, "data:") {
				probeTask.PrivateData.ResultURL = taskInfo.Url
			} else {
				probeTask.PrivateData.ResultURL = taskcommon.BuildProxyURL(probeTask.TaskID)
			}
		} else {
			probeTask.FailReason = taskInfo.Reason
		}
		var finalQuota int
		var disposition string
		finalQuota, disposition, reasonMsg, clamps = computeFinalTaskSettlement(ctx, adaptor, probeTask, taskInfo, taskInfo.Reason)
		finalEvent = &model.TaskBillingEvent{
			OperationID:      sub.OperationID,
			Stage:            model.TaskBillingEventStageFinalDisposition,
			Disposition:      disposition,
			TaskID:           probeTask.TaskID,
			UserID:           probeTask.UserId,
			TokenID:          probeTask.PrivateData.TokenId,
			ChannelID:        probeTask.ChannelId,
			Group:            probeTask.Group,
			ModelName:        taskModelName(probeTask),
			BillingSource:    probeTask.PrivateData.BillingSource,
			SubscriptionID:   probeTask.PrivateData.SubscriptionId,
			PreConsumedQuota: probeTask.Quota,
			FinalQuota:       finalQuota,
			QuotaDelta:       finalQuota - probeTask.Quota,
			Reason:           reasonMsg.Error(),
			NodeName:         probeTask.PrivateData.NodeName,
		}
	} else {
		probeTask.Status = status
		if taskInfo.Progress != "" {
			probeTask.Progress = taskInfo.Progress
		}
	}

	recovered, storedEvent, err := model.RecoverOrphanTaskSubmissionWithLease(
		sub.OperationID,
		owner,
		now,
		probeTask,
		finalEvent,
		!common.BatchUpdateEnabled,
	)
	if errors.Is(err, model.ErrSubmissionLeaseLost) {
		return "lease_lost"
	}
	if err != nil {
		logger.LogError(ctx, common.LogText("credential_pool_reconcile alert=orphan_recovery_failed operation_id=%s error=%v", sub.OperationID, err))
		return "unrecovered"
	}
	if !recovered {
		return "recovered"
	}

	if finalEvent != nil {
		if storedEvent != nil && storedEvent.State == model.TaskBillingEventStateApplied {
			probeTask.Quota = storedEvent.FinalQuota
			postCommitRecoveredOrphanBillingEffects(ctx, probeTask, storedEvent, reasonMsg, clamps...)
		}
		perfmetrics.RecordTaskResult(probeTask, taskInfo)
		reportFinalTask(probeTask)
	} else if probeTask.Quota > 0 && model.LOG_DB != nil {
		// Non-terminal recovered orphan never ran submit-time LogTaskConsumption;
		// emit its initial consume log now that the task row and usage counters exist.
		other := taskBillingOther(probeTask)
		other.SetPublic("recovered_orphan", true)
		model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
			UserId:    probeTask.UserId,
			LogType:   model.LogTypeConsume,
			Content:   []*common.Message{common.NewMessage("Recovered orphan task consumption")},
			ChannelId: probeTask.ChannelId,
			ModelName: taskModelName(probeTask),
			Quota:     probeTask.Quota,
			TokenId:   probeTask.PrivateData.TokenId,
			Group:     probeTask.Group,
			Other:     other,
			NodeName:  probeTask.PrivateData.NodeName,
		})
	}
	return "recovered"
}

// postCommitRecoveredOrphanBillingEffects updates caches and records the real
// billing log for a terminal orphan task that never ran submit-time
// LogTaskConsumption. Unlike normal tasks (which only log post-submit deltas),
// a recovered SUCCESS orphan logs its full FinalQuota as a consume record.
func postCommitRecoveredOrphanBillingEffects(
	ctx context.Context,
	task *model.Task,
	event *model.TaskBillingEvent,
	reasonMsg *common.Message,
	clamps ...*common.QuotaClamp,
) {
	if event == nil {
		return
	}
	if task != nil && task.Status == model.TaskStatusSuccess {
		var tokenKey string
		if event.TokenID > 0 {
			tokenKey = resolveTokenKey(ctx, event.TokenID, event.TaskID)
		}
		model.SyncTaskBillingEventCaches(event, tokenKey)
		if event.LogRecorded {
			return
		}
		if event.FinalQuota <= 0 {
			_ = model.MarkTaskBillingEventLogRecorded(event.ID)
			return
		}
		if model.LOG_DB == nil {
			_ = model.RecordTaskBillingEventRetryFailure(event.ID, "log database unavailable", 30)
			return
		}
		if reasonMsg == nil {
			reasonMsg = common.NewMessage(event.Reason)
		}
		other := taskBillingOther(task)
		other.SetPublic("recovered_orphan", true)
		other.SetPublic("operation_id", event.OperationID)
		other.SetPublic("pre_consumed_quota", event.PreConsumedQuota)
		other.SetPublic("actual_quota", event.FinalQuota)
		for _, clamp := range clamps {
			attachQuotaSaturationToOther(other, clamp)
		}
		model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
			UserId:    event.UserID,
			LogType:   model.LogTypeConsume,
			Content:   []*common.Message{reasonMsg},
			ChannelId: event.ChannelID,
			ModelName: event.ModelName,
			Quota:     event.FinalQuota,
			TokenId:   event.TokenID,
			Group:     event.Group,
			Other:     other,
			NodeName:  event.NodeName,
		})
		_ = model.MarkTaskBillingEventLogRecorded(event.ID)
		return
	}
	postCommitTaskBillingEventEffects(ctx, task, event, reasonMsg, clamps...)
}

// ResolvePoolAllowedOrigins returns the canonical allowed origins for poolID
// from the in-memory snapshot (with DB fallback so rollback reads stay enforced).
// Empty or missing pools fail closed.
func ResolvePoolAllowedOrigins(poolID int64) ([]string, error) {
	if poolID <= 0 {
		return nil, ErrCredentialPoolUnavailable
	}
	var pool *model.CredentialPool
	if snap := CurrentCredentialPoolSnapshot(); snap != nil && snap.LoadedOK {
		pool = snap.PoolsByID[poolID]
	}
	if pool == nil && model.DB != nil {
		if dbPool, err := model.GetCredentialPoolByID(poolID); err == nil && dbPool != nil {
			pool = dbPool
		}
	}
	if pool == nil {
		return nil, fmt.Errorf("%w: pool %d not found", ErrCredentialPoolUnavailable, poolID)
	}
	origins := pool.AllowedOriginList()
	if len(origins) == 0 {
		return nil, fmt.Errorf("%w: pool %s has no allowed origins", ErrCredentialPoolOriginDenied, pool.PoolKey)
	}
	return origins, nil
}

// ResolvePoolAllowedOriginsForTask resolves pool allowed origins whenever a
// task is bound to a credential version (even during rollback) or belongs to an
// enabled pooled channel.
func ResolvePoolAllowedOriginsForTask(channel *model.Channel, task *model.Task) ([]string, bool, error) {
	var poolID int64
	if task != nil && task.PrivateData.CredentialPoolID > 0 {
		poolID = task.PrivateData.CredentialPoolID
	}
	if poolID == 0 && channel != nil && channel.IsPooled() {
		poolID = *channel.CredentialPoolID
	}
	if poolID == 0 && task != nil && task.CredentialVersionID > 0 {
		if snap := CurrentCredentialPoolSnapshot(); snap != nil && snap.LoadedOK {
			if ver := snap.VersionsByID[task.CredentialVersionID]; ver != nil {
				if slot := snap.SlotsByID[ver.SlotID]; slot != nil {
					poolID = slot.PoolID
				}
			}
		}
		if poolID == 0 && model.DB != nil {
			if ver, err := model.GetCredentialVersionByID(task.CredentialVersionID); err == nil && ver != nil {
				var slot model.CredentialSlot
				if err := model.DB.Where("id = ?", ver.SlotID).First(&slot).Error; err == nil {
					poolID = slot.PoolID
				}
			}
		}
	}
	enforced := (task != nil && task.CredentialVersionID > 0) || (channel != nil && channel.IsPooled() && common.CredentialPoolEnabled)
	if !enforced {
		return nil, false, nil
	}
	origins, err := ResolvePoolAllowedOrigins(poolID)
	if err != nil {
		return nil, true, err
	}
	return origins, true, nil
}

// DetachedPersistenceContext returns a bounded background context so accepted
// upstream work is still persisted after client disconnect.
func DetachedPersistenceContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 15*time.Second)
}
