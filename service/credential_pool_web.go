package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const (
	CredentialPoolWebActionRotate = "rotate"
	CredentialPoolWebActionDrain  = "drain"
	CredentialPoolWebActionResume = "resume"
	CredentialPoolWebActionWeight = "weight"
	CredentialPoolWebActionVerify = "verify"
	CredentialPoolWebActionRetire = "retire"

	credentialPoolWebRetireRetentionSeconds int64 = 24 * 3600
)

var credentialPoolWebActions = []string{
	CredentialPoolWebActionRotate,
	CredentialPoolWebActionDrain,
	CredentialPoolWebActionResume,
	CredentialPoolWebActionWeight,
	CredentialPoolWebActionVerify,
	CredentialPoolWebActionRetire,
}

var (
	ErrCredentialPoolWebConflict    = errors.New("credential pool revision conflict")
	ErrCredentialPoolWebBlocked     = errors.New("credential pool operation blocked")
	ErrCredentialPoolWebUnavailable = errors.New("credential pool material unavailable")
	ErrCredentialPoolWebInvalid     = errors.New("credential pool operation invalid")
)

// CredentialPoolActionContext is the exact 6-field payload accepted by
// POST /api/credential-pools/action and bound into X-Security-Proof under
// scope "credential_pool.manage".
type CredentialPoolActionContext struct {
	Action           string `json:"action"`
	PoolID           int64  `json:"pool_id"`
	SlotID           int64  `json:"slot_id"`
	VersionID        int64  `json:"version_id"`
	ExpectedRevision int64  `json:"expected_revision"`
	Weight           int    `json:"weight"`
}

// ParseCredentialPoolActionPayload strictly validates the exact 6-field action
// object with no missing keys, no extra keys, and no null/type coercions.
func ParseCredentialPoolActionPayload(raw []byte) (CredentialPoolActionContext, error) {
	if len(raw) == 0 || common.GetJsonType(raw) != "object" {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}
	var fields map[string]json.RawMessage
	if err := common.Unmarshal(raw, &fields); err != nil {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}
	if len(fields) != 6 {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}
	actionRaw, okAction := fields["action"]
	poolRaw, okPool := fields["pool_id"]
	slotRaw, okSlot := fields["slot_id"]
	versionRaw, okVersion := fields["version_id"]
	revRaw, okRev := fields["expected_revision"]
	weightRaw, okWeight := fields["weight"]
	if !okAction || !okPool || !okSlot || !okVersion || !okRev || !okWeight {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}
	if common.GetJsonType(actionRaw) != "string" ||
		common.GetJsonType(poolRaw) != "number" ||
		common.GetJsonType(slotRaw) != "number" ||
		common.GetJsonType(versionRaw) != "number" ||
		common.GetJsonType(revRaw) != "number" ||
		common.GetJsonType(weightRaw) != "number" {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}

	var ctx CredentialPoolActionContext
	if err := common.Unmarshal(actionRaw, &ctx.Action); err != nil {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}
	if err := common.Unmarshal(poolRaw, &ctx.PoolID); err != nil {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}
	if err := common.Unmarshal(slotRaw, &ctx.SlotID); err != nil {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}
	if err := common.Unmarshal(versionRaw, &ctx.VersionID); err != nil {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}
	if err := common.Unmarshal(revRaw, &ctx.ExpectedRevision); err != nil {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}
	if err := common.Unmarshal(weightRaw, &ctx.Weight); err != nil {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}
	if !slices.Contains(credentialPoolWebActions, ctx.Action) {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}
	if ctx.PoolID <= 0 || ctx.SlotID <= 0 || ctx.VersionID <= 0 || ctx.ExpectedRevision <= 0 {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}
	if ctx.Action == CredentialPoolWebActionWeight {
		if ctx.Weight < 1 || ctx.Weight > 100 {
			return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
		}
	} else if ctx.Weight != 0 {
		return CredentialPoolActionContext{}, ErrCredentialPoolWebInvalid
	}
	return ctx, nil
}

// CredentialPoolWebStatus is the narrow, secret-free response payload for
// GET /api/credential-pools.
type CredentialPoolWebStatus struct {
	Enabled       bool                    `json:"enabled"`
	HealthEnforce bool                    `json:"health_enforce"`
	SafeRetry     bool                    `json:"safe_retry"`
	Pools         []CredentialPoolWebPool `json:"pools"`
}

type CredentialPoolWebPool struct {
	ID             int64                      `json:"id"`
	PoolKey        string                     `json:"pool_key"`
	Provider       string                     `json:"provider"`
	Region         string                     `json:"region"`
	Scope          string                     `json:"scope"`
	Status         string                     `json:"status"`
	Revision       int64                      `json:"revision"`
	AllowedOrigins []string                   `json:"allowed_origins"`
	AllowedModels  []string                   `json:"allowed_models"`
	Channels       []CredentialPoolWebChannel `json:"channels"`
	Slots          []CredentialPoolWebSlot    `json:"slots"`
}

type CredentialPoolWebChannel struct {
	ID           int      `json:"id"`
	Name         string   `json:"name"`
	Models       []string `json:"models"`
	RoutingState string   `json:"routing_state"`
	FixedSlotID  int64    `json:"fixed_slot_id"`
}

type CredentialPoolWebSlot struct {
	ID              int64                      `json:"id"`
	SlotKey         string                     `json:"slot_key"`
	AccountRef      string                     `json:"account_ref"`
	Label           string                     `json:"label"`
	Weight          int                        `json:"weight"`
	State           string                     `json:"state"`
	ActiveVersionID int64                      `json:"active_version_id"`
	RotationReady   bool                       `json:"rotation_ready"`
	Versions        []CredentialPoolWebVersion `json:"versions"`
}

type CredentialPoolWebVersion struct {
	ID         int64                     `json:"id"`
	Version    int                       `json:"version"`
	State      string                    `json:"state"`
	VerifiedAt int64                     `json:"verified_at"`
	CreatedAt  int64                     `json:"created_at"`
	Health     []CredentialPoolWebHealth `json:"health"`
}

type CredentialPoolWebHealth struct {
	ScopeType string `json:"scope_type"`
	State     string `json:"state"`
	Reason    string `json:"reason"`
	UntilAt   int64  `json:"until_at"`
}

// CredentialPoolWebActionResult holds safe, non-secret audit metadata returned
// after a web management action completes.
type CredentialPoolWebActionResult struct {
	NewRevision  int64
	NewVersionID int64
}

type stagedRotationTarget struct {
	poolKey string
	slotKey string
}

type stagedRotationEntry struct {
	ref         string
	fingerprint string
	err         error
}

type webRotationStaging struct {
	parseErr  error
	entries   map[stagedRotationTarget]*stagedRotationEntry
	refCounts map[string]int
	fpCounts  map[string]int
}

func loadWebRotationStaging(resolver SecretResolver) *webRotationStaging {
	staging := &webRotationStaging{
		entries:   make(map[stagedRotationTarget]*stagedRotationEntry),
		refCounts: make(map[string]int),
		fpCounts:  make(map[string]int),
	}
	raw := strings.TrimSpace(os.Getenv(common.CredentialPoolWebRotationsJSONEnv))
	if raw == "" {
		return staging
	}
	if common.GetJsonType([]byte(raw)) != "object" {
		staging.parseErr = ErrCredentialPoolWebInvalid
		return staging
	}
	var top map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(raw, &top); err != nil {
		staging.parseErr = ErrCredentialPoolWebInvalid
		return staging
	}
	for rawPoolKey, poolVal := range top {
		poolKey := strings.TrimSpace(rawPoolKey)
		if poolKey == "" || common.GetJsonType(poolVal) != "object" {
			staging.parseErr = ErrCredentialPoolWebInvalid
			return staging
		}
		var slotMap map[string]json.RawMessage
		if err := common.Unmarshal(poolVal, &slotMap); err != nil {
			staging.parseErr = ErrCredentialPoolWebInvalid
			return staging
		}
		for rawSlotKey, refVal := range slotMap {
			slotKey := strings.TrimSpace(rawSlotKey)
			if slotKey == "" || common.GetJsonType(refVal) != "string" {
				staging.parseErr = ErrCredentialPoolWebInvalid
				return staging
			}
			var ref string
			if err := common.Unmarshal(refVal, &ref); err != nil {
				staging.parseErr = ErrCredentialPoolWebInvalid
				return staging
			}
			ref = strings.TrimSpace(ref)
			if ref == "" {
				staging.parseErr = ErrCredentialPoolWebInvalid
				return staging
			}
			target := stagedRotationTarget{poolKey: poolKey, slotKey: slotKey}
			if _, dupKey := staging.entries[target]; dupKey {
				staging.parseErr = ErrCredentialPoolWebInvalid
				return staging
			}
			staging.entries[target] = &stagedRotationEntry{ref: ref}
			staging.refCounts[ref]++
		}
	}

	_, fpKeyErr := secretFingerprintKey()
	for _, entry := range staging.entries {
		if staging.refCounts[entry.ref] != 1 {
			entry.err = ErrCredentialPoolWebInvalid
			continue
		}
		if err := resolver.ValidateSecretRefSyntax(entry.ref); err != nil {
			entry.err = ErrCredentialPoolWebInvalid
			continue
		}
		if fpKeyErr != nil {
			entry.err = ErrCredentialPoolWebUnavailable
			continue
		}
		secret, err := resolver.Resolve(entry.ref)
		if err != nil {
			entry.err = classifySecretResolveWebError(err)
			continue
		}
		fp := ComputeSecretFingerprint(secret)
		if fp == "" {
			entry.err = ErrCredentialPoolWebUnavailable
			continue
		}
		entry.fingerprint = fp
		staging.fpCounts[fp]++
	}
	for _, entry := range staging.entries {
		if entry.err == nil && staging.fpCounts[entry.fingerprint] != 1 {
			entry.err = ErrCredentialPoolWebInvalid
		}
	}
	return staging
}

func classifySecretResolveWebError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ErrSecretFingerprintKeyMissing),
		errors.Is(err, ErrSecretMountDisabled),
		errors.Is(err, ErrSecretFilePermission),
		errors.Is(err, ErrSecretEmpty),
		errors.Is(err, os.ErrNotExist),
		errors.Is(err, os.ErrPermission):
		return ErrCredentialPoolWebUnavailable
	case errors.Is(err, ErrSecretPathEscapes),
		errors.Is(err, ErrSecretRefUnpinned),
		errors.Is(err, ErrSecretEnvRefDisabled),
		errors.Is(err, ErrSecretEnvDisallowed),
		errors.Is(err, ErrSecretFingerprintMismatch),
		errors.Is(err, ErrSecretFingerprintMissing):
		return ErrCredentialPoolWebInvalid
	case errors.Is(err, ErrSecretRefInvalid):
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "unavailable") || strings.Contains(msg, "unreadable") || strings.Contains(msg, "not set") {
			return ErrCredentialPoolWebUnavailable
		}
		return ErrCredentialPoolWebInvalid
	default:
		return ErrCredentialPoolWebUnavailable
	}
}

func (s *webRotationStaging) lookupForSlot(
	poolKey, slotKey string,
	deployedRefs map[string]struct{},
	deployedFingerprints map[string]struct{},
) (*stagedRotationEntry, error) {
	if s.parseErr != nil {
		return nil, s.parseErr
	}
	entry, ok := s.entries[stagedRotationTarget{poolKey: strings.TrimSpace(poolKey), slotKey: strings.TrimSpace(slotKey)}]
	if !ok {
		return nil, ErrCredentialPoolWebUnavailable
	}
	if entry.err != nil {
		return nil, entry.err
	}
	if _, reusedRef := deployedRefs[entry.ref]; reusedRef {
		return nil, ErrCredentialPoolWebInvalid
	}
	if _, reusedFP := deployedFingerprints[entry.fingerprint]; reusedFP {
		return nil, ErrCredentialPoolWebInvalid
	}
	return entry, nil
}

// GetCredentialPoolWebStatus returns a read-only, secret-free view of all
// credential pools for the root dashboard UI. It performs no database writes
// or runtime cache mutations.
func GetCredentialPoolWebStatus(resolver SecretResolver) (*CredentialPoolWebStatus, error) {
	state, err := model.LoadCredentialPoolState()
	if err != nil {
		return nil, err
	}

	var channels []model.Channel
	if err := model.DB.
		Select("id", "name", "models", "status", "routing_state", "fixed_slot_id", "pool_id").
		Where("pool_id IS NOT NULL").
		Order("id asc").
		Find(&channels).Error; err != nil {
		return nil, err
	}

	channelsByPool := make(map[int64][]CredentialPoolWebChannel)
	for _, ch := range channels {
		if ch.CredentialPoolID == nil || *ch.CredentialPoolID <= 0 {
			continue
		}
		var fixedSlotID int64
		if ch.FixedSlotID != nil && *ch.FixedSlotID > 0 {
			fixedSlotID = *ch.FixedSlotID
		}
		routingState := strings.TrimSpace(ch.RoutingState)
		if ch.Status != common.ChannelStatusEnabled {
			routingState = "disabled"
		} else if routingState == "" {
			routingState = model.ChannelRoutingStateActive
		}
		channelsByPool[*ch.CredentialPoolID] = append(channelsByPool[*ch.CredentialPoolID], CredentialPoolWebChannel{
			ID:           ch.Id,
			Name:         ch.Name,
			Models:       splitCSVNonNil(ch.Models),
			RoutingState: routingState,
			FixedSlotID:  fixedSlotID,
		})
	}

	slotsByPool := make(map[int64][]model.CredentialSlot)
	for _, s := range state.Slots {
		slotsByPool[s.PoolID] = append(slotsByPool[s.PoolID], s)
	}

	versionsBySlot := make(map[int64][]model.CredentialVersion)
	deployedRefs := make(map[string]struct{}, len(state.Versions))
	deployedFingerprints := make(map[string]struct{}, len(state.Versions))
	for _, v := range state.Versions {
		versionsBySlot[v.SlotID] = append(versionsBySlot[v.SlotID], v)
		if trimmed := strings.TrimSpace(v.SecretRef); trimmed != "" {
			deployedRefs[trimmed] = struct{}{}
		}
		if trimmed := strings.TrimSpace(v.SecretFingerprint); trimmed != "" {
			deployedFingerprints[trimmed] = struct{}{}
		}
	}

	now := common.GetTimestamp()
	healthByVersion := make(map[int64][]CredentialPoolWebHealth)
	sharedHealth := make(map[credentialHealthKey][]CredentialPoolWebHealth)
	accountHealthByScope := make(map[string][]CredentialPoolWebHealth)
	var accountModelHealth []model.CredentialHealth
	for _, h := range state.Health {
		if h.State == "" || h.State == model.CredentialHealthStateHealthy {
			continue
		}
		if !isHealthRecordHardBlocked(&h) && h.UntilAt > 0 && h.UntilAt <= now {
			continue
		}
		dto := CredentialPoolWebHealth{
			ScopeType: h.ScopeType,
			State:     h.State,
			Reason:    h.Reason,
			UntilAt:   h.UntilAt,
		}
		if h.VersionID > 0 {
			healthByVersion[h.VersionID] = append(healthByVersion[h.VersionID], dto)
			continue
		}
		switch h.ScopeType {
		case model.CredentialHealthScopeProvider, model.CredentialHealthScopeOrigin:
			key := credentialHealthKey{ScopeType: h.ScopeType, ScopeID: h.ScopeID}
			sharedHealth[key] = append(sharedHealth[key], dto)
		case model.CredentialHealthScopeAccount:
			accountHealthByScope[h.ScopeID] = append(accountHealthByScope[h.ScopeID], dto)
		case model.CredentialHealthScopeAccountModel:
			accountModelHealth = append(accountModelHealth, h)
		}
	}

	staging := loadWebRotationStaging(resolver)

	status := &CredentialPoolWebStatus{
		Enabled:       common.CredentialPoolEnabled,
		HealthEnforce: common.CredentialPoolHealthEnforce,
		SafeRetry:     common.CredentialPoolSafeRetryEnabled,
		Pools:         make([]CredentialPoolWebPool, 0, len(state.Pools)),
	}

	for _, p := range state.Pools {
		poolChannels := channelsByPool[p.ID]
		if poolChannels == nil {
			poolChannels = make([]CredentialPoolWebChannel, 0)
		}
		poolSlots := slotsByPool[p.ID]
		poolDTO := CredentialPoolWebPool{
			ID:             p.ID,
			PoolKey:        p.PoolKey,
			Provider:       p.Provider,
			Region:         p.Region,
			Scope:          p.Scope,
			Status:         p.Status,
			Revision:       p.Revision,
			AllowedOrigins: nonNilStrings(p.AllowedOriginList()),
			AllowedModels:  nonNilStrings(p.AllowedModelList()),
			Channels:       poolChannels,
			Slots:          make([]CredentialPoolWebSlot, 0, len(poolSlots)),
		}

		poolHealth := append([]CredentialPoolWebHealth(nil), sharedHealth[credentialHealthKey{ScopeType: model.CredentialHealthScopeProvider, ScopeID: p.Provider}]...)
		for _, origin := range poolDTO.AllowedOrigins {
			poolHealth = append(poolHealth, sharedHealth[credentialHealthKey{ScopeType: model.CredentialHealthScopeOrigin, ScopeID: origin}]...)
		}
		for _, s := range poolSlots {
			slotVersions := versionsBySlot[s.ID]
			rotationReady := false
			if p.Status == model.CredentialPoolStatusActive &&
				s.State == model.CredentialSlotStateActive &&
				s.ActiveVersionID > 0 {
				if _, stageErr := staging.lookupForSlot(p.PoolKey, s.SlotKey, deployedRefs, deployedFingerprints); stageErr == nil {
					rotationReady = true
				}
			}

			acctScope := poolAccountScopeID(p.ID, s.AccountRef)
			acctModelPrefix := ""
			if trimmedAcct := strings.TrimSpace(s.AccountRef); trimmedAcct != "" {
				acctModelPrefix = fmt.Sprintf("p%d:am:%d:%s:", p.ID, len(trimmedAcct), trimmedAcct)
			}

			slotDTO := CredentialPoolWebSlot{
				ID:              s.ID,
				SlotKey:         s.SlotKey,
				AccountRef:      s.AccountRef,
				Label:           s.Label,
				Weight:          s.Weight,
				State:           s.State,
				ActiveVersionID: s.ActiveVersionID,
				RotationReady:   rotationReady,
				Versions:        make([]CredentialPoolWebVersion, 0, len(slotVersions)),
			}

			for _, v := range slotVersions {
				vHealth := make([]CredentialPoolWebHealth, 0, len(healthByVersion[v.ID]))
				vHealth = append(vHealth, healthByVersion[v.ID]...)
				if v.ID == s.ActiveVersionID {
					vHealth = append(vHealth, poolHealth...)
					if acctScope != "" {
						vHealth = append(vHealth, accountHealthByScope[acctScope]...)
					}
					if acctModelPrefix != "" {
						for _, amh := range accountModelHealth {
							if strings.HasPrefix(amh.ScopeID, acctModelPrefix) {
								vHealth = append(vHealth, CredentialPoolWebHealth{
									ScopeType: amh.ScopeType,
									State:     amh.State,
									Reason:    amh.Reason,
									UntilAt:   amh.UntilAt,
								})
							}
						}
					}
				}
				sortWebHealth(vHealth)
				slotDTO.Versions = append(slotDTO.Versions, CredentialPoolWebVersion{
					ID:         v.ID,
					Version:    v.Version,
					State:      v.State,
					VerifiedAt: v.VerifiedAt,
					CreatedAt:  v.CreatedAt,
					Health:     vHealth,
				})
			}
			poolDTO.Slots = append(poolDTO.Slots, slotDTO)
		}
		status.Pools = append(status.Pools, poolDTO)
	}
	return status, nil
}

// ExecuteCredentialPoolWebAction performs one of the six allowed web actions
// under pool row lock with strict CAS revision verification, membership checks,
// snapshot reload, and sync topic bump.
func ExecuteCredentialPoolWebAction(
	req CredentialPoolActionContext,
	resolver SecretResolver,
) (*CredentialPoolWebActionResult, error) {
	if !common.CredentialPoolEnabled {
		return nil, ErrCredentialPoolWebUnavailable
	}
	switch req.Action {
	case CredentialPoolWebActionRotate:
		return executeCredentialPoolWebRotate(req, resolver)
	case CredentialPoolWebActionDrain:
		return executeCredentialPoolWebDrain(req)
	case CredentialPoolWebActionResume:
		return executeCredentialPoolWebResume(req)
	case CredentialPoolWebActionWeight:
		return executeCredentialPoolWebWeight(req)
	case CredentialPoolWebActionVerify:
		return executeCredentialPoolWebVerify(req, resolver)
	case CredentialPoolWebActionRetire:
		return executeCredentialPoolWebRetire(req)
	default:
		return nil, ErrCredentialPoolWebInvalid
	}
}

func executeCredentialPoolWebRotate(
	req CredentialPoolActionContext,
	resolver SecretResolver,
) (*CredentialPoolWebActionResult, error) {
	var pool model.CredentialPool
	if err := model.DB.Where("id = ?", req.PoolID).First(&pool).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCredentialPoolWebInvalid
		}
		return nil, err
	}
	if pool.Revision != req.ExpectedRevision {
		return nil, ErrCredentialPoolWebConflict
	}
	if pool.Status != model.CredentialPoolStatusActive {
		return nil, ErrCredentialPoolWebBlocked
	}
	var slot model.CredentialSlot
	if err := model.DB.Where("id = ?", req.SlotID).First(&slot).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCredentialPoolWebInvalid
		}
		return nil, err
	}
	if slot.PoolID != pool.ID {
		return nil, ErrCredentialPoolWebInvalid
	}
	if slot.State != model.CredentialSlotStateActive {
		return nil, ErrCredentialPoolWebBlocked
	}
	if slot.ActiveVersionID <= 0 || slot.ActiveVersionID != req.VersionID {
		return nil, ErrCredentialPoolWebInvalid
	}
	var activeVer model.CredentialVersion
	if err := model.DB.Where("id = ?", req.VersionID).First(&activeVer).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCredentialPoolWebInvalid
		}
		return nil, err
	}
	if activeVer.SlotID != slot.ID {
		return nil, ErrCredentialPoolWebInvalid
	}
	if activeVer.State != model.CredentialVersionStateActive || activeVer.RevokedAt > 0 || activeVer.RetiredAt > 0 {
		return nil, ErrCredentialPoolWebBlocked
	}

	var versions []model.CredentialVersion
	if err := model.DB.Select("secret_ref", "secret_fingerprint").Find(&versions).Error; err != nil {
		return nil, err
	}
	deployedRefs := make(map[string]struct{}, len(versions))
	deployedFPs := make(map[string]struct{}, len(versions))
	for _, v := range versions {
		if trimmed := strings.TrimSpace(v.SecretRef); trimmed != "" {
			deployedRefs[trimmed] = struct{}{}
		}
		if trimmed := strings.TrimSpace(v.SecretFingerprint); trimmed != "" {
			deployedFPs[trimmed] = struct{}{}
		}
	}

	staging := loadWebRotationStaging(resolver)
	staged, err := staging.lookupForSlot(pool.PoolKey, slot.SlotKey, deployedRefs, deployedFPs)
	if err != nil {
		return nil, err
	}

	expectedRev := req.ExpectedRevision
	res, err := rotateCredentialSlotWithCAS(staged.ref, resolver, "", rotateCredentialSlotOptions{
		PoolID:                   req.PoolID,
		SlotID:                   req.SlotID,
		ExpectedActiveVersionID:  req.VersionID,
		ExpectedRevision:         &expectedRev,
		EmergencyRevokeOld:       false,
		RequireActivePoolAndSlot: true,
		StagedFingerprint:        staged.fingerprint,
		SkipCLIAudit:             true,
	})
	if err != nil {
		return nil, mapAdminErrorToWebError(err, CredentialPoolWebActionRotate)
	}
	return &CredentialPoolWebActionResult{
		NewRevision:  res.NewRevision,
		NewVersionID: res.NewVersionID,
	}, nil
}

// Check the same model restrictions and health rules used for new requests.
// The caller holds the pool lock, so concurrent drains cannot remove the last route.
func ensureCredentialDrainCoverageTx(tx *gorm.DB, pool *model.CredentialPool, slot *model.CredentialSlot, now int64) error {
	var channels []model.Channel
	if err := tx.Select("models", "status", "type", "base_url", "routing_state", "fixed_slot_id").
		Where("pool_id = ? AND status = ?", pool.ID, common.ChannelStatusEnabled).Find(&channels).Error; err != nil {
		return err
	}
	allowed, err := parseAllowedModelsJSON(slot.AllowedModels)
	if err != nil {
		return ErrCredentialPoolWebBlocked
	}
	poolModels, err := parseAllowedModelsJSON(pool.AllowedModels)
	if err != nil {
		return ErrCredentialPoolWebBlocked
	}
	var state model.CredentialPoolDBState
	if err := tx.Where("pool_id = ? AND id <> ? AND state = ? AND active_version_id > 0", pool.ID, slot.ID, model.CredentialSlotStateActive).Find(&state.Slots).Error; err != nil {
		return err
	}
	if len(state.Slots) == 0 {
		return ErrCredentialPoolWebBlocked
	}
	ids := make([]int64, 0, len(state.Slots))
	for _, other := range state.Slots {
		ids = append(ids, other.ActiveVersionID)
	}
	if err := tx.Where("id IN ? AND state = ? AND revoked_at = 0 AND retired_at = 0", ids, model.CredentialVersionStateActive).Find(&state.Versions).Error; err != nil {
		return err
	}
	if err := tx.Where("(version_id = 0 OR version_id IN ?) AND state <> ?", ids, model.CredentialHealthStateHealthy).Find(&state.Health).Error; err != nil {
		return err
	}
	snap := buildCredentialPoolSnapshot(&state, 0, now)
	hasAlternative := func(name, origin string) bool {
		for i := range state.Slots {
			if version, _ := eligibleActiveVersionForSlot(snap, pool, &state.Slots[i], name, origin, now); version != nil {
				return true
			}
		}
		return false
	}
	if !hasAlternative("", "") {
		return ErrCredentialPoolWebBlocked
	}
	for i := range channels {
		ch := &channels[i]
		if !ch.IsEligibleForNewRequests() {
			continue
		}
		if ch.FixedSlotID != nil && *ch.FixedSlotID > 0 {
			if *ch.FixedSlotID == slot.ID {
				return ErrCredentialPoolWebBlocked
			}
			continue
		}
		origin, _ := OriginMatchesAllowed(channelEffectiveBaseURL(ch), pool.AllowedOriginList())
		for _, name := range splitCSVNonNil(ch.Models) {
			if modelAllowedByList(name, poolModels) && modelAllowedByList(name, allowed) && !hasAlternative(name, origin) {
				return ErrCredentialPoolWebBlocked
			}
		}
	}
	return nil
}

func executeCredentialPoolWebDrain(req CredentialPoolActionContext) (*CredentialPoolWebActionResult, error) {
	now := common.GetTimestamp()
	var newRevision int64
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		pool, slot, _, err := lockPoolSlotVersionForSlotActionTx(tx, req)
		if err != nil {
			return err
		}
		if slot.State != model.CredentialSlotStateActive {
			return ErrCredentialPoolWebInvalid
		}

		if err := ensureCredentialDrainCoverageTx(tx, pool, slot, now); err != nil {
			return err
		}

		slot.State = model.CredentialSlotStateDraining
		slot.UpdatedAt = now
		if err := tx.Save(slot).Error; err != nil {
			return err
		}
		newRevision, err = model.BumpCredentialPoolRevisionTx(tx, pool.ID, req.ExpectedRevision, now)
		if err != nil {
			return err
		}
		return model.BumpSyncTopicTx(tx, model.SyncTopicCredentialPools)
	})
	if err != nil {
		return nil, mapAdminErrorToWebError(err, CredentialPoolWebActionDrain)
	}
	_ = ReloadCredentialPoolSnapshot(context.Background())
	return &CredentialPoolWebActionResult{NewRevision: newRevision}, nil
}

func executeCredentialPoolWebResume(req CredentialPoolActionContext) (*CredentialPoolWebActionResult, error) {
	now := common.GetTimestamp()
	var newRevision int64
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		pool, slot, ver, err := lockPoolSlotVersionForSlotActionTx(tx, req)
		if err != nil {
			return err
		}
		if pool.Status == model.CredentialPoolStatusDisabled {
			return ErrCredentialPoolWebBlocked
		}
		if ver.State == model.CredentialVersionStateRevoked || ver.RevokedAt > 0 ||
			ver.State == model.CredentialVersionStateRetired || ver.RetiredAt > 0 {
			return ErrCredentialPoolWebBlocked
		}
		// Never overwrite or clear credential_health on resume; block if hard-blocked/revoked.
		hardBlocked, err := isVersionHardBlockedTx(tx, pool.ID, ver.ID, slot.AccountRef)
		if err != nil {
			return err
		}
		if hardBlocked {
			return ErrCredentialPoolWebBlocked
		}
		if slot.State != model.CredentialSlotStateDraining {
			return ErrCredentialPoolWebInvalid
		}
		if ver.State != model.CredentialVersionStateActive {
			return ErrCredentialPoolWebBlocked
		}

		slot.State = model.CredentialSlotStateActive
		slot.UpdatedAt = now
		if err := tx.Save(slot).Error; err != nil {
			return err
		}
		newRevision, err = model.BumpCredentialPoolRevisionTx(tx, pool.ID, req.ExpectedRevision, now)
		if err != nil {
			return err
		}
		return model.BumpSyncTopicTx(tx, model.SyncTopicCredentialPools)
	})
	if err != nil {
		return nil, mapAdminErrorToWebError(err, CredentialPoolWebActionResume)
	}
	_ = ReloadCredentialPoolSnapshot(context.Background())
	return &CredentialPoolWebActionResult{NewRevision: newRevision}, nil
}

func executeCredentialPoolWebWeight(req CredentialPoolActionContext) (*CredentialPoolWebActionResult, error) {
	if req.Weight < 1 || req.Weight > 100 {
		return nil, ErrCredentialPoolWebInvalid
	}
	now := common.GetTimestamp()
	var newRevision int64
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		pool, slot, _, err := lockPoolSlotVersionForSlotActionTx(tx, req)
		if err != nil {
			return err
		}
		if slot.State != model.CredentialSlotStateActive && slot.State != model.CredentialSlotStateDraining {
			return ErrCredentialPoolWebInvalid
		}
		slot.Weight = req.Weight
		slot.UpdatedAt = now
		if err := tx.Save(slot).Error; err != nil {
			return err
		}
		newRevision, err = model.BumpCredentialPoolRevisionTx(tx, pool.ID, req.ExpectedRevision, now)
		if err != nil {
			return err
		}
		return model.BumpSyncTopicTx(tx, model.SyncTopicCredentialPools)
	})
	if err != nil {
		return nil, mapAdminErrorToWebError(err, CredentialPoolWebActionWeight)
	}
	_ = ReloadCredentialPoolSnapshot(context.Background())
	return &CredentialPoolWebActionResult{NewRevision: newRevision}, nil
}

func executeCredentialPoolWebVerify(
	req CredentialPoolActionContext,
	resolver SecretResolver,
) (*CredentialPoolWebActionResult, error) {
	expectedRev := req.ExpectedRevision
	_, newRevision, err := verifyCredentialVersionWithCAS(req.VersionID, resolver, "", verifyCredentialVersionOptions{
		ExpectedPoolID:       req.PoolID,
		ExpectedSlotID:       req.SlotID,
		ExpectedRevision:     &expectedRev,
		RequireActiveOrDrain: true,
		Activate:             false,
		SkipCLIAudit:         true,
	})
	if err != nil {
		return nil, mapAdminErrorToWebError(err, CredentialPoolWebActionVerify)
	}
	return &CredentialPoolWebActionResult{NewRevision: newRevision}, nil
}

func executeCredentialPoolWebRetire(req CredentialPoolActionContext) (*CredentialPoolWebActionResult, error) {
	expectedRev := req.ExpectedRevision
	_, newRevision, err := retireOrRevokeCredentialVersionWithCAS(req.VersionID, "", retireOrRevokeCredentialVersionOptions{
		ExpectedPoolID:         req.PoolID,
		ExpectedSlotID:         req.SlotID,
		ExpectedRevision:       &expectedRev,
		RequireDrainingState:   true,
		Emergency:              false,
		Force:                  false,
		RetentionWindowSeconds: credentialPoolWebRetireRetentionSeconds,
		SkipCLIAudit:           true,
	})
	if err != nil {
		return nil, mapAdminErrorToWebError(err, CredentialPoolWebActionRetire)
	}
	return &CredentialPoolWebActionResult{NewRevision: newRevision}, nil
}

func lockPoolSlotVersionForSlotActionTx(
	tx *gorm.DB,
	req CredentialPoolActionContext,
) (*model.CredentialPool, *model.CredentialSlot, *model.CredentialVersion, error) {
	pool, err := model.LockCredentialPoolByIDTx(tx, req.PoolID)
	if err != nil {
		return nil, nil, nil, err
	}
	if pool == nil {
		return nil, nil, nil, ErrCredentialPoolWebInvalid
	}
	if pool.Revision != req.ExpectedRevision {
		return nil, nil, nil, ErrCredentialPoolWebConflict
	}
	var slot model.CredentialSlot
	if err := tx.Where("id = ?", req.SlotID).First(&slot).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, ErrCredentialPoolWebInvalid
		}
		return nil, nil, nil, err
	}
	if slot.PoolID != pool.ID {
		return nil, nil, nil, ErrCredentialPoolWebInvalid
	}
	if slot.ActiveVersionID <= 0 || slot.ActiveVersionID != req.VersionID {
		return nil, nil, nil, ErrCredentialPoolWebInvalid
	}
	var ver model.CredentialVersion
	if err := tx.Where("id = ?", req.VersionID).First(&ver).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, ErrCredentialPoolWebInvalid
		}
		return nil, nil, nil, err
	}
	if ver.SlotID != slot.ID {
		return nil, nil, nil, ErrCredentialPoolWebInvalid
	}
	return pool, &slot, &ver, nil
}

func isVersionHardBlockedTx(tx *gorm.DB, poolID int64, versionID int64, accountRef string) (bool, error) {
	var records []model.CredentialHealth
	if err := tx.Where("version_id = ? AND scope_type = ? AND scope_id = ''", versionID, model.CredentialHealthScopeVersion).
		Find(&records).Error; err != nil {
		return false, err
	}
	for i := range records {
		if isHealthRecordHardBlocked(&records[i]) {
			return true, nil
		}
	}
	if acctScope := poolAccountScopeID(poolID, accountRef); acctScope != "" {
		var acctRecords []model.CredentialHealth
		if err := tx.Where("version_id = 0 AND scope_type = ? AND scope_id = ?", model.CredentialHealthScopeAccount, acctScope).
			Find(&acctRecords).Error; err != nil {
			return false, err
		}
		for i := range acctRecords {
			if isHealthRecordHardBlocked(&acctRecords[i]) {
				return true, nil
			}
		}
	}
	return false, nil
}

func mapAdminErrorToWebError(err error, action string) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ErrCredentialPoolWebConflict), errors.Is(err, model.ErrCredentialPoolRevisionConflict):
		return ErrCredentialPoolWebConflict
	case errors.Is(err, ErrCredentialPoolWebBlocked), errors.Is(err, model.ErrCredentialVersionHasBlockers):
		return ErrCredentialPoolWebBlocked
	case errors.Is(err, ErrCredentialPoolWebUnavailable):
		return ErrCredentialPoolWebUnavailable
	case errors.Is(err, ErrCredentialPoolWebInvalid),
		errors.Is(err, errCredentialMembershipMismatch),
		errors.Is(err, model.ErrCredentialSlotPoolMismatch),
		errors.Is(err, errCredentialSecretReused),
		errors.Is(err, gorm.ErrRecordNotFound):
		return ErrCredentialPoolWebInvalid
	case errors.Is(err, errCredentialPoolStateInvalid), errors.Is(err, errCredentialSlotStateInvalid):
		if action == CredentialPoolWebActionRotate {
			return ErrCredentialPoolWebBlocked
		}
		return ErrCredentialPoolWebInvalid
	case errors.Is(err, errCredentialVersionStateInvalid):
		if action == CredentialPoolWebActionRotate {
			return ErrCredentialPoolWebBlocked
		}
		return ErrCredentialPoolWebInvalid
	case errors.Is(err, ErrSecretFingerprintKeyMissing),
		errors.Is(err, ErrSecretMountDisabled),
		errors.Is(err, ErrSecretFilePermission),
		errors.Is(err, ErrSecretEmpty),
		errors.Is(err, ErrSecretRefInvalid),
		errors.Is(err, ErrSecretRefUnpinned),
		errors.Is(err, ErrSecretPathEscapes),
		errors.Is(err, ErrSecretEnvRefDisabled),
		errors.Is(err, ErrSecretEnvDisallowed),
		errors.Is(err, ErrSecretFingerprintMismatch),
		errors.Is(err, ErrSecretFingerprintMissing),
		errors.Is(err, os.ErrNotExist),
		errors.Is(err, os.ErrPermission):
		return classifySecretResolveWebError(err)
	default:
		return err
	}
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return make([]string, 0)
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func splitCSVNonNil(raw string) []string {
	out := make([]string, 0)
	if strings.TrimSpace(raw) == "" {
		return out
	}
	for part := range strings.SplitSeq(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func sortWebHealth(items []CredentialPoolWebHealth) {
	slices.SortFunc(items, func(a, b CredentialPoolWebHealth) int {
		if c := cmp.Compare(a.ScopeType, b.ScopeType); c != 0 {
			return c
		}
		if c := cmp.Compare(a.State, b.State); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Reason, b.Reason); c != 0 {
			return c
		}
		return cmp.Compare(a.UntilAt, b.UntilAt)
	})
}
