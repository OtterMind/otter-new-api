package model

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	CredentialPoolStatusActive   = "active"
	CredentialPoolStatusDraining = "draining"
	CredentialPoolStatusDisabled = "disabled"

	CredentialSlotStatePendingVerify = "pending_verify"
	CredentialSlotStateActive        = "active"
	CredentialSlotStateDraining      = "draining"
	CredentialSlotStateDisabled      = "disabled"

	CredentialVersionStatePendingVerify = "pending_verify"
	CredentialVersionStateVerified      = "verified"
	CredentialVersionStateActive        = "active"
	CredentialVersionStateDraining      = "draining"
	CredentialVersionStateRetired       = "retired"
	CredentialVersionStateRevoked       = "revoked"

	CredentialHealthScopeVersion      = "version"
	CredentialHealthScopeVersionModel = "version_model"
	CredentialHealthScopeAccount      = "account"
	CredentialHealthScopeAccountModel = "account_model"
	CredentialHealthScopeOrigin       = "origin"
	CredentialHealthScopeProvider     = "provider"

	CredentialHealthStateHealthy   = "healthy"
	CredentialHealthStateCooldown  = "cooldown"
	CredentialHealthStateSuspended = "suspended"
	CredentialHealthStateRevoked   = "revoked"

	CredentialHealthReasonAuthInvalid         = "auth_invalid"
	CredentialHealthReasonModelForbidden      = "model_forbidden"
	CredentialHealthReasonRateLimited         = "rate_limited"
	CredentialHealthReasonInsufficientBalance = "insufficient_balance"
	CredentialHealthReasonUpstreamUnavailable = "upstream_unavailable"
	CredentialHealthReasonManualDisable       = "manual_disable"
	CredentialHealthReasonEmergencyRevoke     = "emergency_revoke"
)

var (
	ErrCredentialPoolRevisionConflict = errors.New("credential pool revision conflict")
	ErrCredentialSlotPoolMismatch     = errors.New("credential slot does not belong to credential pool")
	ErrCredentialVersionHasBlockers   = errors.New("credential version still has active dependencies")
)

// CredentialPool defines a provider/scope/origin management boundary for shared
// upstream API keys. Plaintext secrets are never stored in this table.
type CredentialPool struct {
	ID                  int64  `json:"id" gorm:"primaryKey"`
	PoolKey             string `json:"pool_key" gorm:"type:varchar(64);uniqueIndex;not null"`
	Provider            string `json:"provider" gorm:"type:varchar(64);index;not null"`
	Region              string `json:"region" gorm:"type:varchar(64);default:''"`
	Scope               string `json:"scope" gorm:"type:varchar(128);default:''"`
	AuthMode            string `json:"auth_mode" gorm:"type:varchar(32);default:'channel_default'"`
	AllowedOrigins      string `json:"allowed_origins" gorm:"type:text"`
	AllowedChannelTypes string `json:"allowed_channel_types" gorm:"type:text"`
	AllowedModels       string `json:"allowed_models" gorm:"type:text"`
	Revision            int64  `json:"revision" gorm:"not null;default:1"`
	Status              string `json:"status" gorm:"type:varchar(32);index;not null"`
	CreatedAt           int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt           int64  `json:"updated_at" gorm:"bigint"`
}

func (CredentialPool) TableName() string {
	return "credential_pools"
}

func (p *CredentialPool) AllowedOriginList() []string {
	return decodeStringListJSON(p.AllowedOrigins)
}

func (p *CredentialPool) AllowedChannelTypeList() []int {
	if p == nil || strings.TrimSpace(p.AllowedChannelTypes) == "" {
		return nil
	}
	var out []int
	if err := common.UnmarshalJsonStr(p.AllowedChannelTypes, &out); err != nil {
		return nil
	}
	return out
}

func (p *CredentialPool) AllowedModelList() []string {
	return decodeStringListJSON(p.AllowedModels)
}

// CredentialSlot is a stable logical credential identity inside a pool.
// IDs are internal non-reusable database identifiers, never array indexes.
type CredentialSlot struct {
	ID              int64  `json:"id" gorm:"primaryKey"`
	PoolID          int64  `json:"pool_id" gorm:"index;uniqueIndex:idx_cred_slot_pool_key,priority:1;not null"`
	SlotKey         string `json:"slot_key" gorm:"type:varchar(64);uniqueIndex:idx_cred_slot_pool_key,priority:2;not null"`
	AccountRef      string `json:"account_ref" gorm:"type:varchar(128);index;not null"`
	Label           string `json:"label" gorm:"type:varchar(128);default:''"`
	Weight          int    `json:"weight" gorm:"not null;default:1"`
	State           string `json:"state" gorm:"type:varchar(32);index;not null"`
	AllowedModels   string `json:"allowed_models" gorm:"type:text"`
	ActiveVersionID int64  `json:"active_version_id" gorm:"index;not null;default:0"`
	CreatedAt       int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt       int64  `json:"updated_at" gorm:"bigint"`
}

func (CredentialSlot) TableName() string {
	return "credential_slots"
}

func (s *CredentialSlot) AllowedModelList() []string {
	return decodeStringListJSON(s.AllowedModels)
}

// CredentialVersion is an immutable pinned versioned secret reference belonging
// to a logical slot. Plaintext upstream keys must never be stored here.
type CredentialVersion struct {
	ID                int64  `json:"id" gorm:"primaryKey"`
	SlotID            int64  `json:"slot_id" gorm:"index;uniqueIndex:idx_cred_ver_slot_version,priority:1;not null"`
	Version           int    `json:"version" gorm:"uniqueIndex:idx_cred_ver_slot_version,priority:2;not null"`
	SecretRef         string `json:"secret_ref" gorm:"type:varchar(255);not null"`
	SecretFingerprint string `json:"secret_fingerprint" gorm:"type:varchar(64);index;default:''"`
	State             string `json:"state" gorm:"type:varchar(32);index;not null"`
	VerifiedAt        int64  `json:"verified_at" gorm:"bigint;default:0"`
	CreatedAt         int64  `json:"created_at" gorm:"bigint"`
	RetiredAt         int64  `json:"retired_at" gorm:"bigint;default:0"`
	RevokedAt         int64  `json:"revoked_at" gorm:"bigint;default:0"`
}

func (CredentialVersion) TableName() string {
	return "credential_versions"
}

// CredentialHealth persists scoped fault-domain transitions for pooled credentials.
// Only key state transitions are written; routine selection does not write here.
type CredentialHealth struct {
	ID                int64  `json:"id" gorm:"primaryKey"`
	VersionID         int64  `json:"version_id" gorm:"index;uniqueIndex:idx_cred_health_scope,priority:1;not null"`
	ScopeType         string `json:"scope_type" gorm:"type:varchar(32);uniqueIndex:idx_cred_health_scope,priority:2;not null"`
	ScopeID           string `json:"scope_id" gorm:"type:varchar(128);uniqueIndex:idx_cred_health_scope,priority:3;not null"`
	State             string `json:"state" gorm:"type:varchar(32);index;not null"`
	Reason            string `json:"reason" gorm:"type:varchar(128);default:''"`
	FailureCount      int    `json:"failure_count" gorm:"not null;default:0"`
	UntilAt           int64  `json:"until_at" gorm:"bigint;index;default:0"`
	ProbeClaimedBy    string `json:"probe_claimed_by" gorm:"type:varchar(128);default:''"`
	ProbeClaimedUntil int64  `json:"probe_claimed_until" gorm:"bigint;default:0"`
	Revision          int64  `json:"revision" gorm:"not null;default:1"`
	UpdatedAt         int64  `json:"updated_at" gorm:"bigint"`
}

func (CredentialHealth) TableName() string {
	return "credential_health"
}

// CredentialPoolDBState is the complete consistent read used to construct an
// immutable runtime snapshot.
type CredentialPoolDBState struct {
	Pools    []CredentialPool
	Slots    []CredentialSlot
	Versions []CredentialVersion
	Health   []CredentialHealth
}

// CredentialVersionBlockers summarizes live dependencies blocking safe retirement
// or revocation of a credential version.
type CredentialVersionBlockers struct {
	VersionID              int64 `json:"version_id"`
	ActiveTasks            int64 `json:"active_tasks"`
	PendingReconciliations int64 `json:"pending_reconciliations"`
	PendingBillingEvents   int64 `json:"pending_billing_events"`
	RecentSuccessTasks     int64 `json:"recent_success_tasks"`
	BoundActiveChannels    int64 `json:"bound_active_channels"`
}

func (b *CredentialVersionBlockers) HasHardBlockers() bool {
	if b == nil {
		return false
	}
	return b.ActiveTasks > 0 || b.PendingReconciliations > 0 || b.PendingBillingEvents > 0
}

func decodeStringListJSON(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out []string
	if err := common.UnmarshalJsonStr(raw, &out); err != nil {
		return nil
	}
	return out
}

func EncodeStringListJSON(items []string) (string, error) {
	if len(items) == 0 {
		return "", nil
	}
	cleaned := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" || slices.Contains(cleaned, item) {
			continue
		}
		cleaned = append(cleaned, item)
	}
	if len(cleaned) == 0 {
		return "", nil
	}
	b, err := common.Marshal(cleaned)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func EncodeIntListJSON(items []int) (string, error) {
	if len(items) == 0 {
		return "", nil
	}
	cleaned := make([]int, 0, len(items))
	for _, item := range items {
		if item <= 0 || slices.Contains(cleaned, item) {
			continue
		}
		cleaned = append(cleaned, item)
	}
	if len(cleaned) == 0 {
		return "", nil
	}
	b, err := common.Marshal(cleaned)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

type credentialRevisionRow struct {
	ID       int64
	Revision int64
}

func credentialPoolReadTxOptions(db *gorm.DB) *sql.TxOptions {
	dialect := ""
	if db != nil && db.Dialector != nil {
		dialect = strings.ToLower(db.Dialector.Name())
	}
	switch dialect {
	case "mysql", "postgres":
		return &sql.TxOptions{
			Isolation: sql.LevelRepeatableRead,
			ReadOnly:  true,
		}
	case "sqlite":
		return &sql.TxOptions{
			ReadOnly: true,
		}
	}
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) || common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		return &sql.TxOptions{
			Isolation: sql.LevelRepeatableRead,
			ReadOnly:  true,
		}
	}
	return &sql.TxOptions{ReadOnly: true}
}

func LoadCredentialPoolState() (*CredentialPoolDBState, error) {
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	txOpts := credentialPoolReadTxOptions(DB)
	const maxAttempts = 3
	var lastErr error
	for range maxAttempts {
		state := &CredentialPoolDBState{}
		err := DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Order("id asc").Find(&state.Pools).Error; err != nil {
				return err
			}
			var healthRevsBefore []credentialRevisionRow
			if err := tx.Model(&CredentialHealth{}).Select("id", "revision").Order("id asc").Find(&healthRevsBefore).Error; err != nil {
				return err
			}
			if err := tx.Order("id asc").Find(&state.Slots).Error; err != nil {
				return err
			}
			if err := tx.Order("id asc").Find(&state.Versions).Error; err != nil {
				return err
			}
			if err := tx.Order("id asc").Find(&state.Health).Error; err != nil {
				return err
			}
			var poolRevsAfter []credentialRevisionRow
			if err := tx.Model(&CredentialPool{}).Select("id", "revision").Order("id asc").Find(&poolRevsAfter).Error; err != nil {
				return err
			}
			if len(poolRevsAfter) != len(state.Pools) {
				return ErrCredentialPoolRevisionConflict
			}
			for i := range state.Pools {
				if state.Pools[i].ID != poolRevsAfter[i].ID || state.Pools[i].Revision != poolRevsAfter[i].Revision {
					return ErrCredentialPoolRevisionConflict
				}
			}
			if len(healthRevsBefore) != len(state.Health) {
				return ErrCredentialPoolRevisionConflict
			}
			for i := range state.Health {
				if state.Health[i].ID != healthRevsBefore[i].ID || state.Health[i].Revision != healthRevsBefore[i].Revision {
					return ErrCredentialPoolRevisionConflict
				}
			}
			return nil
		}, txOpts)
		if err == nil {
			return state, nil
		}
		lastErr = err
		if !errors.Is(err, ErrCredentialPoolRevisionConflict) && !isRetryableDeadlockError(err) {
			return nil, err
		}
	}
	return nil, lastErr
}

func GetCredentialPoolByKey(poolKey string) (*CredentialPool, error) {
	var pool CredentialPool
	err := DB.Where("pool_key = ?", poolKey).First(&pool).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &pool, nil
}

func GetCredentialPoolByID(id int64) (*CredentialPool, error) {
	var pool CredentialPool
	err := DB.Where("id = ?", id).First(&pool).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &pool, nil
}

// LockCredentialPoolByIDTx acquires a row-level lock on the credential pool
// inside tx before reading or mutating any slots or versions belonging to it.
func LockCredentialPoolByIDTx(tx *gorm.DB, id int64) (*CredentialPool, error) {
	if tx == nil {
		return nil, errors.New("transaction is required")
	}
	var pool CredentialPool
	err := lockForUpdate(tx).Where("id = ?", id).First(&pool).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &pool, nil
}

// LockCredentialPoolByKeyTx acquires a row-level lock on the credential pool
// identified by poolKey inside tx before reading or mutating mutable state.
func LockCredentialPoolByKeyTx(tx *gorm.DB, poolKey string) (*CredentialPool, error) {
	if tx == nil {
		return nil, errors.New("transaction is required")
	}
	var pool CredentialPool
	err := lockForUpdate(tx).Where("pool_key = ?", strings.TrimSpace(poolKey)).First(&pool).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &pool, nil
}

// BumpCredentialPoolRevisionTx atomically advances pool.revision using a
// conditional CAS update requiring exactly one affected row.
func BumpCredentialPoolRevisionTx(tx *gorm.DB, poolID, expectedRevision, updatedAt int64) (int64, error) {
	if tx == nil {
		return 0, errors.New("transaction is required")
	}
	nextRevision := expectedRevision + 1
	res := tx.Model(&CredentialPool{}).
		Where("id = ? AND revision = ?", poolID, expectedRevision).
		Updates(map[string]any{
			"revision":   nextRevision,
			"updated_at": updatedAt,
		})
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected != 1 {
		return 0, fmt.Errorf("%w: pool %d revision %d changed concurrently", ErrCredentialPoolRevisionConflict, poolID, expectedRevision)
	}
	return nextRevision, nil
}

func GetCredentialSlotByKey(poolID int64, slotKey string) (*CredentialSlot, error) {
	var slot CredentialSlot
	err := DB.Where("pool_id = ? AND slot_key = ?", poolID, slotKey).First(&slot).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &slot, nil
}

func GetCredentialVersionByID(id int64) (*CredentialVersion, error) {
	var version CredentialVersion
	err := DB.Where("id = ?", id).First(&version).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &version, nil
}

// UpsertCredentialHealth persists a scoped health transition. Manual disables
// and emergency revocations cannot be cleared by automatic cooldown recovery.
func UpsertCredentialHealth(versionID int64, scopeType, scopeID, state, reason string, untilAt int64, manual bool) (*CredentialHealth, error) {
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	now := common.GetTimestamp()
	var saved CredentialHealth
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing CredentialHealth
		err := lockForUpdate(tx).
			Where("version_id = ? AND scope_type = ? AND scope_id = ?", versionID, scopeType, scopeID).
			First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			failures := 0
			if state != CredentialHealthStateHealthy {
				failures = 1
			}
			saved = CredentialHealth{
				VersionID:    versionID,
				ScopeType:    scopeType,
				ScopeID:      scopeID,
				State:        state,
				Reason:       reason,
				FailureCount: failures,
				UntilAt:      untilAt,
				Revision:     1,
				UpdatedAt:    now,
			}
			return tx.Create(&saved).Error
		}
		if err != nil {
			return err
		}
		// Never let automatic probing/recovery override manual disable or emergency revoke.
		if !manual && (existing.State == CredentialHealthStateRevoked ||
			existing.Reason == CredentialHealthReasonManualDisable ||
			existing.Reason == CredentialHealthReasonEmergencyRevoke) {
			saved = existing
			return nil
		}
		existing.State = state
		existing.Reason = reason
		existing.UntilAt = untilAt
		if state == CredentialHealthStateHealthy {
			existing.FailureCount = 0
			existing.ProbeClaimedBy = ""
			existing.ProbeClaimedUntil = 0
		} else {
			existing.FailureCount++
		}
		existing.Revision++
		existing.UpdatedAt = now
		if err := tx.Save(&existing).Error; err != nil {
			return err
		}
		saved = existing
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// ClaimCredentialHealthProbe grants one node a bounded lease to probe an expired
// cooldown record so multi-node deployments do not amplify probe traffic.
// Manual disables and emergency revocations are never claimable for auto-probe.
func ClaimCredentialHealthProbe(versionID int64, scopeType, scopeID, nodeName string, leaseSeconds int64) (bool, error) {
	if DB == nil {
		return false, errors.New("database is not initialized")
	}
	nodeName = strings.TrimSpace(nodeName)
	if nodeName == "" {
		return false, errors.New("probe owner node name is required")
	}
	if leaseSeconds <= 0 {
		leaseSeconds = 30
	}
	now := common.GetTimestamp()
	claimed := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var record CredentialHealth
		err := lockForUpdate(tx).
			Where("version_id = ? AND scope_type = ? AND scope_id = ?", versionID, scopeType, scopeID).
			First(&record).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if record.State != CredentialHealthStateCooldown {
			return nil
		}
		if record.Reason == CredentialHealthReasonManualDisable || record.Reason == CredentialHealthReasonEmergencyRevoke {
			return nil
		}
		if record.UntilAt <= 0 || record.UntilAt > now {
			return nil
		}
		// Enforce a strict single active owner: neither another node nor the
		// same node may re-claim the probe lease while it is still active.
		if record.ProbeClaimedUntil > now {
			return nil
		}
		res := tx.Model(&CredentialHealth{}).
			Where("id = ? AND revision = ? AND state = ? AND (reason IS NULL OR reason NOT IN ?) AND until_at > 0 AND until_at <= ? AND (probe_claimed_until IS NULL OR probe_claimed_until <= ?)",
				record.ID,
				record.Revision,
				CredentialHealthStateCooldown,
				[]string{CredentialHealthReasonManualDisable, CredentialHealthReasonEmergencyRevoke},
				now,
				now,
			).
			Updates(map[string]any{
				"probe_claimed_by":    nodeName,
				"probe_claimed_until": now + leaseSeconds,
				"revision":            record.Revision + 1,
				"updated_at":          now,
			})
		if res.Error != nil {
			return res.Error
		}
		claimed = res.RowsAffected == 1
		return nil
	})
	if err != nil {
		return false, err
	}
	return claimed, nil
}

// ListCredentialVersionBlockers computes live task, reconciliation, billing,
// and retention dependencies before a version can be safely retired or revoked.
func ListCredentialVersionBlockers(versionID int64, retentionWindowSeconds int64) (*CredentialVersionBlockers, error) {
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	return ListCredentialVersionBlockersTx(DB, versionID, retentionWindowSeconds)
}

// ListCredentialVersionBlockersTx computes live version dependencies using tx
// so admin retire/revoke decisions stay consistent with locked pool state.
func ListCredentialVersionBlockersTx(tx *gorm.DB, versionID int64, retentionWindowSeconds int64) (*CredentialVersionBlockers, error) {
	if tx == nil {
		return nil, errors.New("database is not initialized")
	}
	blockers := &CredentialVersionBlockers{VersionID: versionID}
	if err := tx.Model(&Task{}).Scopes(unfinishedTasks).Where("credential_version_id = ?", versionID).Count(&blockers.ActiveTasks).Error; err != nil {
		return nil, err
	}
	if err := tx.Model(&TaskSubmission{}).
		Where("credential_version_id = ? AND state IN ?", versionID, []string{
			TaskSubmissionStatePrepared,
			TaskSubmissionStateDispatched,
			TaskSubmissionStateUnknownReconcile,
			TaskSubmissionStateManualReview,
		}).Count(&blockers.PendingReconciliations).Error; err != nil {
		return nil, err
	}
	if err := tx.Model(&TaskBillingEvent{}).
		Joins("JOIN tasks ON tasks.task_id = task_billing_events.task_id").
		Where("tasks.credential_version_id = ? AND task_billing_events.state = ?", versionID, TaskBillingEventStatePending).
		Count(&blockers.PendingBillingEvents).Error; err != nil {
		return nil, err
	}
	if retentionWindowSeconds > 0 {
		cutoff := common.GetTimestamp() - retentionWindowSeconds
		if err := tx.Model(&Task{}).
			Where("credential_version_id = ? AND status = ? AND finish_time >= ?", versionID, TaskStatusSuccess, cutoff).
			Count(&blockers.RecentSuccessTasks).Error; err != nil {
			return nil, err
		}
	}
	var version CredentialVersion
	if err := tx.Where("id = ?", versionID).First(&version).Error; err == nil {
		var slot CredentialSlot
		if err := tx.Where("id = ?", version.SlotID).First(&slot).Error; err == nil && slot.ActiveVersionID == version.ID {
			if err := tx.Model(&Channel{}).
				Where("pool_id = ? AND status = ?", slot.PoolID, common.ChannelStatusEnabled).
				Count(&blockers.BoundActiveChannels).Error; err != nil {
				return nil, err
			}
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	return blockers, nil
}

// UpdateChannelPoolBindingTx updates a channel's pool/slot/routing_state binding
// inside tx, enforcing slot-to-pool ownership and synchronizing ability eligibility.
func UpdateChannelPoolBindingTx(tx *gorm.DB, channelID int, poolID *int64, fixedSlotID *int64, routingState string) error {
	if tx == nil {
		return errors.New("transaction is required")
	}
	switch routingState {
	case "", ChannelRoutingStateActive, ChannelRoutingStateLegacyReadOnly, ChannelRoutingStateDraining:
	default:
		return fmt.Errorf("invalid channel routing_state %q", routingState)
	}
	var ch Channel
	if err := lockForUpdate(tx).Where("id = ?", channelID).First(&ch).Error; err != nil {
		return err
	}
	if poolID != nil && *poolID > 0 {
		var pool CredentialPool
		if err := tx.Where("id = ?", *poolID).First(&pool).Error; err != nil {
			return fmt.Errorf("credential pool %d not found: %w", *poolID, err)
		}
		if fixedSlotID != nil && *fixedSlotID > 0 {
			var slot CredentialSlot
			if err := tx.Where("id = ?", *fixedSlotID).First(&slot).Error; err != nil {
				return fmt.Errorf("credential slot %d not found: %w", *fixedSlotID, err)
			}
			if slot.PoolID != pool.ID {
				return fmt.Errorf("%w: slot %d belongs to pool %d, not %d", ErrCredentialSlotPoolMismatch, slot.ID, slot.PoolID, pool.ID)
			}
		}
	} else if fixedSlotID != nil && *fixedSlotID > 0 {
		return errors.New("fixed_slot_id cannot be set without pool_id")
	}

	updates := map[string]any{
		"pool_id":       poolID,
		"fixed_slot_id": fixedSlotID,
		"routing_state": routingState,
	}
	if err := tx.Model(&Channel{}).Where("id = ?", channelID).Updates(updates).Error; err != nil {
		return err
	}
	ch.CredentialPoolID = poolID
	ch.FixedSlotID = fixedSlotID
	ch.RoutingState = routingState
	return tx.Model(&Ability{}).
		Where("channel_id = ?", channelID).
		Select("enabled").
		Update("enabled", ch.IsEligibleForNewRequests()).Error
}

// credentialSecretFingerprint matches service.ComputeSecretFingerprint so the
// model layer verifies stored version fingerprints with the same operator key
// (no fallback to common.CryptoSecret).
func credentialSecretFingerprint(secret string) (string, error) {
	key := strings.TrimSpace(os.Getenv(common.CredentialPoolFingerprintKeyEnv))
	if key == "" {
		return "", fmt.Errorf("%s is not configured", common.CredentialPoolFingerprintKeyEnv)
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return "", errors.New("secret is empty")
	}
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte(secret))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

type rawJSONBytes []byte

func (r *rawJSONBytes) Scan(val any) error {
	bytesValue := jsonScanBytes(val)
	if len(bytesValue) == 0 {
		*r = nil
		return nil
	}
	*r = slices.Clone(bytesValue)
	return nil
}

type legacyBackfillTaskRow struct {
	ID                  int64        `gorm:"column:id"`
	TaskID              string       `gorm:"column:task_id"`
	ChannelId           int          `gorm:"column:channel_id"`
	CredentialVersionID *int64       `gorm:"column:credential_version_id"`
	OperationID         string       `gorm:"column:operation_id"`
	RawPrivateData      rawJSONBytes `gorm:"column:private_data"`
}

func extractProvableChannelSingleKey(ch *Channel) (string, error) {
	if ch.ChannelInfo.IsMultiKey || ch.ChannelInfo.MultiKeySize > 1 || ch.ChannelInfo.MultiKeyPollingIndex > 0 {
		return "", errors.New("refusing automatic backfill on multi-key channel: ambiguous credential provenance requires manual review")
	}
	if len(ch.ChannelInfo.MultiKeyStatusList) > 1 ||
		len(ch.ChannelInfo.MultiKeyDisabledReason) > 1 ||
		len(ch.ChannelInfo.MultiKeyDisabledTime) > 1 {
		return "", errors.New("refusing automatic backfill: channel has multi-key status history")
	}
	for idx := range ch.ChannelInfo.MultiKeyStatusList {
		if idx != 0 {
			return "", errors.New("refusing automatic backfill: channel has non-zero multi-key index history")
		}
	}
	for idx := range ch.ChannelInfo.MultiKeyDisabledReason {
		if idx != 0 {
			return "", errors.New("refusing automatic backfill: channel has non-zero multi-key disabled history")
		}
	}
	for idx := range ch.ChannelInfo.MultiKeyDisabledTime {
		if idx != 0 {
			return "", errors.New("refusing automatic backfill: channel has non-zero multi-key disabled timestamp history")
		}
	}
	if strings.ContainsAny(ch.Key, "\r\n\x00") {
		return "", errors.New("refusing automatic backfill: channel key contains multiple lines or control characters")
	}
	trimmed := strings.TrimSpace(ch.Key)
	if trimmed == "" {
		return "", errors.New("refusing automatic backfill: original channel single key is empty")
	}
	if strings.HasPrefix(trimmed, "[") {
		return "", errors.New("refusing automatic backfill: channel key uses multi-key JSON array format")
	}
	if keys := ch.GetKeys(); len(keys) != 1 {
		return "", errors.New("refusing automatic backfill: channel does not hold a single key")
	}
	return trimmed, nil
}

// BackfillChannelTasksCredentialVersion binds historical tasks with empty (NULL
// or 0) credential_version_id on a provable single-key channel to a verified
// version of the channel's exact fixed slot. Every candidate task must carry a
// matching private_data.key and agree with all recorded task provenance.
func BackfillChannelTasksCredentialVersion(channelID int, versionID int64, dryRun bool) (int64, error) {
	if DB == nil {
		return 0, errors.New("database is not initialized")
	}
	if channelID <= 0 || versionID <= 0 {
		return 0, errors.New("channel_id and version_id must be positive")
	}

	var affected int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		var ch Channel
		if err := lockForUpdate(tx).Where("id = ?", channelID).First(&ch).Error; err != nil {
			return err
		}
		if !ch.IsPooled() {
			return errors.New("refusing automatic backfill: channel is not bound to a credential pool")
		}
		if ch.FixedSlotID == nil || *ch.FixedSlotID <= 0 {
			return errors.New("refusing automatic backfill: channel must bind an exact fixed_slot_id")
		}
		channelSingleKey, err := extractProvableChannelSingleKey(&ch)
		if err != nil {
			return err
		}

		var pool CredentialPool
		if err := lockForUpdate(tx).Where("id = ?", *ch.CredentialPoolID).First(&pool).Error; err != nil {
			return fmt.Errorf("credential pool %d not found: %w", *ch.CredentialPoolID, err)
		}
		if pool.Status != CredentialPoolStatusActive && pool.Status != CredentialPoolStatusDraining {
			return fmt.Errorf("refusing automatic backfill: credential pool %d has invalid status %q", pool.ID, pool.Status)
		}
		if allowedTypes := pool.AllowedChannelTypeList(); len(allowedTypes) > 0 && !slices.Contains(allowedTypes, ch.Type) {
			return fmt.Errorf("refusing automatic backfill: channel type %d is not allowed by pool %d", ch.Type, pool.ID)
		}

		var slot CredentialSlot
		if err := lockForUpdate(tx).Where("id = ?", *ch.FixedSlotID).First(&slot).Error; err != nil {
			return fmt.Errorf("credential slot %d not found: %w", *ch.FixedSlotID, err)
		}
		if slot.PoolID != pool.ID {
			return fmt.Errorf("%w: slot %d belongs to pool %d, not %d", ErrCredentialSlotPoolMismatch, slot.ID, slot.PoolID, pool.ID)
		}
		if slot.State != CredentialSlotStatePendingVerify && slot.State != CredentialSlotStateActive && slot.State != CredentialSlotStateDraining {
			return fmt.Errorf("refusing automatic backfill: credential slot %d has invalid state %q", slot.ID, slot.State)
		}

		var version CredentialVersion
		if err := lockForUpdate(tx).Where("id = ?", versionID).First(&version).Error; err != nil {
			return fmt.Errorf("credential version %d not found: %w", versionID, err)
		}
		if version.SlotID != slot.ID {
			return fmt.Errorf("refusing automatic backfill: credential version %d belongs to slot %d, not channel fixed slot %d", version.ID, version.SlotID, slot.ID)
		}
		switch version.State {
		case CredentialVersionStateVerified, CredentialVersionStateActive, CredentialVersionStateDraining:
		default:
			return fmt.Errorf("refusing automatic backfill: credential version %d state %q is not valid for backfill", version.ID, version.State)
		}
		if version.VerifiedAt <= 0 {
			return fmt.Errorf("refusing automatic backfill: credential version %d is not verified", version.ID)
		}
		if version.RetiredAt > 0 || version.RevokedAt > 0 {
			return fmt.Errorf("refusing automatic backfill: credential version %d is retired or revoked", version.ID)
		}
		if strings.TrimSpace(version.SecretRef) == "" {
			return fmt.Errorf("refusing automatic backfill: credential version %d has empty secret_ref", version.ID)
		}
		versionFingerprint := strings.ToLower(strings.TrimSpace(version.SecretFingerprint))
		if versionFingerprint == "" {
			return fmt.Errorf("refusing automatic backfill: credential version %d has no verified secret fingerprint", version.ID)
		}

		expectedAccountRef := strings.TrimSpace(slot.AccountRef)
		var revokedHealth int64
		healthQuery := tx.Model(&CredentialHealth{}).
			Where("version_id = ? AND (state = ? OR reason = ?)",
				version.ID, CredentialHealthStateRevoked, CredentialHealthReasonEmergencyRevoke)
		if expectedAccountRef != "" {
			healthQuery = tx.Model(&CredentialHealth{}).
				Where("(version_id = ? OR (scope_type = ? AND scope_id = ?)) AND (state = ? OR reason = ?)",
					version.ID, CredentialHealthScopeAccount, expectedAccountRef,
					CredentialHealthStateRevoked, CredentialHealthReasonEmergencyRevoke)
		}
		if err := healthQuery.Count(&revokedHealth).Error; err != nil {
			return err
		}
		if revokedHealth > 0 {
			return fmt.Errorf("refusing automatic backfill: credential version %d is revoked in health state", version.ID)
		}

		channelFingerprint, err := credentialSecretFingerprint(channelSingleKey)
		if err != nil {
			return fmt.Errorf("refusing automatic backfill: %w", err)
		}
		if !hmac.Equal([]byte(channelFingerprint), []byte(versionFingerprint)) {
			return fmt.Errorf("refusing automatic backfill: channel #%d single key does not match verified credential version %d", channelID, version.ID)
		}

		var invalidVersionTasks int64
		if err := tx.Model(&Task{}).
			Where("channel_id = ? AND credential_version_id < 0", channelID).
			Count(&invalidVersionTasks).Error; err != nil {
			return err
		}
		if invalidVersionTasks > 0 {
			return fmt.Errorf("refusing automatic backfill: channel #%d has %d tasks with negative credential_version_id", channelID, invalidVersionTasks)
		}

		var boundVersionIDs []int64
		if err := tx.Model(&Task{}).
			Where("channel_id = ? AND credential_version_id > 0", channelID).
			Distinct().
			Pluck("credential_version_id", &boundVersionIDs).Error; err != nil {
			return err
		}
		if len(boundVersionIDs) > 0 {
			var boundVersions []CredentialVersion
			if err := tx.Where("id IN ?", boundVersionIDs).Find(&boundVersions).Error; err != nil {
				return err
			}
			if len(boundVersions) != len(boundVersionIDs) {
				return fmt.Errorf("refusing automatic backfill: channel #%d has tasks referencing unknown credential versions", channelID)
			}
			for _, bv := range boundVersions {
				if bv.SlotID != slot.ID {
					return fmt.Errorf("refusing automatic backfill: channel #%d has ambiguous history spanning credential slot %d and fixed slot %d", channelID, bv.SlotID, slot.ID)
				}
			}
		}

		var foreignPoolSubCount int64
		if err := tx.Model(&TaskSubmission{}).
			Where("channel_id = ? AND ((credential_pool_id > 0 AND credential_pool_id != ?) OR (credential_slot_id > 0 AND credential_slot_id != ?))",
				channelID, pool.ID, slot.ID).
			Count(&foreignPoolSubCount).Error; err != nil {
			return err
		}
		if foreignPoolSubCount > 0 {
			return fmt.Errorf("refusing automatic backfill: channel #%d has ambiguous submission history spanning another pool or slot", channelID)
		}

		var legacyTasks []legacyBackfillTaskRow
		if err := lockForUpdate(tx).
			Model(&Task{}).
			Select("id", "task_id", "channel_id", "credential_version_id", "operation_id", "private_data").
			Where("channel_id = ? AND (credential_version_id IS NULL OR credential_version_id = 0)", channelID).
			Order("id asc").
			Find(&legacyTasks).Error; err != nil {
			return err
		}
		if len(legacyTasks) == 0 {
			return nil
		}

		opIDSet := make(map[string]struct{}, len(legacyTasks))
		opIDs := make([]string, 0, len(legacyTasks))
		taskIDSet := make(map[string]struct{}, len(legacyTasks))
		publicTaskIDs := make([]string, 0, len(legacyTasks))
		for i := range legacyTasks {
			if opID := strings.TrimSpace(legacyTasks[i].OperationID); opID != "" {
				if _, seen := opIDSet[opID]; !seen {
					opIDSet[opID] = struct{}{}
					opIDs = append(opIDs, opID)
				}
			}
			if taskID := strings.TrimSpace(legacyTasks[i].TaskID); taskID != "" {
				if _, seen := taskIDSet[taskID]; !seen {
					taskIDSet[taskID] = struct{}{}
					publicTaskIDs = append(publicTaskIDs, taskID)
				}
			}
		}

		subsByOpID := make(map[string][]TaskSubmission)
		subsByPublicTaskID := make(map[string][]TaskSubmission)
		const queryChunkSize = 500
		for start := 0; start < len(opIDs); start += queryChunkSize {
			end := min(start+queryChunkSize, len(opIDs))
			var subs []TaskSubmission
			if err := tx.Where("operation_id IN ?", opIDs[start:end]).Find(&subs).Error; err != nil {
				return err
			}
			for _, sub := range subs {
				subsByOpID[sub.OperationID] = append(subsByOpID[sub.OperationID], sub)
			}
		}
		for start := 0; start < len(publicTaskIDs); start += queryChunkSize {
			end := min(start+queryChunkSize, len(publicTaskIDs))
			var subs []TaskSubmission
			if err := tx.Where("public_task_id IN ?", publicTaskIDs[start:end]).Find(&subs).Error; err != nil {
				return err
			}
			for _, sub := range subs {
				subsByPublicTaskID[sub.PublicTaskID] = append(subsByPublicTaskID[sub.PublicTaskID], sub)
			}
		}

		poolIDJSON, err := common.Marshal(pool.ID)
		if err != nil {
			return err
		}
		slotIDJSON, err := common.Marshal(slot.ID)
		if err != nil {
			return err
		}
		var acctRefJSON []byte
		if expectedAccountRef != "" {
			acctRefJSON, err = common.Marshal(expectedAccountRef)
			if err != nil {
				return err
			}
		}

		type backfillTaskUpdate struct {
			id          int64
			privateData string
		}
		updates := make([]backfillTaskUpdate, len(legacyTasks))
		for i := range legacyTasks {
			t := &legacyTasks[i]
			if len(t.RawPrivateData) == 0 {
				return fmt.Errorf("refusing automatic backfill: task #%d (%s) has no private_data.key to prove credential ownership", t.ID, t.TaskID)
			}
			var pd TaskPrivateData
			if err := common.Unmarshal(t.RawPrivateData, &pd); err != nil {
				return fmt.Errorf("refusing automatic backfill: task #%d (%s) has invalid private_data: %w", t.ID, t.TaskID, err)
			}
			var rawMap map[string]json.RawMessage
			if err := common.Unmarshal(t.RawPrivateData, &rawMap); err != nil || rawMap == nil {
				return fmt.Errorf("refusing automatic backfill: task #%d (%s) private_data is not a JSON object", t.ID, t.TaskID)
			}
			if strings.ContainsAny(pd.Key, "\r\n\x00") {
				return fmt.Errorf("refusing automatic backfill: task #%d (%s) has multi-line or invalid private_data.key", t.ID, t.TaskID)
			}
			taskSecret := strings.TrimSpace(pd.Key)
			if taskSecret == "" {
				return fmt.Errorf("refusing automatic backfill: task #%d (%s) has no private_data.key to prove credential ownership", t.ID, t.TaskID)
			}
			if subtle.ConstantTimeCompare([]byte(taskSecret), []byte(channelSingleKey)) != 1 {
				return fmt.Errorf("refusing automatic backfill: task #%d (%s) private_data.key does not match channel #%d single key", t.ID, t.TaskID, channelID)
			}
			if pd.CredentialPoolID != 0 && pd.CredentialPoolID != pool.ID {
				return fmt.Errorf("refusing automatic backfill: task #%d (%s) provenance pool %d does not match pool %d", t.ID, t.TaskID, pd.CredentialPoolID, pool.ID)
			}
			if pd.CredentialSlotID != 0 && pd.CredentialSlotID != slot.ID {
				return fmt.Errorf("refusing automatic backfill: task #%d (%s) provenance slot %d does not match slot %d", t.ID, t.TaskID, pd.CredentialSlotID, slot.ID)
			}
			if acctRef := strings.TrimSpace(pd.CredentialAccountRef); acctRef != "" && acctRef != expectedAccountRef {
				return fmt.Errorf("refusing automatic backfill: task #%d (%s) provenance account_ref does not match slot %d", t.ID, t.TaskID, slot.ID)
			}
			if pluginAcct := strings.TrimSpace(pd.CredentialAccount); pluginAcct != "" && pluginAcct != expectedAccountRef {
				return fmt.Errorf("refusing automatic backfill: task #%d (%s) provenance credential_account does not match slot %d", t.ID, t.TaskID, slot.ID)
			}
			for _, subGroup := range [][]TaskSubmission{
				subsByOpID[strings.TrimSpace(t.OperationID)],
				subsByPublicTaskID[strings.TrimSpace(t.TaskID)],
			} {
				for _, sub := range subGroup {
					if sub.ChannelID != 0 && sub.ChannelID != channelID {
						return fmt.Errorf("refusing automatic backfill: task #%d (%s) submission %s belongs to channel #%d, not #%d", t.ID, t.TaskID, sub.OperationID, sub.ChannelID, channelID)
					}
					if sub.CredentialPoolID != 0 && sub.CredentialPoolID != pool.ID {
						return fmt.Errorf("refusing automatic backfill: task #%d (%s) submission %s provenance pool %d does not match pool %d", t.ID, t.TaskID, sub.OperationID, sub.CredentialPoolID, pool.ID)
					}
					if sub.CredentialSlotID != 0 && sub.CredentialSlotID != slot.ID {
						return fmt.Errorf("refusing automatic backfill: task #%d (%s) submission %s provenance slot %d does not match slot %d", t.ID, t.TaskID, sub.OperationID, sub.CredentialSlotID, slot.ID)
					}
					if sub.CredentialVersionID != 0 && sub.CredentialVersionID != version.ID {
						return fmt.Errorf("refusing automatic backfill: task #%d (%s) submission %s provenance version %d does not match version %d", t.ID, t.TaskID, sub.OperationID, sub.CredentialVersionID, version.ID)
					}
					if subAcct := strings.TrimSpace(sub.CredentialAccountRef); subAcct != "" && subAcct != expectedAccountRef {
						return fmt.Errorf("refusing automatic backfill: task #%d (%s) submission %s provenance account_ref does not match slot %d", t.ID, t.TaskID, sub.OperationID, slot.ID)
					}
				}
			}

			// Atomically clear verified plaintext private_data.key and record full
			// pool provenance while preserving every other private_data key verbatim.
			delete(rawMap, "key")
			rawMap["credential_pool_id"] = json.RawMessage(poolIDJSON)
			rawMap["credential_slot_id"] = json.RawMessage(slotIDJSON)
			if len(acctRefJSON) > 0 {
				rawMap["credential_account_ref"] = json.RawMessage(acctRefJSON)
			}
			encodedPrivateData, err := common.Marshal(rawMap)
			if err != nil {
				return err
			}
			updates[i] = backfillTaskUpdate{
				id:          t.ID,
				privateData: string(encodedPrivateData),
			}
		}

		if dryRun {
			affected = int64(len(updates))
			return nil
		}

		var updated int64
		for _, u := range updates {
			res := tx.Model(&Task{}).
				Where("id = ? AND channel_id = ? AND (credential_version_id IS NULL OR credential_version_id = 0)", u.id, channelID).
				Updates(map[string]any{
					"credential_version_id": version.ID,
					"private_data":          u.privateData,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return fmt.Errorf("backfill failed to update locked task #%d on channel #%d", u.id, channelID)
			}
			updated++
		}
		affected = updated
		return nil
	})
	if err != nil {
		return 0, err
	}
	return affected, nil
}

// ScrubPooledChannelPlaintextKey clears legacy channels.key after verifying
// inside a locked transaction that the channel is pooled and has no unresolved
// legacy tasks, retrievable legacy task downloads, or pending submissions.
func ScrubPooledChannelPlaintextKey(channelID int, dryRun bool) (int64, error) {
	if DB == nil {
		return 0, errors.New("database is not initialized")
	}
	if channelID <= 0 {
		return 0, errors.New("channel_id must be positive")
	}

	var blockers int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		var ch Channel
		if err := lockForUpdate(tx).Where("id = ?", channelID).First(&ch).Error; err != nil {
			return err
		}
		if !ch.IsPooled() {
			return errors.New("channel is not bound to a credential pool")
		}
		var pool CredentialPool
		if err := lockForUpdate(tx).Where("id = ?", *ch.CredentialPoolID).First(&pool).Error; err != nil {
			return fmt.Errorf("credential pool %d not found: %w", *ch.CredentialPoolID, err)
		}

		var candidateTasks []Task
		if err := lockForUpdate(tx).
			Select("id", "status", "private_data").
			Where("channel_id = ? AND (credential_version_id IS NULL OR credential_version_id <= 0) AND (status IS NULL OR status != ?)",
				channelID, TaskStatusFailure).
			Order("id asc").
			Find(&candidateTasks).Error; err != nil {
			return err
		}
		var unresolvedActive int64
		var unresolvedDownloads int64
		for i := range candidateTasks {
			t := &candidateTasks[i]
			if t.Status == TaskStatusSuccess {
				if t.ResultRetrievable() {
					unresolvedDownloads++
				}
				continue
			}
			unresolvedActive++
		}

		var pendingSubs []TaskSubmission
		if err := lockForUpdate(tx).
			Select("id").
			Where("channel_id = ? AND (credential_version_id IS NULL OR credential_version_id <= 0) AND state IN ?",
				channelID, []string{
					TaskSubmissionStatePrepared,
					TaskSubmissionStateDispatched,
					TaskSubmissionStateUnknownReconcile,
					TaskSubmissionStateManualReview,
				}).
			Order("id asc").
			Find(&pendingSubs).Error; err != nil {
			return err
		}
		unresolvedSubmissions := int64(len(pendingSubs))

		unresolvedTotal := unresolvedActive + unresolvedDownloads + unresolvedSubmissions
		if unresolvedTotal > 0 {
			blockers = unresolvedTotal
			return fmt.Errorf(
				"channel #%d still has %d unresolved legacy dependencies without credential_version_id (active_tasks=%d, downloadable_tasks=%d, pending_submissions=%d)",
				channelID, unresolvedTotal, unresolvedActive, unresolvedDownloads, unresolvedSubmissions,
			)
		}
		if dryRun {
			return nil
		}
		if err := tx.Model(&Channel{}).Where("id = ?", channelID).Updates(map[string]any{
			"key":          "",
			"channel_info": ChannelInfo{},
		}).Error; err != nil {
			return err
		}
		return BumpSyncTopicTx(tx, SyncTopicChannels)
	})
	if err != nil {
		return blockers, err
	}
	return 0, nil
}
