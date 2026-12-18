package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// CredentialPoolManifest is the declarative operator configuration for pools,
// slots, pinned versioned secret references, and channel bindings.
type CredentialPoolManifest struct {
	Version         int                         `json:"version"`
	Pools           []CredentialPoolSpec        `json:"pools"`
	ChannelBindings []CredentialChannelBindSpec `json:"channel_bindings,omitempty"`
}

type CredentialPoolSpec struct {
	PoolKey             string               `json:"pool_key"`
	Provider            string               `json:"provider"`
	Region              string               `json:"region,omitempty"`
	Scope               string               `json:"scope,omitempty"`
	AuthMode            string               `json:"auth_mode,omitempty"`
	AllowedOrigins      []string             `json:"allowed_origins"`
	AllowedChannelTypes []int                `json:"allowed_channel_types,omitempty"`
	AllowedModels       []string             `json:"allowed_models,omitempty"`
	Status              string               `json:"status,omitempty"`
	ExpectedRevision    *int64               `json:"expected_revision,omitempty"`
	Slots               []CredentialSlotSpec `json:"slots"`
}

type CredentialSlotSpec struct {
	SlotKey       string   `json:"slot_key"`
	AccountRef    string   `json:"account_ref"`
	Label         string   `json:"label,omitempty"`
	Weight        int      `json:"weight,omitempty"`
	State         string   `json:"state,omitempty"`
	AllowedModels []string `json:"allowed_models,omitempty"`
	SecretRef     string   `json:"secret_ref"`
	Activate      bool     `json:"activate,omitempty"`
}

type CredentialChannelBindSpec struct {
	ChannelID    int    `json:"channel_id"`
	PoolKey      string `json:"pool_key"`
	FixedSlotKey string `json:"fixed_slot_key,omitempty"`
	RoutingState string `json:"routing_state,omitempty"`
}

// CredentialPoolPlanResult summarizes dry-run changes, impact preview, and
// controlled fingerprint deduplication without revealing any plaintext secret.
type CredentialPoolPlanResult struct {
	PoolsToCreate         []string                    `json:"pools_to_create"`
	PoolsToUpdate         []string                    `json:"pools_to_update"`
	SlotsToCreate         []string                    `json:"slots_to_create"`
	SlotsToUpdate         []string                    `json:"slots_to_update"`
	VersionsToCreate      []string                    `json:"versions_to_create"`
	ChannelBindings       []CredentialChannelBindPlan `json:"channel_bindings"`
	DuplicateFingerprints map[string][]string         `json:"duplicate_fingerprints,omitempty"`
	Impact                CredentialPoolImpactPreview `json:"impact"`
}

type CredentialChannelBindPlan struct {
	ChannelID    int      `json:"channel_id"`
	PoolKey      string   `json:"pool_key"`
	FixedSlotKey string   `json:"fixed_slot_key,omitempty"`
	RoutingState string   `json:"routing_state"`
	Models       []string `json:"models,omitempty"`
}

type CredentialPoolImpactPreview struct {
	AffectedChannels       int      `json:"affected_channels"`
	AffectedModels         []string `json:"affected_models"`
	ActiveTasks            int64    `json:"active_tasks"`
	PendingReconciliations int64    `json:"pending_reconciliations"`
	PendingBillingEvents   int64    `json:"pending_billing_events"`
}

// CredentialPoolStatusReport is the safe read-only operator status output.
type CredentialPoolStatusReport struct {
	Enabled        bool                       `json:"enabled"`
	HealthEnforce  bool                       `json:"health_enforce"`
	SafeRetry      bool                       `json:"safe_retry"`
	Pools          []CredentialPoolStatusItem `json:"pools"`
	NodeSync       *NodeSyncStatus            `json:"node_sync,omitempty"`
	ReconcileQueue *model.ReconcileQueueStats `json:"reconcile_queue,omitempty"`
}

type CredentialPoolStatusItem struct {
	ID             int64                      `json:"id"`
	PoolKey        string                     `json:"pool_key"`
	Provider       string                     `json:"provider"`
	Region         string                     `json:"region,omitempty"`
	Scope          string                     `json:"scope,omitempty"`
	Status         string                     `json:"status"`
	Revision       int64                      `json:"revision"`
	AllowedOrigins []string                   `json:"allowed_origins"`
	BoundChannels  int64                      `json:"bound_channels"`
	Slots          []CredentialSlotStatusItem `json:"slots"`
}

type CredentialSlotStatusItem struct {
	ID              int64                         `json:"id"`
	SlotKey         string                        `json:"slot_key"`
	AccountRef      string                        `json:"account_ref"`
	Label           string                        `json:"label,omitempty"`
	Weight          int                           `json:"weight"`
	State           string                        `json:"state"`
	ActiveVersionID int64                         `json:"active_version_id"`
	Versions        []CredentialVersionStatusItem `json:"versions"`
}

type CredentialVersionStatusItem struct {
	ID                int64  `json:"id"`
	Version           int    `json:"version"`
	State             string `json:"state"`
	SecretRef         string `json:"secret_ref"`
	FingerprintPrefix string `json:"fingerprint_prefix,omitempty"`
	VerifiedAt        int64  `json:"verified_at,omitempty"`
	CreatedAt         int64  `json:"created_at"`
	RetiredAt         int64  `json:"retired_at,omitempty"`
	RevokedAt         int64  `json:"revoked_at,omitempty"`
}

type validatedSlotSecret struct {
	ref         string
	fingerprint string
}

func validateCredentialPoolManifest(manifest *CredentialPoolManifest, resolver SecretResolver) (map[string]validatedSlotSecret, error) {
	if manifest == nil {
		return nil, errors.New("manifest is nil")
	}
	if manifest.Version != 0 && manifest.Version != 1 {
		return nil, fmt.Errorf("unsupported manifest version %d (expected 1)", manifest.Version)
	}
	if len(manifest.Pools) == 0 && len(manifest.ChannelBindings) == 0 {
		return nil, errors.New("manifest must define at least one pool or channel binding")
	}
	if _, err := secretFingerprintKey(); err != nil {
		return nil, fmt.Errorf("%w: set %s before planning or applying credential pools", err, common.CredentialPoolFingerprintKeyEnv)
	}

	poolKeys := make(map[string]map[string]struct{}, len(manifest.Pools))
	resolvedSecrets := make(map[string]validatedSlotSecret)

	for _, pool := range manifest.Pools {
		poolKey := strings.TrimSpace(pool.PoolKey)
		if poolKey == "" || len(poolKey) > 64 {
			return nil, fmt.Errorf("invalid pool_key %q", pool.PoolKey)
		}
		if _, dup := poolKeys[poolKey]; dup {
			return nil, fmt.Errorf("duplicate pool_key %q", poolKey)
		}
		if strings.TrimSpace(pool.Provider) == "" {
			return nil, fmt.Errorf("pool %q requires provider", poolKey)
		}
		if len(pool.AllowedOrigins) == 0 {
			return nil, fmt.Errorf("pool %q requires at least one allowed_origins entry", poolKey)
		}
		for _, origin := range pool.AllowedOrigins {
			if _, err := CanonicalOrigin(origin); err != nil {
				return nil, fmt.Errorf("pool %q has invalid allowed_origin %q: %w", poolKey, origin, err)
			}
		}
		status := strings.TrimSpace(pool.Status)
		if status != "" && status != model.CredentialPoolStatusActive && status != model.CredentialPoolStatusDraining && status != model.CredentialPoolStatusDisabled {
			return nil, fmt.Errorf("pool %q has invalid status %q", poolKey, status)
		}

		slotSet := make(map[string]struct{}, len(pool.Slots))
		for _, slot := range pool.Slots {
			slotKey := strings.TrimSpace(slot.SlotKey)
			if slotKey == "" || len(slotKey) > 64 {
				return nil, fmt.Errorf("pool %q has invalid slot_key %q", poolKey, slot.SlotKey)
			}
			if _, dup := slotSet[slotKey]; dup {
				return nil, fmt.Errorf("pool %q has duplicate slot_key %q", poolKey, slotKey)
			}
			if strings.TrimSpace(slot.AccountRef) == "" {
				return nil, fmt.Errorf("pool %q slot %q requires account_ref", poolKey, slotKey)
			}
			if slot.Weight < 0 {
				return nil, fmt.Errorf("pool %q slot %q weight must be non-negative", poolKey, slotKey)
			}
			if slot.State != "" &&
				slot.State != model.CredentialSlotStatePendingVerify &&
				slot.State != model.CredentialSlotStateActive &&
				slot.State != model.CredentialSlotStateDraining &&
				slot.State != model.CredentialSlotStateDisabled {
				return nil, fmt.Errorf("pool %q slot %q has invalid state %q", poolKey, slotKey, slot.State)
			}
			secret, err := resolver.Resolve(slot.SecretRef)
			if err != nil {
				return nil, fmt.Errorf("pool %q slot %q secret_ref failed validation: %w", poolKey, slotKey, err)
			}
			fp := ComputeSecretFingerprint(secret)
			if fp == "" {
				return nil, fmt.Errorf("%w: set %s", ErrSecretFingerprintKeyMissing, common.CredentialPoolFingerprintKeyEnv)
			}
			resolvedSecrets[poolKey+"/"+slotKey] = validatedSlotSecret{
				ref:         strings.TrimSpace(slot.SecretRef),
				fingerprint: fp,
			}
			slotSet[slotKey] = struct{}{}
		}
		poolKeys[poolKey] = slotSet
	}

	seenChannels := make(map[int]struct{}, len(manifest.ChannelBindings))
	for _, bind := range manifest.ChannelBindings {
		if bind.ChannelID <= 0 {
			return nil, fmt.Errorf("invalid channel_id %d in channel_bindings", bind.ChannelID)
		}
		if _, dup := seenChannels[bind.ChannelID]; dup {
			return nil, fmt.Errorf("duplicate channel_id %d in channel_bindings", bind.ChannelID)
		}
		seenChannels[bind.ChannelID] = struct{}{}
		switch strings.TrimSpace(bind.RoutingState) {
		case "", model.ChannelRoutingStateActive, model.ChannelRoutingStateLegacyReadOnly, model.ChannelRoutingStateDraining:
		default:
			return nil, fmt.Errorf("channel %d has invalid routing_state %q", bind.ChannelID, bind.RoutingState)
		}
		poolKey := strings.TrimSpace(bind.PoolKey)
		if poolKey == "" {
			if strings.TrimSpace(bind.FixedSlotKey) != "" {
				return nil, fmt.Errorf("channel %d cannot set fixed_slot_key without pool_key", bind.ChannelID)
			}
			continue
		}
		if slotSet, inManifest := poolKeys[poolKey]; inManifest {
			if bind.FixedSlotKey != "" {
				if _, ok := slotSet[strings.TrimSpace(bind.FixedSlotKey)]; !ok {
					return nil, fmt.Errorf("channel %d fixed_slot_key %q does not exist in pool %q", bind.ChannelID, bind.FixedSlotKey, poolKey)
				}
			}
		} else {
			existingPool, err := model.GetCredentialPoolByKey(poolKey)
			if err != nil {
				return nil, err
			}
			if existingPool == nil {
				return nil, fmt.Errorf("channel %d references unknown pool_key %q", bind.ChannelID, poolKey)
			}
			if bind.FixedSlotKey != "" {
				existingSlot, err := model.GetCredentialSlotByKey(existingPool.ID, strings.TrimSpace(bind.FixedSlotKey))
				if err != nil {
					return nil, err
				}
				if existingSlot == nil {
					return nil, fmt.Errorf("channel %d references unknown fixed_slot_key %q in pool %q", bind.ChannelID, bind.FixedSlotKey, poolKey)
				}
			}
		}
	}

	return resolvedSecrets, nil
}

// PlanCredentialPoolManifest computes a dry-run diff, revision check,
// controlled HMAC deduplication report, and live impact preview.
func PlanCredentialPoolManifest(manifest *CredentialPoolManifest, resolver SecretResolver) (*CredentialPoolPlanResult, error) {
	secrets, err := validateCredentialPoolManifest(manifest, resolver)
	if err != nil {
		return nil, err
	}
	state, err := model.LoadCredentialPoolState()
	if err != nil {
		return nil, err
	}
	snap := buildCredentialPoolSnapshot(state, 0, common.GetTimestamp())

	result := &CredentialPoolPlanResult{
		PoolsToCreate:    []string{},
		PoolsToUpdate:    []string{},
		SlotsToCreate:    []string{},
		SlotsToUpdate:    []string{},
		VersionsToCreate: []string{},
		ChannelBindings:  []CredentialChannelBindPlan{},
	}

	// Track keyed fingerprints across slots to flag duplicate upstream keys safely.
	fpOwners := make(map[string][]string)
	for id, sec := range secrets {
		if sec.fingerprint != "" {
			prefix := fingerprintPrefix(sec.fingerprint)
			fpOwners[prefix] = append(fpOwners[prefix], id)
		}
	}
	for fp, owners := range fpOwners {
		if len(owners) > 1 {
			slices.Sort(owners)
			if result.DuplicateFingerprints == nil {
				result.DuplicateFingerprints = make(map[string][]string)
			}
			result.DuplicateFingerprints[fp] = owners
		}
	}

	for _, poolSpec := range manifest.Pools {
		poolKey := strings.TrimSpace(poolSpec.PoolKey)
		existingPool := snap.PoolsByKey[poolKey]
		if existingPool == nil {
			if poolSpec.ExpectedRevision != nil && *poolSpec.ExpectedRevision != 0 {
				return nil, fmt.Errorf("%w: pool %s does not exist (expected revision %d)",
					model.ErrCredentialPoolRevisionConflict, poolKey, *poolSpec.ExpectedRevision)
			}
			result.PoolsToCreate = append(result.PoolsToCreate, poolKey)
		} else {
			if poolSpec.ExpectedRevision != nil && existingPool.Revision != *poolSpec.ExpectedRevision {
				return nil, fmt.Errorf("%w: pool %s has revision %d, expected %d",
					model.ErrCredentialPoolRevisionConflict, poolKey, existingPool.Revision, *poolSpec.ExpectedRevision)
			}
			result.PoolsToUpdate = append(result.PoolsToUpdate, poolKey)
		}

		for _, slotSpec := range poolSpec.Slots {
			slotKey := strings.TrimSpace(slotSpec.SlotKey)
			fullKey := poolKey + "/" + slotKey
			var existingSlot *model.CredentialSlot
			if existingPool != nil {
				for _, s := range snap.SlotsByPoolID[existingPool.ID] {
					if s.SlotKey == slotKey {
						existingSlot = s
						break
					}
				}
			}
			if existingSlot == nil {
				result.SlotsToCreate = append(result.SlotsToCreate, fullKey)
				result.VersionsToCreate = append(result.VersionsToCreate, fullKey+"@v1")
			} else {
				result.SlotsToUpdate = append(result.SlotsToUpdate, fullKey)
				activeVer := snap.VersionsByID[existingSlot.ActiveVersionID]
				if activeVer == nil || activeVer.SecretRef != strings.TrimSpace(slotSpec.SecretRef) {
					result.VersionsToCreate = append(result.VersionsToCreate, fullKey+"@next")
				}
			}
		}
	}

	affectedModelSet := make(map[string]struct{})
	channelIDs := make([]int, 0, len(manifest.ChannelBindings))
	for _, bind := range manifest.ChannelBindings {
		ch, err := model.GetChannelById(bind.ChannelID, false)
		if err != nil {
			return nil, fmt.Errorf("channel #%d not found: %w", bind.ChannelID, err)
		}
		models := ch.GetModels()
		for _, m := range models {
			if m != "" {
				affectedModelSet[m] = struct{}{}
			}
		}
		channelIDs = append(channelIDs, ch.Id)
		routingState := bind.RoutingState
		if routingState == "" {
			routingState = model.ChannelRoutingStateActive
		}
		result.ChannelBindings = append(result.ChannelBindings, CredentialChannelBindPlan{
			ChannelID:    bind.ChannelID,
			PoolKey:      bind.PoolKey,
			FixedSlotKey: bind.FixedSlotKey,
			RoutingState: routingState,
			Models:       models,
		})
	}
	result.Impact.AffectedChannels = len(channelIDs)
	for m := range affectedModelSet {
		result.Impact.AffectedModels = append(result.Impact.AffectedModels, m)
	}
	slices.Sort(result.Impact.AffectedModels)

	if len(channelIDs) > 0 {
		_ = model.DB.Model(&model.Task{}).
			Where("channel_id IN ? AND status NOT IN ?", channelIDs, []model.TaskStatus{model.TaskStatusSuccess, model.TaskStatusFailure}).
			Count(&result.Impact.ActiveTasks).Error
		_ = model.DB.Model(&model.TaskSubmission{}).
			Where("channel_id IN ? AND state IN ?", channelIDs, []string{
				model.TaskSubmissionStatePrepared,
				model.TaskSubmissionStateDispatched,
				model.TaskSubmissionStateUnknownReconcile,
				model.TaskSubmissionStateManualReview,
			}).Count(&result.Impact.PendingReconciliations).Error
		_ = model.DB.Model(&model.TaskBillingEvent{}).
			Where("channel_id IN ? AND state = ?", channelIDs, model.TaskBillingEventStatePending).
			Count(&result.Impact.PendingBillingEvents).Error
	}

	return result, nil
}

// ApplyCredentialPoolManifest atomically applies pools, slots, immutable
// versions, and channel bindings in a single DB transaction, bumps node sync
// topics inside that transaction, and records an audit log entry.
func ApplyCredentialPoolManifest(manifest *CredentialPoolManifest, resolver SecretResolver, operator string) (*CredentialPoolPlanResult, error) {
	secrets, err := validateCredentialPoolManifest(manifest, resolver)
	if err != nil {
		return nil, err
	}
	plan, err := PlanCredentialPoolManifest(manifest, resolver)
	if err != nil {
		return nil, err
	}

	now := common.GetTimestamp()
	channelsTouched := len(manifest.ChannelBindings) > 0

	err = model.DB.Transaction(func(tx *gorm.DB) error {
		poolIDByKey := make(map[string]int64, len(manifest.Pools))
		slotIDByFullKey := make(map[string]int64)

		for _, poolSpec := range manifest.Pools {
			poolKey := strings.TrimSpace(poolSpec.PoolKey)
			originsJSON, err := encodeCanonicalOrigins(poolSpec.AllowedOrigins)
			if err != nil {
				return err
			}
			channelTypesJSON, err := model.EncodeIntListJSON(poolSpec.AllowedChannelTypes)
			if err != nil {
				return err
			}
			modelsJSON, err := model.EncodeStringListJSON(poolSpec.AllowedModels)
			if err != nil {
				return err
			}
			status := strings.TrimSpace(poolSpec.Status)
			if status == "" {
				status = model.CredentialPoolStatusActive
			}
			authMode := strings.TrimSpace(poolSpec.AuthMode)
			if authMode == "" {
				authMode = "channel_default"
			}

			var pool model.CredentialPool
			existingPool, err := model.LockCredentialPoolByKeyTx(tx, poolKey)
			if err != nil {
				return err
			}
			if existingPool == nil {
				if poolSpec.ExpectedRevision != nil && *poolSpec.ExpectedRevision != 0 {
					return fmt.Errorf("%w: pool %s does not exist", model.ErrCredentialPoolRevisionConflict, poolKey)
				}
				pool = model.CredentialPool{
					PoolKey:             poolKey,
					Provider:            strings.TrimSpace(poolSpec.Provider),
					Region:              strings.TrimSpace(poolSpec.Region),
					Scope:               strings.TrimSpace(poolSpec.Scope),
					AuthMode:            authMode,
					AllowedOrigins:      originsJSON,
					AllowedChannelTypes: channelTypesJSON,
					AllowedModels:       modelsJSON,
					Revision:            1,
					Status:              status,
					CreatedAt:           now,
					UpdatedAt:           now,
				}
				if err := tx.Create(&pool).Error; err != nil {
					return err
				}
			} else {
				currentRevision := existingPool.Revision
				if poolSpec.ExpectedRevision != nil && currentRevision != *poolSpec.ExpectedRevision {
					return fmt.Errorf("%w: pool %s revision %d != expected %d",
						model.ErrCredentialPoolRevisionConflict, poolKey, currentRevision, *poolSpec.ExpectedRevision)
				}
				nextRevision := currentRevision + 1
				res := tx.Model(&model.CredentialPool{}).
					Where("id = ? AND revision = ?", existingPool.ID, currentRevision).
					Updates(map[string]any{
						"provider":              strings.TrimSpace(poolSpec.Provider),
						"region":                strings.TrimSpace(poolSpec.Region),
						"scope":                 strings.TrimSpace(poolSpec.Scope),
						"auth_mode":             authMode,
						"allowed_origins":       originsJSON,
						"allowed_channel_types": channelTypesJSON,
						"allowed_models":        modelsJSON,
						"status":                status,
						"revision":              nextRevision,
						"updated_at":            now,
					})
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected != 1 {
					return fmt.Errorf("%w: pool %s revision %d changed concurrently",
						model.ErrCredentialPoolRevisionConflict, poolKey, currentRevision)
				}
				pool = *existingPool
				pool.Provider = strings.TrimSpace(poolSpec.Provider)
				pool.Region = strings.TrimSpace(poolSpec.Region)
				pool.Scope = strings.TrimSpace(poolSpec.Scope)
				pool.AuthMode = authMode
				pool.AllowedOrigins = originsJSON
				pool.AllowedChannelTypes = channelTypesJSON
				pool.AllowedModels = modelsJSON
				pool.Status = status
				pool.Revision = nextRevision
				pool.UpdatedAt = now
			}
			poolIDByKey[poolKey] = pool.ID

			for _, slotSpec := range poolSpec.Slots {
				slotKey := strings.TrimSpace(slotSpec.SlotKey)
				fullKey := poolKey + "/" + slotKey
				sec := secrets[fullKey]
				slotModelsJSON, err := model.EncodeStringListJSON(slotSpec.AllowedModels)
				if err != nil {
					return err
				}
				weight := slotSpec.Weight
				if weight <= 0 {
					weight = 1
				}

				var slot model.CredentialSlot
				err = tx.Where("pool_id = ? AND slot_key = ?", pool.ID, slotKey).First(&slot).Error
				if errors.Is(err, gorm.ErrRecordNotFound) {
					// New slots default to pending_verify until verified/activated.
					slotState := strings.TrimSpace(slotSpec.State)
					if slotState == "" {
						if slotSpec.Activate {
							slotState = model.CredentialSlotStateActive
						} else {
							slotState = model.CredentialSlotStatePendingVerify
						}
					}
					slot = model.CredentialSlot{
						PoolID:        pool.ID,
						SlotKey:       slotKey,
						AccountRef:    strings.TrimSpace(slotSpec.AccountRef),
						Label:         strings.TrimSpace(slotSpec.Label),
						Weight:        weight,
						State:         slotState,
						AllowedModels: slotModelsJSON,
						CreatedAt:     now,
						UpdatedAt:     now,
					}
					if err := tx.Create(&slot).Error; err != nil {
						return err
					}
					verState := model.CredentialVersionStatePendingVerify
					var verifiedAt int64
					if slotSpec.Activate || slotState == model.CredentialSlotStateActive {
						verState = model.CredentialVersionStateActive
						verifiedAt = now
					}
					ver := model.CredentialVersion{
						SlotID:            slot.ID,
						Version:           1,
						SecretRef:         sec.ref,
						SecretFingerprint: sec.fingerprint,
						State:             verState,
						VerifiedAt:        verifiedAt,
						CreatedAt:         now,
					}
					if err := tx.Create(&ver).Error; err != nil {
						return err
					}
					if verState == model.CredentialVersionStateActive {
						slot.ActiveVersionID = ver.ID
						if err := tx.Model(&slot).Update("active_version_id", ver.ID).Error; err != nil {
							return err
						}
					}
				} else if err != nil {
					return err
				} else {
					slot.AccountRef = strings.TrimSpace(slotSpec.AccountRef)
					slot.Label = strings.TrimSpace(slotSpec.Label)
					slot.Weight = weight
					slot.AllowedModels = slotModelsJSON
					if strings.TrimSpace(slotSpec.State) != "" {
						slot.State = strings.TrimSpace(slotSpec.State)
					}
					slot.UpdatedAt = now

					var currentActive model.CredentialVersion
					hasActive := false
					if slot.ActiveVersionID > 0 {
						verErr := tx.Where("id = ?", slot.ActiveVersionID).First(&currentActive).Error
						if verErr != nil && !errors.Is(verErr, gorm.ErrRecordNotFound) {
							return verErr
						}
						if verErr == nil {
							if currentActive.State == model.CredentialVersionStateRevoked || currentActive.State == model.CredentialVersionStateRetired {
								if currentActive.SecretRef == sec.ref {
									return fmt.Errorf("pool %q slot %q cannot resurrect %s version %d", poolKey, slotKey, currentActive.State, currentActive.ID)
								}
							} else {
								hasActive = true
							}
						}
					}
					if !hasActive || currentActive.SecretRef != sec.ref {
						var maxVer int
						if err := tx.Model(&model.CredentialVersion{}).
							Where("slot_id = ?", slot.ID).
							Select("COALESCE(MAX(version), 0)").
							Scan(&maxVer).Error; err != nil {
							return err
						}
						verState := model.CredentialVersionStatePendingVerify
						var verifiedAt int64
						if slotSpec.Activate {
							verState = model.CredentialVersionStateActive
							verifiedAt = now
						}
						newVer := model.CredentialVersion{
							SlotID:            slot.ID,
							Version:           maxVer + 1,
							SecretRef:         sec.ref,
							SecretFingerprint: sec.fingerprint,
							State:             verState,
							VerifiedAt:        verifiedAt,
							CreatedAt:         now,
						}
						if err := tx.Create(&newVer).Error; err != nil {
							return err
						}
						if slotSpec.Activate {
							if hasActive && currentActive.State == model.CredentialVersionStateActive {
								if err := tx.Model(&model.CredentialVersion{}).
									Where("id = ? AND state = ?", currentActive.ID, model.CredentialVersionStateActive).
									Update("state", model.CredentialVersionStateDraining).Error; err != nil {
									return err
								}
							}
							slot.ActiveVersionID = newVer.ID
							if slot.State == model.CredentialSlotStatePendingVerify {
								slot.State = model.CredentialSlotStateActive
							}
						}
					}
					if err := tx.Save(&slot).Error; err != nil {
						return err
					}
				}
				slotIDByFullKey[fullKey] = slot.ID
			}
		}

		for _, bind := range manifest.ChannelBindings {
			poolKey := strings.TrimSpace(bind.PoolKey)
			var poolIDPtr *int64
			var slotIDPtr *int64
			if poolKey != "" {
				poolID, ok := poolIDByKey[poolKey]
				if !ok {
					p, err := model.LockCredentialPoolByKeyTx(tx, poolKey)
					if err != nil {
						return fmt.Errorf("pool %q lookup failed: %w", poolKey, err)
					}
					if p == nil {
						return fmt.Errorf("pool %q not found: %w", poolKey, gorm.ErrRecordNotFound)
					}
					poolID = p.ID
					poolIDByKey[poolKey] = poolID
				}
				poolIDPtr = &poolID
				if slotKey := strings.TrimSpace(bind.FixedSlotKey); slotKey != "" {
					slotID, ok := slotIDByFullKey[poolKey+"/"+slotKey]
					if !ok {
						var s model.CredentialSlot
						if err := tx.Where("pool_id = ? AND slot_key = ?", poolID, slotKey).First(&s).Error; err != nil {
							return fmt.Errorf("slot %q not found in pool %q: %w", slotKey, poolKey, err)
						}
						slotID = s.ID
					}
					slotIDPtr = &slotID
				}
			}
			if err := model.UpdateChannelPoolBindingTx(tx, bind.ChannelID, poolIDPtr, slotIDPtr, strings.TrimSpace(bind.RoutingState)); err != nil {
				return err
			}
		}

		if err := model.BumpSyncTopicTx(tx, model.SyncTopicCredentialPools); err != nil {
			return err
		}
		if channelsTouched {
			if err := model.BumpSyncTopicTx(tx, model.SyncTopicChannels); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	_ = ReloadCredentialPoolSnapshot(context.Background())
	if channelsTouched && common.MemoryCacheEnabled {
		model.InitChannelCache()
	}
	recordCredentialPoolAudit("credential_pool.apply", operator, true, map[string]any{
		"pools_created":    len(plan.PoolsToCreate),
		"pools_updated":    len(plan.PoolsToUpdate),
		"slots_created":    len(plan.SlotsToCreate),
		"versions_created": len(plan.VersionsToCreate),
		"channel_bindings": len(plan.ChannelBindings),
	})
	return plan, nil
}

// VerifyCredentialVersion validates a credential version's pinned secret
// reference, checks fingerprint integrity, marks it verified, and optionally
// activates it on its slot in one transaction.
func VerifyCredentialVersion(versionID int64, activate bool, resolver SecretResolver, operator string) (*model.CredentialVersion, error) {
	saved, _, err := verifyCredentialVersionWithCAS(versionID, resolver, operator, verifyCredentialVersionOptions{
		Activate: activate,
	})
	return saved, err
}

type verifyCredentialVersionOptions struct {
	ExpectedPoolID       int64
	ExpectedSlotID       int64
	ExpectedRevision     *int64
	RequireActiveOrDrain bool
	Activate             bool
	SkipCLIAudit         bool
}

var (
	errCredentialVersionStateInvalid = errors.New("credential version state does not permit this operation")
	errCredentialSlotStateInvalid    = errors.New("credential slot state does not permit this operation")
	errCredentialPoolStateInvalid    = errors.New("credential pool state does not permit this operation")
	errCredentialMembershipMismatch  = errors.New("credential pool/slot/version membership mismatch")
	errCredentialSecretReused        = errors.New("credential secret ref or material is already deployed")
)

func redactCredentialSecretError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrSecretRefInvalid):
		return "secret_ref_invalid"
	case errors.Is(err, ErrSecretRefUnpinned):
		return "secret_ref_unpinned"
	case errors.Is(err, ErrSecretMountDisabled):
		return "secret_mount_disabled"
	case errors.Is(err, ErrSecretEnvRefDisabled):
		return "secret_env_disabled"
	case errors.Is(err, ErrSecretEnvDisallowed):
		return "secret_env_disallowed"
	case errors.Is(err, ErrSecretPathEscapes):
		return "secret_path_invalid"
	case errors.Is(err, ErrSecretFilePermission):
		return "secret_permission_denied"
	case errors.Is(err, ErrSecretEmpty):
		return "secret_empty"
	case errors.Is(err, ErrSecretFingerprintKeyMissing):
		return "fingerprint_key_missing"
	case errors.Is(err, ErrSecretFingerprintMismatch), errors.Is(err, ErrSecretFingerprintMissing):
		return "secret_fingerprint_mismatch"
	default:
		return "secret_unavailable"
	}
}

func verifyCredentialVersionWithCAS(
	versionID int64,
	resolver SecretResolver,
	operator string,
	opts verifyCredentialVersionOptions,
) (*model.CredentialVersion, int64, error) {
	if versionID <= 0 {
		return nil, 0, errors.New("version_id must be positive")
	}
	ver, err := model.GetCredentialVersionByID(versionID)
	if err != nil || ver == nil {
		return nil, 0, fmt.Errorf("credential version %d not found: %w", versionID, gorm.ErrRecordNotFound)
	}
	if opts.ExpectedSlotID > 0 && ver.SlotID != opts.ExpectedSlotID {
		return nil, 0, fmt.Errorf("%w: version %d does not belong to slot %d", errCredentialMembershipMismatch, versionID, opts.ExpectedSlotID)
	}

	var initialSlot model.CredentialSlot
	if err := model.DB.Select("id", "pool_id").Where("id = ?", ver.SlotID).First(&initialSlot).Error; err != nil {
		return nil, 0, fmt.Errorf("credential slot %d not found: %w", ver.SlotID, err)
	}
	if opts.ExpectedPoolID > 0 && initialSlot.PoolID != opts.ExpectedPoolID {
		return nil, 0, fmt.Errorf("%w: slot %d does not belong to pool %d", errCredentialMembershipMismatch, initialSlot.ID, opts.ExpectedPoolID)
	}
	if opts.ExpectedRevision != nil {
		var initialPool model.CredentialPool
		if err := model.DB.Select("id", "pool_key", "revision").Where("id = ?", initialSlot.PoolID).First(&initialPool).Error; err != nil {
			return nil, 0, fmt.Errorf("credential pool %d not found: %w", initialSlot.PoolID, err)
		}
		if initialPool.Revision != *opts.ExpectedRevision {
			return nil, 0, fmt.Errorf("%w: pool %s revision %d != expected %d",
				model.ErrCredentialPoolRevisionConflict, initialPool.PoolKey, initialPool.Revision, *opts.ExpectedRevision)
		}
	}

	if ver.State == model.CredentialVersionStateRevoked || ver.State == model.CredentialVersionStateRetired ||
		ver.RevokedAt > 0 || ver.RetiredAt > 0 {
		return nil, 0, fmt.Errorf("%w: credential version %d cannot be verified in state %s", errCredentialVersionStateInvalid, ver.ID, ver.State)
	}
	if opts.RequireActiveOrDrain && ver.State != model.CredentialVersionStateActive && ver.State != model.CredentialVersionStateDraining {
		return nil, 0, fmt.Errorf("%w: credential version %d cannot be verified in state %s", errCredentialVersionStateInvalid, ver.ID, ver.State)
	}
	if _, err := secretFingerprintKey(); err != nil {
		return nil, 0, fmt.Errorf("%w: set %s", err, common.CredentialPoolFingerprintKeyEnv)
	}
	secret, err := resolver.Resolve(ver.SecretRef)
	if err != nil {
		if !opts.SkipCLIAudit {
			recordCredentialPoolAudit("credential_pool.verify", operator, false, map[string]any{
				"version_id": versionID,
				"reason":     redactCredentialSecretError(err),
			})
		}
		return nil, 0, err
	}
	fp := ComputeSecretFingerprint(secret)
	if fp == "" {
		return nil, 0, fmt.Errorf("%w: set %s", ErrSecretFingerprintKeyMissing, common.CredentialPoolFingerprintKeyEnv)
	}
	if ver.SecretFingerprint != "" {
		if err := verifySecretFingerprint(secret, ver.SecretFingerprint); err != nil {
			return nil, 0, fmt.Errorf("secret fingerprint mismatch for version %d (secret file/env content changed under a pinned ref): %w", ver.ID, err)
		}
	}

	now := common.GetTimestamp()
	var saved model.CredentialVersion
	var newRevision int64
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		// Lock the owning pool first, then re-read slot and version under the
		// lock so a concurrent revoke/retire cannot be resurrected.
		pool, err := model.LockCredentialPoolByIDTx(tx, initialSlot.PoolID)
		if err != nil {
			return err
		}
		if pool == nil {
			return fmt.Errorf("credential pool %d not found: %w", initialSlot.PoolID, gorm.ErrRecordNotFound)
		}
		if opts.ExpectedRevision != nil && pool.Revision != *opts.ExpectedRevision {
			return fmt.Errorf("%w: pool %s revision %d != expected %d",
				model.ErrCredentialPoolRevisionConflict, pool.PoolKey, pool.Revision, *opts.ExpectedRevision)
		}
		var dbVer model.CredentialVersion
		if err := tx.Where("id = ?", versionID).First(&dbVer).Error; err != nil {
			return err
		}
		var slot model.CredentialSlot
		if err := tx.Where("id = ?", dbVer.SlotID).First(&slot).Error; err != nil {
			return err
		}
		if slot.PoolID != pool.ID {
			return fmt.Errorf("%w: slot %d belongs to pool %d, not %d", model.ErrCredentialSlotPoolMismatch, slot.ID, slot.PoolID, pool.ID)
		}
		if opts.ExpectedSlotID > 0 && (slot.ID != opts.ExpectedSlotID || dbVer.SlotID != opts.ExpectedSlotID) {
			return fmt.Errorf("%w: version %d does not belong to slot %d", errCredentialMembershipMismatch, dbVer.ID, opts.ExpectedSlotID)
		}
		if dbVer.State == model.CredentialVersionStateRevoked || dbVer.State == model.CredentialVersionStateRetired ||
			dbVer.RevokedAt > 0 || dbVer.RetiredAt > 0 {
			return fmt.Errorf("%w: credential version %d cannot be verified in state %s", errCredentialVersionStateInvalid, dbVer.ID, dbVer.State)
		}
		if opts.RequireActiveOrDrain && dbVer.State != model.CredentialVersionStateActive && dbVer.State != model.CredentialVersionStateDraining {
			return fmt.Errorf("%w: credential version %d cannot be verified in state %s", errCredentialVersionStateInvalid, dbVer.ID, dbVer.State)
		}
		if dbVer.SecretRef != ver.SecretRef {
			return fmt.Errorf("%w: credential version %d secret_ref changed concurrently", model.ErrCredentialPoolRevisionConflict, dbVer.ID)
		}
		if dbVer.SecretFingerprint != "" {
			if err := verifySecretFingerprint(secret, dbVer.SecretFingerprint); err != nil {
				return fmt.Errorf("secret fingerprint mismatch for version %d (secret file/env content changed under a pinned ref): %w", dbVer.ID, err)
			}
		}
		if len(pool.AllowedOriginList()) == 0 {
			return fmt.Errorf("%w: pool %s has no allowed_origins configured", errCredentialPoolStateInvalid, pool.PoolKey)
		}

		dbVer.SecretFingerprint = fp
		dbVer.VerifiedAt = now
		if opts.Activate {
			if slot.ActiveVersionID > 0 && slot.ActiveVersionID != dbVer.ID {
				if err := tx.Model(&model.CredentialVersion{}).
					Where("id = ? AND state = ?", slot.ActiveVersionID, model.CredentialVersionStateActive).
					Update("state", model.CredentialVersionStateDraining).Error; err != nil {
					return err
				}
			}
			dbVer.State = model.CredentialVersionStateActive
			slot.ActiveVersionID = dbVer.ID
			slot.State = model.CredentialSlotStateActive
			slot.UpdatedAt = now
			if err := tx.Save(&slot).Error; err != nil {
				return err
			}
		} else if !opts.RequireActiveOrDrain && dbVer.State == model.CredentialVersionStatePendingVerify {
			dbVer.State = model.CredentialVersionStateVerified
		}
		if err := tx.Save(&dbVer).Error; err != nil {
			return err
		}
		expectedRev := pool.Revision
		if opts.ExpectedRevision != nil {
			expectedRev = *opts.ExpectedRevision
		}
		newRevision, err = model.BumpCredentialPoolRevisionTx(tx, pool.ID, expectedRev, now)
		if err != nil {
			return err
		}
		saved = dbVer
		return model.BumpSyncTopicTx(tx, model.SyncTopicCredentialPools)
	})
	if err != nil {
		return nil, 0, err
	}
	_ = ReloadCredentialPoolSnapshot(context.Background())
	if !opts.SkipCLIAudit {
		recordCredentialPoolAudit("credential_pool.verify", operator, true, map[string]any{
			"version_id": saved.ID,
			"slot_id":    saved.SlotID,
			"state":      saved.State,
			"activated":  opts.Activate,
		})
	}
	return &saved, newRevision, nil
}

// RotateCredentialSlotResult describes the atomic rotation outcome.
type RotateCredentialSlotResult struct {
	PoolKey          string `json:"pool_key"`
	SlotKey          string `json:"slot_key"`
	NewRevision      int64  `json:"new_revision"`
	PreviousVersion  int64  `json:"previous_version_id"`
	PreviousState    string `json:"previous_state"`
	NewVersionID     int64  `json:"new_version_id"`
	NewVersionNumber int    `json:"new_version_number"`
}

type rotateCredentialSlotOptions struct {
	PoolID                   int64
	SlotID                   int64
	ExpectedActiveVersionID  int64
	PoolKey                  string
	SlotKey                  string
	ExpectedRevision         *int64
	EmergencyRevokeOld       bool
	RequireActivePoolAndSlot bool
	StagedFingerprint        string
	SkipCLIAudit             bool
}

// RotateCredentialSlot verifies a new pinned secret reference, creates an
// immutable version, atomically switches slot.ActiveVersionID, moves the prior
// version to draining (or revoked on emergency), bumps revision & sync topic.
func RotateCredentialSlot(
	poolKey string,
	slotKey string,
	newSecretRef string,
	expectedRevision *int64,
	emergencyRevokeOld bool,
	resolver SecretResolver,
	operator string,
) (*RotateCredentialSlotResult, error) {
	return rotateCredentialSlotWithCAS(newSecretRef, resolver, operator, rotateCredentialSlotOptions{
		PoolKey:            poolKey,
		SlotKey:            slotKey,
		ExpectedRevision:   expectedRevision,
		EmergencyRevokeOld: emergencyRevokeOld,
	})
}

func rotateCredentialSlotWithCAS(
	newSecretRef string,
	resolver SecretResolver,
	operator string,
	opts rotateCredentialSlotOptions,
) (*RotateCredentialSlotResult, error) {
	trimmedRef := strings.TrimSpace(newSecretRef)
	if _, err := secretFingerprintKey(); err != nil {
		return nil, fmt.Errorf("%w: set %s", err, common.CredentialPoolFingerprintKeyEnv)
	}
	secret, err := resolver.Resolve(trimmedRef)
	if err != nil {
		return nil, fmt.Errorf("new secret_ref failed pre-rotation verification: %w", err)
	}
	fp := ComputeSecretFingerprint(secret)
	if fp == "" {
		return nil, fmt.Errorf("%w: set %s", ErrSecretFingerprintKeyMissing, common.CredentialPoolFingerprintKeyEnv)
	}
	now := common.GetTimestamp()
	var out *RotateCredentialSlotResult

	err = model.DB.Transaction(func(tx *gorm.DB) error {
		// Lock the pool first so concurrent rotations on different slots cannot
		// read the same revision and lose updates.
		var pool *model.CredentialPool
		if opts.PoolID > 0 {
			pool, err = model.LockCredentialPoolByIDTx(tx, opts.PoolID)
			if err != nil {
				return err
			}
			if pool == nil {
				return fmt.Errorf("pool %d not found: %w", opts.PoolID, gorm.ErrRecordNotFound)
			}
		} else {
			pool, err = model.LockCredentialPoolByKeyTx(tx, opts.PoolKey)
			if err != nil {
				return fmt.Errorf("pool %q lookup failed: %w", opts.PoolKey, err)
			}
			if pool == nil {
				return fmt.Errorf("pool %q not found: %w", opts.PoolKey, gorm.ErrRecordNotFound)
			}
		}
		if opts.ExpectedRevision != nil && pool.Revision != *opts.ExpectedRevision {
			return fmt.Errorf("%w: pool %s revision %d != expected %d",
				model.ErrCredentialPoolRevisionConflict, pool.PoolKey, pool.Revision, *opts.ExpectedRevision)
		}
		if opts.RequireActivePoolAndSlot && pool.Status != model.CredentialPoolStatusActive {
			return fmt.Errorf("%w: pool %s is %s", errCredentialPoolStateInvalid, pool.PoolKey, pool.Status)
		}

		var slot model.CredentialSlot
		if opts.SlotID > 0 {
			if err := tx.Where("id = ?", opts.SlotID).First(&slot).Error; err != nil {
				return err
			}
			if slot.PoolID != pool.ID {
				return fmt.Errorf("%w: slot %d does not belong to pool %d", errCredentialMembershipMismatch, slot.ID, pool.ID)
			}
		} else {
			if err := tx.Where("pool_id = ? AND slot_key = ?", pool.ID, strings.TrimSpace(opts.SlotKey)).First(&slot).Error; err != nil {
				return fmt.Errorf("slot %q not found in pool %q: %w", opts.SlotKey, opts.PoolKey, err)
			}
		}

		if opts.RequireActivePoolAndSlot {
			if slot.State != model.CredentialSlotStateActive {
				return fmt.Errorf("%w: slot %s is %s", errCredentialSlotStateInvalid, slot.SlotKey, slot.State)
			}
			if slot.ActiveVersionID <= 0 {
				return fmt.Errorf("%w: slot %s has no active version", errCredentialSlotStateInvalid, slot.SlotKey)
			}
		}
		if opts.ExpectedActiveVersionID > 0 {
			var targeted model.CredentialVersion
			if err := tx.Where("id = ?", opts.ExpectedActiveVersionID).First(&targeted).Error; err != nil {
				return err
			}
			if targeted.SlotID != slot.ID || slot.ActiveVersionID != targeted.ID {
				return fmt.Errorf("%w: version %d is not the active version of slot %d", errCredentialMembershipMismatch, opts.ExpectedActiveVersionID, slot.ID)
			}
			if opts.RequireActivePoolAndSlot && (targeted.State != model.CredentialVersionStateActive || targeted.RevokedAt > 0 || targeted.RetiredAt > 0) {
				return fmt.Errorf("%w: active version %d is %s", errCredentialVersionStateInvalid, targeted.ID, targeted.State)
			}
		}

		if opts.StagedFingerprint != "" {
			// Do not promote material replaced between staging and rotation.
			if opts.StagedFingerprint != fp {
				return ErrSecretFingerprintMismatch
			}
			var reusedCount int64
			if err := tx.Model(&model.CredentialVersion{}).
				Where("secret_ref = ? OR secret_fingerprint = ?", trimmedRef, fp).
				Count(&reusedCount).Error; err != nil {
				return err
			}
			if reusedCount > 0 {
				return fmt.Errorf("%w: staged secret ref or material is already deployed", errCredentialSecretReused)
			}
		}

		var maxVer int
		if err := tx.Model(&model.CredentialVersion{}).
			Where("slot_id = ?", slot.ID).
			Select("COALESCE(MAX(version), 0)").
			Scan(&maxVer).Error; err != nil {
			return err
		}

		newVer := model.CredentialVersion{
			SlotID:            slot.ID,
			Version:           maxVer + 1,
			SecretRef:         trimmedRef,
			SecretFingerprint: fp,
			State:             model.CredentialVersionStateActive,
			VerifiedAt:        now,
			CreatedAt:         now,
		}
		if err := tx.Create(&newVer).Error; err != nil {
			return err
		}

		prevVersionID := slot.ActiveVersionID
		prevNewState := model.CredentialVersionStateDraining
		if opts.EmergencyRevokeOld {
			prevNewState = model.CredentialVersionStateRevoked
		}
		if prevVersionID > 0 {
			updates := map[string]any{"state": prevNewState}
			if opts.EmergencyRevokeOld {
				updates["revoked_at"] = now
			}
			prevQuery := tx.Model(&model.CredentialVersion{}).Where("id = ?", prevVersionID)
			if !opts.EmergencyRevokeOld {
				prevQuery = prevQuery.Where("state NOT IN ?", []string{
					model.CredentialVersionStateRevoked,
					model.CredentialVersionStateRetired,
				})
			}
			if err := prevQuery.Updates(updates).Error; err != nil {
				return err
			}
		}

		slot.ActiveVersionID = newVer.ID
		slot.State = model.CredentialSlotStateActive
		slot.UpdatedAt = now
		if err := tx.Save(&slot).Error; err != nil {
			return err
		}

		expectedRev := pool.Revision
		if opts.ExpectedRevision != nil {
			expectedRev = *opts.ExpectedRevision
		}
		newRevision, err := model.BumpCredentialPoolRevisionTx(tx, pool.ID, expectedRev, now)
		if err != nil {
			return err
		}

		if err := model.BumpSyncTopicTx(tx, model.SyncTopicCredentialPools); err != nil {
			return err
		}
		out = &RotateCredentialSlotResult{
			PoolKey:          pool.PoolKey,
			SlotKey:          slot.SlotKey,
			NewRevision:      newRevision,
			PreviousVersion:  prevVersionID,
			PreviousState:    prevNewState,
			NewVersionID:     newVer.ID,
			NewVersionNumber: newVer.Version,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if opts.EmergencyRevokeOld && out.PreviousVersion > 0 {
		_, _ = model.UpsertCredentialHealth(out.PreviousVersion, model.CredentialHealthScopeVersion, "", model.CredentialHealthStateRevoked, model.CredentialHealthReasonEmergencyRevoke, 0, true)
	}
	_ = ReloadCredentialPoolSnapshot(context.Background())
	if !opts.SkipCLIAudit {
		recordCredentialPoolAudit("credential_pool.rotate", operator, true, map[string]any{
			"pool_key":             out.PoolKey,
			"slot_key":             out.SlotKey,
			"previous_version_id":  out.PreviousVersion,
			"previous_state":       out.PreviousState,
			"new_version_id":       out.NewVersionID,
			"new_revision":         out.NewRevision,
			"emergency_revoke_old": opts.EmergencyRevokeOld,
		})
	}
	return out, nil
}

// RetireOrRevokeCredentialVersion retires a draining version once blockers are
// clear, or immediately revokes a leaked version in emergency mode while
// returning the full blocker impact report.
func RetireOrRevokeCredentialVersion(
	versionID int64,
	emergency bool,
	force bool,
	retentionWindowSeconds int64,
	operator string,
) (*model.CredentialVersionBlockers, error) {
	blockers, _, err := retireOrRevokeCredentialVersionWithCAS(versionID, operator, retireOrRevokeCredentialVersionOptions{
		Emergency:              emergency,
		Force:                  force,
		RetentionWindowSeconds: retentionWindowSeconds,
	})
	return blockers, err
}

type retireOrRevokeCredentialVersionOptions struct {
	ExpectedPoolID         int64
	ExpectedSlotID         int64
	ExpectedRevision       *int64
	RequireDrainingState   bool
	Emergency              bool
	Force                  bool
	RetentionWindowSeconds int64
	SkipCLIAudit           bool
}

func retireOrRevokeCredentialVersionWithCAS(
	versionID int64,
	operator string,
	opts retireOrRevokeCredentialVersionOptions,
) (*model.CredentialVersionBlockers, int64, error) {
	if versionID <= 0 {
		return nil, 0, errors.New("version_id must be positive")
	}
	targetPoolID := opts.ExpectedPoolID
	if targetPoolID <= 0 {
		var initialVer model.CredentialVersion
		if err := model.DB.Select("id", "slot_id").Where("id = ?", versionID).First(&initialVer).Error; err != nil {
			return nil, 0, err
		}
		var initialSlot model.CredentialSlot
		if err := model.DB.Select("id", "pool_id").Where("id = ?", initialVer.SlotID).First(&initialSlot).Error; err != nil {
			return nil, 0, err
		}
		targetPoolID = initialSlot.PoolID
	}

	now := common.GetTimestamp()
	var blockers *model.CredentialVersionBlockers
	var newRevision int64
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// Lock the owning pool first, then re-read version, slot, and blockers
		// under the lock so concurrent rotations/verifies stay serialized.
		pool, err := model.LockCredentialPoolByIDTx(tx, targetPoolID)
		if err != nil {
			return err
		}
		if pool == nil {
			return fmt.Errorf("credential pool %d not found: %w", targetPoolID, gorm.ErrRecordNotFound)
		}
		if opts.ExpectedRevision != nil && pool.Revision != *opts.ExpectedRevision {
			return fmt.Errorf("%w: pool %s revision %d != expected %d",
				model.ErrCredentialPoolRevisionConflict, pool.PoolKey, pool.Revision, *opts.ExpectedRevision)
		}
		var ver model.CredentialVersion
		if err := tx.Where("id = ?", versionID).First(&ver).Error; err != nil {
			return err
		}
		var slot model.CredentialSlot
		if err := tx.Where("id = ?", ver.SlotID).First(&slot).Error; err != nil {
			return err
		}
		if slot.PoolID != pool.ID {
			return fmt.Errorf("%w: slot %d belongs to pool %d, not %d", model.ErrCredentialSlotPoolMismatch, slot.ID, slot.PoolID, pool.ID)
		}
		if opts.ExpectedSlotID > 0 && (slot.ID != opts.ExpectedSlotID || ver.SlotID != opts.ExpectedSlotID) {
			return fmt.Errorf("%w: version %d does not belong to slot %d", errCredentialMembershipMismatch, ver.ID, opts.ExpectedSlotID)
		}

		blockers, err = model.ListCredentialVersionBlockersTx(tx, versionID, opts.RetentionWindowSeconds)
		if err != nil {
			return err
		}

		if !opts.Emergency {
			if ver.State == model.CredentialVersionStateRevoked || ver.RevokedAt > 0 {
				return fmt.Errorf("%w: credential version %d is already revoked and cannot be retired", errCredentialVersionStateInvalid, ver.ID)
			}
			if slot.ActiveVersionID == ver.ID || ver.State == model.CredentialVersionStateActive {
				return fmt.Errorf("%w: credential version %d is still the active version on slot %s (rotate before retiring or use emergency revoke)",
					model.ErrCredentialVersionHasBlockers, ver.ID, slot.SlotKey)
			}
			if opts.RequireDrainingState && (ver.State != model.CredentialVersionStateDraining || ver.RetiredAt > 0) {
				return fmt.Errorf("%w: credential version %d must be draining to retire (state=%s)", errCredentialVersionStateInvalid, ver.ID, ver.State)
			}
			if !opts.Force && (blockers.HasHardBlockers() || blockers.RecentSuccessTasks > 0 || blockers.BoundActiveChannels > 0) {
				return fmt.Errorf("%w: active_tasks=%d pending_reconciliations=%d pending_billing=%d recent_success_tasks=%d bound_active_channels=%d",
					model.ErrCredentialVersionHasBlockers,
					blockers.ActiveTasks, blockers.PendingReconciliations, blockers.PendingBillingEvents, blockers.RecentSuccessTasks, blockers.BoundActiveChannels)
			}
		}

		if opts.Emergency {
			ver.State = model.CredentialVersionStateRevoked
			ver.RevokedAt = now
		} else {
			ver.State = model.CredentialVersionStateRetired
			ver.RetiredAt = now
		}
		if err := tx.Save(&ver).Error; err != nil {
			return err
		}
		if opts.Emergency && slot.ActiveVersionID == ver.ID {
			slot.ActiveVersionID = 0
			slot.State = model.CredentialSlotStateDisabled
			slot.UpdatedAt = now
			if err := tx.Save(&slot).Error; err != nil {
				return err
			}
		}
		expectedRev := pool.Revision
		if opts.ExpectedRevision != nil {
			expectedRev = *opts.ExpectedRevision
		}
		newRevision, err = model.BumpCredentialPoolRevisionTx(tx, pool.ID, expectedRev, now)
		if err != nil {
			return err
		}
		return model.BumpSyncTopicTx(tx, model.SyncTopicCredentialPools)
	})
	if err != nil {
		return blockers, 0, err
	}
	if opts.Emergency {
		_, _ = model.UpsertCredentialHealth(versionID, model.CredentialHealthScopeVersion, "", model.CredentialHealthStateRevoked, model.CredentialHealthReasonEmergencyRevoke, 0, true)
	}
	_ = ReloadCredentialPoolSnapshot(context.Background())
	if !opts.SkipCLIAudit {
		action := "credential_pool.retire"
		if opts.Emergency {
			action = "credential_pool.emergency_revoke"
		}
		recordCredentialPoolAudit(action, operator, true, map[string]any{
			"version_id":              versionID,
			"emergency":               opts.Emergency,
			"force":                   opts.Force,
			"active_tasks":            blockers.ActiveTasks,
			"pending_reconciliations": blockers.PendingReconciliations,
			"pending_billing_events":  blockers.PendingBillingEvents,
			"recent_success_tasks":    blockers.RecentSuccessTasks,
		})
	}
	return blockers, newRevision, nil
}

// GetCredentialPoolStatusReport builds a safe operator status snapshot with
// pool revisions, slot/version states, node sync convergence, and queue stats.
func GetCredentialPoolStatusReport(filterPoolKey string) (*CredentialPoolStatusReport, error) {
	state, err := model.LoadCredentialPoolState()
	if err != nil {
		return nil, err
	}
	slotsByPool := make(map[int64][]model.CredentialSlot)
	for _, s := range state.Slots {
		slotsByPool[s.PoolID] = append(slotsByPool[s.PoolID], s)
	}
	versionsBySlot := make(map[int64][]model.CredentialVersion)
	for _, v := range state.Versions {
		versionsBySlot[v.SlotID] = append(versionsBySlot[v.SlotID], v)
	}

	report := &CredentialPoolStatusReport{
		Enabled:       common.CredentialPoolEnabled,
		HealthEnforce: common.CredentialPoolHealthEnforce,
		SafeRetry:     common.CredentialPoolSafeRetryEnabled,
		Pools:         make([]CredentialPoolStatusItem, 0, len(state.Pools)),
	}
	for _, p := range state.Pools {
		if filterPoolKey != "" && p.PoolKey != filterPoolKey {
			continue
		}
		var boundChannels int64
		_ = model.DB.Model(&model.Channel{}).Where("pool_id = ?", p.ID).Count(&boundChannels).Error
		item := CredentialPoolStatusItem{
			ID:             p.ID,
			PoolKey:        p.PoolKey,
			Provider:       p.Provider,
			Region:         p.Region,
			Scope:          p.Scope,
			Status:         p.Status,
			Revision:       p.Revision,
			AllowedOrigins: p.AllowedOriginList(),
			BoundChannels:  boundChannels,
			Slots:          make([]CredentialSlotStatusItem, 0, len(slotsByPool[p.ID])),
		}
		for _, s := range slotsByPool[p.ID] {
			slotItem := CredentialSlotStatusItem{
				ID:              s.ID,
				SlotKey:         s.SlotKey,
				AccountRef:      s.AccountRef,
				Label:           s.Label,
				Weight:          s.Weight,
				State:           s.State,
				ActiveVersionID: s.ActiveVersionID,
				Versions:        make([]CredentialVersionStatusItem, 0, len(versionsBySlot[s.ID])),
			}
			for _, v := range versionsBySlot[s.ID] {
				slotItem.Versions = append(slotItem.Versions, CredentialVersionStatusItem{
					ID:                v.ID,
					Version:           v.Version,
					State:             v.State,
					SecretRef:         v.SecretRef,
					FingerprintPrefix: fingerprintPrefix(v.SecretFingerprint),
					VerifiedAt:        v.VerifiedAt,
					CreatedAt:         v.CreatedAt,
					RetiredAt:         v.RetiredAt,
					RevokedAt:         v.RevokedAt,
				})
			}
			item.Slots = append(item.Slots, slotItem)
		}
		report.Pools = append(report.Pools, item)
	}

	if syncStatus, syncErr := GetNodeSyncStatus(); syncErr == nil {
		report.NodeSync = &syncStatus
	}
	if queueStats, qErr := model.GetReconcileQueueStats(); qErr == nil {
		report.ReconcileQueue = queueStats
	}
	return report, nil
}

func encodeCanonicalOrigins(origins []string) (string, error) {
	canonical := make([]string, 0, len(origins))
	for _, raw := range origins {
		c, err := CanonicalOrigin(raw)
		if err != nil {
			return "", err
		}
		if !slices.Contains(canonical, c) {
			canonical = append(canonical, c)
		}
	}
	return model.EncodeStringListJSON(canonical)
}

func fingerprintPrefix(fp string) string {
	if len(fp) <= 12 {
		return fp
	}
	return fp[:12]
}

func recordCredentialPoolAudit(action, operator string, success bool, meta map[string]any) {
	if model.LOG_DB == nil {
		return
	}
	if operator == "" {
		operator = "cli"
	}
	params := make(model.AuditFields, len(meta)+1)
	params["operator"] = operator
	for k, v := range meta {
		params[k] = v
	}
	model.RecordAuditLog(nil, model.AuditLog{
		Username:   operator,
		ActorRole:  common.RoleRootUser,
		Category:   model.AuditCategorySecurity,
		Action:     action,
		AuthMethod: "local_cli",
		Success:    success,
		Content:    action,
		Other: model.AuditOther{
			Op: &model.AuditOperation{
				Action: action,
				Params: params,
			},
			AdminInfo: &model.AuditAdminInfo{
				AdminUsername: operator,
				AdminRole:     common.RoleRootUser,
				AuthMethod:    "local_cli",
			},
		},
	})
}
