package service

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/types"
)

var (
	ErrCredentialPoolUnavailable         = errors.New("credential pool unavailable")
	ErrCredentialPoolSnapshotStale       = errors.New("credential pool snapshot is unloaded or stale")
	ErrCredentialPoolOriginDenied        = errors.New("upstream origin is not authorized by credential pool")
	ErrCredentialPoolModelDenied         = errors.New("model is not authorized by credential pool")
	ErrCredentialPoolPolicyInvalid       = errors.New("credential pool policy is invalid")
	ErrCredentialPoolAuthModeUnsupported = errors.New("credential pool auth mode is not supported")
	ErrCredentialVersionRevoked          = errors.New("credential version is revoked or unavailable")
	ErrPooledTaskMissingVersion          = errors.New("pooled task has no bound credential_version_id and requires manual review")
	ErrCredentialTaskMismatch            = errors.New("task does not match credential binding")
)

type credentialHealthKey struct {
	VersionID int64
	ScopeType string
	ScopeID   string
}

// CredentialPoolSnapshot is an immutable, ID-indexed in-memory snapshot of all
// credential pools, slots, versions, and health states on a node.
type CredentialPoolSnapshot struct {
	PoolsByID     map[int64]*model.CredentialPool
	PoolsByKey    map[string]*model.CredentialPool
	SlotsByID     map[int64]*model.CredentialSlot
	SlotsByPoolID map[int64][]*model.CredentialSlot
	VersionsByID  map[int64]*model.CredentialVersion
	HealthByKey   map[credentialHealthKey]*model.CredentialHealth
	LoadedAt      int64
	SyncRevision  int64
	LoadedOK      bool
}

// SelectedCredential is a materialized runtime credential bound to a single
// host-side request attempt or task operation. Secret is never JSON-encoded.
type SelectedCredential struct {
	PoolID     int64  `json:"pool_id"`
	PoolKey    string `json:"pool_key"`
	Provider   string `json:"provider"`
	SlotID     int64  `json:"slot_id"`
	SlotKey    string `json:"slot_key"`
	VersionID  int64  `json:"version_id"`
	AccountRef string `json:"account_ref"`
	Origin     string `json:"origin"`
	Secret     string `json:"-"`
}

var (
	credentialPoolSnapshotPtr atomic.Pointer[CredentialPoolSnapshot]
	credentialPoolReloadMu    sync.Mutex
	credentialPoolCursors     sync.Map // string -> *atomic.Uint64
	credentialPoolLocalHealth sync.Map // credentialHealthKey -> *model.CredentialHealth
)

// CurrentCredentialPoolSnapshot returns the active immutable snapshot, or nil.
func CurrentCredentialPoolSnapshot() *CredentialPoolSnapshot {
	return credentialPoolSnapshotPtr.Load()
}

// ResetCredentialPoolRuntimeState resets in-memory snapshot, cursors, and local
// health overrides. Intended for test isolation.
func ResetCredentialPoolRuntimeState() {
	credentialPoolSnapshotPtr.Store(nil)
	credentialPoolCursors.Range(func(key, _ any) bool {
		credentialPoolCursors.Delete(key)
		return true
	})
	credentialPoolLocalHealth.Range(func(key, _ any) bool {
		credentialPoolLocalHealth.Delete(key)
		return true
	})
}

// ReloadCredentialPoolSnapshot loads the latest pool/slot/version/health rows
// from the primary database and atomically replaces the runtime snapshot.
func ReloadCredentialPoolSnapshot(ctx context.Context) error {
	credentialPoolReloadMu.Lock()
	defer credentialPoolReloadMu.Unlock()

	state, err := model.LoadCredentialPoolState()
	if err != nil {
		return err
	}
	var syncRevision int64
	if revs, revErr := model.GetLatestSystemTaskIDs([]string{model.SyncTaskType(model.SyncTopicCredentialPools)}); revErr == nil {
		syncRevision = revs[model.SyncTaskType(model.SyncTopicCredentialPools)]
	}
	snap := buildCredentialPoolSnapshot(state, syncRevision, common.GetTimestamp())
	credentialPoolSnapshotPtr.Store(snap)
	// Clear superseded local health overrides once DB state is loaded.
	credentialPoolLocalHealth.Range(func(key, val any) bool {
		k := key.(credentialHealthKey)
		local := val.(*model.CredentialHealth)
		if persisted, ok := snap.HealthByKey[k]; ok && persisted.Revision >= local.Revision {
			credentialPoolLocalHealth.Delete(key)
		}
		return true
	})
	return nil
}

func buildCredentialPoolSnapshot(state *model.CredentialPoolDBState, syncRevision int64, loadedAt int64) *CredentialPoolSnapshot {
	snap := &CredentialPoolSnapshot{
		PoolsByID:     make(map[int64]*model.CredentialPool, len(state.Pools)),
		PoolsByKey:    make(map[string]*model.CredentialPool, len(state.Pools)),
		SlotsByID:     make(map[int64]*model.CredentialSlot, len(state.Slots)),
		SlotsByPoolID: make(map[int64][]*model.CredentialSlot, len(state.Pools)),
		VersionsByID:  make(map[int64]*model.CredentialVersion, len(state.Versions)),
		HealthByKey:   make(map[credentialHealthKey]*model.CredentialHealth, len(state.Health)),
		LoadedAt:      loadedAt,
		SyncRevision:  syncRevision,
		LoadedOK:      true,
	}
	for i := range state.Pools {
		pool := state.Pools[i]
		snap.PoolsByID[pool.ID] = &pool
		snap.PoolsByKey[pool.PoolKey] = &pool
	}
	for i := range state.Slots {
		slot := state.Slots[i]
		snap.SlotsByID[slot.ID] = &slot
		snap.SlotsByPoolID[slot.PoolID] = append(snap.SlotsByPoolID[slot.PoolID], &slot)
	}
	for i := range state.Versions {
		version := state.Versions[i]
		snap.VersionsByID[version.ID] = &version
	}
	for i := range state.Health {
		h := state.Health[i]
		key := credentialHealthKey{VersionID: h.VersionID, ScopeType: h.ScopeType, ScopeID: h.ScopeID}
		snap.HealthByKey[key] = &h
	}
	return snap
}

func (s *CredentialPoolSnapshot) isFresh(now int64) bool {
	if s == nil || !s.LoadedOK {
		return false
	}
	staleAfter := int64(common.CredentialPoolStaleSnapshotSeconds)
	if staleAfter <= 0 {
		return true
	}
	return now-s.LoadedAt <= staleAfter
}

func (s *CredentialPoolSnapshot) effectiveHealth(versionID int64, scopeType, scopeID string) *model.CredentialHealth {
	key := credentialHealthKey{VersionID: versionID, ScopeType: scopeType, ScopeID: scopeID}
	var best *model.CredentialHealth
	if s != nil {
		best = s.HealthByKey[key]
	}
	if localVal, ok := credentialPoolLocalHealth.Load(key); ok {
		local := localVal.(*model.CredentialHealth)
		if local != nil && (best == nil || local.Revision > best.Revision || (local.Revision == best.Revision && local.UpdatedAt > best.UpdatedAt)) {
			best = local
		}
	}
	return best
}

func isSupportedPoolAuthMode(authMode string) bool {
	switch strings.TrimSpace(authMode) {
	case "", "channel_default":
		return true
	default:
		return false
	}
}

func parseAllowedOriginsJSON(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "[") {
		return nil, ErrCredentialPoolOriginDenied
	}
	var items []string
	if err := common.UnmarshalJsonStr(raw, &items); err != nil || len(items) == 0 {
		return nil, ErrCredentialPoolOriginDenied
	}
	cleaned := make([]string, 0, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			return nil, ErrCredentialPoolOriginDenied
		}
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed == nil || parsed.RawQuery != "" || parsed.ForceQuery || (parsed.Path != "" && parsed.Path != "/") {
			return nil, ErrCredentialPoolOriginDenied
		}
		canonical, err := CanonicalOrigin(trimmed)
		if err != nil {
			return nil, ErrCredentialPoolOriginDenied
		}
		cleaned = append(cleaned, canonical)
	}
	return cleaned, nil
}

func parseAllowedChannelTypesJSON(raw string) ([]int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if !strings.HasPrefix(raw, "[") {
		return nil, ErrCredentialPoolPolicyInvalid
	}
	var items []int
	if err := common.UnmarshalJsonStr(raw, &items); err != nil || len(items) == 0 {
		return nil, ErrCredentialPoolPolicyInvalid
	}
	for _, ct := range items {
		if ct <= 0 {
			return nil, ErrCredentialPoolPolicyInvalid
		}
	}
	return items, nil
}

func parseAllowedModelsJSON(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if !strings.HasPrefix(raw, "[") {
		return nil, ErrCredentialPoolPolicyInvalid
	}
	var items []string
	if err := common.UnmarshalJsonStr(raw, &items); err != nil || len(items) == 0 {
		return nil, ErrCredentialPoolPolicyInvalid
	}
	cleaned := make([]string, 0, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
			return nil, ErrCredentialPoolPolicyInvalid
		}
		if trimmed != "*" && strings.Contains(strings.TrimSuffix(trimmed, "*"), "*") {
			return nil, ErrCredentialPoolPolicyInvalid
		}
		cleaned = append(cleaned, trimmed)
	}
	return cleaned, nil
}

func isValidTaskChannelRoutingState(routingState string) bool {
	switch strings.TrimSpace(routingState) {
	case "", model.ChannelRoutingStateActive, model.ChannelRoutingStateDraining, model.ChannelRoutingStateLegacyReadOnly:
		return true
	default:
		return false
	}
}

func isDynamicPluginCredentialKey(channelType int, key string) bool {
	if channelType != constant.ChannelTypeTaskPlugin || strings.TrimSpace(key) == "" || strings.ContainsRune(key, '\x00') {
		return false
	}
	if !strings.Contains(key, jsplugin.CredentialType) {
		return false
	}
	for line := range strings.SplitSeq(strings.Trim(key, "\n"), "\n") {
		if _, ok := jsplugin.ParseCredential(line); ok {
			return true
		}
	}
	return false
}

func isServiceAccountJSONKey(key string) bool {
	if strings.ContainsRune(key, '\x00') {
		return false
	}
	trimmed := strings.TrimSpace(key)
	if !strings.HasPrefix(trimmed, "{") || !strings.HasSuffix(trimmed, "}") {
		return false
	}
	var sa struct {
		Type        string `json:"type"`
		PrivateKey  string `json:"private_key"`
		ClientEmail string `json:"client_email"`
	}
	if err := common.Unmarshal([]byte(trimmed), &sa); err != nil {
		return false
	}
	return strings.TrimSpace(sa.PrivateKey) != "" &&
		(strings.TrimSpace(sa.ClientEmail) != "" || strings.EqualFold(strings.TrimSpace(sa.Type), "service_account"))
}

func modelAllowedByList(modelName string, allowed []string) bool {
	if len(allowed) == 0 || strings.TrimSpace(modelName) == "" {
		return true
	}
	for _, pattern := range allowed {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		if pattern == "*" || pattern == modelName {
			return true
		}
		if prefix, ok := strings.CutSuffix(pattern, "*"); ok && strings.HasPrefix(modelName, prefix) {
			return true
		}
	}
	return false
}

func channelEffectiveBaseURL(ch *model.Channel) string {
	if ch == nil {
		return ""
	}
	baseURL := strings.TrimSpace(ch.GetBaseURL())
	if baseURL == "" {
		baseURL = strings.TrimSpace(constant.GetChannelBaseURL(ch.Type))
	}
	return baseURL
}

func poolSelectionCursor(key string) *atomic.Uint64 {
	if existing, ok := credentialPoolCursors.Load(key); ok {
		return existing.(*atomic.Uint64)
	}
	cursor := &atomic.Uint64{}
	cursor.Store(rand.Uint64())
	actual, _ := credentialPoolCursors.LoadOrStore(key, cursor)
	return actual.(*atomic.Uint64)
}

// SelectCredentialForChannel selects and materializes a healthy credential
// version for a pooled channel on a new request attempt. Direct channels
// (channel.CredentialPoolID == nil) must not call this function.
func SelectCredentialForChannel(channel *model.Channel, modelName string) (*SelectedCredential, *types.NewAPIError) {
	return selectCredentialForChannelWithResolver(channel, modelName, DefaultSecretResolver(), common.GetTimestamp())
}

func selectCredentialForChannelWithResolver(
	channel *model.Channel,
	modelName string,
	resolver SecretResolver,
	now int64,
) (*SelectedCredential, *types.NewAPIError) {
	if channel == nil || !channel.IsPooled() {
		return nil, types.NewErrorWithStatusCode(ErrCredentialPoolUnavailable, types.ErrorCodeChannelNoAvailableKey, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	// Disabled, draining, and legacy_readonly channels must never receive new traffic.
	if !channel.IsEligibleForNewRequests() {
		return nil, types.NewErrorWithStatusCode(ErrCredentialPoolUnavailable, types.ErrorCodeChannelNoAvailableKey, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}

	snap := CurrentCredentialPoolSnapshot()
	if !snap.isFresh(now) {
		// Fail closed on unloaded or expired snapshot (try one synchronous reload if DB is reachable).
		if err := ReloadCredentialPoolSnapshot(context.Background()); err == nil {
			snap = CurrentCredentialPoolSnapshot()
		}
	}
	if !snap.isFresh(now) {
		return nil, types.NewErrorWithStatusCode(ErrCredentialPoolSnapshotStale, types.ErrorCodeChannelNoAvailableKey, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}

	pool, ok := snap.PoolsByID[*channel.CredentialPoolID]
	if !ok || pool == nil || pool.Status != model.CredentialPoolStatusActive {
		return nil, types.NewErrorWithStatusCode(ErrCredentialPoolUnavailable, types.ErrorCodeChannelNoAvailableKey, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	if !isSupportedPoolAuthMode(pool.AuthMode) {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool rejected unsupported auth_mode: pool=%s auth_mode=%q",
			pool.PoolKey, pool.AuthMode,
		))
		return nil, types.NewErrorWithStatusCode(ErrCredentialPoolAuthModeUnsupported, types.ErrorCodeChannelNoAvailableKey, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}

	allowedOrigins, err := parseAllowedOriginsJSON(pool.AllowedOrigins)
	if err != nil {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool rejected malformed allowed_origins: pool=%s",
			pool.PoolKey,
		))
		return nil, types.NewErrorWithStatusCode(ErrCredentialPoolOriginDenied, types.ErrorCodeChannelNoAvailableKey, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	allowedTypes, err := parseAllowedChannelTypesJSON(pool.AllowedChannelTypes)
	if err != nil {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool rejected malformed allowed_channel_types: pool=%s",
			pool.PoolKey,
		))
		return nil, types.NewErrorWithStatusCode(ErrCredentialPoolPolicyInvalid, types.ErrorCodeChannelNoAvailableKey, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	allowedModels, err := parseAllowedModelsJSON(pool.AllowedModels)
	if err != nil {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool rejected malformed allowed_models: pool=%s",
			pool.PoolKey,
		))
		return nil, types.NewErrorWithStatusCode(ErrCredentialPoolPolicyInvalid, types.ErrorCodeChannelNoAvailableKey, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}

	if len(allowedTypes) > 0 && !slices.Contains(allowedTypes, channel.Type) {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool denied channel type: channel_id=%d channel_type=%d pool=%s",
			channel.Id, channel.Type, pool.PoolKey,
		))
		return nil, types.NewErrorWithStatusCode(ErrCredentialPoolPolicyInvalid, types.ErrorCodeChannelNoAvailableKey, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if !modelAllowedByList(modelName, allowedModels) {
		return nil, types.NewErrorWithStatusCode(ErrCredentialPoolModelDenied, types.ErrorCodeChannelNoAvailableKey, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}

	origin, originOK := OriginMatchesAllowed(channelEffectiveBaseURL(channel), allowedOrigins)
	if !originOK {
		return nil, types.NewErrorWithStatusCode(ErrCredentialPoolOriginDenied, types.ErrorCodeChannelNoAvailableKey, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}

	// Read-only origin/provider health check before scanning slots; any expired
	// cooldown probe claim is deferred until a candidate is actually chosen.
	var poolProbeScopes []credentialHealthKey
	if common.CredentialPoolHealthEnforce {
		if blocked, reason, needsProbe := inspectScopeHealth(snap, 0, model.CredentialHealthScopeOrigin, origin, now); blocked {
			logger.LogWarn(context.Background(), common.LogText(
				"credential pool origin temporarily unavailable: pool=%s origin=%s reason=%s",
				pool.PoolKey, origin, reason,
			))
			return nil, types.NewErrorWithStatusCode(ErrCredentialPoolUnavailable, types.ErrorCodeChannelNoAvailableKey, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
		} else if needsProbe {
			poolProbeScopes = append(poolProbeScopes, credentialHealthKey{
				VersionID: 0,
				ScopeType: model.CredentialHealthScopeOrigin,
				ScopeID:   origin,
			})
		}
		if provider := strings.TrimSpace(pool.Provider); provider != "" {
			if blocked, reason, needsProbe := inspectScopeHealth(snap, 0, model.CredentialHealthScopeProvider, provider, now); blocked {
				logger.LogWarn(context.Background(), common.LogText(
					"credential pool provider temporarily unavailable: pool=%s provider=%s reason=%s",
					pool.PoolKey, provider, reason,
				))
				return nil, types.NewErrorWithStatusCode(ErrCredentialPoolUnavailable, types.ErrorCodeChannelNoAvailableKey, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
			} else if needsProbe {
				poolProbeScopes = append(poolProbeScopes, credentialHealthKey{
					VersionID: 0,
					ScopeType: model.CredentialHealthScopeProvider,
					ScopeID:   provider,
				})
			}
		}
	}

	var candidates []poolSlotCandidate
	if channel.FixedSlotID != nil {
		if *channel.FixedSlotID <= 0 {
			return nil, types.NewErrorWithStatusCode(model.ErrCredentialSlotPoolMismatch, types.ErrorCodeChannelNoAvailableKey, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		slot := snap.SlotsByID[*channel.FixedSlotID]
		if slot == nil || slot.PoolID != pool.ID {
			return nil, types.NewErrorWithStatusCode(model.ErrCredentialSlotPoolMismatch, types.ErrorCodeChannelNoAvailableKey, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		if _, slotErr := parseAllowedModelsJSON(slot.AllowedModels); slotErr != nil {
			logger.LogWarn(context.Background(), common.LogText(
				"credential pool rejected malformed slot allowed_models: pool=%s slot=%s",
				pool.PoolKey, slot.SlotKey,
			))
			return nil, types.NewErrorWithStatusCode(ErrCredentialPoolPolicyInvalid, types.ErrorCodeChannelNoAvailableKey, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
		}
		if version, probeScopes := eligibleActiveVersionForSlot(snap, pool, slot, modelName, origin, now); version != nil {
			candidates = append(candidates, poolSlotCandidate{
				slot:        slot,
				version:     version,
				weight:      max(slot.Weight, 1),
				probeScopes: append(probeScopes, poolProbeScopes...),
			})
		}
	} else {
		slots := snap.SlotsByPoolID[pool.ID]
		for _, slot := range slots {
			if version, probeScopes := eligibleActiveVersionForSlot(snap, pool, slot, modelName, origin, now); version != nil {
				candidates = append(candidates, poolSlotCandidate{
					slot:        slot,
					version:     version,
					weight:      max(slot.Weight, 1),
					probeScopes: append(probeScopes, poolProbeScopes...),
				})
			}
		}
	}

	if len(candidates) == 0 {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool has no healthy eligible candidate: pool=%s channel_id=%d",
			pool.PoolKey, channel.Id,
		))
		return nil, types.NewErrorWithStatusCode(ErrCredentialPoolUnavailable, types.ErrorCodeChannelNoAvailableKey, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}

	// Refuse real selections when the operator HMAC fingerprint key is unset.
	if _, err := secretFingerprintKey(); err != nil {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool selection refused: fingerprint key unavailable: pool=%s error=%s",
			pool.PoolKey, err.Error(),
		))
		return nil, types.NewErrorWithStatusCode(ErrCredentialPoolUnavailable, types.ErrorCodeChannelNoAvailableKey, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}

	// Node-local random-start weighted round-robin without any DB cursor writes.
	ordered := orderWeightedCandidates(pool.PoolKey, modelName, candidates)
	for _, cand := range ordered {
		secret, resolveErr := resolver.Resolve(cand.version.SecretRef)
		if resolveErr != nil {
			logger.LogWarn(context.Background(), common.LogText(
				"credential pool secret resolution failed: pool=%s slot=%s version_id=%d error=%s",
				pool.PoolKey, cand.slot.SlotKey, cand.version.ID, resolveErr.Error(),
			))
			continue
		}
		if fpErr := verifySecretFingerprint(secret, cand.version.SecretFingerprint); fpErr != nil {
			logger.LogWarn(context.Background(), common.LogText(
				"credential pool secret fingerprint verification failed: pool=%s slot=%s version_id=%d error=%s",
				pool.PoolKey, cand.slot.SlotKey, cand.version.ID, fpErr.Error(),
			))
			if errors.Is(fpErr, ErrSecretFingerprintKeyMissing) {
				break
			}
			continue
		}
		if strings.ContainsAny(secret, "\r\n\x00") {
			logger.LogWarn(context.Background(), common.LogText(
				"credential pool resolved invalid multiline secret: pool=%s slot=%s version_id=%d",
				pool.PoolKey, cand.slot.SlotKey, cand.version.ID,
			))
			continue
		}
		// Claim expired-cooldown probes only for the chosen candidate immediately before use.
		if common.CredentialPoolHealthEnforce && len(cand.probeScopes) > 0 {
			if !claimHealthProbes(snap, cand.probeScopes, now) {
				continue
			}
		}
		return &SelectedCredential{
			PoolID:     pool.ID,
			PoolKey:    pool.PoolKey,
			Provider:   pool.Provider,
			SlotID:     cand.slot.ID,
			SlotKey:    cand.slot.SlotKey,
			VersionID:  cand.version.ID,
			AccountRef: cand.slot.AccountRef,
			Origin:     origin,
			Secret:     secret,
		}, nil
	}

	return nil, types.NewErrorWithStatusCode(ErrCredentialPoolUnavailable, types.ErrorCodeChannelNoAvailableKey, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
}

func eligibleActiveVersionForSlot(
	snap *CredentialPoolSnapshot,
	pool *model.CredentialPool,
	slot *model.CredentialSlot,
	modelName string,
	origin string,
	now int64,
) (*model.CredentialVersion, []credentialHealthKey) {
	if slot == nil || slot.State != model.CredentialSlotStateActive || slot.ActiveVersionID <= 0 {
		return nil, nil
	}
	slotAllowedModels, err := parseAllowedModelsJSON(slot.AllowedModels)
	if err != nil {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool skipped slot with malformed allowed_models: pool=%s slot=%s",
			pool.PoolKey, slot.SlotKey,
		))
		return nil, nil
	}
	if !modelAllowedByList(modelName, slotAllowedModels) {
		return nil, nil
	}
	version := snap.VersionsByID[slot.ActiveVersionID]
	if version == nil || version.SlotID != slot.ID || version.State != model.CredentialVersionStateActive {
		return nil, nil
	}
	if strings.TrimSpace(version.SecretFingerprint) == "" {
		return nil, nil
	}
	// Emergency revocation and manual disable are ALWAYS enforced, even in observe mode.
	if isVersionHardBlocked(snap, pool.ID, version.ID, slot.AccountRef) {
		return nil, nil
	}
	if !common.CredentialPoolHealthEnforce {
		return version, nil
	}
	blocked, _, probeScopes := inspectVersionHealthForRequest(snap, pool.ID, version.ID, slot.AccountRef, modelName, origin, pool.Provider, now)
	if blocked {
		return nil, nil
	}
	return version, probeScopes
}

type poolSlotCandidate struct {
	slot        *model.CredentialSlot
	version     *model.CredentialVersion
	weight      int
	probeScopes []credentialHealthKey
}

func orderWeightedCandidates(poolKey, modelName string, candidates []poolSlotCandidate) []poolSlotCandidate {
	if len(candidates) <= 1 {
		return candidates
	}
	// Build a bounded weighted schedule (cap each slot weight at 100 so huge weights do not allocate unboundedly).
	schedule := make([]int, 0, len(candidates)*2)
	for i, c := range candidates {
		w := min(max(c.weight, 1), 100)
		for range w {
			schedule = append(schedule, i)
		}
	}
	cursorKey := poolKey + "|" + modelName
	idx := poolSelectionCursor(cursorKey).Add(1) - 1
	startPos := int(idx % uint64(len(schedule)))
	firstIdx := schedule[startPos]

	ordered := make([]poolSlotCandidate, 0, len(candidates))
	ordered = append(ordered, candidates[firstIdx])
	for i := 1; i < len(candidates); i++ {
		ordered = append(ordered, candidates[(firstIdx+i)%len(candidates)])
	}
	return ordered
}

// ResolveCredentialVersionByID resolves a pinned credential version for an
// existing task's poll, batch poll, download, or origin-task continuation.
// Both active and draining pool/slot/version states remain usable; stale
// snapshots, unbound channels, policy violations, and revoked/retired/missing
// entries fail closed.
func ResolveCredentialVersionByID(channel *model.Channel, versionID int64) (*SelectedCredential, error) {
	return resolveCredentialVersionByIDWithResolver(channel, versionID, DefaultSecretResolver())
}

func resolveCredentialVersionByIDWithResolver(channel *model.Channel, versionID int64, resolver SecretResolver) (*SelectedCredential, error) {
	return resolveCredentialVersionByIDAt(channel, versionID, resolver, common.GetTimestamp())
}

func (s *CredentialPoolSnapshot) lookupVersion(versionID int64) (*model.CredentialVersion, *model.CredentialSlot, *model.CredentialPool) {
	if s == nil {
		return nil, nil, nil
	}
	v := s.VersionsByID[versionID]
	if v == nil {
		return nil, nil, nil
	}
	sl := s.SlotsByID[v.SlotID]
	if sl == nil {
		return v, nil, nil
	}
	return v, sl, s.PoolsByID[sl.PoolID]
}

func resolveCredentialVersionByIDAt(channel *model.Channel, versionID int64, resolver SecretResolver, now int64) (*SelectedCredential, error) {
	if versionID <= 0 {
		return nil, ErrCredentialVersionRevoked
	}
	if channel == nil || !channel.IsPooled() {
		return nil, ErrCredentialPoolOriginDenied
	}
	if channel.FixedSlotID != nil && *channel.FixedSlotID <= 0 {
		return nil, model.ErrCredentialSlotPoolMismatch
	}
	if !isValidTaskChannelRoutingState(channel.RoutingState) {
		return nil, ErrCredentialPoolUnavailable
	}

	snap := CurrentCredentialPoolSnapshot()
	if !snap.isFresh(now) {
		if err := ReloadCredentialPoolSnapshot(context.Background()); err == nil {
			snap = CurrentCredentialPoolSnapshot()
		}
	}
	if !snap.isFresh(now) {
		return nil, ErrCredentialPoolSnapshotStale
	}

	version, slot, pool := snap.lookupVersion(versionID)
	if version == nil || slot == nil || pool == nil {
		if err := ReloadCredentialPoolSnapshot(context.Background()); err == nil {
			snap = CurrentCredentialPoolSnapshot()
			if !snap.isFresh(now) {
				return nil, ErrCredentialPoolSnapshotStale
			}
			version, slot, pool = snap.lookupVersion(versionID)
		}
	}
	if version == nil || slot == nil || pool == nil {
		return nil, ErrCredentialVersionRevoked
	}
	if version.SlotID != slot.ID || slot.PoolID != pool.ID {
		return nil, ErrCredentialVersionRevoked
	}
	if *channel.CredentialPoolID != pool.ID {
		return nil, ErrCredentialPoolOriginDenied
	}
	if channel.FixedSlotID != nil && *channel.FixedSlotID != slot.ID {
		return nil, model.ErrCredentialSlotPoolMismatch
	}

	if pool.Status != model.CredentialPoolStatusActive && pool.Status != model.CredentialPoolStatusDraining {
		return nil, ErrCredentialPoolUnavailable
	}
	if slot.State != model.CredentialSlotStateActive && slot.State != model.CredentialSlotStateDraining {
		return nil, ErrCredentialVersionRevoked
	}
	if version.State != model.CredentialVersionStateActive && version.State != model.CredentialVersionStateDraining {
		return nil, ErrCredentialVersionRevoked
	}
	if !isSupportedPoolAuthMode(pool.AuthMode) {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool task resolution rejected unsupported auth_mode: pool=%s auth_mode=%q",
			pool.PoolKey, pool.AuthMode,
		))
		return nil, ErrCredentialPoolAuthModeUnsupported
	}

	allowedOrigins, err := parseAllowedOriginsJSON(pool.AllowedOrigins)
	if err != nil {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool task resolution rejected malformed allowed_origins: pool=%s",
			pool.PoolKey,
		))
		return nil, ErrCredentialPoolOriginDenied
	}
	allowedTypes, err := parseAllowedChannelTypesJSON(pool.AllowedChannelTypes)
	if err != nil {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool task resolution rejected malformed allowed_channel_types: pool=%s",
			pool.PoolKey,
		))
		return nil, ErrCredentialPoolPolicyInvalid
	}
	if _, err := parseAllowedModelsJSON(pool.AllowedModels); err != nil {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool task resolution rejected malformed allowed_models: pool=%s",
			pool.PoolKey,
		))
		return nil, ErrCredentialPoolPolicyInvalid
	}
	if _, err := parseAllowedModelsJSON(slot.AllowedModels); err != nil {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool task resolution rejected malformed slot allowed_models: pool=%s slot=%s",
			pool.PoolKey, slot.SlotKey,
		))
		return nil, ErrCredentialPoolPolicyInvalid
	}
	if len(allowedTypes) > 0 && !slices.Contains(allowedTypes, channel.Type) {
		return nil, ErrCredentialPoolPolicyInvalid
	}
	origin, ok := OriginMatchesAllowed(channelEffectiveBaseURL(channel), allowedOrigins)
	if !ok {
		return nil, ErrCredentialPoolOriginDenied
	}

	if isVersionHardBlocked(snap, pool.ID, version.ID, slot.AccountRef) {
		return nil, ErrCredentialVersionRevoked
	}

	if _, err := secretFingerprintKey(); err != nil {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool task resolution refused: fingerprint key unavailable: pool=%s version_id=%d",
			pool.PoolKey, version.ID,
		))
		return nil, ErrCredentialPoolUnavailable
	}

	secret, err := resolver.Resolve(version.SecretRef)
	if err != nil {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool task secret resolution failed: pool=%s slot=%s version_id=%d error=%s",
			pool.PoolKey, slot.SlotKey, version.ID, err.Error(),
		))
		return nil, ErrCredentialPoolUnavailable
	}
	if fpErr := verifySecretFingerprint(secret, version.SecretFingerprint); fpErr != nil {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool task secret fingerprint verification failed: pool=%s slot=%s version_id=%d error=%s",
			pool.PoolKey, slot.SlotKey, version.ID, fpErr.Error(),
		))
		return nil, ErrCredentialVersionRevoked
	}
	if strings.ContainsAny(secret, "\r\n\x00") {
		logger.LogWarn(context.Background(), common.LogText(
			"credential pool task resolved invalid multiline secret: pool=%s slot=%s version_id=%d",
			pool.PoolKey, slot.SlotKey, version.ID,
		))
		return nil, ErrSecretRefInvalid
	}
	return &SelectedCredential{
		PoolID:     pool.ID,
		PoolKey:    pool.PoolKey,
		Provider:   pool.Provider,
		SlotID:     slot.ID,
		SlotKey:    slot.SlotKey,
		VersionID:  version.ID,
		AccountRef: slot.AccountRef,
		Origin:     origin,
		Secret:     secret,
	}, nil
}

// ResolveTaskCredential is the single entry point for single-task polling,
// batch polling, realtime fetch, and authenticated artifact downloads.
// For pooled tasks and pooled channels it strictly resolves by
// task.CredentialVersionID and never falls back to legacy keys even when the
// pool feature flag is off. Direct channels preserve dynamic plugin and
// service-account formats while rejecting raw multiline static keys.
func ResolveTaskCredential(channel *model.Channel, task *model.Task) (string, *SelectedCredential, error) {
	if task == nil || channel == nil {
		return "", nil, errors.New("channel and task are required")
	}
	if channel.CredentialPoolID != nil && *channel.CredentialPoolID <= 0 {
		return "", nil, ErrCredentialPoolUnavailable
	}
	if task.CredentialVersionID < 0 || task.PrivateData.CredentialPoolID < 0 || task.PrivateData.CredentialSlotID < 0 {
		return "", nil, ErrCredentialTaskMismatch
	}

	taskHasPoolMetadata := task.CredentialVersionID > 0 ||
		task.PrivateData.CredentialPoolID > 0 ||
		task.PrivateData.CredentialSlotID > 0 ||
		strings.TrimSpace(task.PrivateData.CredentialAccountRef) != ""

	if channel.IsPooled() || taskHasPoolMetadata {
		if channel.Id <= 0 || task.ChannelId != channel.Id {
			return "", nil, ErrCredentialTaskMismatch
		}
		if !channel.IsPooled() {
			return "", nil, ErrCredentialTaskMismatch
		}
		if task.CredentialVersionID <= 0 {
			return "", nil, fmt.Errorf("%w: task %s on pooled channel #%d", ErrPooledTaskMissingVersion, task.TaskID, channel.Id)
		}
		selected, err := ResolveCredentialVersionByID(channel, task.CredentialVersionID)
		if err != nil {
			return "", nil, err
		}
		if task.PrivateData.CredentialPoolID > 0 && task.PrivateData.CredentialPoolID != selected.PoolID {
			return "", nil, ErrCredentialTaskMismatch
		}
		if task.PrivateData.CredentialSlotID > 0 && task.PrivateData.CredentialSlotID != selected.SlotID {
			return "", nil, ErrCredentialTaskMismatch
		}
		if acct := strings.TrimSpace(task.PrivateData.CredentialAccountRef); acct != "" && acct != selected.AccountRef {
			return "", nil, ErrCredentialTaskMismatch
		}
		if strings.ContainsAny(selected.Secret, "\r\n\x00") {
			return "", nil, ErrSecretRefInvalid
		}
		return selected.Secret, selected, nil
	}

	// Direct non-pooled channel path.
	if task.ChannelId > 0 && channel.Id > 0 && task.ChannelId != channel.Id {
		return "", nil, ErrCredentialTaskMismatch
	}
	hasPrivateKey := task.PrivateData.Key != ""
	key := channel.Key
	if hasPrivateKey {
		key = task.PrivateData.Key
	}
	if isDynamicPluginCredentialKey(channel.Type, key) || isServiceAccountJSONKey(key) {
		return key, nil, nil
	}
	if !hasPrivateKey && channel.ChannelInfo.IsMultiKey {
		return "", nil, errors.New("multi-key direct channel task is missing bound credential")
	}
	if strings.ContainsAny(key, "\r\n\x00") {
		return "", nil, errors.New("direct static task credential must be single-line without control characters")
	}
	return key, nil, nil
}

// ResolveChannelManagementCredential resolves a single credential for
// management operations (model sync, balance check, test) on a pooled channel.
// Pooled channels always fail closed when CREDENTIAL_POOL_ENABLED is false and
// never fall back to legacy keys. Direct channels use channel.GetNextEnabledKey().
func ResolveChannelManagementCredential(channel *model.Channel, modelName string) (string, *SelectedCredential, error) {
	if channel == nil {
		return "", nil, errors.New("channel is nil")
	}
	if channel.CredentialPoolID != nil {
		if !channel.IsPooled() || !common.CredentialPoolEnabled {
			return "", nil, ErrCredentialPoolUnavailable
		}
		selected, apiErr := SelectCredentialForChannel(channel, modelName)
		if apiErr != nil {
			return "", nil, apiErr
		}
		return selected.Secret, selected, nil
	}
	key, _, apiErr := channel.GetNextEnabledKey()
	if apiErr != nil {
		return "", nil, apiErr
	}
	return key, nil, nil
}
