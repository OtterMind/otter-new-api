package model

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	sqlitedriver "github.com/glebarez/go-sqlite"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const (
	TaskSubmissionStatePrepared         = "prepared"
	TaskSubmissionStateDispatched       = "dispatched"
	TaskSubmissionStateAccepted         = "accepted"
	TaskSubmissionStateRejected         = "rejected"
	TaskSubmissionStateUnknownReconcile = "unknown_reconcile"
	TaskSubmissionStateManualReview     = "manual_review"
	TaskSubmissionStateCompleted        = "completed"
	TaskSubmissionStateRefunded         = "refunded"

	TaskBillingEventStageReserve          = "reserve"
	TaskBillingEventStageFinalDisposition = "final_disposition"

	TaskBillingDispositionSettle = "settle"
	TaskBillingDispositionRefund = "refund"
	TaskBillingDispositionNoop   = "noop"

	TaskBillingEventStatePending = "pending"
	TaskBillingEventStateApplied = "applied"
	TaskBillingEventStateFailed  = "failed"
)

var (
	ErrIdempotencyPayloadConflict = errors.New("idempotency key reused with a different request payload")
	ErrFinalDispositionExists     = errors.New("final billing disposition already recorded for operation")
)

// TaskSubmission is the durable pre-outbound journal for async task submits.
// It stores only safe identifiers, request digest, and billing snapshot — never
// raw media payloads or plaintext credentials.
type TaskSubmission struct {
	ID                   int64   `json:"id" gorm:"primaryKey"`
	OperationID          string  `json:"operation_id" gorm:"type:varchar(64);uniqueIndex;not null"`
	UserID               int     `json:"user_id" gorm:"index;uniqueIndex:idx_task_sub_idemp,priority:1;not null"`
	Endpoint             string  `json:"endpoint" gorm:"type:varchar(128);uniqueIndex:idx_task_sub_idemp,priority:2;not null"`
	IdempotencyKey       *string `json:"idempotency_key,omitempty" gorm:"type:varchar(128);uniqueIndex:idx_task_sub_idemp,priority:3"`
	RequestDigest        string  `json:"request_digest" gorm:"type:varchar(64);not null"`
	ChannelID            int     `json:"channel_id" gorm:"index;not null"`
	Platform             string  `json:"platform" gorm:"type:varchar(64);default:''"`
	ModelName            string  `json:"model_name" gorm:"type:varchar(128);default:''"`
	CredentialPoolID     int64   `json:"credential_pool_id" gorm:"index;default:0"`
	CredentialSlotID     int64   `json:"credential_slot_id" gorm:"index;default:0"`
	CredentialVersionID  int64   `json:"credential_version_id" gorm:"index;default:0"`
	CredentialAccountRef string  `json:"credential_account_ref" gorm:"type:varchar(128);default:''"`
	Attempt              int     `json:"attempt" gorm:"not null;default:1"`
	State                string  `json:"state" gorm:"type:varchar(32);index;not null"`
	PublicTaskID         string  `json:"public_task_id" gorm:"type:varchar(191);index;default:''"`
	UpstreamTaskID       string  `json:"upstream_task_id" gorm:"type:varchar(191);index;default:''"`
	UpstreamIdentityKey  string  `json:"upstream_identity_key" gorm:"type:varchar(191);index;default:''"`
	BillingSource        string  `json:"billing_source" gorm:"type:varchar(32);default:''"`
	SubscriptionID       int     `json:"subscription_id" gorm:"default:0"`
	TokenID              int     `json:"token_id" gorm:"default:0"`
	Group                string  `json:"group" gorm:"type:varchar(64);default:''"`
	PreConsumedQuota     int     `json:"pre_consumed_quota" gorm:"default:0"`
	BillingSnapshotJSON  string  `json:"billing_snapshot_json" gorm:"type:text"`
	ReconcileAttempts    int     `json:"reconcile_attempts" gorm:"not null;default:0"`
	NextReconcileAt      int64   `json:"next_reconcile_at" gorm:"bigint;index;default:0"`
	FirstUnknownAt       int64   `json:"first_unknown_at" gorm:"bigint;default:0"`
	FreezeDeadlineAt     int64   `json:"freeze_deadline_at" gorm:"bigint;index;default:0"`
	LeaseOwner           string  `json:"lease_owner" gorm:"type:varchar(128);default:''"`
	LeaseUntil           int64   `json:"lease_until" gorm:"bigint;default:0"`
	LastError            string  `json:"last_error" gorm:"type:varchar(512);default:''"`
	UpstreamCostRisk     bool    `json:"upstream_cost_risk"`
	CreatedAt            int64   `json:"created_at" gorm:"bigint;index"`
	UpdatedAt            int64   `json:"updated_at" gorm:"bigint"`
}

func (TaskSubmission) TableName() string {
	return "task_submissions"
}

// TaskBillingEvent guarantees exactly-once final accounting per operation.
// Settlement and refund compete for the same (operation_id, "final_disposition")
// unique key, so both can never succeed independently.
type TaskBillingEvent struct {
	ID               int64  `json:"id" gorm:"primaryKey"`
	OperationID      string `json:"operation_id" gorm:"type:varchar(64);index;uniqueIndex:idx_task_bill_op_stage,priority:1;not null"`
	Stage            string `json:"stage" gorm:"type:varchar(32);uniqueIndex:idx_task_bill_op_stage,priority:2;not null"`
	Disposition      string `json:"disposition" gorm:"type:varchar(32);not null"`
	TaskID           string `json:"task_id" gorm:"type:varchar(191);index;default:''"`
	UserID           int    `json:"user_id" gorm:"index;not null"`
	TokenID          int    `json:"token_id" gorm:"default:0"`
	ChannelID        int    `json:"channel_id" gorm:"default:0"`
	Group            string `json:"group" gorm:"type:varchar(64);default:''"`
	ModelName        string `json:"model_name" gorm:"type:varchar(128);default:''"`
	BillingSource    string `json:"billing_source" gorm:"type:varchar(32);default:''"`
	SubscriptionID   int    `json:"subscription_id" gorm:"default:0"`
	PreConsumedQuota int    `json:"pre_consumed_quota" gorm:"default:0"`
	FinalQuota       int    `json:"final_quota" gorm:"default:0"`
	QuotaDelta       int    `json:"quota_delta" gorm:"default:0"`
	State            string `json:"state" gorm:"type:varchar(32);index;not null"`
	FundingApplied   bool   `json:"funding_applied"`
	TokenApplied     bool   `json:"token_applied"`
	UsageApplied     bool   `json:"usage_applied"`
	TaskQuotaSynced  bool   `json:"task_quota_synced"`
	LogRecorded      bool   `json:"log_recorded"`
	Reason           string `json:"reason" gorm:"type:varchar(255);default:''"`
	NodeName         string `json:"node_name" gorm:"type:varchar(128);default:''"`
	AttemptCount     int    `json:"attempt_count" gorm:"not null;default:0"`
	NextRetryAt      int64  `json:"next_retry_at" gorm:"bigint;index;default:0"`
	LastError        string `json:"last_error" gorm:"type:varchar(512);default:''"`
	CreatedAt        int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt        int64  `json:"updated_at" gorm:"bigint"`
}

func (TaskBillingEvent) TableName() string {
	return "task_billing_events"
}

func GenerateTaskOperationID() string {
	key, _ := common.GenerateRandomCharsKey(24)
	return "op_" + key
}

// BuildUpstreamIdentityKey scopes upstream task IDs by provider and account
// reference to avoid cross-account task ID collisions.
func BuildUpstreamIdentityKey(provider, accountRef, upstreamTaskID string) string {
	upstreamTaskID = strings.TrimSpace(upstreamTaskID)
	if upstreamTaskID == "" {
		return ""
	}
	return fmt.Sprintf("%s|%s|%s", strings.TrimSpace(provider), strings.TrimSpace(accountRef), upstreamTaskID)
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	if e, ok := errors.AsType[*mysql.MySQLError](err); ok && e.Number == 1062 {
		return true
	}
	if e, ok := errors.AsType[*pgconn.PgError](err); ok && e.Code == "23505" {
		return true
	}
	if e, ok := errors.AsType[*sqlitedriver.Error](err); ok && (e.Code() == 2067 || e.Code() == 1555) {
		return true
	}
	return false
}

func isRetryableDeadlockError(err error) bool {
	if err == nil {
		return false
	}
	if e, ok := errors.AsType[*mysql.MySQLError](err); ok && e.Number == 1213 {
		return true
	}
	if e, ok := errors.AsType[*pgconn.PgError](err); ok && (e.Code == "40P01" || e.Code == "40001") {
		return true
	}
	return false
}

// LookupOrCreateTaskSubmission handles optional client idempotency keys atomically.
// When idempotencyKey is non-empty and already exists for (userID, endpoint), it
// returns (existing, true, nil) on matching digest or ErrIdempotencyPayloadConflict
// on digest mismatch.
func LookupOrCreateTaskSubmission(sub *TaskSubmission) (*TaskSubmission, bool, error) {
	if DB == nil {
		return nil, false, errors.New("database is not initialized")
	}
	if sub == nil {
		return nil, false, errors.New("task submission is nil")
	}
	now := common.GetTimestamp()
	if sub.OperationID == "" {
		sub.OperationID = GenerateTaskOperationID()
	}
	if sub.State == "" {
		sub.State = TaskSubmissionStatePrepared
	}
	if sub.Attempt <= 0 {
		sub.Attempt = 1
	}
	sub.CreatedAt = now
	sub.UpdatedAt = now

	if sub.IdempotencyKey != nil && strings.TrimSpace(*sub.IdempotencyKey) == "" {
		sub.IdempotencyKey = nil
	}
	if sub.IdempotencyKey == nil {
		sub.ID = 0
		res := DB.Create(sub)
		if res.Error != nil {
			return nil, false, res.Error
		}
		if res.RowsAffected != 1 {
			return nil, false, errors.New("task submission insert affected unexpected row count")
		}
		return sub, false, nil
	}

	// Plain INSERT inside its own transaction without a pre-SELECT FOR UPDATE
	// avoids InnoDB gap-lock deadlocks on MySQL 8.4 and keeps PostgreSQL
	// unique-violation aborts isolated before reading the existing row outside.
	var insertErr error
	const maxDeadlockRetries = 3
	for attempt := range maxDeadlockRetries {
		sub.ID = 0
		insertErr = DB.Transaction(func(tx *gorm.DB) error {
			res := tx.Create(sub)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return errors.New("task submission insert affected unexpected row count")
			}
			return nil
		})
		if insertErr == nil {
			return sub, false, nil
		}
		if isRetryableDeadlockError(insertErr) && attempt+1 < maxDeadlockRetries {
			continue
		}
		break
	}

	if !isUniqueConstraintError(insertErr) {
		return nil, false, insertErr
	}

	var existing TaskSubmission
	lookupErr := DB.Where("user_id = ? AND endpoint = ? AND idempotency_key = ?",
		sub.UserID, sub.Endpoint, *sub.IdempotencyKey).
		First(&existing).Error
	if lookupErr != nil {
		if errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return nil, false, insertErr
		}
		return nil, false, lookupErr
	}
	if existing.RequestDigest != sub.RequestDigest {
		return nil, false, ErrIdempotencyPayloadConflict
	}
	// Never report reused=false after a conflict, even if existing.OperationID
	// matches sub.OperationID, because our insert failed and did not create a fresh row.
	return &existing, true, nil
}

func GetTaskSubmissionByOperationID(operationID string) (*TaskSubmission, error) {
	if DB == nil || operationID == "" {
		return nil, nil
	}
	var sub TaskSubmission
	err := DB.Where("operation_id = ?", operationID).First(&sub).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &sub, nil
}

func UpdateTaskSubmissionFields(operationID string, updates map[string]any) error {
	if DB == nil || operationID == "" || len(updates) == 0 {
		return nil
	}
	updates["updated_at"] = common.GetTimestamp()
	return DB.Model(&TaskSubmission{}).Where("operation_id = ?", operationID).Updates(updates).Error
}

// ClaimPendingTaskReconciliations leases due unknown-outcome submissions for
// bounded reconciliation without overlapping another worker's lease.
func ClaimPendingTaskReconciliations(owner string, leaseSeconds int64, limit int) ([]*TaskSubmission, error) {
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	if leaseSeconds <= 0 {
		leaseSeconds = 60
	}
	if limit <= 0 {
		limit = 50
	}
	now := common.GetTimestamp()
	var candidates []*TaskSubmission
	if err := DB.Where("state = ? AND next_reconcile_at <= ? AND (lease_until = 0 OR lease_until < ?)",
		TaskSubmissionStateUnknownReconcile, now, now).
		Order("next_reconcile_at asc, id asc").
		Limit(limit).
		Find(&candidates).Error; err != nil {
		return nil, err
	}
	claimed := make([]*TaskSubmission, 0, len(candidates))
	leaseUntil := now + leaseSeconds
	for _, sub := range candidates {
		res := DB.Model(&TaskSubmission{}).
			Where("id = ? AND state = ? AND (lease_until = 0 OR lease_until < ?)", sub.ID, TaskSubmissionStateUnknownReconcile, now).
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

func HasPendingTaskReconciliations() bool {
	if DB == nil {
		return false
	}
	var id int64
	err := DB.Model(&TaskSubmission{}).
		Where("state = ?", TaskSubmissionStateUnknownReconcile).
		Limit(1).
		Pluck("id", &id).Error
	return err == nil && id != 0
}

func HasPendingTaskBillingEvents() bool {
	if DB == nil {
		return false
	}
	var id int64
	err := DB.Model(&TaskBillingEvent{}).
		Where("state = ? OR (state = ? AND log_recorded = ?)", TaskBillingEventStatePending, TaskBillingEventStateApplied, false).
		Limit(1).
		Pluck("id", &id).Error
	return err == nil && id != 0
}

// ReconcileQueueStats summarizes pending reconciliation depth and age for status/alerts.
type ReconcileQueueStats struct {
	PendingCount        int64 `json:"pending_count"`
	ManualReviewCount   int64 `json:"manual_review_count"`
	OldestPendingAge    int64 `json:"oldest_pending_age_seconds"`
	PendingBillingCount int64 `json:"pending_billing_count"`
	UpstreamCostRisks   int64 `json:"upstream_cost_risk_count"`
}

func GetReconcileQueueStats() (*ReconcileQueueStats, error) {
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	stats := &ReconcileQueueStats{}
	if err := DB.Model(&TaskSubmission{}).Where("state = ?", TaskSubmissionStateUnknownReconcile).Count(&stats.PendingCount).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&TaskSubmission{}).Where("state = ?", TaskSubmissionStateManualReview).Count(&stats.ManualReviewCount).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&TaskSubmission{}).Where("upstream_cost_risk = ?", true).Count(&stats.UpstreamCostRisks).Error; err != nil {
		return nil, err
	}
	if stats.PendingCount > 0 {
		var oldest int64
		if err := DB.Model(&TaskSubmission{}).
			Where("state = ? AND first_unknown_at > 0", TaskSubmissionStateUnknownReconcile).
			Select("MIN(first_unknown_at)").
			Scan(&oldest).Error; err == nil && oldest > 0 {
			stats.OldestPendingAge = max(common.GetTimestamp()-oldest, 0)
		}
	}
	if err := DB.Model(&TaskBillingEvent{}).Where("state = ?", TaskBillingEventStatePending).Count(&stats.PendingBillingCount).Error; err != nil {
		return nil, err
	}
	return stats, nil
}

// TransitionTaskAndRecordFinalBilling atomically updates a task from fromStatus
// to its terminal status AND inserts the unique final_disposition billing event
// in the same main-DB transaction. When applyDirectInTx is true and database-direct
// accounting applies, wallet/subscription/token/used_quota mutations are also
// committed in that exact same transaction.
func TransitionTaskAndRecordFinalBilling(
	task *Task,
	fromStatus TaskStatus,
	event *TaskBillingEvent,
	applyDirectInTx bool,
) (won bool, storedEvent *TaskBillingEvent, err error) {
	if DB == nil {
		return false, nil, errors.New("database is not initialized")
	}
	if task == nil || event == nil {
		return false, nil, errors.New("task and billing event are required")
	}
	if task.ID <= 0 {
		return false, nil, errors.New("task id must be positive")
	}
	now := common.GetTimestamp()
	operationID := strings.TrimSpace(event.OperationID)
	if operationID == "" {
		if strings.TrimSpace(task.OperationID) != "" {
			operationID = strings.TrimSpace(task.OperationID)
		} else if strings.TrimSpace(task.TaskID) != "" {
			operationID = "task:" + strings.TrimSpace(task.TaskID)
		} else {
			return false, nil, errors.New("billing event operation_id is required")
		}
	}
	working := *event
	working.ID = 0
	working.OperationID = operationID
	working.Stage = TaskBillingEventStageFinalDisposition
	working.State = TaskBillingEventStatePending
	working.CreatedAt = now
	working.UpdatedAt = now

	txWon := false
	err = DB.Transaction(func(tx *gorm.DB) error {
		// 1. Guard task transition with lockForUpdate + primary-key-scoped CAS.
		var current Task
		if err := lockForUpdate(tx).Select("id", "status").Where("id = ?", task.ID).First(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if current.Status != fromStatus {
			return nil
		}
		res := tx.Model(task).Where("id = ? AND status = ?", task.ID, fromStatus).Select("*").Updates(task)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}

		// 2. Plain INSERT on the unique (operation_id, stage) index; never rely
		// on OnConflict DoNothing + RowsAffected, which clientFoundRows on MySQL
		// can misreport as 1 on duplicate rows.
		insertRes := tx.Create(&working)
		if insertRes.Error != nil {
			if isUniqueConstraintError(insertRes.Error) {
				return ErrFinalDispositionExists
			}
			return insertRes.Error
		}
		if insertRes.RowsAffected != 1 {
			return errors.New("final billing event insert affected unexpected row count")
		}

		// 3. Apply main-DB accounting inside the same transaction when possible.
		if applyDirectInTx {
			if err := applyTaskBillingEventDBStepsWithTaskTx(tx, &working, task.ID, true, now); err != nil {
				return err
			}
		}

		// 4. Mark any matching submission record completed/refunded.
		if task.OperationID != "" {
			nextSubState := TaskSubmissionStateCompleted
			if working.Disposition == TaskBillingDispositionRefund {
				nextSubState = TaskSubmissionStateRefunded
			}
			if err := tx.Model(&TaskSubmission{}).
				Where("operation_id = ?", task.OperationID).
				Updates(map[string]any{
					"state":       nextSubState,
					"lease_owner": "",
					"lease_until": int64(0),
					"updated_at":  now,
				}).Error; err != nil {
				return err
			}
		}

		txWon = true
		return nil
	})
	if errors.Is(err, ErrFinalDispositionExists) {
		var existing TaskBillingEvent
		lookupErr := DB.Where("operation_id = ? AND stage = ?", working.OperationID, working.Stage).First(&existing).Error
		if lookupErr != nil {
			if errors.Is(lookupErr, gorm.ErrRecordNotFound) {
				return false, nil, nil
			}
			return false, nil, lookupErr
		}
		return false, &existing, nil
	}
	if err != nil {
		return false, nil, err
	}
	if !txWon {
		return false, nil, nil
	}
	*event = working
	stored := working
	return true, &stored, nil
}

// CreateFinalBillingEvent creates a standalone unique final_disposition event
// (for example when releasing reservation on reconciliation freeze expiry where
// no tasks row exists yet). Returns (created, storedEvent, err).
func CreateFinalBillingEvent(event *TaskBillingEvent, applyDirectInTx bool) (bool, *TaskBillingEvent, error) {
	if DB == nil {
		return false, nil, errors.New("database is not initialized")
	}
	if event == nil || strings.TrimSpace(event.OperationID) == "" {
		return false, nil, errors.New("billing event operation_id is required")
	}
	now := common.GetTimestamp()
	working := *event
	working.ID = 0
	working.OperationID = strings.TrimSpace(event.OperationID)
	working.Stage = TaskBillingEventStageFinalDisposition
	working.State = TaskBillingEventStatePending
	working.CreatedAt = now
	working.UpdatedAt = now

	err := DB.Transaction(func(tx *gorm.DB) error {
		res := tx.Create(&working)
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
			if err := applyTaskBillingEventDBStepsWithTaskTx(tx, &working, 0, false, now); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, ErrFinalDispositionExists) {
		var existing TaskBillingEvent
		if lookupErr := DB.Where("operation_id = ? AND stage = ?", working.OperationID, working.Stage).First(&existing).Error; lookupErr != nil {
			return false, nil, lookupErr
		}
		return false, &existing, nil
	}
	if err != nil {
		return false, nil, err
	}
	*event = working
	cp := working
	return true, &cp, nil
}

// ApplyPendingTaskBillingEventTx idempotently executes any unapplied DB steps
// of a pending TaskBillingEvent inside a single transaction guarded by lockForUpdate.
func ApplyPendingTaskBillingEventTx(eventID int64) (*TaskBillingEvent, bool, error) {
	if DB == nil {
		return nil, false, errors.New("database is not initialized")
	}
	if eventID <= 0 {
		return nil, false, errors.New("billing event id must be positive")
	}
	now := common.GetTimestamp()
	var updated TaskBillingEvent
	appliedNow := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var event TaskBillingEvent
		if err := lockForUpdate(tx).Where("id = ?", eventID).First(&event).Error; err != nil {
			return err
		}
		if event.State == TaskBillingEventStateApplied {
			updated = event
			return nil
		}
		if err := applyTaskBillingEventDBStepsWithTaskTx(tx, &event, 0, false, now); err != nil {
			return err
		}
		updated = event
		appliedNow = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return &updated, appliedNow, nil
}

// applyTaskBillingEventDBStepsTx applies wallet/subscription, token, used_quota,
// and tasks.quota adjustments idempotently based on step flags inside tx.
func applyTaskBillingEventDBStepsTx(tx *gorm.DB, event *TaskBillingEvent, now int64) error {
	return applyTaskBillingEventDBStepsWithTaskTx(tx, event, 0, false, now)
}

func applyTaskBillingEventDBStepsWithTaskTx(tx *gorm.DB, event *TaskBillingEvent, targetTaskPK int64, requireTaskRow bool, now int64) error {
	if event.ID <= 0 {
		return errors.New("billing event id must be positive")
	}
	if event.QuotaDelta != 0 {
		if event.QuotaDelta == math.MinInt {
			return errors.New("invalid quota delta")
		}
		if !event.FundingApplied {
			if event.BillingSource == "subscription" {
				if event.SubscriptionID <= 0 {
					return errors.New("subscription billing event requires positive subscription_id")
				}
				subQuery := lockForUpdate(tx).Where("id = ?", event.SubscriptionID)
				if event.UserID > 0 {
					subQuery = subQuery.Where("user_id = ?", event.UserID)
				}
				var sub UserSubscription
				if err := subQuery.First(&sub).Error; err != nil {
					return err
				}
				charge := int64(event.QuotaDelta)
				if charge > 0 {
					limit := int64(math.MaxInt64)
					if sub.AmountTotal > 0 {
						limit = sub.AmountTotal
					}
					charge = min(charge, max(limit-max(sub.AmountUsed, 0), 0))
				}
				newUsed := max(sub.AmountUsed+charge, 0)
				if newUsed != sub.AmountUsed {
					res := tx.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", newUsed)
					if res.Error != nil {
						return res.Error
					}
					if res.RowsAffected == 0 {
						return gorm.ErrRecordNotFound
					}
				}
			} else {
				if event.UserID <= 0 {
					return errors.New("wallet billing event requires positive user_id")
				}
				if event.QuotaDelta > 0 {
					res := tx.Model(&User{}).
						Where("id = ?", event.UserID).
						Update("quota", gorm.Expr("quota - ?", event.QuotaDelta))
					if res.Error != nil {
						return res.Error
					}
					if res.RowsAffected == 0 {
						return gorm.ErrRecordNotFound
					}
				} else {
					refund := -event.QuotaDelta
					if err := common.ValidateWalletQuota(refund); err != nil {
						return err
					}
					res := tx.Model(&User{}).
						Where("id = ? AND quota <= ?", event.UserID, common.MaxWalletQuota-refund).
						Update("quota", gorm.Expr("quota + ?", refund))
					if res.Error != nil {
						return res.Error
					}
					if res.RowsAffected == 0 {
						var count int64
						if err := tx.Model(&User{}).Where("id = ?", event.UserID).Count(&count).Error; err != nil {
							return err
						}
						if count == 0 {
							return gorm.ErrRecordNotFound
						}
						return ErrWalletQuotaLimitExceeded
					}
				}
			}
			event.FundingApplied = true
		}

		if !event.TokenApplied {
			if event.TokenID > 0 {
				var res *gorm.DB
				if event.QuotaDelta > 0 {
					res = tx.Model(&Token{}).Where("id = ?", event.TokenID).Updates(map[string]any{
						"remain_quota":  gorm.Expr("remain_quota - ?", event.QuotaDelta),
						"used_quota":    gorm.Expr("used_quota + ?", event.QuotaDelta),
						"accessed_time": now,
					})
				} else {
					refund := -event.QuotaDelta
					res = tx.Model(&Token{}).Where("id = ?", event.TokenID).Updates(map[string]any{
						"remain_quota":  gorm.Expr("remain_quota + ?", refund),
						"used_quota":    gorm.Expr("used_quota - ?", refund),
						"accessed_time": now,
					})
				}
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					return gorm.ErrRecordNotFound
				}
			}
			event.TokenApplied = true
		}

		if !event.UsageApplied {
			if event.UserID > 0 {
				res := tx.Model(&User{}).Where("id = ?", event.UserID).
					Update("used_quota", gorm.Expr("used_quota + ?", event.QuotaDelta))
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					return gorm.ErrRecordNotFound
				}
			}
			if event.ChannelID > 0 {
				if err := tx.Model(&Channel{}).Where("id = ?", event.ChannelID).
					Update("used_quota", gorm.Expr("used_quota + ?", event.QuotaDelta)).Error; err != nil {
					return err
				}
			}
			event.UsageApplied = true
		}
	} else {
		event.FundingApplied = true
		event.TokenApplied = true
		event.UsageApplied = true
	}

	if !event.TaskQuotaSynced {
		if err := syncTaskQuotaTx(tx, event, targetTaskPK, requireTaskRow); err != nil {
			return err
		}
		event.TaskQuotaSynced = true
	}

	event.State = TaskBillingEventStateApplied
	event.UpdatedAt = now
	res := tx.Model(&TaskBillingEvent{}).Where("id = ?", event.ID).Updates(map[string]any{
		"funding_applied":   event.FundingApplied,
		"token_applied":     event.TokenApplied,
		"usage_applied":     event.UsageApplied,
		"task_quota_synced": event.TaskQuotaSynced,
		"state":             event.State,
		"updated_at":        event.UpdatedAt,
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func syncTaskQuotaTx(tx *gorm.DB, event *TaskBillingEvent, targetTaskPK int64, requireTaskRow bool) error {
	if targetTaskPK > 0 {
		var target Task
		if err := lockForUpdate(tx).
			Select("id", "user_id", "channel_id", "task_id", "quota").
			Where("id = ?", targetTaskPK).
			First(&target).Error; err != nil {
			return err
		}
		if event.UserID > 0 && target.UserId != event.UserID {
			return fmt.Errorf("task #%d user %d does not match billing event user %d", target.ID, target.UserId, event.UserID)
		}
		if event.TaskID != "" && target.TaskID != event.TaskID {
			return fmt.Errorf("task #%d task_id %q does not match billing event task_id %q", target.ID, target.TaskID, event.TaskID)
		}
		if target.Quota != event.FinalQuota {
			res := tx.Model(&Task{}).Where("id = ?", target.ID).Update("quota", event.FinalQuota)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
		}
		return nil
	}

	hasOpScope := event.OperationID != "" && !strings.HasPrefix(event.OperationID, "task:")
	if event.TaskID == "" && !hasOpScope {
		if requireTaskRow {
			return gorm.ErrRecordNotFound
		}
		return nil
	}

	var matches []Task
	if hasOpScope {
		q := lockForUpdate(tx).
			Select("id", "quota").
			Where("operation_id = ?", event.OperationID)
		if event.UserID > 0 {
			q = q.Where("user_id = ?", event.UserID)
		}
		if event.ChannelID > 0 {
			q = q.Where("channel_id = ?", event.ChannelID)
		}
		if event.TaskID != "" {
			q = q.Where("task_id = ?", event.TaskID)
		}
		if err := q.Order("id asc").Limit(2).Find(&matches).Error; err != nil {
			return err
		}
	}
	if len(matches) == 0 && event.TaskID != "" {
		q := lockForUpdate(tx).
			Select("id", "quota").
			Where("task_id = ?", event.TaskID)
		if event.UserID > 0 {
			q = q.Where("user_id = ?", event.UserID)
		}
		if event.ChannelID > 0 {
			q = q.Where("channel_id = ?", event.ChannelID)
		}
		if hasOpScope {
			q = q.Where("(operation_id IS NULL OR operation_id = '' OR operation_id = ?)", event.OperationID)
		}
		if err := q.Order("id asc").Limit(2).Find(&matches).Error; err != nil {
			return err
		}
	}
	if len(matches) > 1 {
		return fmt.Errorf("ambiguous task match for billing event operation_id=%s task_id=%s", event.OperationID, event.TaskID)
	}
	if len(matches) == 0 {
		if requireTaskRow {
			return gorm.ErrRecordNotFound
		}
		return nil
	}
	if matches[0].Quota != event.FinalQuota {
		res := tx.Model(&Task{}).Where("id = ?", matches[0].ID).Update("quota", event.FinalQuota)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
	}
	return nil
}

// SyncTaskBillingEventCaches updates optional Redis caches after DB commit.
func SyncTaskBillingEventCaches(event *TaskBillingEvent, tokenKey string) {
	if event == nil || event.QuotaDelta == 0 || !common.RedisEnabled {
		return
	}
	if event.BillingSource != "subscription" && event.UserID > 0 {
		if event.QuotaDelta > 0 {
			_ = cacheDecrUserQuota(event.UserID, int64(event.QuotaDelta))
		} else {
			_ = cacheIncrUserQuota(event.UserID, int64(-event.QuotaDelta))
		}
	}
	if event.TokenID > 0 && tokenKey != "" {
		_, _ = cacheApplyTokenQuotaDelta(event.TokenID, tokenKey, int64(-event.QuotaDelta))
	}
}

func MarkTaskBillingEventLogRecorded(eventID int64) error {
	if DB == nil || eventID <= 0 {
		return nil
	}
	res := DB.Model(&TaskBillingEvent{}).Where("id = ?", eventID).Updates(map[string]any{
		"log_recorded":  true,
		"next_retry_at": int64(0),
		"last_error":    "",
		"updated_at":    common.GetTimestamp(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func RecordTaskBillingEventRetryFailure(eventID int64, errMsg string, backoffSeconds int64) error {
	if DB == nil || eventID <= 0 {
		return nil
	}
	if len(errMsg) > 512 {
		errMsg = errMsg[:512]
	}
	now := common.GetTimestamp()
	res := DB.Model(&TaskBillingEvent{}).Where("id = ?", eventID).Updates(map[string]any{
		"log_recorded":  false,
		"attempt_count": gorm.Expr("attempt_count + 1"),
		"next_retry_at": now + max(backoffSeconds, 5),
		"last_error":    errMsg,
		"updated_at":    now,
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func ListDueTaskBillingEvents(limit int) ([]*TaskBillingEvent, error) {
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	if limit <= 0 {
		limit = 100
	}
	now := common.GetTimestamp()
	var events []*TaskBillingEvent
	err := DB.Where("(state = ? AND next_retry_at <= ?) OR (state = ? AND log_recorded = ? AND next_retry_at <= ?)",
		TaskBillingEventStatePending, now,
		TaskBillingEventStateApplied, false, now).
		Order("id asc").
		Limit(limit).
		Find(&events).Error
	return events, err
}
