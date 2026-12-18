package model

import (
	"errors"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrSubmissionLeaseLost              = errors.New("task submission reconciliation lease lost")
	ErrJournaledTokenQuotaInsufficient  = errors.New("token quota insufficient")
	ErrJournaledWalletQuotaInsufficient = errors.New("wallet quota insufficient")
	ErrJournaledSubmissionNotReservable = errors.New("task submission is not in reservable prepared state")
)

// JournaledTaskPreConsumeParams carries the inputs for an atomic first
// pre-consumption on a journaled task submission (token + wallet/subscription +
// task_submissions reservation metadata in one primary-DB transaction).
type JournaledTaskPreConsumeParams struct {
	OperationID          string
	UserID               int
	TokenID              int
	TokenKey             string
	TokenUnlimited       bool
	IsPlayground         bool
	BillingSource        string
	Quota                int
	RequestID            string
	BillingModelName     string
	Group                string
	PublicTaskID         string
	ChannelID            int
	CredentialPoolID     int64
	CredentialSlotID     int64
	CredentialVersionID  int64
	CredentialAccountRef string
	BillingSnapshotJSON  string
}

// JournaledTaskPreConsumeResult summarizes the committed atomic reservation.
type JournaledTaskPreConsumeResult struct {
	EffectiveQuota  int
	TokenConsumed   int
	BillingSource   string
	SubscriptionRes *SubscriptionPreConsumeResult
}

// PreConsumeJournaledTaskReservation atomically debits token quota, debits
// wallet OR subscription quota, and records the reservation funding metadata
// onto the matching prepared, unleased task_submissions row in a single
// primary-DB transaction. Any failure rolls back all debits cleanly; Redis
// caches are updated strictly after commit.
func PreConsumeJournaledTaskReservation(params JournaledTaskPreConsumeParams) (*JournaledTaskPreConsumeResult, error) {
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	if strings.TrimSpace(params.OperationID) == "" {
		return nil, errors.New("operation_id is required")
	}
	if params.Quota < 0 {
		return nil, errors.New("quota cannot be negative")
	}
	if params.BillingSource != "wallet" && params.BillingSource != "subscription" {
		return nil, errors.New("unsupported billing source")
	}

	effectiveQuota := params.Quota
	if params.BillingSource == "subscription" && effectiveQuota <= 0 {
		effectiveQuota = 1
	}

	now := common.GetTimestamp()
	subNow := GetDBTimestamp()
	result := &JournaledTaskPreConsumeResult{
		EffectiveQuota: effectiveQuota,
		BillingSource:  params.BillingSource,
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub TaskSubmission
		if err := lockForUpdate(tx).
			Where("operation_id = ?", params.OperationID).
			First(&sub).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrJournaledSubmissionNotReservable
			}
			return err
		}
		if sub.UserID != params.UserID ||
			sub.State != TaskSubmissionStatePrepared ||
			sub.PreConsumedQuota != 0 ||
			sub.LeaseOwner != "" ||
			sub.LeaseUntil != 0 {
			return ErrJournaledSubmissionNotReservable
		}

		// 1. Debit token quota (preserving unlimited-token and playground semantics).
		tokenConsumed := 0
		if effectiveQuota > 0 && !params.IsPlayground {
			var tokenRes *gorm.DB
			if params.TokenUnlimited {
				tokenRes = tx.Model(&Token{}).Where("id = ?", params.TokenID).Updates(map[string]any{
					"remain_quota":  gorm.Expr("remain_quota - ?", effectiveQuota),
					"used_quota":    gorm.Expr("used_quota + ?", effectiveQuota),
					"accessed_time": now,
				})
				if tokenRes.Error != nil {
					return tokenRes.Error
				}
				if tokenRes.RowsAffected != 1 {
					return gorm.ErrRecordNotFound
				}
			} else {
				tokenRes = tx.Model(&Token{}).
					Where("id = ? AND remain_quota >= ?", params.TokenID, effectiveQuota).
					Updates(map[string]any{
						"remain_quota":  gorm.Expr("remain_quota - ?", effectiveQuota),
						"used_quota":    gorm.Expr("used_quota + ?", effectiveQuota),
						"accessed_time": now,
					})
				if tokenRes.Error != nil {
					return tokenRes.Error
				}
				if tokenRes.RowsAffected != 1 {
					return ErrJournaledTokenQuotaInsufficient
				}
			}
			tokenConsumed = effectiveQuota
		}

		// 2. Debit wallet OR subscription quota in the same primary-DB transaction.
		subscriptionID := 0
		if params.BillingSource == "wallet" {
			if effectiveQuota > 0 {
				userRes := tx.Model(&User{}).
					Where("id = ? AND quota >= ?", params.UserID, effectiveQuota).
					Update("quota", gorm.Expr("quota - ?", effectiveQuota))
				if userRes.Error != nil {
					return userRes.Error
				}
				if userRes.RowsAffected != 1 {
					return ErrJournaledWalletQuotaInsufficient
				}
			}
		} else {
			subRes, subErr := preConsumeUserSubscriptionTx(tx, params.RequestID, params.UserID, params.BillingModelName, 0, int64(effectiveQuota), subNow)
			if subErr != nil {
				return subErr
			}
			subscriptionID = subRes.UserSubscriptionId
			result.SubscriptionRes = subRes
		}

		// 3. Persist reservation funding metadata conditionally on the prepared, unleased row.
		updates := map[string]any{
			"billing_source":         params.BillingSource,
			"subscription_id":        subscriptionID,
			"token_id":               params.TokenID,
			"group":                  params.Group,
			"pre_consumed_quota":     effectiveQuota,
			"billing_snapshot_json":  params.BillingSnapshotJSON,
			"credential_pool_id":     params.CredentialPoolID,
			"credential_slot_id":     params.CredentialSlotID,
			"credential_version_id":  params.CredentialVersionID,
			"credential_account_ref": params.CredentialAccountRef,
			"updated_at":             now,
		}
		if params.PublicTaskID != "" {
			updates["public_task_id"] = params.PublicTaskID
		}
		if params.ChannelID > 0 {
			updates["channel_id"] = params.ChannelID
		}
		subUpdateRes := tx.Model(&TaskSubmission{}).
			Where("id = ? AND operation_id = ? AND state = ? AND pre_consumed_quota = 0 AND lease_owner = '' AND lease_until = 0",
				sub.ID, params.OperationID, TaskSubmissionStatePrepared).
			Updates(updates)
		if subUpdateRes.Error != nil {
			return subUpdateRes.Error
		}
		if subUpdateRes.RowsAffected != 1 {
			return ErrJournaledSubmissionNotReservable
		}

		result.TokenConsumed = tokenConsumed
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Update Redis caches strictly after primary-DB commit.
	if common.RedisEnabled {
		if result.TokenConsumed > 0 && params.TokenID > 0 && params.TokenKey != "" {
			tokenID := params.TokenID
			tokenKey := params.TokenKey
			delta := int64(-result.TokenConsumed)
			gopool.Go(func() {
				if _, cacheErr := cacheApplyTokenQuotaDelta(tokenID, tokenKey, delta); cacheErr != nil {
					common.SysLog(common.LogText("failed to sync token quota cache after journaled pre-consume: %s", cacheErr.Error()))
				}
			})
		}
		if params.BillingSource == "wallet" && result.EffectiveQuota > 0 && params.UserID > 0 {
			userID := params.UserID
			delta := int64(-result.EffectiveQuota)
			gopool.Go(func() {
				if _, cacheErr := cacheApplyUserQuotaDelta(userID, delta); cacheErr != nil {
					common.SysLog(common.LogText("failed to sync user quota cache after journaled pre-consume: %s", cacheErr.Error()))
				}
			})
		}
	}

	return result, nil
}

// MarkTaskSubmissionDispatchedConditional transitions an unleased prepared
// submission to dispatched immediately before sending upstream. Returning
// updated=false means a reconciler already reclaimed or rejected the row.
func MarkTaskSubmissionDispatchedConditional(operationID, publicTaskID string, actualPreConsumedQuota int) (bool, error) {
	if DB == nil || strings.TrimSpace(operationID) == "" {
		return false, errors.New("database or operation_id unavailable")
	}
	now := common.GetTimestamp()
	updates := map[string]any{
		"state":              TaskSubmissionStateDispatched,
		"pre_consumed_quota": max(actualPreConsumedQuota, 0),
		"updated_at":         now,
	}
	if publicTaskID != "" {
		updates["public_task_id"] = publicTaskID
	}
	res := DB.Model(&TaskSubmission{}).
		Where("operation_id = ? AND state = ? AND lease_owner = '' AND lease_until = 0", operationID, TaskSubmissionStatePrepared).
		Updates(updates)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// RejectAndRefundTaskSubmission atomically rejects an unleased prepared or
// dispatched submission and, when pre_consumed_quota > 0, refunds funds via
// the single unique (operation_id, final_disposition) billing event in the
// same primary-DB transaction. This prevents double refunds across pre-dispatch
// failures, DB timeouts, and concurrent orphan reclamation.
func RejectAndRefundTaskSubmission(
	operationID string,
	requestID string,
	tokenKey string,
	isPlayground bool,
	safeReason string,
) (bool, *TaskBillingEvent, error) {
	if DB == nil {
		return false, nil, errors.New("database is not initialized")
	}
	if strings.TrimSpace(operationID) == "" {
		return false, nil, errors.New("operation_id is required")
	}
	if len(safeReason) > 128 {
		safeReason = safeReason[:128]
	}

	now := common.GetTimestamp()
	rejected := false
	var appliedEvent *TaskBillingEvent

	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub TaskSubmission
		if err := lockForUpdate(tx).Where("operation_id = ?", operationID).First(&sub).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if sub.State != TaskSubmissionStatePrepared && sub.State != TaskSubmissionStateDispatched {
			return nil
		}
		if sub.LeaseOwner != "" && sub.LeaseUntil >= now {
			return ErrSubmissionLeaseLost
		}

		if sub.PreConsumedQuota > 0 {
			event := &TaskBillingEvent{
				OperationID:      operationID,
				Stage:            TaskBillingEventStageFinalDisposition,
				Disposition:      TaskBillingDispositionRefund,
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
				State:            TaskBillingEventStatePending,
				TokenApplied:     isPlayground || sub.TokenID <= 0,
				UsageApplied:     true,
				TaskQuotaSynced:  true,
				LogRecorded:      true,
				Reason:           safeReason,
				NodeName:         common.NodeName,
				CreatedAt:        now,
				UpdatedAt:        now,
			}
			res := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "operation_id"}, {Name: "stage"}},
				DoNothing: true,
			}).Create(event)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 1 && event.ID > 0 {
				if err := applyTaskBillingEventDBStepsTx(tx, event, now); err != nil {
					return err
				}
				if sub.BillingSource == "subscription" && strings.TrimSpace(requestID) != "" {
					if err := tx.Model(&SubscriptionPreConsumeRecord{}).
						Where("request_id = ? AND status != ?", requestID, "refunded").
						Update("status", "refunded").Error; err != nil {
						return err
					}
				}
				cp := *event
				appliedEvent = &cp
			}
		}

		res := tx.Model(&TaskSubmission{}).
			Where("id = ? AND state IN ? AND (lease_owner = '' OR lease_until < ?)",
				sub.ID, []string{TaskSubmissionStatePrepared, TaskSubmissionStateDispatched}, now).
			Updates(map[string]any{
				"state":       TaskSubmissionStateRejected,
				"last_error":  safeReason,
				"lease_owner": "",
				"lease_until": int64(0),
				"updated_at":  now,
			})
		if res.Error != nil {
			return res.Error
		}
		rejected = res.RowsAffected == 1
		return nil
	})
	if err != nil {
		return false, nil, err
	}

	if appliedEvent != nil {
		SyncTaskBillingEventCaches(appliedEvent, tokenKey)
	}
	return rejected, appliedEvent, nil
}

// pollableTasks excludes tasks that were escalated to manual_review so stuck
// manual-review rows cannot starve the active polling queue.
func pollableTasks(tx *gorm.DB) *gorm.DB {
	tx = tx.Scopes(unfinishedTasks)
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		return tx.Where("private_data IS NULL OR COALESCE(private_data->>'reconcile_state', '') <> ?", "manual_review")
	}
	return tx.Where("private_data IS NULL OR private_data NOT LIKE ?", `%"reconcile_state":"manual_review"%`)
}

// GetUnfinishedPollableSyncTasks returns unfinished async tasks excluding those
// already parked in manual_review so active tasks are never starved.
func GetUnfinishedPollableSyncTasks(limit int) []*Task {
	if DB == nil {
		return nil
	}
	var tasks []*Task
	if err := DB.Scopes(pollableTasks).Limit(limit).Order("id").Find(&tasks).Error; err != nil {
		return nil
	}
	return tasks
}

// HasUnfinishedPollableSyncTasks reports whether at least one unfinished task
// outside manual_review is awaiting polling.
func HasUnfinishedPollableSyncTasks() bool {
	if DB == nil {
		return false
	}
	var id int64
	err := DB.Model(&Task{}).Scopes(pollableTasks).Limit(1).Pluck("id", &id).Error
	return err == nil && id != 0
}

// HasReconcilableTaskSubmissions reports whether any unknown_reconcile row,
// freeze-expired manual_review row, or stale prepared/dispatched/orphan-accepted
// submission is eligible for reconciliation.
func HasReconcilableTaskSubmissions(staleOrphanSeconds int64) bool {
	if DB == nil {
		return false
	}
	if staleOrphanSeconds <= 0 {
		staleOrphanSeconds = 300
	}
	now := common.GetTimestamp()
	staleCutoff := now - staleOrphanSeconds
	var id int64
	err := DB.Model(&TaskSubmission{}).
		Where(
			"(state = ?) OR "+
				"(state = ? AND freeze_deadline_at > 0 AND freeze_deadline_at <= ? AND upstream_cost_risk = ?) OR "+
				"(state IN ? AND updated_at <= ?) OR "+
				"(state = ? AND updated_at <= ? AND (public_task_id = '' OR NOT EXISTS (SELECT 1 FROM tasks WHERE tasks.user_id = task_submissions.user_id AND tasks.task_id = task_submissions.public_task_id)))",
			TaskSubmissionStateUnknownReconcile,
			TaskSubmissionStateManualReview, now, false,
			[]string{TaskSubmissionStatePrepared, TaskSubmissionStateDispatched}, staleCutoff,
			TaskSubmissionStateAccepted, staleCutoff,
		).
		Limit(1).
		Pluck("id", &id).Error
	return err == nil && id != 0
}

// ClaimReconcilableTaskSubmissions leases due unknown_reconcile submissions,
// freeze-deadline-expired manual_review submissions (so they never drop out of
// bounded deadline refunds), and stale prepared/dispatched/orphan-accepted rows.
func ClaimReconcilableTaskSubmissions(owner string, leaseSeconds, staleOrphanSeconds int64, limit int) ([]*TaskSubmission, error) {
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	if leaseSeconds <= 0 {
		leaseSeconds = 60
	}
	if staleOrphanSeconds <= 0 {
		staleOrphanSeconds = 300
	}
	if limit <= 0 {
		limit = 50
	}
	now := common.GetTimestamp()
	staleCutoff := now - staleOrphanSeconds

	var candidates []*TaskSubmission
	err := DB.Where(
		"((state = ? AND next_reconcile_at <= ?) OR "+
			"(state = ? AND freeze_deadline_at > 0 AND freeze_deadline_at <= ? AND upstream_cost_risk = ?) OR "+
			"(state IN ? AND updated_at <= ?) OR "+
			"(state = ? AND updated_at <= ? AND (public_task_id = '' OR NOT EXISTS (SELECT 1 FROM tasks WHERE tasks.user_id = task_submissions.user_id AND tasks.task_id = task_submissions.public_task_id)))) "+
			"AND (lease_until = 0 OR lease_until < ?)",
		TaskSubmissionStateUnknownReconcile, now,
		TaskSubmissionStateManualReview, now, false,
		[]string{TaskSubmissionStatePrepared, TaskSubmissionStateDispatched}, staleCutoff,
		TaskSubmissionStateAccepted, staleCutoff,
		now,
	).
		Order("id asc").
		Limit(limit).
		Find(&candidates).Error
	if err != nil {
		return nil, err
	}

	claimed := make([]*TaskSubmission, 0, len(candidates))
	leaseUntil := now + leaseSeconds
	for _, sub := range candidates {
		res := DB.Model(&TaskSubmission{}).
			Where("id = ? AND state = ? AND (lease_until = 0 OR lease_until < ?)", sub.ID, sub.State, now).
			Updates(map[string]any{
				"lease_owner": owner,
				"lease_until": leaseUntil,
				"updated_at":  now,
			})
		if res.Error != nil {
			return claimed, res.Error
		}
		if res.RowsAffected > 0 {
			sub.LeaseOwner = owner
			sub.LeaseUntil = leaseUntil
			claimed = append(claimed, sub)
		}
	}
	return claimed, nil
}

// UpdateTaskSubmissionWithLease writes submission updates only while the caller
// still holds a live lease on the submission row.
func UpdateTaskSubmissionWithLease(operationID, leaseOwner string, now int64, updates map[string]any) (bool, error) {
	if DB == nil || operationID == "" || leaseOwner == "" {
		return false, errors.New("operation_id and lease_owner are required")
	}
	payload := make(map[string]any, len(updates)+1)
	for k, v := range updates {
		payload[k] = v
	}
	payload["updated_at"] = now
	res := DB.Model(&TaskSubmission{}).
		Where("operation_id = ? AND lease_owner = ? AND lease_until >= ?", operationID, leaseOwner, now).
		Updates(payload)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// ReleaseOrphanSubmissionReservationWithLease atomically verifies the worker's
// lease, creates the unique final_disposition refund event, applies wallet and
// token refunds WITHOUT decrementing used_quota when no task was ever logged,
// and records upstream_cost_risk + terminal submission state.
func ReleaseOrphanSubmissionReservationWithLease(
	operationID string,
	leaseOwner string,
	now int64,
	event *TaskBillingEvent,
	nextSubState string,
	upstreamCostRisk bool,
	attempts int,
	lastError string,
	applyDirectInTx bool,
) (bool, *TaskBillingEvent, error) {
	if DB == nil {
		return false, nil, errors.New("database is not initialized")
	}
	if operationID == "" || leaseOwner == "" {
		return false, nil, errors.New("operation_id and lease_owner are required")
	}

	created := false
	var storedEvent *TaskBillingEvent

	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub TaskSubmission
		if err := lockForUpdate(tx).
			Where("operation_id = ? AND lease_owner = ? AND lease_until >= ?", operationID, leaseOwner, now).
			First(&sub).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSubmissionLeaseLost
			}
			return err
		}

		var existingTaskCount int64
		if sub.PublicTaskID != "" {
			if err := tx.Model(&Task{}).
				Where("user_id = ? AND task_id = ?", sub.UserID, sub.PublicTaskID).
				Count(&existingTaskCount).Error; err != nil {
				return err
			}
		}

		if event != nil && event.PreConsumedQuota > 0 {
			event.OperationID = operationID
			event.Stage = TaskBillingEventStageFinalDisposition
			event.State = TaskBillingEventStatePending
			event.CreatedAt = now
			event.UpdatedAt = now
			// For an orphan submission that never persisted a task row and never
			// ran LogTaskConsumption, users.used_quota and channels.used_quota were
			// never incremented; mark UsageApplied & TaskQuotaSynced true so refund
			// does not subtract from unincremented counters.
			if existingTaskCount == 0 {
				event.UsageApplied = true
				event.TaskQuotaSynced = true
			}

			event.ID = 0
			res := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "operation_id"}, {Name: "stage"}},
				DoNothing: true,
			}).Create(event)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 1 && event.ID > 0 {
				if applyDirectInTx {
					if err := applyTaskBillingEventDBStepsTx(tx, event, now); err != nil {
						return err
					}
				}
				created = true
				cp := *event
				storedEvent = &cp
			} else {
				var existing TaskBillingEvent
				if err := tx.Where("operation_id = ? AND stage = ?", operationID, TaskBillingEventStageFinalDisposition).First(&existing).Error; err == nil {
					storedEvent = &existing
				}
			}
		}

		if len(lastError) > 512 {
			lastError = lastError[:512]
		}
		return tx.Model(&TaskSubmission{}).
			Where("id = ? AND lease_owner = ?", sub.ID, leaseOwner).
			Updates(map[string]any{
				"state":              nextSubState,
				"reconcile_attempts": attempts,
				"upstream_cost_risk": upstreamCostRisk,
				"lease_owner":        "",
				"lease_until":        int64(0),
				"last_error":         lastError,
				"updated_at":         now,
			}).Error
	})
	return created, storedEvent, err
}

// RecoverOrphanTaskSubmissionWithLease atomically persists a recovered task
// row under the caller's lease, reconciles usage counters accurately (since
// initial LogTaskConsumption never ran for an orphan), and records any terminal
// final_disposition billing event in the same transaction.
func RecoverOrphanTaskSubmissionWithLease(
	operationID string,
	leaseOwner string,
	now int64,
	recoveredTask *Task,
	finalEvent *TaskBillingEvent,
	applyDirectInTx bool,
) (bool, *TaskBillingEvent, error) {
	if DB == nil {
		return false, nil, errors.New("database is not initialized")
	}
	if operationID == "" || leaseOwner == "" || recoveredTask == nil {
		return false, nil, errors.New("operation_id, lease_owner, and recoveredTask are required")
	}

	var storedEvent *TaskBillingEvent
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub TaskSubmission
		if err := lockForUpdate(tx).
			Where("operation_id = ? AND lease_owner = ? AND lease_until >= ?", operationID, leaseOwner, now).
			First(&sub).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSubmissionLeaseLost
			}
			return err
		}

		// Ensure we don't duplicate an already-persisted task row.
		var existing Task
		lookupErr := tx.Where("user_id = ? AND task_id = ?", recoveredTask.UserId, recoveredTask.TaskID).First(&existing).Error
		if lookupErr == nil {
			nextState := TaskSubmissionStateAccepted
			if existing.Status == TaskStatusSuccess {
				nextState = TaskSubmissionStateCompleted
			} else if existing.Status == TaskStatusFailure {
				nextState = TaskSubmissionStateRefunded
			}
			return tx.Model(&TaskSubmission{}).Where("id = ?", sub.ID).Updates(map[string]any{
				"state":          nextState,
				"public_task_id": existing.TaskID,
				"lease_owner":    "",
				"lease_until":    int64(0),
				"updated_at":     now,
			}).Error
		}
		if !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return lookupErr
		}

		if err := tx.Create(recoveredTask).Error; err != nil {
			return err
		}

		isTerminal := recoveredTask.Status == TaskStatusSuccess || recoveredTask.Status == TaskStatusFailure
		if !isTerminal {
			// Non-terminal recovered task enters normal polling; increment initial
			// usage counters once now so later settlement/refund deltas match.
			if recoveredTask.Quota > 0 {
				if recoveredTask.UserId > 0 {
					if err := tx.Model(&User{}).Where("id = ?", recoveredTask.UserId).Updates(map[string]any{
						"used_quota":    gorm.Expr("used_quota + ?", recoveredTask.Quota),
						"request_count": gorm.Expr("request_count + 1"),
					}).Error; err != nil {
						return err
					}
				}
				if recoveredTask.ChannelId > 0 {
					if err := tx.Model(&Channel{}).Where("id = ?", recoveredTask.ChannelId).
						Update("used_quota", gorm.Expr("used_quota + ?", recoveredTask.Quota)).Error; err != nil {
						return err
					}
				}
			}
			return tx.Model(&TaskSubmission{}).Where("id = ?", sub.ID).Updates(map[string]any{
				"state":          TaskSubmissionStateAccepted,
				"public_task_id": recoveredTask.TaskID,
				"lease_owner":    "",
				"lease_until":    int64(0),
				"updated_at":     now,
			}).Error
		}

		// Terminal recovered orphan: never ran initial LogTaskConsumption.
		if finalEvent != nil {
			finalEvent.OperationID = operationID
			finalEvent.Stage = TaskBillingEventStageFinalDisposition
			finalEvent.State = TaskBillingEventStatePending
			finalEvent.CreatedAt = now
			finalEvent.UpdatedAt = now
			// Handle used_quota directly for the orphan:
			// - On FAILURE: used_quota was never incremented, so do not decrement it.
			// - On SUCCESS: increment used_quota by exact FinalQuota (+1 request_count).
			if recoveredTask.Status == TaskStatusSuccess && finalEvent.FinalQuota > 0 {
				if recoveredTask.UserId > 0 {
					if err := tx.Model(&User{}).Where("id = ?", recoveredTask.UserId).Updates(map[string]any{
						"used_quota":    gorm.Expr("used_quota + ?", finalEvent.FinalQuota),
						"request_count": gorm.Expr("request_count + 1"),
					}).Error; err != nil {
						return err
					}
				}
				if recoveredTask.ChannelId > 0 {
					if err := tx.Model(&Channel{}).Where("id = ?", recoveredTask.ChannelId).
						Update("used_quota", gorm.Expr("used_quota + ?", finalEvent.FinalQuota)).Error; err != nil {
						return err
					}
				}
			}
			finalEvent.UsageApplied = true

			finalEvent.ID = 0
			res := tx.Create(finalEvent)
			if res.Error != nil {
				if isUniqueConstraintError(res.Error) {
					return ErrFinalDispositionExists
				}
				return res.Error
			}
			if res.RowsAffected != 1 {
				return errors.New("final billing event insert affected unexpected row count")
			}
			if applyDirectInTx {
				if err := applyTaskBillingEventDBStepsWithTaskTx(tx, finalEvent, recoveredTask.ID, true, now); err != nil {
					return err
				}
			}
			cp := *finalEvent
			storedEvent = &cp
		}

		nextState := TaskSubmissionStateCompleted
		if recoveredTask.Status == TaskStatusFailure {
			nextState = TaskSubmissionStateRefunded
		}
		return tx.Model(&TaskSubmission{}).Where("id = ?", sub.ID).Updates(map[string]any{
			"state":          nextState,
			"public_task_id": recoveredTask.TaskID,
			"lease_owner":    "",
			"lease_until":    int64(0),
			"updated_at":     now,
		}).Error
	})
	if errors.Is(err, ErrFinalDispositionExists) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	return true, storedEvent, nil
}

// InitCredentialPoolCLIDB opens the primary and log databases for local CLI
// commands without running AutoMigrate or startup option writes unless
// allowMigrate is explicitly requested.
func InitCredentialPoolCLIDB(allowMigrate bool) error {
	if allowMigrate {
		if err := InitDB(); err != nil {
			return err
		}
		return InitLogDB()
	}
	db, dbType, err := chooseDB("SQL_DSN", false)
	if err != nil {
		return err
	}
	common.SetMainDatabaseType(dbType)
	if os.Getenv("LOG_SQL_DSN") == "" {
		common.SetLogDatabaseType(dbType)
	}
	initCol()
	if common.DebugEnabled {
		db = db.Debug()
	}
	DB = db
	sqlDB, err := DB.DB()
	if err != nil {
		return err
	}
	sqlDB.SetMaxIdleConns(common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", 10))
	sqlDB.SetMaxOpenConns(common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", 20))
	sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_LIFETIME", 60)))

	if os.Getenv("LOG_SQL_DSN") == "" {
		LOG_DB = DB
		return nil
	}
	logDB, logDBType, err := chooseDB("LOG_SQL_DSN", true)
	if err != nil {
		return err
	}
	common.SetLogDatabaseType(logDBType)
	initCol()
	if common.DebugEnabled {
		logDB = logDB.Debug()
	}
	LOG_DB = logDB
	return nil
}
