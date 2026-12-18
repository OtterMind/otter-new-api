package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// CredentialHealthDecision describes the scoped action decided for an upstream
// failure on a pooled channel.
type CredentialHealthDecision struct {
	Apply           bool
	ScopeType       string
	ScopeID         string
	VersionID       int64
	State           string
	Reason          string
	CooldownSeconds int64
	RetryAfterUsed  bool
}

const (
	defaultAuthSuspendSeconds      int64 = 300
	defaultModelForbiddenSeconds   int64 = 180
	defaultRateLimitBackoffSeconds int64 = 30
	defaultBalanceSuspendSeconds   int64 = 600
	defaultTransientOriginSeconds  int64 = 20
	maxRateLimitBackoffSeconds     int64 = 600
	defaultProbeLeaseSeconds       int64 = 30
	maxHealthScopeIDLen                  = 128
)

func localNodeName() string {
	if name := strings.TrimSpace(common.NodeName); name != "" {
		return name
	}
	return "local-node"
}

func boundedHealthScopeID(prefix, raw string) string {
	if len(raw) <= maxHealthScopeIDLen {
		return raw
	}
	sum := sha256.Sum256([]byte(raw))
	return fmt.Sprintf("%s:h:%s", prefix, hex.EncodeToString(sum[:24]))
}

func poolAccountScopeID(poolID int64, accountRef string) string {
	accountRef = strings.TrimSpace(accountRef)
	if poolID <= 0 || accountRef == "" {
		return ""
	}
	prefix := fmt.Sprintf("p%d:a", poolID)
	return boundedHealthScopeID(prefix, fmt.Sprintf("%s:%s", prefix, accountRef))
}

func poolAccountModelScopeID(poolID int64, accountRef, modelName string) string {
	accountRef = strings.TrimSpace(accountRef)
	modelName = strings.TrimSpace(modelName)
	if poolID <= 0 || accountRef == "" || modelName == "" {
		return ""
	}
	prefix := fmt.Sprintf("p%d:am", poolID)
	raw := fmt.Sprintf("%s:%d:%s:%s", prefix, len(accountRef), accountRef, modelName)
	return boundedHealthScopeID(prefix, raw)
}

func versionModelScopeID(modelName string) string {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return ""
	}
	return boundedHealthScopeID("vm", modelName)
}

func isHealthRecordHardBlocked(h *model.CredentialHealth) bool {
	if h == nil {
		return false
	}
	return h.State == model.CredentialHealthStateRevoked ||
		h.Reason == model.CredentialHealthReasonManualDisable ||
		h.Reason == model.CredentialHealthReasonEmergencyRevoke
}

func storeLocalCredentialHealth(entry *model.CredentialHealth) {
	if entry == nil {
		return
	}
	copied := *entry
	key := credentialHealthKey{
		VersionID: copied.VersionID,
		ScopeType: copied.ScopeType,
		ScopeID:   copied.ScopeID,
	}
	if existingVal, ok := credentialPoolLocalHealth.Load(key); ok {
		existing := existingVal.(*model.CredentialHealth)
		if existing != nil && (existing.Revision > copied.Revision ||
			(existing.Revision == copied.Revision && existing.UpdatedAt > copied.UpdatedAt)) {
			return
		}
	}
	credentialPoolLocalHealth.Store(key, &copied)
}

func isVersionHardBlocked(snap *CredentialPoolSnapshot, poolID int64, versionID int64, accountRef string) bool {
	if isHealthRecordHardBlocked(snap.effectiveHealth(versionID, model.CredentialHealthScopeVersion, "")) {
		return true
	}
	if acctScope := poolAccountScopeID(poolID, accountRef); acctScope != "" {
		if isHealthRecordHardBlocked(snap.effectiveHealth(0, model.CredentialHealthScopeAccount, acctScope)) {
			return true
		}
	}
	return false
}

func inspectScopeHealth(snap *CredentialPoolSnapshot, versionID int64, scopeType, scopeID string, now int64) (blocked bool, reason string, needsProbe bool) {
	h := snap.effectiveHealth(versionID, scopeType, scopeID)
	if h == nil || h.State == model.CredentialHealthStateHealthy {
		return false, "", false
	}
	if isHealthRecordHardBlocked(h) {
		return true, h.Reason, false
	}
	switch h.State {
	case model.CredentialHealthStateSuspended:
		if h.UntilAt <= 0 || h.UntilAt > now {
			return true, h.Reason, false
		}
		return false, "", false
	case model.CredentialHealthStateCooldown:
		if h.UntilAt <= 0 || h.UntilAt > now {
			return true, h.Reason, false
		}
		// Cooldown expired: allow at most one node at a time to probe after real DB claim.
		if h.ProbeClaimedUntil > now && h.ProbeClaimedBy != "" && h.ProbeClaimedBy != localNodeName() {
			return true, h.Reason, false
		}
		return false, "", true
	default:
		return true, h.Reason, false
	}
}

func inspectVersionHealthForRequest(
	snap *CredentialPoolSnapshot,
	poolID int64,
	versionID int64,
	accountRef string,
	modelName string,
	origin string,
	provider string,
	now int64,
) (bool, string, []credentialHealthKey) {
	checks := []credentialHealthKey{
		{VersionID: versionID, ScopeType: model.CredentialHealthScopeVersion, ScopeID: ""},
		{VersionID: versionID, ScopeType: model.CredentialHealthScopeVersionModel, ScopeID: versionModelScopeID(modelName)},
		{VersionID: 0, ScopeType: model.CredentialHealthScopeAccount, ScopeID: poolAccountScopeID(poolID, accountRef)},
		{VersionID: 0, ScopeType: model.CredentialHealthScopeAccountModel, ScopeID: poolAccountModelScopeID(poolID, accountRef, modelName)},
		{VersionID: 0, ScopeType: model.CredentialHealthScopeOrigin, ScopeID: strings.TrimSpace(origin)},
		{VersionID: 0, ScopeType: model.CredentialHealthScopeProvider, ScopeID: strings.TrimSpace(provider)},
	}
	var probeScopes []credentialHealthKey
	for _, check := range checks {
		if check.ScopeType != model.CredentialHealthScopeVersion && check.ScopeID == "" {
			continue
		}
		blocked, reason, needsProbe := inspectScopeHealth(snap, check.VersionID, check.ScopeType, check.ScopeID, now)
		if blocked {
			return true, reason, nil
		}
		if needsProbe {
			probeScopes = append(probeScopes, check)
		}
	}
	return false, "", probeScopes
}

func claimHealthProbes(snap *CredentialPoolSnapshot, scopes []credentialHealthKey, now int64) bool {
	if len(scopes) == 0 || !common.CredentialPoolHealthEnforce {
		return true
	}
	nodeName := localNodeName()
	seen := make(map[credentialHealthKey]struct{}, len(scopes))
	anyClaimed := false
	for _, scope := range scopes {
		if _, dup := seen[scope]; dup {
			continue
		}
		seen[scope] = struct{}{}
		claimed, err := model.ClaimCredentialHealthProbe(scope.VersionID, scope.ScopeType, scope.ScopeID, nodeName, defaultProbeLeaseSeconds)
		if err != nil {
			logger.LogWarn(context.Background(), common.LogText(
				"credential_pool_health probe claim failed: version_id=%d scope_type=%s error=%v",
				scope.VersionID, scope.ScopeType, err,
			))
			if anyClaimed {
				model.BumpSyncTopic(model.SyncTopicCredentialPools)
			}
			return false
		}
		if !claimed {
			if anyClaimed {
				model.BumpSyncTopic(model.SyncTopicCredentialPools)
			}
			return false
		}
		anyClaimed = true
		var fresh model.CredentialHealth
		if model.DB != nil && model.DB.Where(
			"version_id = ? AND scope_type = ? AND scope_id = ?",
			scope.VersionID, scope.ScopeType, scope.ScopeID,
		).First(&fresh).Error == nil {
			storeLocalCredentialHealth(&fresh)
		} else {
			var updated model.CredentialHealth
			if cur := snap.effectiveHealth(scope.VersionID, scope.ScopeType, scope.ScopeID); cur != nil {
				updated = *cur
				updated.Revision++
			} else {
				updated = model.CredentialHealth{
					VersionID: scope.VersionID,
					ScopeType: scope.ScopeType,
					ScopeID:   scope.ScopeID,
					State:     model.CredentialHealthStateCooldown,
					Revision:  1,
				}
			}
			updated.ProbeClaimedBy = nodeName
			updated.ProbeClaimedUntil = now + defaultProbeLeaseSeconds
			updated.UpdatedAt = now
			storeLocalCredentialHealth(&updated)
		}
	}
	if anyClaimed {
		model.BumpSyncTopic(model.SyncTopicCredentialPools)
	}
	return true
}

func isExplicitCredentialAuthError(status int, code, msg string) bool {
	if containsAny(msg,
		"clock skew", "timestamp expired", "timestamp",
		"missing header", "malformed header", "invalid header",
		"proxy", "signature",
		"content", "policy", "moderation", "safety",
		"model_not_found", "permission denied for model",
	) {
		return false
	}
	switch code {
	case "invalid_api_key", "api_key_invalid", "api_key_revoked", "expired_api_key", "invalid_auth":
		return true
	case "authentication_error":
		if status == http.StatusUnauthorized {
			return true
		}
	}
	if containsAny(msg,
		"invalid_api_key", "incorrect api key", "invalid api key",
		"api key invalid", "api key is invalid", "api key not valid",
		"api key revoked", "api key expired", "api key disabled",
		"invalid x-api-key", "invalid api-key", "invalid bearer token",
		"credential revoked", "token revoked", "invalid authentication credentials",
		"account_deactivated",
	) {
		return true
	}
	return status == http.StatusUnauthorized &&
		containsAny(msg, "invalid authentication", "authentication failed", "invalid token", "invalid credential")
}

func isExplicitModelForbiddenError(status int, code, msg string) bool {
	if containsAny(msg,
		"content", "policy", "moderation", "safety", "user permission",
		"cloudflare", "waf", "captcha",
		"region", "country", "territory", "geo", "ip address",
		"unsupported_country_region_territory",
	) {
		return false
	}
	switch code {
	case "model_not_found", "model_access_denied", "model_forbidden":
		return true
	}
	return containsAny(msg,
		"model_not_found",
		"access denied for model",
		"not authorized to access model",
		"permission denied for model",
		"does not have access to model",
		"do not have access to the model",
		"not allowed to access model",
		"not allowed to use model",
		"model is not allowed",
		"not authorized for model",
	)
}

func isProvenPreConnectTransportError(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr != nil {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr != nil {
		return opErr.Op == "dial"
	}
	msg := strings.ToLower(err.Error())
	if containsAny(msg, "read tcp", "write tcp", "eof", "connection reset", "broken pipe", "header timeout", "client.timeout", "context deadline", "context canceled") {
		return false
	}
	if containsAny(msg, "connection refused", "no such host") {
		return true
	}
	return strings.Contains(msg, "dial tcp") && !containsAny(msg, "read ", "write ", "timeout")
}

func isPaidGenerationContext(c *gin.Context) bool {
	if c == nil {
		return false
	}
	if strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyTaskOperationID)) != "" ||
		strings.TrimSpace(c.GetString("task_plugin_key")) != "" {
		return true
	}
	relayMode := c.GetInt("relay_mode")
	if relayMode == relayconstant.RelayModeUnknown && c.Request != nil && c.Request.URL != nil {
		relayMode = relayconstant.Path2RelayMode(c.Request.URL.Path)
	}
	switch relayMode {
	case relayconstant.RelayModeImagesGenerations,
		relayconstant.RelayModeImagesEdits,
		relayconstant.RelayModeVideoSubmit,
		relayconstant.RelayModeAudioSpeech,
		relayconstant.RelayModeAudioTranscription,
		relayconstant.RelayModeAudioTranslation,
		relayconstant.RelayModeMidjourneyImagine,
		relayconstant.RelayModeMidjourneyDescribe,
		relayconstant.RelayModeMidjourneyBlend,
		relayconstant.RelayModeMidjourneyChange,
		relayconstant.RelayModeMidjourneySimpleChange,
		relayconstant.RelayModeMidjourneyAction,
		relayconstant.RelayModeMidjourneyModal,
		relayconstant.RelayModeMidjourneyShorten,
		relayconstant.RelayModeSwapFace,
		relayconstant.RelayModeMidjourneyUpload,
		relayconstant.RelayModeMidjourneyVideo,
		relayconstant.RelayModeMidjourneyEdits:
		return true
	}
	if c.Request != nil && c.Request.URL != nil {
		path := strings.ToLower(strings.TrimSpace(c.Request.URL.Path))
		if strings.HasPrefix(path, "/v1/images/") ||
			strings.HasPrefix(path, "/v1/videos") ||
			strings.HasPrefix(path, "/v1/audio/") ||
			strings.HasPrefix(path, "/v1/batches") ||
			strings.HasPrefix(path, "/mj") ||
			strings.HasPrefix(path, "/suno") ||
			strings.HasPrefix(path, "/kling") ||
			strings.HasPrefix(path, "/vidu") ||
			strings.HasPrefix(path, "/jimeng") ||
			strings.HasPrefix(path, "/sora") {
			return true
		}
	}
	return false
}

// ClassifyPooledError maps an upstream failure on a pooled channel to its
// minimal fault domain according to the credential pool health policy.
func ClassifyPooledError(
	err *types.NewAPIError,
	respHeader http.Header,
	versionID int64,
	accountRef string,
	modelName string,
	origin string,
) CredentialHealthDecision {
	if err == nil {
		return CredentialHealthDecision{}
	}
	// Never penalize upstream keys for local gateway errors or client cancellation.
	source := RelayErrorSource(err)
	if source == "local" || errors.Is(err, context.Canceled) {
		return CredentialHealthDecision{}
	}
	msg := strings.ToLower(err.Error())
	code := strings.ToLower(string(err.GetErrorCode()))
	status := err.StatusCode

	// Input validation, content moderation, and client policy rejections never penalize keys.
	if status == http.StatusBadRequest || status == http.StatusUnprocessableEntity ||
		containsAny(msg, "content_filter", "content_policy", "moderation", "safety", "inappropriate", "invalid_request_error", "context_length_exceeded") {
		return CredentialHealthDecision{}
	}

	// Explicit insufficient balance / quota exhausted -> version scope only
	// (never escalate automatically to unverified account scope).
	if status == http.StatusPaymentRequired ||
		containsAny(msg, "insufficient_balance", "insufficient balance", "arrears", "overdue", "account balance", "credit balance is too low", "quota exceeded for account", "insufficient_quota") {
		if versionID <= 0 {
			return CredentialHealthDecision{}
		}
		return CredentialHealthDecision{
			Apply:           true,
			ScopeType:       model.CredentialHealthScopeVersion,
			ScopeID:         "",
			VersionID:       versionID,
			State:           model.CredentialHealthStateSuspended,
			Reason:          model.CredentialHealthReasonInsufficientBalance,
			CooldownSeconds: defaultBalanceSuspendSeconds,
		}
	}

	// Explicit credential invalid / revoked -> version scope (avoid blanket 401).
	if isExplicitCredentialAuthError(status, code, msg) {
		if versionID <= 0 {
			return CredentialHealthDecision{}
		}
		return CredentialHealthDecision{
			Apply:           true,
			ScopeType:       model.CredentialHealthScopeVersion,
			ScopeID:         "",
			VersionID:       versionID,
			State:           model.CredentialHealthStateSuspended,
			Reason:          model.CredentialHealthReasonAuthInvalid,
			CooldownSeconds: defaultAuthSuspendSeconds,
		}
	}

	// Explicit single-model access denial -> isolate (version, model) only (avoid blanket 403).
	if isExplicitModelForbiddenError(status, code, msg) {
		modelScope := versionModelScopeID(modelName)
		if versionID <= 0 || modelScope == "" {
			return CredentialHealthDecision{}
		}
		return CredentialHealthDecision{
			Apply:           true,
			ScopeType:       model.CredentialHealthScopeVersionModel,
			ScopeID:         modelScope,
			VersionID:       versionID,
			State:           model.CredentialHealthStateCooldown,
			Reason:          model.CredentialHealthReasonModelForbidden,
			CooldownSeconds: defaultModelForbiddenSeconds,
		}
	}

	// 429 rate limit -> respect Retry-After with bounded jitter; isolate minimal version/model fault domain
	// without automatically escalating to unverified account scope.
	if status == http.StatusTooManyRequests || code == "rate_limit_exceeded" || containsAny(msg, "rate limit", "too many requests", "throttl") {
		if versionID <= 0 {
			return CredentialHealthDecision{}
		}
		backoff, fromHeader := parseRetryAfterSeconds(respHeader)
		if !fromHeader {
			backoff = defaultRateLimitBackoffSeconds
		}
		backoff = addBackoffJitter(backoff)
		if modelScope := versionModelScopeID(modelName); modelScope != "" && containsAny(msg, "model") {
			return CredentialHealthDecision{
				Apply:           true,
				ScopeType:       model.CredentialHealthScopeVersionModel,
				ScopeID:         modelScope,
				VersionID:       versionID,
				State:           model.CredentialHealthStateCooldown,
				Reason:          model.CredentialHealthReasonRateLimited,
				CooldownSeconds: backoff,
				RetryAfterUsed:  fromHeader,
			}
		}
		return CredentialHealthDecision{
			Apply:           true,
			ScopeType:       model.CredentialHealthScopeVersion,
			ScopeID:         "",
			VersionID:       versionID,
			State:           model.CredentialHealthStateCooldown,
			Reason:          model.CredentialHealthReasonRateLimited,
			CooldownSeconds: backoff,
			RetryAfterUsed:  fromHeader,
		}
	}

	// Upstream connectivity / 502 / 503 / 504 / timeout -> short origin-scoped backoff, never permanent key ban.
	var netErr net.Error
	isTransportFailure := source == "transport" && (status == 0 ||
		errors.As(err, &netErr) ||
		containsAny(msg, "connection refused", "connection reset", "dial tcp", "i/o timeout", "tls handshake timeout", "eof", "no such host"))
	if status == http.StatusBadGateway || status == http.StatusServiceUnavailable ||
		status == http.StatusGatewayTimeout || isTransportFailure {
		canonicalOrigin, originErr := CanonicalOrigin(origin)
		if originErr != nil || canonicalOrigin == "" {
			return CredentialHealthDecision{}
		}
		return CredentialHealthDecision{
			Apply:           true,
			ScopeType:       model.CredentialHealthScopeOrigin,
			ScopeID:         canonicalOrigin,
			VersionID:       0,
			State:           model.CredentialHealthStateCooldown,
			Reason:          model.CredentialHealthReasonUpstreamUnavailable,
			CooldownSeconds: addBackoffJitter(defaultTransientOriginSeconds),
		}
	}

	return CredentialHealthDecision{}
}

// RecordPooledChannelError observes (and, when CREDENTIAL_POOL_HEALTH_ENFORCE=true,
// enforces) scoped health updates for pooled channels without triggering legacy
// whole-channel auto-disable.
func RecordPooledChannelError(
	c *gin.Context,
	channelID int,
	poolID int64,
	slotID int64,
	versionID int64,
	accountRef string,
	modelName string,
	origin string,
	err *types.NewAPIError,
) CredentialHealthDecision {
	decision := ClassifyPooledError(err, nil, versionID, accountRef, modelName, origin)
	if !decision.Apply {
		return decision
	}
	switch decision.ScopeType {
	case model.CredentialHealthScopeAccount:
		decision.ScopeID = poolAccountScopeID(poolID, decision.ScopeID)
		if decision.ScopeID == "" {
			decision.Apply = false
			return decision
		}
	case model.CredentialHealthScopeAccountModel:
		decision.ScopeID = poolAccountModelScopeID(poolID, accountRef, modelName)
		if decision.ScopeID == "" {
			decision.Apply = false
			return decision
		}
	}
	enforce := common.CredentialPoolHealthEnforce
	logger.LogWarn(c, common.LogText(
		"credential_pool_health event=decision enforce=%t channel_id=%d pool_id=%d slot_id=%d version_id=%d scope_type=%s scope_id=%q state=%s reason=%s cooldown_s=%d",
		enforce, channelID, poolID, slotID, decision.VersionID, decision.ScopeType, decision.ScopeID, decision.State, decision.Reason, decision.CooldownSeconds,
	))
	if !enforce {
		return decision
	}
	untilAt := int64(0)
	if decision.CooldownSeconds > 0 {
		untilAt = common.GetTimestamp() + decision.CooldownSeconds
	}
	saved, dbErr := model.UpsertCredentialHealth(decision.VersionID, decision.ScopeType, decision.ScopeID, decision.State, decision.Reason, untilAt, false)
	if dbErr != nil {
		logger.LogWarn(c, common.LogText("credential_pool_health persist failed: %v", dbErr))
		return decision
	}
	if saved != nil {
		storeLocalCredentialHealth(saved)
		model.BumpSyncTopic(model.SyncTopicCredentialPools)
	}
	return decision
}

// RecordPooledChannelSuccess clears an expired automatic cooldown on the used
// scopes after a successful request or probe, using revision-checked CAS updates
// so late successes never clear newer faults. Manual disables and emergency
// revocations are never cleared automatically.
func RecordPooledChannelSuccess(versionID int64, modelName string) {
	if versionID <= 0 || !common.CredentialPoolHealthEnforce || model.DB == nil {
		return
	}
	snap := CurrentCredentialPoolSnapshot()
	if snap == nil {
		return
	}
	now := common.GetTimestamp()
	nodeName := localNodeName()

	scopes := []credentialHealthKey{
		{VersionID: versionID, ScopeType: model.CredentialHealthScopeVersion, ScopeID: ""},
	}
	if vm := versionModelScopeID(modelName); vm != "" {
		scopes = append(scopes, credentialHealthKey{
			VersionID: versionID,
			ScopeType: model.CredentialHealthScopeVersionModel,
			ScopeID:   vm,
		})
	}
	if ver := snap.VersionsByID[versionID]; ver != nil {
		if slot := snap.SlotsByID[ver.SlotID]; slot != nil {
			if pool := snap.PoolsByID[slot.PoolID]; pool != nil {
				if acct := poolAccountScopeID(pool.ID, slot.AccountRef); acct != "" {
					scopes = append(scopes, credentialHealthKey{
						VersionID: 0,
						ScopeType: model.CredentialHealthScopeAccount,
						ScopeID:   acct,
					})
				}
				if acctModel := poolAccountModelScopeID(pool.ID, slot.AccountRef, modelName); acctModel != "" {
					scopes = append(scopes, credentialHealthKey{
						VersionID: 0,
						ScopeType: model.CredentialHealthScopeAccountModel,
						ScopeID:   acctModel,
					})
				}
				if prov := strings.TrimSpace(pool.Provider); prov != "" {
					scopes = append(scopes, credentialHealthKey{
						VersionID: 0,
						ScopeType: model.CredentialHealthScopeProvider,
						ScopeID:   prov,
					})
				}
			}
		}
	}

	for _, scope := range scopes {
		h := snap.effectiveHealth(scope.VersionID, scope.ScopeType, scope.ScopeID)
		if h == nil || h.State == model.CredentialHealthStateHealthy || isHealthRecordHardBlocked(h) {
			continue
		}
		if (h.State != model.CredentialHealthStateCooldown && h.State != model.CredentialHealthStateSuspended) ||
			h.UntilAt <= 0 || h.UntilAt > now {
			continue
		}
		if h.State == model.CredentialHealthStateCooldown &&
			h.ProbeClaimedBy != "" && h.ProbeClaimedUntil > now && h.ProbeClaimedBy != nodeName {
			continue
		}

		expectedRev := h.Revision
		cleared := false
		var latest *model.CredentialHealth
		txErr := model.DB.Transaction(func(tx *gorm.DB) error {
			res := tx.Model(&model.CredentialHealth{}).
				Where(
					"version_id = ? AND scope_type = ? AND scope_id = ? AND revision = ? AND state IN ? AND until_at > 0 AND until_at <= ? AND reason NOT IN ? AND (probe_claimed_by = '' OR probe_claimed_by = ? OR probe_claimed_until <= ?)",
					scope.VersionID, scope.ScopeType, scope.ScopeID, expectedRev,
					[]string{model.CredentialHealthStateCooldown, model.CredentialHealthStateSuspended},
					now,
					[]string{model.CredentialHealthReasonManualDisable, model.CredentialHealthReasonEmergencyRevoke},
					nodeName, now,
				).
				Updates(map[string]any{
					"state":               model.CredentialHealthStateHealthy,
					"reason":              "",
					"failure_count":       0,
					"until_at":            int64(0),
					"probe_claimed_by":    "",
					"probe_claimed_until": int64(0),
					"revision":            expectedRev + 1,
					"updated_at":          now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected > 0 {
				cleared = true
				return model.BumpSyncTopicTx(tx, model.SyncTopicCredentialPools)
			}
			var current model.CredentialHealth
			if findErr := tx.Where("version_id = ? AND scope_type = ? AND scope_id = ?", scope.VersionID, scope.ScopeType, scope.ScopeID).First(&current).Error; findErr == nil {
				latest = &current
			}
			return nil
		})
		if txErr != nil {
			continue
		}
		if cleared {
			updated := *h
			updated.State = model.CredentialHealthStateHealthy
			updated.Reason = ""
			updated.FailureCount = 0
			updated.UntilAt = 0
			updated.ProbeClaimedBy = ""
			updated.ProbeClaimedUntil = 0
			updated.Revision = expectedRev + 1
			updated.UpdatedAt = now
			storeLocalCredentialHealth(&updated)
		} else if latest != nil {
			storeLocalCredentialHealth(latest)
		}
	}
}

// ShouldAllowPooledSafeRetry decides whether a pooled channel request may make
// at most one additional safe attempt. Paid generation tasks are never replayed;
// ordinary chat requests may retry once only when CREDENTIAL_POOL_SAFE_RETRY_ENABLED
// is true, no response bytes were written, and the failure proves non-acceptance.
func ShouldAllowPooledSafeRetry(c *gin.Context, err *types.NewAPIError, isPaidGeneration bool, attempts int) bool {
	if !common.CredentialPoolSafeRetryEnabled || isPaidGeneration || isPaidGenerationContext(c) || err == nil || attempts < 0 || attempts >= 2 {
		return false
	}
	if types.IsSkipRetryError(err) {
		return false
	}
	if c != nil && c.Writer != nil && c.Writer.Written() {
		return false
	}
	if c != nil && c.Request != nil && c.Request.Context() != nil && c.Request.Context().Err() != nil {
		return false
	}
	source := RelayErrorSource(err)
	if source == "local" || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if source == "transport" {
		return isProvenPreConnectTransportError(err)
	}
	if source != "upstream" {
		return false
	}
	msg := strings.ToLower(err.Error())
	code := strings.ToLower(string(err.GetErrorCode()))
	if containsAny(msg, "content_filter", "content_policy", "moderation", "safety", "inappropriate", "invalid_request_error", "context_length_exceeded") {
		return false
	}
	switch err.StatusCode {
	case http.StatusTooManyRequests:
		return true
	case http.StatusUnauthorized:
		return isExplicitCredentialAuthError(err.StatusCode, code, msg)
	case http.StatusForbidden:
		return isExplicitModelForbiddenError(err.StatusCode, code, msg)
	default:
		return false
	}
}

func parseRetryAfterSeconds(header http.Header) (int64, bool) {
	if header == nil {
		return 0, false
	}
	val := strings.TrimSpace(header.Get("Retry-After"))
	if val == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(val, 10, 64); err == nil && secs > 0 {
		return min(secs, maxRateLimitBackoffSeconds), true
	}
	if when, err := http.ParseTime(val); err == nil {
		secs := int64(time.Until(when).Seconds())
		if secs > 0 {
			return min(secs, maxRateLimitBackoffSeconds), true
		}
	}
	return 0, false
}

func addBackoffJitter(seconds int64) int64 {
	if seconds <= 0 {
		return 1
	}
	maxJitter := max(seconds/4, 1)
	return min(seconds+int64(rand.Int64N(maxJitter+1)), maxRateLimitBackoffSeconds)
}

func containsAny(haystack string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}
