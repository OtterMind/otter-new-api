package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const (
	testCredentialPoolPGDSNEnv = "TEST_CREDENTIAL_POOL_POSTGRES_DSN"
	testFingerprintHMACKey     = "test-credential-pool-hmac-key-0123456789abcdef"
)

func withPostgresSearchPath(dsn, schema string) string {
	trimmed := strings.TrimSpace(dsn)
	if strings.HasPrefix(trimmed, "postgres://") || strings.HasPrefix(trimmed, "postgresql://") {
		parsed, err := url.Parse(trimmed)
		if err == nil {
			q := parsed.Query()
			q.Set("search_path", schema)
			parsed.RawQuery = q.Encode()
			return parsed.String()
		}
	}
	parts := strings.Fields(trimmed)
	filtered := make([]string, 0, len(parts)+1)
	for _, p := range parts {
		if strings.HasPrefix(strings.ToLower(p), "search_path=") {
			continue
		}
		filtered = append(filtered, p)
	}
	filtered = append(filtered, "search_path="+schema)
	return strings.Join(filtered, " ")
}

func generateTestPGSchema(t *testing.T) string {
	t.Helper()
	var buf [8]byte
	_, err := rand.Read(buf[:])
	require.NoError(t, err)
	return "credpool_svc_" + hex.EncodeToString(buf[:])
}

func setupCredentialPoolTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	baseDSN := strings.TrimSpace(os.Getenv(testCredentialPoolPGDSNEnv))
	if baseDSN == "" {
		t.Skipf("%s is not set; skipping PostgreSQL credential pool test", testCredentialPoolPGDSNEnv)
	}

	t.Setenv(common.CredentialPoolFingerprintKeyEnv, testFingerprintHMACKey)

	adminDB, err := gorm.Open(postgres.New(postgres.Config{
		DSN:                  baseDSN,
		PreferSimpleProtocol: true,
	}), &gorm.Config{})
	require.NoError(t, err)

	schema := generateTestPGSchema(t)
	require.NoError(t, adminDB.Exec(fmt.Sprintf(`CREATE SCHEMA "%s"`, schema)).Error)

	origDB := model.DB
	origLogDB := model.LOG_DB
	origMainType := common.MainDatabaseType()
	origLogType := common.LogDatabaseType()
	origEnabled := common.CredentialPoolEnabled
	origReliability := common.CredentialPoolTaskReliabilityEnabled
	origHealthEnforce := common.CredentialPoolHealthEnforce
	origSafeRetry := common.CredentialPoolSafeRetryEnabled
	origSecretDir := common.CredentialPoolSecretDir
	origAllowEnv := common.CredentialPoolAllowEnvRefs
	origEnvPrefix := common.CredentialPoolAllowedEnvPrefix
	origMemoryCache := common.MemoryCacheEnabled
	origBatch := common.BatchUpdateEnabled
	origNodeName := common.NodeName

	schemaDSN := withPostgresSearchPath(baseDSN, schema)
	t.Setenv("SQL_DSN", schemaDSN)
	t.Setenv("LOG_SQL_DSN", "")

	// Open the schema-scoped PostgreSQL DB without running AutoMigrate on public,
	// while properly initializing model dialect column quotes (initCol).
	require.NoError(t, model.InitCredentialPoolCLIDB(false))
	db := model.DB
	require.NotNil(t, db)
	require.Equal(t, common.DatabaseTypePostgreSQL, common.MainDatabaseType())
	require.Equal(t, common.DatabaseTypePostgreSQL, common.LogDatabaseType())

	var activeSchema string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&activeSchema).Error)
	require.Equal(t, schema, activeSchema)

	common.MemoryCacheEnabled = false
	require.False(t, common.RedisEnabled, "TestMain must disable Redis for isolated database tests")
	common.BatchUpdateEnabled = false
	common.NodeName = "node-a"
	ResetCredentialPoolRuntimeState()

	tables := []any{
		&model.Channel{},
		&model.Ability{},
		&model.User{},
		&model.Token{},
		&model.Task{},
		&model.Log{},
		&model.AuditLog{},
		&model.SystemTask{},
		&model.SystemTaskLock{},
		&model.SystemInstance{},
		&model.CredentialPool{},
		&model.CredentialSlot{},
		&model.CredentialVersion{},
		&model.CredentialHealth{},
		&model.TaskSubmission{},
		&model.TaskBillingEvent{},
		&model.SubscriptionPlan{},
		&model.UserSubscription{},
		&model.SubscriptionPreConsumeRecord{},
	}
	// Run AutoMigrate twice to prove idempotency on PostgreSQL.
	require.NoError(t, db.AutoMigrate(tables...))
	require.NoError(t, db.AutoMigrate(tables...))

	t.Cleanup(func() {
		if sqlDB, sqlErr := db.DB(); sqlErr == nil && sqlDB != nil {
			_ = sqlDB.Close()
		}
		_ = adminDB.Exec(fmt.Sprintf(`DROP SCHEMA IF EXISTS "%s" CASCADE`, schema)).Error
		if adminSQL, sqlErr := adminDB.DB(); sqlErr == nil && adminSQL != nil {
			_ = adminSQL.Close()
		}
		model.DB = origDB
		model.LOG_DB = origLogDB
		common.SetMainDatabaseType(origMainType)
		common.SetLogDatabaseType(origLogType)
		common.CredentialPoolEnabled = origEnabled
		common.CredentialPoolTaskReliabilityEnabled = origReliability
		common.CredentialPoolHealthEnforce = origHealthEnforce
		common.CredentialPoolSafeRetryEnabled = origSafeRetry
		common.CredentialPoolSecretDir = origSecretDir
		common.CredentialPoolAllowEnvRefs = origAllowEnv
		common.CredentialPoolAllowedEnvPrefix = origEnvPrefix
		common.MemoryCacheEnabled = origMemoryCache
		common.BatchUpdateEnabled = origBatch
		common.NodeName = origNodeName
		ResetCredentialPoolRuntimeState()
	})

	return db
}

func writeRestrictedSecretFile(t *testing.T, rootDir, relPath, value string) string {
	t.Helper()
	full := filepath.Join(rootDir, filepath.FromSlash(relPath))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o700))
	require.NoError(t, os.WriteFile(full, []byte(value+"\n"), 0o600))
	return "file:" + relPath
}

func TestSecretResolverFailClosed(t *testing.T) {
	t.Setenv(common.CredentialPoolFingerprintKeyEnv, testFingerprintHMACKey)

	secretDir := t.TempDir()
	outsideDir := t.TempDir()

	validRef := writeRestrictedSecretFile(t, secretDir, "bailian/slot1-v1.key", "sk-bailian-secret-v1")
	outsideFile := filepath.Join(outsideDir, "escaped-v1.key")
	require.NoError(t, os.WriteFile(outsideFile, []byte("sk-escaped"), 0o600))

	// Internal symlink (Kubernetes secret ..data layout) must work.
	internalTarget := filepath.Join(secretDir, "bailian", "..data", "slot2-v2.key")
	require.NoError(t, os.MkdirAll(filepath.Dir(internalTarget), 0o700))
	require.NoError(t, os.WriteFile(internalTarget, []byte("sk-k8s-mounted-v2"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join("..data", "slot2-v2.key"), filepath.Join(secretDir, "bailian", "slot2-v2.key")))

	// Escaping symlink must fail closed.
	require.NoError(t, os.Symlink(outsideFile, filepath.Join(secretDir, "bailian", "escape-v1.key")))

	// World-readable file must fail closed.
	worldReadable := filepath.Join(secretDir, "bailian", "world-v1.key")
	require.NoError(t, os.WriteFile(worldReadable, []byte("sk-world-v1"), 0o644))
	require.NoError(t, os.Chmod(worldReadable, 0o644))

	t.Setenv("NEW_API_CREDENTIAL_POOL_SECRET_TD_V1", "sk-env-td-v1")
	t.Setenv("OTHER_SECRET_V1", "sk-disallowed-prefix")

	resolver := SecretResolver{
		SecretDir:        secretDir,
		AllowEnvRefs:     true,
		AllowedEnvPrefix: "NEW_API_CREDENTIAL_POOL_SECRET_",
	}

	cases := []struct {
		name       string
		resolver   SecretResolver
		ref        string
		wantSecret string
		wantErr    error
	}{
		{name: "valid pinned file", resolver: resolver, ref: validRef, wantSecret: "sk-bailian-secret-v1"},
		{name: "internal symlink inside mount", resolver: resolver, ref: "file:bailian/slot2-v2.key", wantSecret: "sk-k8s-mounted-v2"},
		{name: "symlink escaping mount", resolver: resolver, ref: "file:bailian/escape-v1.key", wantErr: ErrSecretPathEscapes},
		{name: "path traversal", resolver: resolver, ref: "file:../escaped-v1.key", wantErr: ErrSecretPathEscapes},
		{name: "floating latest alias", resolver: resolver, ref: "file:bailian/latest.key", wantErr: ErrSecretRefUnpinned},
		{name: "missing version pin", resolver: resolver, ref: "file:bailian/slot1.key", wantErr: ErrSecretRefUnpinned},
		{name: "world readable permission rejected", resolver: resolver, ref: "file:bailian/world-v1.key", wantErr: ErrSecretFilePermission},
		{name: "empty mount dir fails closed", resolver: SecretResolver{SecretDir: ""}, ref: validRef, wantErr: ErrSecretMountDisabled},
		{name: "env ref disabled by default", resolver: SecretResolver{SecretDir: secretDir, AllowEnvRefs: false, AllowedEnvPrefix: "NEW_API_CREDENTIAL_POOL_SECRET_"}, ref: "env:NEW_API_CREDENTIAL_POOL_SECRET_TD_V1", wantErr: ErrSecretEnvRefDisabled},
		{name: "unrestricted env prefix denied", resolver: resolver, ref: "env:OTHER_SECRET_V1", wantErr: ErrSecretEnvDisallowed},
		{name: "env floating latest denied", resolver: resolver, ref: "env:NEW_API_CREDENTIAL_POOL_SECRET_TD_LATEST", wantErr: ErrSecretRefUnpinned},
		{name: "valid allowlisted pinned env", resolver: resolver, ref: "env:NEW_API_CREDENTIAL_POOL_SECRET_TD_V1", wantSecret: "sk-env-td-v1"},
		{name: "http ssrf scheme denied", resolver: resolver, ref: "https://evil.example/v1/key", wantErr: ErrSecretRefInvalid},
		{name: "plaintext key denied", resolver: resolver, ref: "sk-live-plaintext-123456", wantErr: ErrSecretRefInvalid},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.resolver.Resolve(tc.ref)
			if tc.wantErr != nil {
				require.Error(t, err)
				assert.ErrorIs(t, err, tc.wantErr)
				assert.Empty(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantSecret, got)
		})
	}

	// Keyed HMAC fingerprint and scrubbing checks.
	fp1 := ComputeSecretFingerprint("sk-bailian-secret-v1")
	fp2 := ComputeSecretFingerprint("sk-bailian-secret-v1")
	fp3 := ComputeSecretFingerprint("sk-bailian-secret-v2")
	assert.Len(t, fp1, 64)
	assert.Equal(t, fp1, fp2)
	assert.NotEqual(t, fp1, fp3)
	assert.NotContains(t, fp1, "sk-bailian")

	// Missing HMAC key fails closed (empty fingerprint, never falls back to CryptoSecret).
	t.Run("missing fingerprint key fails closed", func(t *testing.T) {
		t.Setenv(common.CredentialPoolFingerprintKeyEnv, "")
		assert.Empty(t, ComputeSecretFingerprint("sk-bailian-secret-v1"))
		err := verifySecretFingerprint("sk-bailian-secret-v1", fp1)
		assert.ErrorIs(t, err, ErrSecretFingerprintKeyMissing)
	})

	scrubbed := ScrubSecretFromText("upstream failed for sk-bailian-secret-v1?k="+url.QueryEscape("sk-bailian-secret-v1"), "sk-bailian-secret-v1")
	assert.NotContains(t, scrubbed, "sk-bailian-secret-v1")
	assert.Contains(t, scrubbed, "[REDACTED]")

	// CLI read-only commands must never auto-migrate by default or accept --migrate.
	allow, err := cliAllowsMigrate("plan", []string{"--config", "manifest.json"})
	require.NoError(t, err)
	assert.False(t, allow)
	allow, err = cliAllowsMigrate("status", nil)
	require.NoError(t, err)
	assert.False(t, allow)
	_, err = cliAllowsMigrate("plan", []string{"--migrate"})
	require.Error(t, err)
	_, err = cliAllowsMigrate("status", []string{"--migrate=true"})
	require.Error(t, err)
	allow, err = cliAllowsMigrate("apply", []string{"--config", "manifest.json"})
	require.NoError(t, err)
	assert.False(t, allow)
	allow, err = cliAllowsMigrate("apply", []string{"--migrate", "--config", "manifest.json"})
	require.NoError(t, err)
	assert.True(t, allow)
}

func TestCredentialPoolCLIPlanApplyVerifyRotateRevokeAndMigration(t *testing.T) {
	db := setupCredentialPoolTestDB(t)
	secretDir := t.TempDir()
	common.CredentialPoolSecretDir = secretDir
	common.CredentialPoolEnabled = true

	ref1 := writeRestrictedSecretFile(t, secretDir, "bailian/s1-v1.key", "sk-secret-alpha-v1")
	ref2 := writeRestrictedSecretFile(t, secretDir, "bailian/s2-v1.key", "sk-secret-alpha-v1") // deliberate duplicate secret to test HMAC dedup
	ref1v2 := writeRestrictedSecretFile(t, secretDir, "bailian/s1-v2.key", "sk-secret-alpha-v2")

	baseURL := "https://dashscope.aliyuncs.com"
	ch1 := &model.Channel{
		Type:    constant.ChannelTypeAli,
		Key:     "sk-legacy-plaintext-1",
		Status:  common.ChannelStatusEnabled,
		Name:    "bailian-chat-1",
		Models:  "qwen-plus,qwen-max",
		Group:   "default",
		BaseURL: &baseURL,
	}
	require.NoError(t, ch1.Insert())
	chLegacy := &model.Channel{
		Type:    constant.ChannelTypeAli,
		Key:     "sk-legacy-plaintext-2",
		Status:  common.ChannelStatusEnabled,
		Name:    "bailian-old-readonly",
		Models:  "qwen-plus",
		Group:   "default",
		BaseURL: &baseURL,
	}
	require.NoError(t, chLegacy.Insert())

	manifestPath := filepath.Join(t.TempDir(), "manifest.json")
	manifest := CredentialPoolManifest{
		Version: 1,
		Pools: []CredentialPoolSpec{
			{
				PoolKey:             "bailian-beijing",
				Provider:            "bailian",
				Region:              "cn-beijing",
				Scope:               "domestic-default",
				AllowedOrigins:      []string{"https://dashscope.aliyuncs.com"},
				AllowedChannelTypes: []int{constant.ChannelTypeAli},
				AllowedModels:       []string{"qwen-*"},
				Slots: []CredentialSlotSpec{
					{SlotKey: "slot-1", AccountRef: "acct-1", Label: "Primary 1", Weight: 2, SecretRef: ref1, Activate: true},
					{SlotKey: "slot-2", AccountRef: "acct-2", Label: "Pending 2", Weight: 1, SecretRef: ref2, Activate: false},
				},
			},
		},
		ChannelBindings: []CredentialChannelBindSpec{
			{ChannelID: ch1.Id, PoolKey: "bailian-beijing", FixedSlotKey: "slot-1", RoutingState: model.ChannelRoutingStateActive},
			{ChannelID: chLegacy.Id, PoolKey: "bailian-beijing", FixedSlotKey: "slot-1", RoutingState: model.ChannelRoutingStateLegacyReadOnly},
		},
	}
	rawManifest, err := common.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(manifestPath, rawManifest, 0o600))

	// 0. Plan fails closed when CREDENTIAL_POOL_FINGERPRINT_KEY is unset.
	t.Run("plan rejects missing fingerprint key", func(t *testing.T) {
		t.Setenv(common.CredentialPoolFingerprintKeyEnv, "")
		var out, errBuf bytes.Buffer
		c := RunCredentialPoolCLIWithDB([]string{"plan", "--config", manifestPath, "--secret-dir", secretDir}, &out, &errBuf)
		assert.Equal(t, 1, c)
		assert.Contains(t, errBuf.String(), "fingerprint key")
	})

	// 1. Plan detects duplicate HMAC fingerprint without printing plaintext secret.
	var stdout, stderr bytes.Buffer
	code := RunCredentialPoolCLIWithDB([]string{"plan", "--config", manifestPath, "--secret-dir", secretDir}, &stdout, &stderr)
	require.Equal(t, 0, code, stderr.String())
	assert.NotContains(t, stdout.String(), "sk-secret-alpha-v1")
	var planOut CredentialPoolPlanResult
	require.NoError(t, common.Unmarshal(stdout.Bytes(), &planOut))
	assert.Equal(t, []string{"bailian-beijing"}, planOut.PoolsToCreate)
	assert.Len(t, planOut.DuplicateFingerprints, 1)
	assert.Equal(t, 2, planOut.Impact.AffectedChannels)

	// 2. Apply atomically writes pool, slots, versions, bindings, sync tasks, and audit logs.
	stdout.Reset()
	stderr.Reset()
	code = RunCredentialPoolCLIWithDB([]string{"apply", "--config", manifestPath, "--secret-dir", secretDir}, &stdout, &stderr)
	require.Equal(t, 0, code, stderr.String())
	assert.NotContains(t, stdout.String(), "sk-secret-alpha-v1")

	// Verify legacy_readonly channel was disabled in abilities while remaining Status=Enabled.
	var legacyAbilities []model.Ability
	require.NoError(t, db.Where("channel_id = ?", chLegacy.Id).Find(&legacyAbilities).Error)
	require.NotEmpty(t, legacyAbilities)
	for _, a := range legacyAbilities {
		assert.False(t, a.Enabled, "legacy_readonly channel must not be enabled for new requests")
	}

	// Verify no plaintext secret exists in pool/version/audit tables.
	var versions []model.CredentialVersion
	require.NoError(t, db.Order("id asc").Find(&versions).Error)
	require.Len(t, versions, 2)
	for _, v := range versions {
		assert.NotContains(t, v.SecretRef, "sk-secret-alpha")
		assert.NotContains(t, v.SecretFingerprint, "sk-secret-alpha")
	}
	assert.Equal(t, model.CredentialVersionStateActive, versions[0].State)
	assert.Equal(t, model.CredentialVersionStatePendingVerify, versions[1].State)

	var auditCount int64
	require.NoError(t, db.Model(&model.AuditLog{}).Where("action = ?", "credential_pool.apply").Count(&auditCount).Error)
	assert.EqualValues(t, 1, auditCount)

	// 3. Verify & activate slot-2 version.
	stdout.Reset()
	stderr.Reset()
	code = RunCredentialPoolCLIWithDB([]string{"verify", "--version-id", strconvInt64(versions[1].ID), "--activate", "--secret-dir", secretDir}, &stdout, &stderr)
	require.Equal(t, 0, code, stderr.String())
	v2Refreshed, err := model.GetCredentialVersionByID(versions[1].ID)
	require.NoError(t, err)
	assert.Equal(t, model.CredentialVersionStateActive, v2Refreshed.State)

	// 4. Optimistic revision check rejects stale expected-revision on rotate.
	stdout.Reset()
	stderr.Reset()
	code = RunCredentialPoolCLIWithDB([]string{"rotate", "--pool", "bailian-beijing", "--slot", "slot-1", "--secret-ref", ref1v2, "--expected-revision", "999", "--secret-dir", secretDir}, &stdout, &stderr)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "revision conflict")

	// 5. Normal rotation switches active to v2 and moves v1 to draining.
	pool, err := model.GetCredentialPoolByKey("bailian-beijing")
	require.NoError(t, err)
	stdout.Reset()
	stderr.Reset()
	code = RunCredentialPoolCLIWithDB([]string{"rotate", "--pool", "bailian-beijing", "--slot", "slot-1", "--secret-ref", ref1v2, "--expected-revision", strconvInt64(pool.Revision), "--secret-dir", secretDir}, &stdout, &stderr)
	require.Equal(t, 0, code, stderr.String())
	var rotRes RotateCredentialSlotResult
	require.NoError(t, common.Unmarshal(stdout.Bytes(), &rotRes))
	assert.Equal(t, versions[0].ID, rotRes.PreviousVersion)
	assert.Equal(t, model.CredentialVersionStateDraining, rotRes.PreviousState)
	assert.Equal(t, 2, rotRes.NewVersionNumber)

	// Active task bound to draining v1 still resolves v1 cleanly, AND blocks normal retire of v1.
	activeTask := &model.Task{
		TaskID:              "task_active_v1",
		Platform:            "ali",
		UserId:              1,
		ChannelId:           ch1.Id,
		CredentialVersionID: versions[0].ID,
		Status:              model.TaskStatusInProgress,
	}
	require.NoError(t, activeTask.Insert())
	reloadedCh1, err := model.GetChannelById(ch1.Id, true)
	require.NoError(t, err)
	key, _, err := ResolveTaskCredential(reloadedCh1, activeTask)
	require.NoError(t, err)
	assert.Equal(t, "sk-secret-alpha-v1", key, "draining version must continue serving existing tasks")

	// Normal revoke refuses while active task depends on v1; blocker JSON goes to stderr.
	stdout.Reset()
	stderr.Reset()
	code = RunCredentialPoolCLIWithDB([]string{"revoke", "--version-id", strconvInt64(versions[0].ID)}, &stdout, &stderr)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), `"active_tasks": 1`)

	// Emergency revoke immediately revokes v1 so resolution fails closed (never falling back to ch1.Key).
	stdout.Reset()
	stderr.Reset()
	code = RunCredentialPoolCLIWithDB([]string{"revoke", "--version-id", strconvInt64(versions[0].ID), "--emergency"}, &stdout, &stderr)
	require.Equal(t, 0, code, stderr.String())
	_, _, err = ResolveTaskCredential(reloadedCh1, activeTask)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrCredentialVersionRevoked)

	// Status reports safe inventory with zero plaintext secrets.
	stdout.Reset()
	stderr.Reset()
	code = RunCredentialPoolCLIWithDB([]string{"status", "--pool", "bailian-beijing"}, &stdout, &stderr)
	require.Equal(t, 0, code, stderr.String())
	assert.NotContains(t, stdout.String(), "sk-secret-alpha")
	assert.Contains(t, stdout.String(), "bailian-beijing")

	// Migrate backfill and scrub-channel-key guards.
	// 6a. Unprovable historical task (empty PrivateData.Key and mismatched ch1.Key) MUST be rejected!
	unprovableTask := &model.Task{
		TaskID:    "task_legacy_unprovable",
		Platform:  "ali",
		UserId:    1,
		ChannelId: ch1.Id,
		Status:    model.TaskStatusInProgress,
	}
	require.NoError(t, unprovableTask.Insert())
	stdout.Reset()
	stderr.Reset()
	code = RunCredentialPoolCLIWithDB([]string{"migrate-backfill", "--channel-id", strconvInt(ch1.Id), "--version-id", strconvInt64(rotRes.NewVersionID), "--dry-run=false"}, &stdout, &stderr)
	assert.Equal(t, 1, code, "unprovable historical task without matching key must be rejected")
	assert.Contains(t, stderr.String(), "refusing automatic backfill")

	// Scrub must refuse while active legacy task has credential_version_id = 0.
	stdout.Reset()
	stderr.Reset()
	code = RunCredentialPoolCLIWithDB([]string{"scrub-channel-key", "--channel-id", strconvInt(ch1.Id), "--dry-run=false"}, &stdout, &stderr)
	assert.Equal(t, 1, code)

	// 6b. Provable backfill: both ch1.Key and legacyTask.PrivateData.Key match sk-secret-alpha-v2!
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", ch1.Id).Update("key", "sk-secret-alpha-v2").Error)
	unprovableTask.PrivateData.Key = "sk-secret-alpha-v2"
	require.NoError(t, db.Model(&model.Task{}).Where("id = ?", unprovableTask.ID).Update("private_data", unprovableTask.PrivateData).Error)

	stdout.Reset()
	stderr.Reset()
	code = RunCredentialPoolCLIWithDB([]string{"migrate-backfill", "--channel-id", strconvInt(ch1.Id), "--version-id", strconvInt64(rotRes.NewVersionID), "--dry-run=false"}, &stdout, &stderr)
	require.Equal(t, 0, code, stderr.String())

	// After provable backfill binds credential_version_id, scrub succeeds and clears channels.key.
	stdout.Reset()
	stderr.Reset()
	code = RunCredentialPoolCLIWithDB([]string{"scrub-channel-key", "--channel-id", strconvInt(ch1.Id), "--dry-run=false"}, &stdout, &stderr)
	require.Equal(t, 0, code, stderr.String())
	scrubbedCh, err := model.GetChannelById(ch1.Id, true)
	require.NoError(t, err)
	assert.Empty(t, scrubbedCh.Key)
}

func TestCredentialPoolSelectionHealthAndRedirectGuards(t *testing.T) {
	setupCredentialPoolTestDB(t)
	secretDir := t.TempDir()
	common.CredentialPoolSecretDir = secretDir
	common.CredentialPoolEnabled = true

	refA := writeRestrictedSecretFile(t, secretDir, "td/slotA-v1.key", "sk-td-a-v1")
	refB := writeRestrictedSecretFile(t, secretDir, "td/slotB-v1.key", "sk-td-b-v1")
	refC := writeRestrictedSecretFile(t, secretDir, "td/slotC-v1.key", "sk-td-c-v1")

	manifest := &CredentialPoolManifest{
		Version: 1,
		Pools: []CredentialPoolSpec{
			{
				PoolKey:        "tokendance",
				Provider:       "tokendance",
				AllowedOrigins: []string{"https://api.tokendance.example"},
				AllowedModels:  []string{"td-video-*", "td-chat-*"},
				Slots: []CredentialSlotSpec{
					{SlotKey: "s1", AccountRef: "acct-shared", Weight: 1, SecretRef: refA, Activate: true},
					{SlotKey: "s2", AccountRef: "acct-shared", Weight: 1, SecretRef: refB, Activate: true},
					{SlotKey: "s3", AccountRef: "acct-other", Weight: 1, SecretRef: refC, Activate: true},
				},
			},
		},
	}
	_, err := ApplyCredentialPoolManifest(manifest, DefaultSecretResolver(), "test")
	require.NoError(t, err)

	pool, err := model.GetCredentialPoolByKey("tokendance")
	require.NoError(t, err)
	slot1, err := model.GetCredentialSlotByKey(pool.ID, "s1")
	require.NoError(t, err)

	// Origin mismatch must fail closed.
	evilURL := "https://attacker.example"
	chEvil := &model.Channel{
		Id:               101,
		Type:             constant.ChannelTypeOpenAI,
		Status:           common.ChannelStatusEnabled,
		BaseURL:          &evilURL,
		CredentialPoolID: &pool.ID,
	}
	_, apiErr := SelectCredentialForChannel(chEvil, "td-chat-1")
	require.NotNil(t, apiErr)
	assert.ErrorIs(t, apiErr.Err, ErrCredentialPoolOriginDenied)

	// Unauthorized model must fail closed.
	goodURL := "https://api.tokendance.example"
	chGood := &model.Channel{
		Id:               102,
		Type:             constant.ChannelTypeOpenAI,
		Status:           common.ChannelStatusEnabled,
		BaseURL:          &goodURL,
		CredentialPoolID: &pool.ID,
	}
	_, apiErr = SelectCredentialForChannel(chGood, "unauthorized-model")
	require.NotNil(t, apiErr)
	assert.ErrorIs(t, apiErr.Err, ErrCredentialPoolModelDenied)

	// Fixed slot pins selection to slot1 only.
	chFixed := &model.Channel{
		Id:               103,
		Type:             constant.ChannelTypeOpenAI,
		Status:           common.ChannelStatusEnabled,
		BaseURL:          &goodURL,
		CredentialPoolID: &pool.ID,
		FixedSlotID:      &slot1.ID,
	}
	for range 5 {
		sel, selErr := SelectCredentialForChannel(chFixed, "td-chat-1")
		require.Nil(t, selErr)
		assert.Equal(t, slot1.ID, sel.SlotID)
		assert.Equal(t, "sk-td-a-v1", sel.Secret)
	}

	// Single-model explicit 403 isolates ONLY (version, model) when HealthEnforce=true: other models on same key keep working!
	common.CredentialPoolHealthEnforce = true
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	dec := RecordPooledChannelError(ctx, chFixed.Id, pool.ID, slot1.ID, slot1.ActiveVersionID, slot1.AccountRef, "td-video-1", "https://api.tokendance.example",
		types.NewErrorWithStatusCode(errString("model_not_found: model access denied"), types.ErrorCodeBadResponseStatusCode, http.StatusForbidden))
	assert.Equal(t, model.CredentialHealthScopeVersionModel, dec.ScopeType)
	assert.Equal(t, versionModelScopeID("td-video-1"), dec.ScopeID)

	_, apiErr = SelectCredentialForChannel(chFixed, "td-video-1")
	require.NotNil(t, apiErr, "blocked model must be isolated")
	selOtherModel, apiErr := SelectCredentialForChannel(chFixed, "td-chat-1")
	require.Nil(t, apiErr, "other model on the same credential version must remain healthy")
	assert.Equal(t, slot1.ActiveVersionID, selOtherModel.VersionID)

	// 429 rate limit with account text alone stays version-scoped (never escalates automatically to unverified account scope).
	dec429 := RecordPooledChannelError(ctx, chGood.Id, pool.ID, slot1.ID, slot1.ActiveVersionID, "acct-shared", "td-chat-1", "https://api.tokendance.example",
		types.NewErrorWithStatusCode(http.ErrHandlerTimeout, types.ErrorCodeBadResponseStatusCode, http.StatusTooManyRequests))
	assert.True(t, dec429.Apply)

	decAcct := ClassifyPooledError(
		types.NewErrorWithStatusCode(errString("account rpm rate limit exceeded"), types.ErrorCodeBadResponseStatusCode, http.StatusTooManyRequests),
		http.Header{"Retry-After": []string{"45"}},
		slot1.ActiveVersionID, "acct-shared", "td-chat-1", "https://api.tokendance.example",
	)
	assert.Equal(t, model.CredentialHealthScopeVersion, decAcct.ScopeType)
	assert.Equal(t, slot1.ActiveVersionID, decAcct.VersionID)
	assert.True(t, decAcct.RetryAfterUsed)
	assert.GreaterOrEqual(t, decAcct.CooldownSeconds, int64(45))

	// Verified account-scoped cooldown uses poolAccountScopeID(pool.ID, "acct-shared") and isolates all slots sharing acct-shared.
	acctScope := poolAccountScopeID(pool.ID, "acct-shared")
	_, err = model.UpsertCredentialHealth(0, model.CredentialHealthScopeAccount, acctScope, model.CredentialHealthStateCooldown, model.CredentialHealthReasonRateLimited, common.GetTimestamp()+60, false)
	require.NoError(t, err)
	require.NoError(t, ReloadCredentialPoolSnapshot(context.Background()))
	for range 4 {
		sel, selErr := SelectCredentialForChannel(chGood, "td-chat-1")
		require.Nil(t, selErr)
		assert.Equal(t, "acct-other", sel.AccountRef, "account-level cooldown must avoid all slots sharing acct-shared")
	}

	// Single-node probe lease prevents dual-node amplification on expired cooldown.
	_, err = model.UpsertCredentialHealth(0, model.CredentialHealthScopeAccount, acctScope, model.CredentialHealthStateCooldown, model.CredentialHealthReasonRateLimited, common.GetTimestamp()-1, false)
	require.NoError(t, err)
	claimedA, err := model.ClaimCredentialHealthProbe(0, model.CredentialHealthScopeAccount, acctScope, "node-a", 30)
	require.NoError(t, err)
	assert.True(t, claimedA)
	claimedB, err := model.ClaimCredentialHealthProbe(0, model.CredentialHealthScopeAccount, acctScope, "node-b", 30)
	require.NoError(t, err)
	assert.False(t, claimedB, "second node must not claim probe lease while first node holds it")

	// Disable DNS-backed SSRF check during redirect guard unit assertions so checkRedirect
	// reaches credential stripping and origin allowlist enforcement directly.
	fetch := system_setting.GetFetchSetting()
	previousFetch := *fetch
	fetch.EnableSSRFProtection = false
	t.Cleanup(func() { *fetch = previousFetch })

	// Cross-origin redirect with auth header is blocked and strips Authorization.
	prevReq := httptest.NewRequest(http.MethodPost, "https://api.tokendance.example/v1/chat/completions", nil)
	prevReq.Header.Set("Authorization", "Bearer sk-td-a-v1")
	nextReq := httptest.NewRequest(http.MethodPost, "https://storage.external.example/leak", nil)
	nextReq.Header.Set("Authorization", "Bearer sk-td-a-v1")
	redirErr := checkRedirect(nextReq, []*http.Request{prevReq})
	require.Error(t, redirErr)
	assert.Empty(t, nextReq.Header.Get("Authorization"))

	// Cross-origin redirect carrying credential query parameter (?key=...) is blocked.
	prevQueryReq := httptest.NewRequest(http.MethodGet, "https://api.tokendance.example/v1/models?key=sk-td-a-v1", nil)
	nextQueryReq := httptest.NewRequest(http.MethodGet, "https://storage.external.example/leak?key=sk-td-a-v1", nil)
	queryRedirErr := checkRedirect(nextQueryReq, []*http.Request{prevQueryReq})
	require.Error(t, queryRedirErr)
	assert.Contains(t, queryRedirErr.Error(), "credentialed cross-origin redirect blocked")

	// Transport-level originGuardRoundTripper blocks untrusted final destination & Host override.
	stubCalled := false
	rt := &originGuardRoundTripper{
		base: roundTripFunc(func(*http.Request) (*http.Response, error) {
			stubCalled = true
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		}),
	}
	guardedCtx := WithPooledAllowedOrigins(context.Background(), []string{"https://api.tokendance.example"})
	badFinalReq := httptest.NewRequest(http.MethodPost, "https://evil.example/v1/videos", nil).WithContext(guardedCtx)
	_, rtErr := rt.RoundTrip(badFinalReq)
	require.ErrorIs(t, rtErr, ErrCredentialPoolOriginDenied)
	assert.False(t, stubCalled)

	spoofHostReq := httptest.NewRequest(http.MethodPost, "https://api.tokendance.example/v1/videos", nil).WithContext(guardedCtx)
	spoofHostReq.Host = "evil.example"
	_, rtErr = rt.RoundTrip(spoofHostReq)
	require.ErrorIs(t, rtErr, ErrCredentialPoolOriginDenied)
	assert.False(t, stubCalled)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type recordingBatchAdaptor struct {
	mu           sync.Mutex
	mode         string
	calls        []batchCallRecord
	results      map[string]*BatchTaskResult
	fetchStatus  int
	singleResult *relaycommon.TaskInfo
}

type batchCallRecord struct {
	key     string
	taskIDs []string
}

func (a *recordingBatchAdaptor) Init(*relaycommon.RelayInfo) {}
func (a *recordingBatchAdaptor) FetchMode() string {
	if a.mode != "" {
		return a.mode
	}
	return "batch"
}
func (a *recordingBatchAdaptor) FetchTask(_ string, key string, task *model.Task, _ string) (*http.Response, error) {
	a.mu.Lock()
	a.calls = append(a.calls, batchCallRecord{key: key, taskIDs: []string{task.GetUpstreamTaskID()}})
	status := a.fetchStatus
	a.mu.Unlock()
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"status":"SUCCESS"}`))}, nil
}
func (a *recordingBatchAdaptor) ParseTaskResult(*model.Task, *http.Response, []byte) (*relaycommon.TaskInfo, error) {
	if a.singleResult != nil {
		cp := *a.singleResult
		return &cp, nil
	}
	return &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, Progress: "100%", Url: "https://cdn.example/video.mp4"}, nil
}
func (a *recordingBatchAdaptor) AdjustBillingOnComplete(*model.Task, *relaycommon.TaskInfo) int {
	return 0
}
func (a *recordingBatchAdaptor) FetchBatchTasks(_ string, key string, tasks []*model.Task, _ string) (*http.Response, error) {
	ids := make([]string, 0, len(tasks))
	for _, task := range tasks {
		ids = append(ids, task.GetUpstreamTaskID())
	}
	a.mu.Lock()
	a.calls = append(a.calls, batchCallRecord{key: key, taskIDs: ids})
	status := a.fetchStatus
	a.mu.Unlock()
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
}
func (a *recordingBatchAdaptor) ParseBatchResult(tasks []*model.Task, _ *http.Response, _ []byte) (map[string]*BatchTaskResult, error) {
	out := make(map[string]*BatchTaskResult, len(tasks))
	for _, task := range tasks {
		uid := task.GetUpstreamTaskID()
		if res, ok := a.results[uid]; ok {
			out[uid] = res
		} else {
			out[uid] = &BatchTaskResult{TaskInfo: relaycommon.TaskInfo{TaskID: uid, Status: model.TaskStatusInProgress, Progress: "50%"}}
		}
	}
	return out, nil
}

type recordingSingleOnlyAdaptor struct {
	mu          sync.Mutex
	calls       []batchCallRecord
	fetchStatus int
	result      *relaycommon.TaskInfo
}

func (a *recordingSingleOnlyAdaptor) Init(*relaycommon.RelayInfo) {}
func (a *recordingSingleOnlyAdaptor) FetchTask(_ string, key string, task *model.Task, _ string) (*http.Response, error) {
	a.mu.Lock()
	a.calls = append(a.calls, batchCallRecord{key: key, taskIDs: []string{task.GetUpstreamTaskID()}})
	status := a.fetchStatus
	a.mu.Unlock()
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"status":"IN_PROGRESS"}`))}, nil
}
func (a *recordingSingleOnlyAdaptor) ParseTaskResult(_ *model.Task, _ *http.Response, _ []byte) (*relaycommon.TaskInfo, error) {
	if a.result != nil {
		cp := *a.result
		return &cp, nil
	}
	return &relaycommon.TaskInfo{Status: model.TaskStatusInProgress, Progress: "50%"}, nil
}
func (a *recordingSingleOnlyAdaptor) AdjustBillingOnComplete(*model.Task, *relaycommon.TaskInfo) int {
	return 0
}

func TestBatchAndSinglePollingCollisionManualReviewAndNoBlindRefund(t *testing.T) {
	previousLimit, previousTimeout := constant.TaskQueryLimit, constant.TaskTimeoutMinutes
	constant.TaskQueryLimit, constant.TaskTimeoutMinutes = 100, 0
	t.Cleanup(func() {
		constant.TaskQueryLimit, constant.TaskTimeoutMinutes = previousLimit, previousTimeout
	})
	db := setupCredentialPoolTestDB(t)
	secretDir := t.TempDir()
	common.CredentialPoolSecretDir = secretDir
	common.CredentialPoolEnabled = true
	common.CredentialPoolTaskReliabilityEnabled = true

	ref1 := writeRestrictedSecretFile(t, secretDir, "td/k1-v1.key", "sk-batch-key-1")
	ref2 := writeRestrictedSecretFile(t, secretDir, "td/k2-v1.key", "sk-batch-key-2")

	baseURL := "https://api.tokendance.example"
	ch := &model.Channel{
		Type:        constant.ChannelTypeOpenAI,
		Key:         "sk-legacy-multikey-1\nsk-legacy-multikey-2",
		Status:      common.ChannelStatusEnabled,
		Name:        "td-batch-ch",
		Models:      "td-video",
		Group:       "default",
		BaseURL:     &baseURL,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2},
	}
	require.NoError(t, ch.Insert())

	_, err := ApplyCredentialPoolManifest(&CredentialPoolManifest{
		Version: 1,
		Pools: []CredentialPoolSpec{
			{
				PoolKey:        "td-pool",
				Provider:       "tokendance",
				AllowedOrigins: []string{baseURL},
				Slots: []CredentialSlotSpec{
					{SlotKey: "s1", AccountRef: "acct-1", Weight: 1, SecretRef: ref1, Activate: true},
					{SlotKey: "s2", AccountRef: "acct-2", Weight: 1, SecretRef: ref2, Activate: true},
				},
			},
		},
		ChannelBindings: []CredentialChannelBindSpec{
			{ChannelID: ch.Id, PoolKey: "td-pool"},
		},
	}, DefaultSecretResolver(), "test")
	require.NoError(t, err)

	pool, _ := model.GetCredentialPoolByKey("td-pool")
	s1, _ := model.GetCredentialSlotByKey(pool.ID, "s1")
	s2, _ := model.GetCredentialSlotByKey(pool.ID, "s2")

	user := &model.User{Username: "poll_user", Password: "x", Quota: 1000, UsedQuota: 200, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)

	// 1. Same upstream_task_id ("shared-up-1") across two different accounts/versions in BOTH batch and single RunTaskPollingOnce!
	tBatch1 := &model.Task{TaskID: "task_batch_acct1", Platform: "td_batch", UserId: user.Id, ChannelId: ch.Id, CredentialVersionID: s1.ActiveVersionID, Status: model.TaskStatusInProgress, PrivateData: model.TaskPrivateData{UpstreamTaskID: "shared-up-1", CredentialAccountRef: "acct-1", CredentialPoolID: pool.ID}}
	tBatch2 := &model.Task{TaskID: "task_batch_acct2", Platform: "td_batch", UserId: user.Id, ChannelId: ch.Id, CredentialVersionID: s2.ActiveVersionID, Status: model.TaskStatusInProgress, PrivateData: model.TaskPrivateData{UpstreamTaskID: "shared-up-1", CredentialAccountRef: "acct-2", CredentialPoolID: pool.ID}}
	tSingle1 := &model.Task{TaskID: "task_single_acct1", Platform: "td_single", UserId: user.Id, ChannelId: ch.Id, CredentialVersionID: s1.ActiveVersionID, Status: model.TaskStatusInProgress, PrivateData: model.TaskPrivateData{UpstreamTaskID: "shared-up-1", CredentialAccountRef: "acct-1", CredentialPoolID: pool.ID}}
	tSingle2 := &model.Task{TaskID: "task_single_acct2", Platform: "td_single", UserId: user.Id, ChannelId: ch.Id, CredentialVersionID: s2.ActiveVersionID, Status: model.TaskStatusInProgress, PrivateData: model.TaskPrivateData{UpstreamTaskID: "shared-up-1", CredentialAccountRef: "acct-2", CredentialPoolID: pool.ID}}
	tUnbound := &model.Task{TaskID: "task_unbound_pooled", Platform: "td_batch", UserId: user.Id, ChannelId: ch.Id, CredentialVersionID: 0, Status: model.TaskStatusInProgress, PrivateData: model.TaskPrivateData{UpstreamTaskID: "up-unbound", CredentialPoolID: pool.ID}}
	tManualStarve := &model.Task{TaskID: "task_parked_manual", Platform: "td_batch", UserId: user.Id, ChannelId: ch.Id, CredentialVersionID: s1.ActiveVersionID, Status: model.TaskStatusInProgress, PrivateData: model.TaskPrivateData{UpstreamTaskID: "up-parked", CredentialAccountRef: "acct-1", CredentialPoolID: pool.ID, ReconcileState: "manual_review"}}
	for _, tk := range []*model.Task{tBatch1, tBatch2, tSingle1, tSingle2, tUnbound, tManualStarve} {
		require.NoError(t, tk.Insert())
	}

	// Verify parked manual_review task is excluded from pollable queue (never starves active queue).
	pollable := model.GetUnfinishedPollableSyncTasks(100)
	for _, tk := range pollable {
		assert.NotEqual(t, "task_parked_manual", tk.TaskID, "manual_review tasks must not enter pollable queue")
	}

	batchAdaptor := &recordingBatchAdaptor{}
	singleAdaptor := &recordingSingleOnlyAdaptor{}
	origGetAdaptor := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(platform constant.TaskPlatform) TaskPollingAdaptor {
		switch platform {
		case "td_batch":
			return batchAdaptor
		case "td_single":
			return singleAdaptor
		default:
			return nil
		}
	}
	t.Cleanup(func() { GetTaskAdaptorFunc = origGetAdaptor })

	RunTaskPollingOnce(context.Background(), nil)

	// Both batch tasks with identical upstream_task_id MUST have been polled separately with their own version keys.
	require.Len(t, batchAdaptor.calls, 2)
	batchKeys := map[string][]string{}
	for _, call := range batchAdaptor.calls {
		assert.NotContains(t, call.key, "sk-legacy-multikey")
		batchKeys[call.key] = call.taskIDs
	}
	assert.Equal(t, []string{"shared-up-1"}, batchKeys["sk-batch-key-1"])
	assert.Equal(t, []string{"shared-up-1"}, batchKeys["sk-batch-key-2"])

	// Both single tasks with identical upstream_task_id MUST have been polled separately with their own version keys.
	require.Len(t, singleAdaptor.calls, 2)
	singleKeys := map[string][]string{}
	for _, call := range singleAdaptor.calls {
		assert.NotContains(t, call.key, "sk-legacy-multikey")
		singleKeys[call.key] = call.taskIDs
	}
	assert.Equal(t, []string{"shared-up-1"}, singleKeys["sk-batch-key-1"])
	assert.Equal(t, []string{"shared-up-1"}, singleKeys["sk-batch-key-2"])

	// Unbound pooled task must be flagged manual_review rather than failing or refunding.
	reloadedUnbound, exists, err := model.GetByTaskId(user.Id, "task_unbound_pooled")
	require.NoError(t, err)
	require.True(t, exists)
	assert.EqualValues(t, model.TaskStatusInProgress, reloadedUnbound.Status)
	assert.Equal(t, "manual_review", reloadedUnbound.PrivateData.ReconcileState)

	// 2. Ambiguous pooled poll 404 must NOT blindly auto-refund; it escalates to manual_review.
	t404 := &model.Task{
		TaskID:              "task_pooled_404",
		OperationID:         "op_pooled_404",
		Platform:            "td_single_404",
		UserId:              user.Id,
		ChannelId:           ch.Id,
		CredentialVersionID: s1.ActiveVersionID,
		Quota:               120,
		Status:              model.TaskStatusInProgress,
		PrivateData:         model.TaskPrivateData{UpstreamTaskID: "up-404", CredentialAccountRef: "acct-1", CredentialPoolID: pool.ID, BillingSource: BillingSourceWallet},
	}
	require.NoError(t, t404.Insert())
	single404 := &recordingSingleOnlyAdaptor{fetchStatus: http.StatusNotFound}
	GetTaskAdaptorFunc = func(platform constant.TaskPlatform) TaskPollingAdaptor {
		if platform == "td_single_404" {
			return single404
		}
		return nil
	}
	// Run enough polls to trigger manual_review escalation (default alert threshold = 3).
	for range 3 {
		RunTaskPollingOnce(context.Background(), nil)
	}
	reloaded404, exists, err := model.GetByTaskId(user.Id, "task_pooled_404")
	require.NoError(t, err)
	require.True(t, exists)
	assert.EqualValues(t, model.TaskStatusInProgress, reloaded404.Status, "pooled 404 poll must never blindly mark task failed")
	assert.Equal(t, "manual_review", reloaded404.PrivateData.ReconcileState)
	var uAfter model.User
	require.NoError(t, db.First(&uAfter, user.Id).Error)
	assert.Equal(t, 1000, uAfter.Quota, "pooled 404 poll must never blindly auto-refund")
}

func TestTransactionalBillingExactlyOnceReplayAndReconciliation(t *testing.T) {
	db := setupCredentialPoolTestDB(t)
	common.CredentialPoolTaskReliabilityEnabled = true

	user := &model.User{Username: "u1", Password: "x", Quota: 1000, UsedQuota: 100, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)
	token := &model.Token{UserId: user.Id, Key: "tk-test-1", Name: "t1", RemainQuota: 500, UsedQuota: 100, Status: common.TokenStatusEnabled}
	require.NoError(t, db.Create(token).Error)
	baseURL := "https://api.example.com"
	ch := &model.Channel{Type: constant.ChannelTypeOpenAI, Key: "sk-direct-1", Status: common.ChannelStatusEnabled, Name: "direct-ch", Models: "vid-1", Group: "default", BaseURL: &baseURL}
	require.NoError(t, ch.Insert())

	// 1. Competing terminal settlement vs timeout refund compete for the same final_disposition key.
	task := &model.Task{
		TaskID:      "task_race_1",
		OperationID: "op_race_1",
		Platform:    "vid",
		UserId:      user.Id,
		Group:       "default",
		ChannelId:   ch.Id,
		Quota:       100,
		Status:      model.TaskStatusInProgress,
		Properties:  model.Properties{OriginModelName: "vid-1"},
		PrivateData: model.TaskPrivateData{TokenId: token.Id, BillingSource: BillingSourceWallet, NodeName: "node-a"},
	}
	require.NoError(t, task.Insert())

	// Winner: task fails and refunds 100.
	failCopy := *task
	failCopy.Status = model.TaskStatusFailure
	failCopy.FailReason = "upstream failed"
	wonFail, err := FinalizeTaskTerminalTransactional(context.Background(), nil, &failCopy, model.TaskStatusInProgress, nil, "upstream failed")
	require.NoError(t, err)
	assert.True(t, wonFail)

	// Competitor: stale poller tries to settle success on same task/operation -> must lose with zero second mutation.
	succCopy := *task
	succCopy.Status = model.TaskStatusSuccess
	wonSucc, err := FinalizeTaskTerminalTransactional(context.Background(), nil, &succCopy, model.TaskStatusInProgress, &relaycommon.TaskInfo{Status: model.TaskStatusSuccess}, "")
	require.NoError(t, err)
	assert.False(t, wonSucc)

	var uAfter model.User
	require.NoError(t, db.First(&uAfter, user.Id).Error)
	assert.Equal(t, 1100, uAfter.Quota, "refund must be applied exactly once")
	assert.Equal(t, 0, uAfter.UsedQuota)
	var tAfter model.Token
	require.NoError(t, db.First(&tAfter, token.Id).Error)
	assert.Equal(t, 600, tAfter.RemainQuota, "token refund must be applied exactly once")

	// 2. Crash recovery replay: pending TaskBillingEvent replays idempotently, and LOG_DB outage does not duplicate funds.
	pendingEvt := &model.TaskBillingEvent{
		OperationID:      "op_crash_replay_1",
		Stage:            model.TaskBillingEventStageFinalDisposition,
		Disposition:      model.TaskBillingDispositionRefund,
		TaskID:           "",
		UserID:           user.Id,
		TokenID:          token.Id,
		ChannelID:        ch.Id,
		Group:            "default",
		ModelName:        "vid-1",
		BillingSource:    BillingSourceWallet,
		PreConsumedQuota: 50,
		FinalQuota:       0,
		QuotaDelta:       -50,
		UsageApplied:     true,
		TaskQuotaSynced:  true,
		State:            model.TaskBillingEventStatePending,
		Reason:           "crash recovery refund",
	}
	require.NoError(t, db.Create(pendingEvt).Error)

	// Simulate LOG_DB unavailable on first replay -> funds applied once, LogRecorded stays false.
	savedLogDB := model.LOG_DB
	model.LOG_DB = nil
	s1 := RunTaskBillingReplayOnce(context.Background(), nil)
	assert.Equal(t, 1, s1.Applied)
	require.NoError(t, db.First(&uAfter, user.Id).Error)
	assert.Equal(t, 1150, uAfter.Quota)

	// Restore LOG_DB and clear next_retry_at so replay runs immediately -> log is written, funds NOT refunded again!
	model.LOG_DB = savedLogDB
	require.NoError(t, db.Model(&model.TaskBillingEvent{}).Where("id = ?", pendingEvt.ID).Update("next_retry_at", int64(0)).Error)
	s2 := RunTaskBillingReplayOnce(context.Background(), nil)
	assert.Equal(t, 0, s2.Applied)
	assert.Equal(t, 1, s2.Logged)
	require.NoError(t, db.First(&uAfter, user.Id).Error)
	assert.Equal(t, 1150, uAfter.Quota, "log retry must never double-refund wallet")

	// 3. Idempotency key conflict detection.
	idempKey := "client-idem-001"
	sub1, reused, err := model.LookupOrCreateTaskSubmission(&model.TaskSubmission{
		OperationID:    "op_idem_1",
		UserID:         user.Id,
		Endpoint:       "/v1/videos",
		IdempotencyKey: &idempKey,
		RequestDigest:  "digest-aaa",
		ChannelID:      ch.Id,
		PublicTaskID:   "task_idem_1",
	})
	require.NoError(t, err)
	assert.False(t, reused)
	assert.Equal(t, "op_idem_1", sub1.OperationID)

	sub2, reused, err := model.LookupOrCreateTaskSubmission(&model.TaskSubmission{
		OperationID:    "op_idem_2",
		UserID:         user.Id,
		Endpoint:       "/v1/videos",
		IdempotencyKey: &idempKey,
		RequestDigest:  "digest-aaa",
		ChannelID:      ch.Id,
	})
	require.NoError(t, err)
	assert.True(t, reused)
	assert.Equal(t, "op_idem_1", sub2.OperationID)

	_, _, err = model.LookupOrCreateTaskSubmission(&model.TaskSubmission{
		OperationID:    "op_idem_3",
		UserID:         user.Id,
		Endpoint:       "/v1/videos",
		IdempotencyKey: &idempKey,
		RequestDigest:  "digest-bbb",
		ChannelID:      ch.Id,
	})
	require.ErrorIs(t, err, model.ErrIdempotencyPayloadConflict)

	// 4. Freeze-deadline-expired manual_review submission is reclaimed & refunded WITHOUT decrementing unincremented used_quota!
	now := common.GetTimestamp()
	manualExpired := &model.TaskSubmission{
		OperationID:      "op_manual_expire",
		UserID:           user.Id,
		Endpoint:         "/v1/videos",
		RequestDigest:    "digest-man",
		ChannelID:        ch.Id,
		Platform:         "vid",
		ModelName:        "vid-1",
		State:            model.TaskSubmissionStateManualReview,
		BillingSource:    BillingSourceWallet,
		TokenID:          token.Id,
		Group:            "default",
		PreConsumedQuota: 80,
		FirstUnknownAt:   now - 7200,
		FreezeDeadlineAt: now - 1,
	}
	require.NoError(t, db.Create(manualExpired).Error)

	// Stale pre-dispatch `prepared` orphan (with pre-consumed quota) is also reclaimed and refunded cleanly without upstream_cost_risk.
	stalePrepared := &model.TaskSubmission{
		OperationID:      "op_stale_prepared",
		UserID:           user.Id,
		Endpoint:         "/v1/videos",
		RequestDigest:    "digest-prep",
		ChannelID:        ch.Id,
		Platform:         "vid",
		ModelName:        "vid-1",
		State:            model.TaskSubmissionStatePrepared,
		BillingSource:    BillingSourceWallet,
		TokenID:          token.Id,
		Group:            "default",
		PreConsumedQuota: 40,
		FreezeDeadlineAt: now + 3600,
	}
	require.NoError(t, db.Create(stalePrepared).Error)
	require.NoError(t, db.Model(&model.TaskSubmission{}).Where("operation_id = ?", "op_stale_prepared").Update("updated_at", now-TaskSubmissionStaleOrphanSeconds-10).Error)

	// Snapshot used_quota before orphan refunds (orphans never ran LogTaskConsumption!).
	require.NoError(t, db.First(&uAfter, user.Id).Error)
	usedQuotaBeforeOrphans := uAfter.UsedQuota
	var chBefore model.Channel
	require.NoError(t, db.First(&chBefore, ch.Id).Error)

	recSummary := RunTaskReconciliationOnce(context.Background(), nil)
	assert.Equal(t, 2, recSummary.RefundedExpired)

	require.NoError(t, db.First(&uAfter, user.Id).Error)
	assert.Equal(t, 1270, uAfter.Quota, "manual_review expiry (+80) and stale prepared orphan (+40) must refund wallet")
	assert.Equal(t, usedQuotaBeforeOrphans, uAfter.UsedQuota, "orphan refunds must not decrement unincremented users.used_quota")
	var chAfter model.Channel
	require.NoError(t, db.First(&chAfter, ch.Id).Error)
	assert.Equal(t, chBefore.UsedQuota, chAfter.UsedQuota, "orphan refunds must not decrement unincremented channels.used_quota")

	var subAfter model.TaskSubmission
	require.NoError(t, db.Where("operation_id = ?", "op_manual_expire").First(&subAfter).Error)
	assert.True(t, subAfter.UpstreamCostRisk)
	assert.Equal(t, model.TaskSubmissionStateManualReview, subAfter.State)

	var prepAfter model.TaskSubmission
	require.NoError(t, db.Where("operation_id = ?", "op_stale_prepared").First(&prepAfter).Error)
	assert.False(t, prepAfter.UpstreamCostRisk)
	assert.Equal(t, model.TaskSubmissionStateRefunded, prepAfter.State)

	// Verify real LogTypeRefund records were emitted for orphan refunds.
	var refundLogs int64
	require.NoError(t, db.Model(&model.Log{}).Where("user_id = ? AND type = ?", user.Id, model.LogTypeRefund).Count(&refundLogs).Error)
	assert.GreaterOrEqual(t, refundLogs, int64(2))

	// Late settlement attempt on same operation_id must be blocked by the unique final_disposition key!
	createdLate, _, err := model.CreateFinalBillingEvent(&model.TaskBillingEvent{
		OperationID:      "op_manual_expire",
		Disposition:      model.TaskBillingDispositionSettle,
		UserID:           user.Id,
		PreConsumedQuota: 80,
		FinalQuota:       80,
		QuotaDelta:       80,
	}, true)
	require.NoError(t, err)
	assert.False(t, createdLate, "late result after freeze-expiry refund must never double-charge customer")
	require.NoError(t, db.First(&uAfter, user.Id).Error)
	assert.Equal(t, 1270, uAfter.Quota)

	// 5. Lease fencing rejects writes from a stale worker that lost its reconciliation lease.
	leaseSub := &model.TaskSubmission{
		OperationID:      "op_lease_fence",
		UserID:           user.Id,
		Endpoint:         "/v1/videos",
		RequestDigest:    "digest-lease",
		ChannelID:        ch.Id,
		Platform:         "vid",
		ModelName:        "vid-1",
		State:            model.TaskSubmissionStateUnknownReconcile,
		BillingSource:    BillingSourceWallet,
		TokenID:          token.Id,
		Group:            "default",
		PreConsumedQuota: 30,
		LeaseOwner:       "node-b",
		LeaseUntil:       now + 60,
		FreezeDeadlineAt: now - 1,
	}
	require.NoError(t, db.Create(leaseSub).Error)
	_, _, leaseErr := model.ReleaseOrphanSubmissionReservationWithLease(
		"op_lease_fence", "node-a", now,
		buildOrphanRefundBillingEvent(leaseSub, "stale worker"),
		model.TaskSubmissionStateManualReview, true, 1, "stale", true,
	)
	require.ErrorIs(t, leaseErr, model.ErrSubmissionLeaseLost)
	require.NoError(t, db.First(&uAfter, user.Id).Error)
	assert.Equal(t, 1270, uAfter.Quota, "stale worker without lease must not mutate quota")

	// 6. Stale dispatched orphan recovery restores task row, exact used_quota (+request_count), and real consume log.
	staleDispatched := &model.TaskSubmission{
		OperationID:      "op_orphan_recover_succ",
		UserID:           user.Id,
		Endpoint:         "/v1/videos",
		RequestDigest:    "digest-rec",
		ChannelID:        ch.Id,
		Platform:         "vid_recover",
		ModelName:        "vid-1",
		State:            model.TaskSubmissionStateDispatched,
		PublicTaskID:     "task_recovered_orphan_1",
		UpstreamTaskID:   "up-recovered-1",
		BillingSource:    BillingSourceWallet,
		TokenID:          token.Id,
		Group:            "default",
		PreConsumedQuota: 60,
		FreezeDeadlineAt: now + 3600,
	}
	require.NoError(t, db.Create(staleDispatched).Error)
	require.NoError(t, db.Model(&model.TaskSubmission{}).Where("operation_id = ?", "op_orphan_recover_succ").Update("updated_at", now-TaskSubmissionStaleOrphanSeconds-10).Error)

	origGetAdaptor := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(platform constant.TaskPlatform) TaskPollingAdaptor {
		if platform == "vid_recover" {
			return &recordingSingleOnlyAdaptor{
				result: &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, Progress: "100%", Url: "https://cdn.example/out.mp4"},
			}
		}
		return nil
	}
	t.Cleanup(func() { GetTaskAdaptorFunc = origGetAdaptor })

	usedBeforeRecover := uAfter.UsedQuota
	reqCountBeforeRecover := uAfter.RequestCount
	recOrphan := RunTaskReconciliationOnce(context.Background(), nil)
	assert.Equal(t, 1, recOrphan.Recovered)

	recoveredTask, exists, err := model.GetByTaskId(user.Id, "task_recovered_orphan_1")
	require.NoError(t, err)
	require.True(t, exists)
	assert.EqualValues(t, model.TaskStatusSuccess, recoveredTask.Status)

	require.NoError(t, db.First(&uAfter, user.Id).Error)
	assert.Equal(t, usedBeforeRecover+60, uAfter.UsedQuota, "recovered SUCCESS orphan must restore exact used_quota")
	assert.Equal(t, reqCountBeforeRecover+1, uAfter.RequestCount, "recovered SUCCESS orphan must restore request_count")

	var consumeLogs int64
	require.NoError(t, db.Model(&model.Log{}).Where("user_id = ? AND type = ? AND quota = ?", user.Id, model.LogTypeConsume, 60).Count(&consumeLogs).Error)
	assert.EqualValues(t, 1, consumeLogs, "recovered SUCCESS orphan must write real LogTypeConsume record")
}

func TestJournaledFirstPreConsumeAtomicRollbackAndSafeReject(t *testing.T) {
	db := setupCredentialPoolTestDB(t)
	common.CredentialPoolTaskReliabilityEnabled = true
	gin.SetMode(gin.TestMode)

	baseURL := "https://api.example.com"
	ch := &model.Channel{
		Type:    constant.ChannelTypeOpenAI,
		Key:     "sk-direct-atomic",
		Status:  common.ChannelStatusEnabled,
		Name:    "atomic-preconsume-ch",
		Models:  "vid-atomic",
		Group:   "default",
		BaseURL: &baseURL,
	}
	require.NoError(t, ch.Insert())

	installFailTrigger := func(t *testing.T) {
		t.Helper()
		require.NoError(t, db.Exec(`
			CREATE OR REPLACE FUNCTION fail_task_submission_update() RETURNS trigger AS $$
			BEGIN
				RAISE EXCEPTION 'forced journal update failure';
			END;
			$$ LANGUAGE plpgsql
		`).Error)
		require.NoError(t, db.Exec(`
			CREATE TRIGGER trg_fail_task_sub_update
			BEFORE UPDATE ON task_submissions
			FOR EACH ROW EXECUTE FUNCTION fail_task_submission_update()
		`).Error)
	}
	dropFailTrigger := func(t *testing.T) {
		t.Helper()
		require.NoError(t, db.Exec(`DROP TRIGGER IF EXISTS trg_fail_task_sub_update ON task_submissions`).Error)
		require.NoError(t, db.Exec(`DROP FUNCTION IF EXISTS fail_task_submission_update()`).Error)
	}

	// 1. Wallet + Token: forced task_submissions UPDATE failure rolls back BOTH token and wallet debits.
	user := &model.User{Username: "atomic_wallet_u", AffCode: "test-wallet", Password: "x", Quota: 500, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)
	token := &model.Token{UserId: user.Id, Key: "tk-atomic-wallet", Name: "t-wallet", RemainQuota: 400, UsedQuota: 0, Status: common.TokenStatusEnabled}
	require.NoError(t, db.Create(token).Error)

	newTestCtx := func(idempKey string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader([]byte(`{"model":"vid-atomic"}`)))
		if idempKey != "" {
			req.Header.Set("Idempotency-Key", idempKey)
		}
		c.Request = req
		return c
	}

	cWallet := newTestCtx("idem-atomic-wallet-1")
	walletInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		TokenId:         token.Id,
		TokenKey:        token.Key,
		UsingGroup:      "default",
		OriginModelName: "vid-atomic",
		UserSetting:     kitdto.UserSetting{BillingPreference: "wallet_only"},
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: ch.Id, ChannelType: ch.Type},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_atomic_wallet_1"},
	}
	sub, reused, claimErr := ClaimTaskSubmissionIdempotency(cWallet, walletInfo, "vid")
	require.Nil(t, claimErr)
	require.Nil(t, reused)
	require.Equal(t, model.TaskSubmissionStatePrepared, sub.State)
	require.Equal(t, 0, sub.PreConsumedQuota)

	installFailTrigger(t)
	apiErr := PreConsumeJournaledTaskBilling(cWallet, sub.OperationID, 120, walletInfo)
	require.NotNil(t, apiErr, "forced journal update failure must fail pre-consume")
	assert.Nil(t, walletInfo.Billing)
	dropFailTrigger(t)

	var uAfter model.User
	var tAfter model.Token
	var sAfter model.TaskSubmission
	require.NoError(t, db.First(&uAfter, user.Id).Error)
	require.NoError(t, db.First(&tAfter, token.Id).Error)
	require.NoError(t, db.Where("operation_id = ?", sub.OperationID).First(&sAfter).Error)
	assert.Equal(t, 500, uAfter.Quota, "wallet debit must roll back when journal update fails")
	assert.Equal(t, 400, tAfter.RemainQuota, "token remain_quota debit must roll back when journal update fails")
	assert.Equal(t, 0, tAfter.UsedQuota, "token used_quota increment must roll back when journal update fails")
	assert.Equal(t, 0, sAfter.PreConsumedQuota)
	assert.Equal(t, model.TaskSubmissionStatePrepared, sAfter.State)

	// 2. Successful atomic wallet + token debit persists funding metadata in the same transaction.
	apiErr = PreConsumeJournaledTaskBilling(cWallet, sub.OperationID, 120, walletInfo)
	require.Nil(t, apiErr)
	require.NotNil(t, walletInfo.Billing)
	assert.Equal(t, 120, walletInfo.Billing.GetPreConsumedQuota())

	require.NoError(t, db.First(&uAfter, user.Id).Error)
	require.NoError(t, db.First(&tAfter, token.Id).Error)
	require.NoError(t, db.Where("operation_id = ?", sub.OperationID).First(&sAfter).Error)
	assert.Equal(t, 380, uAfter.Quota)
	assert.Equal(t, 280, tAfter.RemainQuota)
	assert.Equal(t, 120, tAfter.UsedQuota)
	assert.Equal(t, 120, sAfter.PreConsumedQuota)
	assert.Equal(t, BillingSourceWallet, sAfter.BillingSource)
	assert.Equal(t, token.Id, sAfter.TokenID)

	// 3. Pre-dispatch reject refunds atomically once, strips raw upstream text, and blocks double refund + replay leak.
	require.NoError(t, RejectJournaledTaskSubmission(walletInfo, sub.OperationID, "raw upstream https://internal.secret/path sk-live-leak"))
	// Simulate deferred BillingSession.Refund, duplicate reject call, and reconciler pass -> ZERO double refund!
	walletInfo.Billing.Refund(cWallet)
	require.NoError(t, RejectJournaledTaskSubmission(walletInfo, sub.OperationID, "duplicate_reject"))
	RunTaskReconciliationOnce(context.Background(), nil)

	require.NoError(t, db.First(&uAfter, user.Id).Error)
	require.NoError(t, db.First(&tAfter, token.Id).Error)
	require.NoError(t, db.Where("operation_id = ?", sub.OperationID).First(&sAfter).Error)
	assert.Equal(t, 500, uAfter.Quota, "pre-dispatch reject must refund wallet exactly once")
	assert.Equal(t, 400, tAfter.RemainQuota, "pre-dispatch reject must refund token exactly once")
	assert.Equal(t, 0, tAfter.UsedQuota)
	assert.Equal(t, model.TaskSubmissionStateRejected, sAfter.State)
	assert.Equal(t, "submission_error", sAfter.LastError, "raw upstream error text must never be persisted")
	assert.NotContains(t, sAfter.LastError, "sk-live-leak")

	// Idempotent replay of the rejected key must NOT expose stored.LastError.
	cReplay := newTestCtx("idem-atomic-wallet-1")
	replayInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		OriginModelName: "vid-atomic",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: ch.Id, ChannelType: ch.Type},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
	}
	_, _, replayErr := ClaimTaskSubmissionIdempotency(cReplay, replayInfo, "vid")
	require.NotNil(t, replayErr)
	assert.Equal(t, "idempotency_previously_rejected", replayErr.Code)
	assert.NotContains(t, replayErr.Message, "submission_error")
	assert.NotContains(t, replayErr.Message, "sk-live-leak")

	// 4. Unlimited token skips remain_quota guard while recording remain/used; playground skips token debit entirely.
	unlimToken := &model.Token{UserId: user.Id, Key: "tk-atomic-unlim", Name: "t-unlim", RemainQuota: 10, UsedQuota: 0, UnlimitedQuota: true, Status: common.TokenStatusEnabled}
	require.NoError(t, db.Create(unlimToken).Error)
	cUnlim := newTestCtx("")
	unlimInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		TokenId:         unlimToken.Id,
		TokenKey:        unlimToken.Key,
		TokenUnlimited:  true,
		UsingGroup:      "default",
		OriginModelName: "vid-atomic",
		UserSetting:     kitdto.UserSetting{BillingPreference: "wallet_only"},
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: ch.Id, ChannelType: ch.Type},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_atomic_unlim"},
	}
	subUnlim, _, errClaim := ClaimTaskSubmissionIdempotency(cUnlim, unlimInfo, "vid")
	require.Nil(t, errClaim)
	require.Nil(t, PreConsumeJournaledTaskBilling(cUnlim, subUnlim.OperationID, 50, unlimInfo))
	var tUnlimAfter model.Token
	require.NoError(t, db.First(&tUnlimAfter, unlimToken.Id).Error)
	assert.Equal(t, -40, tUnlimAfter.RemainQuota, "unlimited token skips remain guard while keeping accounting")
	assert.Equal(t, 50, tUnlimAfter.UsedQuota)

	cPlay := newTestCtx("")
	playInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		TokenId:         token.Id,
		TokenKey:        token.Key,
		IsPlayground:    true,
		UsingGroup:      "default",
		OriginModelName: "vid-atomic",
		UserSetting:     kitdto.UserSetting{BillingPreference: "wallet_only"},
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: ch.Id, ChannelType: ch.Type},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_atomic_play"},
	}
	subPlay, _, errClaim := ClaimTaskSubmissionIdempotency(cPlay, playInfo, "vid")
	require.Nil(t, errClaim)
	require.Nil(t, PreConsumeJournaledTaskBilling(cPlay, subPlay.OperationID, 30, playInfo))
	require.NoError(t, db.First(&tAfter, token.Id).Error)
	assert.Equal(t, 400, tAfter.RemainQuota, "playground request must not debit token quota")

	// 5. Subscription + Token: forced journal UPDATE failure rolls back BOTH subscription and token; success + reject work atomically.
	subUser := &model.User{Username: "atomic_sub_u", AffCode: "test-sub", Password: "x", Quota: 0, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(subUser).Error)
	subToken := &model.Token{UserId: subUser.Id, Key: "tk-atomic-sub", Name: "t-sub", RemainQuota: 300, UsedQuota: 0, Status: common.TokenStatusEnabled}
	require.NoError(t, db.Create(subToken).Error)
	plan := &model.SubscriptionPlan{
		Title:               "Pro Plan",
		TotalAmount:         1000,
		Enabled:             true,
		AllowWalletOverflow: common.GetPointer(false),
	}
	require.NoError(t, db.Create(plan).Error)
	now := common.GetTimestamp()
	userSub := &model.UserSubscription{
		UserId:              subUser.Id,
		PlanId:              plan.Id,
		AmountTotal:         1000,
		AmountUsed:          0,
		StartTime:           now - 60,
		EndTime:             now + 86400,
		Status:              "active",
		AllowWalletOverflow: false,
	}
	require.NoError(t, db.Create(userSub).Error)

	cSub := newTestCtx("idem-atomic-sub-1")
	subInfo := &relaycommon.RelayInfo{
		RequestId:       "req-atomic-sub-1",
		UserId:          subUser.Id,
		TokenId:         subToken.Id,
		TokenKey:        subToken.Key,
		UsingGroup:      "default",
		OriginModelName: "vid-atomic",
		UserSetting:     kitdto.UserSetting{BillingPreference: "subscription_only"},
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: ch.Id, ChannelType: ch.Type},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_atomic_sub_1"},
	}
	subRow, _, claimSubErr := ClaimTaskSubmissionIdempotency(cSub, subInfo, "vid")
	require.Nil(t, claimSubErr)

	installFailTrigger(t)
	subApiErr := PreConsumeJournaledTaskBilling(cSub, subRow.OperationID, 90, subInfo)
	require.NotNil(t, subApiErr, "forced journal update failure must roll back subscription pre-consume")
	assert.Nil(t, subInfo.Billing)
	dropFailTrigger(t)

	var usAfter model.UserSubscription
	var stAfter model.Token
	var recCount int64
	require.NoError(t, db.First(&usAfter, userSub.Id).Error)
	require.NoError(t, db.First(&stAfter, subToken.Id).Error)
	require.NoError(t, db.Model(&model.SubscriptionPreConsumeRecord{}).Where("request_id = ?", "req-atomic-sub-1").Count(&recCount).Error)
	assert.EqualValues(t, 0, usAfter.AmountUsed, "subscription debit must roll back when journal update fails")
	assert.EqualValues(t, 0, recCount, "subscription pre-consume record must roll back when journal update fails")
	assert.Equal(t, 300, stAfter.RemainQuota, "token debit must roll back when subscription journal update fails")

	// Now succeed atomically.
	require.Nil(t, PreConsumeJournaledTaskBilling(cSub, subRow.OperationID, 90, subInfo))
	require.NotNil(t, subInfo.Billing)
	require.NoError(t, db.First(&usAfter, userSub.Id).Error)
	require.NoError(t, db.First(&stAfter, subToken.Id).Error)
	var subscriptionJournal model.TaskSubmission
	require.NoError(t, db.Where("operation_id = ?", subRow.OperationID).First(&subscriptionJournal).Error)
	assert.EqualValues(t, 90, usAfter.AmountUsed)
	assert.Equal(t, 210, stAfter.RemainQuota)
	assert.Equal(t, BillingSourceSubscription, subscriptionJournal.BillingSource)
	assert.Equal(t, userSub.Id, subscriptionJournal.SubscriptionID)
	assert.Equal(t, 90, subscriptionJournal.PreConsumedQuota)

	// Pre-dispatch reject refunds subscription & token atomically once; subsequent RefundSubscriptionPreConsume is a no-op!
	require.NoError(t, RejectJournaledTaskSubmission(subInfo, subRow.OperationID, "upstream_http_400"))
	subInfo.Billing.Refund(cSub)
	require.NoError(t, model.RefundSubscriptionPreConsume("req-atomic-sub-1"))

	require.NoError(t, db.First(&usAfter, userSub.Id).Error)
	require.NoError(t, db.First(&stAfter, subToken.Id).Error)
	assert.EqualValues(t, 0, usAfter.AmountUsed, "subscription pre-dispatch reject must refund exactly once")
	assert.Equal(t, 300, stAfter.RemainQuota, "token pre-dispatch reject must refund exactly once")
}

type errString string

func (e errString) Error() string { return string(e) }

func strconvInt(v int) string {
	return strconvInt64(int64(v))
}

func strconvInt64(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [32]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
