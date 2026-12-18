package controller

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const (
	testControllerCredPoolPGDSNEnv = "TEST_CREDENTIAL_POOL_POSTGRES_DSN"
	testControllerHMACKey          = "test-credential-pool-hmac-key-0123456789abcdef"
)

func withControllerPostgresSearchPath(dsn, schema string) string {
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

func setupControllerCredPoolDB(t *testing.T) *gorm.DB {
	t.Helper()
	baseDSN := strings.TrimSpace(os.Getenv(testControllerCredPoolPGDSNEnv))
	if baseDSN == "" {
		t.Skipf("%s is not set; skipping PostgreSQL controller credential pool test", testControllerCredPoolPGDSNEnv)
	}

	t.Setenv(common.CredentialPoolFingerprintKeyEnv, testControllerHMACKey)

	adminDB, err := gorm.Open(postgres.New(postgres.Config{
		DSN:                  baseDSN,
		PreferSimpleProtocol: true,
	}), &gorm.Config{})
	require.NoError(t, err)

	var buf [8]byte
	_, err = rand.Read(buf[:])
	require.NoError(t, err)
	schema := "credpool_ctrl_" + hex.EncodeToString(buf[:])
	require.NoError(t, adminDB.Exec(fmt.Sprintf(`CREATE SCHEMA "%s"`, schema)).Error)

	origDB := model.DB
	origLogDB := model.LOG_DB
	origMainType := common.MainDatabaseType()
	origLogType := common.LogDatabaseType()
	origEnabled := common.CredentialPoolEnabled
	origReliability := common.CredentialPoolTaskReliabilityEnabled
	origSecretDir := common.CredentialPoolSecretDir
	origMemCache := common.MemoryCacheEnabled
	origRedis := common.RedisEnabled
	origBatch := common.BatchUpdateEnabled
	origAutoDisable := common.AutomaticDisableChannelEnabled

	schemaDSN := withControllerPostgresSearchPath(baseDSN, schema)
	t.Setenv("SQL_DSN", schemaDSN)
	t.Setenv("LOG_SQL_DSN", "")

	require.NoError(t, model.InitCredentialPoolCLIDB(false))
	db := model.DB
	require.NotNil(t, db)
	require.Equal(t, common.DatabaseTypePostgreSQL, common.MainDatabaseType())
	require.Equal(t, common.DatabaseTypePostgreSQL, common.LogDatabaseType())

	var activeSchema string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&activeSchema).Error)
	require.Equal(t, schema, activeSchema)

	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	common.BatchUpdateEnabled = false
	service.ResetCredentialPoolRuntimeState()

	require.NoError(t, db.AutoMigrate(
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
	))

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
		common.CredentialPoolSecretDir = origSecretDir
		common.MemoryCacheEnabled = origMemCache
		common.RedisEnabled = origRedis
		common.BatchUpdateEnabled = origBatch
		common.AutomaticDisableChannelEnabled = origAutoDisable
		service.ResetCredentialPoolRuntimeState()
	})
	return db
}

type fakeBillingSettler struct {
	reserved int
	settled  int
	refunded bool
}

func (f *fakeBillingSettler) Settle(actualQuota int) error { f.settled = actualQuota; return nil }
func (f *fakeBillingSettler) Refund(*gin.Context)          { f.refunded = true }
func (f *fakeBillingSettler) NeedsRefund() bool            { return !f.refunded && f.reserved > 0 }
func (f *fakeBillingSettler) GetPreConsumedQuota() int     { return f.reserved }
func (f *fakeBillingSettler) Reserve(targetQuota int) error {
	f.reserved = max(f.reserved, targetQuota)
	return nil
}
func (f *fakeBillingSettler) ReserveBeforeSubmit(targetQuota int) error {
	return f.Reserve(targetQuota)
}

func TestCredentialPoolEndToEndRoutingAffinitySubmitAndSecurityGuards(t *testing.T) {
	db := setupControllerCredPoolDB(t)
	secretDir := t.TempDir()
	common.CredentialPoolSecretDir = secretDir

	v1Path := filepath.Join(secretDir, "bailian", "slot1-v1.key")
	v2Path := filepath.Join(secretDir, "bailian", "slot1-v2.key")
	require.NoError(t, os.MkdirAll(filepath.Dir(v1Path), 0o700))
	require.NoError(t, os.WriteFile(v1Path, []byte("sk-pooled-v1\n"), 0o600))
	require.NoError(t, os.WriteFile(v2Path, []byte("sk-pooled-v2\n"), 0o600))

	baseURL := "https://dashscope.aliyuncs.com"
	directCh := &model.Channel{
		Type:    constant.ChannelTypeAli,
		Key:     "sk-direct-channel-key",
		Status:  common.ChannelStatusEnabled,
		Name:    "direct-ali",
		Models:  "qwen-direct",
		Group:   "default",
		BaseURL: &baseURL,
	}
	require.NoError(t, directCh.Insert())

	pooledCh := &model.Channel{
		Type:    constant.ChannelTypeAli,
		Key:     "sk-old-legacy-key",
		Status:  common.ChannelStatusEnabled,
		Name:    "pooled-ali",
		Models:  "wan-video",
		Group:   "default",
		BaseURL: &baseURL,
	}
	require.NoError(t, pooledCh.Insert())

	legacyReadOnlyCh := &model.Channel{
		Type:    constant.ChannelTypeAli,
		Key:     "",
		Status:  common.ChannelStatusEnabled,
		Name:    "legacy-readonly-ali",
		Models:  "wan-video-old",
		Group:   "default",
		BaseURL: &baseURL,
	}
	require.NoError(t, legacyReadOnlyCh.Insert())

	// 1. Feature disabled by default: direct channel behaves identically.
	common.CredentialPoolEnabled = false
	gin.SetMode(gin.TestMode)
	cDirect, _ := gin.CreateTestContext(httptest.NewRecorder())
	cDirect.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	require.Nil(t, middleware.SetupContextForSelectedChannel(cDirect, directCh, "qwen-direct"))
	assert.Equal(t, "sk-direct-channel-key", common.GetContextKeyString(cDirect, constant.ContextKeyChannelKey))
	assert.EqualValues(t, 0, common.GetContextKeyInt64(cDirect, constant.ContextKeyCredentialVersionID))

	// 2. Enable credential pool, apply manifest binding pooledCh + legacyReadOnlyCh.
	common.CredentialPoolEnabled = true
	_, err := service.ApplyCredentialPoolManifest(&service.CredentialPoolManifest{
		Version: 1,
		Pools: []service.CredentialPoolSpec{
			{
				PoolKey:        "bailian-bj",
				Provider:       "bailian",
				AllowedOrigins: []string{baseURL},
				Slots: []service.CredentialSlotSpec{
					{SlotKey: "slot-1", AccountRef: "acct-bj-1", Weight: 1, SecretRef: "file:bailian/slot1-v1.key", Activate: true},
				},
			},
		},
		ChannelBindings: []service.CredentialChannelBindSpec{
			{ChannelID: pooledCh.Id, PoolKey: "bailian-bj", FixedSlotKey: "slot-1", RoutingState: model.ChannelRoutingStateActive},
			{ChannelID: legacyReadOnlyCh.Id, PoolKey: "bailian-bj", FixedSlotKey: "slot-1", RoutingState: model.ChannelRoutingStateLegacyReadOnly},
		},
	}, service.DefaultSecretResolver(), "test")
	require.NoError(t, err)

	pooledReloaded, err := model.GetChannelById(pooledCh.Id, true)
	require.NoError(t, err)
	legacyReloaded, err := model.GetChannelById(legacyReadOnlyCh.Id, true)
	require.NoError(t, err)

	// New requests select pooled credential version v1 and never legacy channel.Key.
	cPooled, _ := gin.CreateTestContext(httptest.NewRecorder())
	cPooled.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	require.Nil(t, middleware.SetupContextForSelectedChannel(cPooled, pooledReloaded, "wan-video"))
	assert.Equal(t, "sk-pooled-v1", common.GetContextKeyString(cPooled, constant.ContextKeyChannelKey))
	v1ID := common.GetContextKeyInt64(cPooled, constant.ContextKeyCredentialVersionID)
	require.Greater(t, v1ID, int64(0))

	// Legacy read-only channel is excluded from new requests, but permitted for origin-task pins!
	cNewReq, _ := gin.CreateTestContext(httptest.NewRecorder())
	cNewReq.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	_, _, selErr := service.SelectChannelForRequest(cNewReq, "wan-video-old", &service.RetryParam{
		Ctx:        cNewReq,
		TokenGroup: "default",
		ModelName:  "wan-video-old",
	})
	require.NotNil(t, selErr, "legacy_readonly channel must be excluded from new-request candidates")

	cOriginPin, _ := gin.CreateTestContext(httptest.NewRecorder())
	cOriginPin.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	service.GetChannelConstraints(cOriginPin).AddPin(taskdto.ChannelPin{
		ChannelId: legacyReloaded.Id,
		Source:    taskdto.PinSourceOriginTask,
		RetryMode: taskdto.PinRetrySameChannel,
	})
	pinnedCh, _, pinErr := service.SelectChannelForRequest(cOriginPin, "wan-video-old", &service.RetryParam{
		Ctx:        cOriginPin,
		TokenGroup: "default",
		ModelName:  "wan-video-old",
	})
	require.Nil(t, pinErr, "legacy_readonly channel must still serve authenticated origin-task pins")
	assert.Equal(t, legacyReloaded.Id, pinnedCh.Id)

	// 3. Rotate slot-1 to v2 (v1 becomes draining). Remix on an origin task from v1 MUST resolve v1 (even on legacy_readonly)!
	rotRes, err := service.RotateCredentialSlot("bailian-bj", "slot-1", "file:bailian/slot1-v2.key", nil, false, service.DefaultSecretResolver(), "test")
	require.NoError(t, err)
	v2ID := rotRes.NewVersionID

	originTask := &model.Task{
		TaskID:              "task_origin_v1",
		Platform:            "alibaba",
		UserId:              7,
		ChannelId:           legacyReloaded.Id,
		CredentialVersionID: v1ID,
		Status:              model.TaskStatusSuccess,
		Properties:          model.Properties{OriginModelName: "wan-video-old"},
	}
	require.NoError(t, originTask.Insert())

	cRemix, _ := gin.CreateTestContext(httptest.NewRecorder())
	cRemix.Request = httptest.NewRequest(http.MethodPost, "/v1/videos/task_origin_v1/remix", nil)
	cRemix.Params = gin.Params{{Key: "video_id", Value: "task_origin_v1"}}
	remixInfo := &relaycommon.RelayInfo{
		UserId:        7,
		ChannelMeta:   &relaycommon.ChannelMeta{},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{},
	}
	remixErr := relay.ResolveOriginTask(cRemix, remixInfo)
	require.Nil(t, remixErr)
	assert.Equal(t, v1ID, remixInfo.CredentialVersionID)
	assert.Equal(t, "sk-pooled-v1", remixInfo.ApiKey, "remix must resolve the origin task's pinned v1 credential across rotation")

	// 3b. ApplyChannelPin rejects multi-origin-task requests mixing different credential versions.
	cMismatchPin, _ := gin.CreateTestContext(httptest.NewRecorder())
	cMismatchPin.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	common.SetContextKey(cMismatchPin, constant.ContextKeyOriginTasks, []*model.Task{
		{TaskID: "t_orig_a", ChannelId: pooledReloaded.Id, CredentialVersionID: v1ID},
		{TaskID: "t_orig_b", ChannelId: pooledReloaded.Id, CredentialVersionID: v2ID},
	})
	service.GetChannelConstraints(cMismatchPin).AddPin(taskdto.ChannelPin{
		ChannelId: pooledReloaded.Id,
		Source:    taskdto.PinSourceOriginTask,
		RetryMode: taskdto.PinRetrySameChannel,
	})
	mismatchErr := relay.ApplyChannelPin(cMismatchPin, &relaycommon.RelayInfo{
		ChannelMeta:   &relaycommon.ChannelMeta{},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{},
	})
	require.NotNil(t, mismatchErr)
	assert.Equal(t, "origin_task_credential_mismatch", mismatchErr.Code)
	assert.True(t, mismatchErr.NoRetry)

	// 4. Pooled channel error must NOT trigger legacy whole-channel auto-disable.
	common.AutomaticDisableChannelEnabled = true
	autoBan := 1
	pooledReloaded.AutoBan = &autoBan
	service.ProcessChannelError(cPooled,
		*types.NewChannelError(pooledReloaded.Id, pooledReloaded.Type, pooledReloaded.Name, false, "sk-pooled-v1", true),
		types.NewErrorWithStatusCode(errors.New("invalid_api_key"), types.ErrorCodeBadResponseStatusCode, http.StatusUnauthorized),
		&relaycommon.RelayInfo{},
	)
	afterErrCh, err := model.GetChannelById(pooledReloaded.Id, false)
	require.NoError(t, err)
	assert.Equal(t, common.ChannelStatusEnabled, afterErrCh.Status, "pooled credential failure must not auto-disable channel")

	// 5. Submit durability + idempotency before billing + unknown-outcome reservation hold.
	user := &model.User{Id: 9, Username: "taskuser", Password: "x", Quota: 5000, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)

	// 5a. Accepted then client context canceled -> task persisted with CredentialVersionID and empty PrivateData.Key.
	cSubmit, _ := gin.CreateTestContext(httptest.NewRecorder())
	reqCtx, cancelReq := context.WithCancel(context.Background())
	cSubmit.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader([]byte(`{"model":"wan-video"}`))).WithContext(reqCtx)
	cSubmit.Request.Header.Set("Idempotency-Key", "idem-e2e-001")
	cSubmit.Set("id", user.Id)
	require.Nil(t, middleware.SetupContextForSelectedChannel(cSubmit, pooledReloaded, "wan-video"))
	selectedV2ID := common.GetContextKeyInt64(cSubmit, constant.ContextKeyCredentialVersionID)
	assert.Equal(t, v2ID, selectedV2ID)
	billingA := &fakeBillingSettler{reserved: 100}
	submitInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		UsingGroup:      "default",
		TokenGroup:      "default",
		OriginModelName: "wan-video",
		Billing:         billingA,
		BillingSource:   service.BillingSourceWallet,
		ChannelMeta:     &relaycommon.ChannelMeta{},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_disconnect_durable"},
	}
	submitInfo.UserSetting.QuotaWarningEnabled = new(false)
	submitInfo.InitChannelMeta(cSubmit)
	submitInfo.LockedChannel = pooledReloaded

	outcome, taskErr := executeTaskSubmissionWith(cSubmit, submitInfo, func(c *gin.Context, info *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *taskdto.TaskError) {
		sub, reusedTask, claimErr := service.ClaimTaskSubmissionIdempotency(c, info, "alibaba")
		require.Nil(t, claimErr)
		require.Nil(t, reusedTask)
		require.NoError(t, service.RecordTaskSubmissionPreConsumed(sub.OperationID, info, billingA.GetPreConsumedQuota()))
		require.NoError(t, service.MarkTaskSubmissionDispatched(sub.OperationID, info.PublicTaskID, billingA.GetPreConsumedQuota()))
		// Simulate client disconnecting immediately after upstream accepted.
		cancelReq()
		require.NoError(t, service.MarkTaskSubmissionAccepted(sub.OperationID, info.PublicTaskID, "alibaba", info.CredentialAccountRef, "up-accepted-1", billingA.GetPreConsumedQuota()))
		return &relay.TaskSubmitResult{
			UpstreamTaskID: "up-accepted-1",
			Platform:       "alibaba",
			Quota:          100,
			TaskData:       []byte(`{"id":"up-accepted-1"}`),
		}, nil
	})
	require.Nil(t, taskErr)
	require.NotNil(t, outcome)
	assert.Equal(t, v2ID, outcome.Task.CredentialVersionID)
	assert.Empty(t, outcome.Task.PrivateData.Key, "pooled task must never persist plaintext API key")
	assert.False(t, billingA.refunded)

	// 5b. Idempotent replay with identical key & payload claims BEFORE PreConsumeBilling -> returns existing task with ZERO second billing!
	cReplay, _ := gin.CreateTestContext(httptest.NewRecorder())
	cReplay.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader([]byte(`{"model":"wan-video"}`)))
	cReplay.Request.Header.Set("Idempotency-Key", "idem-e2e-001")
	cReplay.Set("id", user.Id)
	require.Nil(t, middleware.SetupContextForSelectedChannel(cReplay, pooledReloaded, "wan-video"))
	replayInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		UsingGroup:      "default",
		TokenGroup:      "default",
		OriginModelName: "wan-video",
		ChannelMeta:     &relaycommon.ChannelMeta{},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
	}
	replayInfo.InitChannelMeta(cReplay)
	replayInfo.LockedChannel = pooledReloaded

	preConsumeCalled := false
	replayOutcome, replayErr := executeTaskSubmissionWith(cReplay, replayInfo, func(c *gin.Context, info *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *taskdto.TaskError) {
		_, reusedTask, claimErr := service.ClaimTaskSubmissionIdempotency(c, info, "alibaba")
		if claimErr != nil {
			return nil, claimErr
		}
		if reusedTask != nil {
			return &relay.TaskSubmitResult{
				UpstreamTaskID: reusedTask.GetUpstreamTaskID(),
				TaskData:       reusedTask.Data,
				Platform:       reusedTask.Platform,
				Quota:          reusedTask.Quota,
				ReusedExisting: reusedTask,
			}, nil
		}
		preConsumeCalled = true
		return nil, nil
	})
	require.Nil(t, replayErr)
	require.NotNil(t, replayOutcome)
	assert.False(t, preConsumeCalled, "idempotent replay must claim before PreConsumeBilling and never double-charge")
	assert.Nil(t, replayInfo.Billing)
	assert.Equal(t, outcome.Task.TaskID, replayOutcome.Task.TaskID)

	// 5c. Conservative unknown outcome for 5xx/408/499 & reservation held for reconciliation.
	assert.True(t, service.IsSubmissionUnknownHTTPStatus(http.StatusBadGateway))
	assert.True(t, service.IsSubmissionUnknownHTTPStatus(http.StatusRequestTimeout))
	assert.False(t, service.IsSubmissionUnknownHTTPStatus(http.StatusBadRequest))

	cUnknown, _ := gin.CreateTestContext(httptest.NewRecorder())
	cUnknown.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader([]byte(`{"model":"wan-video"}`)))
	cUnknown.Set("id", user.Id)
	require.Nil(t, middleware.SetupContextForSelectedChannel(cUnknown, pooledReloaded, "wan-video"))
	billingB := &fakeBillingSettler{reserved: 100}
	unknownInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		UsingGroup:      "default",
		TokenGroup:      "default",
		OriginModelName: "wan-video",
		Billing:         billingB,
		BillingSource:   service.BillingSourceWallet,
		ChannelMeta:     &relaycommon.ChannelMeta{},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_unknown_1", OperationID: "op_unknown_1"},
	}
	unknownInfo.InitChannelMeta(cUnknown)
	unknownInfo.LockedChannel = pooledReloaded

	_, unkErr := executeTaskSubmissionWith(cUnknown, unknownInfo, func(c *gin.Context, info *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *taskdto.TaskError) {
		return nil, &taskdto.TaskError{
			NoRetry:        true,
			UnknownOutcome: true,
			Code:           "do_request_unknown_outcome",
			Message:        "upstream timeout",
			StatusCode:     http.StatusGatewayTimeout,
		}
	})
	require.NotNil(t, unkErr)
	assert.False(t, billingB.refunded, "unknown-outcome submission must hold reservation for reconciliation instead of refunding immediately")

	// 6. Credentialed media proxy blocks requests targeting external storage origin outside pool AllowedOrigins
	// (both when pool is enabled AND during rollback when CredentialPoolEnabled=false for version-bound tasks).
	cProxy, _ := gin.CreateTestContext(httptest.NewRecorder())
	cProxy.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/task_disconnect_durable/content", nil)
	proxyErr := proxyTaskMedia(cProxy, outcome.Task, &relaychannel.TaskContentRequest{
		URL:            "https://oss-external-bucket.example/video.mp4",
		Method:         http.MethodGet,
		Headers:        map[string]string{"Authorization": "Bearer sk-pooled-v2"},
		Credentialless: false,
	})
	require.Error(t, proxyErr)
	assert.Contains(t, proxyErr.Error(), "outside pool allowed origins")

	common.CredentialPoolEnabled = false
	proxyRollbackErr := proxyTaskMedia(cProxy, outcome.Task, &relaychannel.TaskContentRequest{
		URL:            "https://oss-external-bucket.example/video.mp4",
		Method:         http.MethodGet,
		Headers:        map[string]string{"Authorization": "Bearer sk-pooled-v2"},
		Credentialless: false,
	})
	require.Error(t, proxyRollbackErr)
	assert.Contains(t, proxyRollbackErr.Error(), "outside pool allowed origins")
	common.CredentialPoolEnabled = true

	// 7. CopyChannel on a pooled channel must either reject the clone OR safely unbind pool & clear key,
	// never exposing plaintext keys or granting pool credential access.
	recCopy := httptest.NewRecorder()
	cCopy, _ := gin.CreateTestContext(recCopy)
	cCopy.Request = httptest.NewRequest(http.MethodPost, "/api/channel/copy/1", nil)
	cCopy.Params = gin.Params{{Key: "id", Value: intToStr(pooledReloaded.Id)}}
	cCopy.Set("id", 1)
	cCopy.Set("role", common.RoleRootUser)
	CopyChannel(cCopy)
	assert.NotContains(t, recCopy.Body.String(), "sk-old-legacy-key")
	assert.NotContains(t, recCopy.Body.String(), "sk-pooled")

	var copyResp struct {
		Success bool `json:"success"`
		Data    struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recCopy.Body.Bytes(), &copyResp))
	if copyResp.Success {
		clonedCh, loadErr := model.GetChannelById(copyResp.Data.ID, true)
		require.NoError(t, loadErr)
		assert.Empty(t, clonedCh.Key, "cloned pooled channel must never copy legacy plaintext keys")
		assert.Nil(t, clonedCh.CredentialPoolID, "cloned pooled channel must not retain pool binding")
		assert.Nil(t, clonedCh.FixedSlotID, "cloned pooled channel must not retain fixed_slot_id")
		_, _, mgmtErr := service.ResolveChannelManagementCredential(clonedCh, "wan-video")
		assert.Error(t, mgmtErr, "unbound cloned channel with empty key must not obtain credentials")
	} else {
		var cloneCount int64
		require.NoError(t, db.Model(&model.Channel{}).Where("name = ?", pooledReloaded.Name+"_copy").Count(&cloneCount).Error)
		assert.Zero(t, cloneCount, "rejected CopyChannel must not create a channel row")
	}
}

func intToStr(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

type credPoolWebTestEnv struct {
	db            *gorm.DB
	engine        *gin.Engine
	secretDir     string
	rootUser      *model.User
	rootPassword  string
	rootToken     string
	adminToken    string
	rootScopedPAT string
	rootLegacyPAT string
	poolA         model.CredentialPool
	slot1         model.CredentialSlot
	slot2         model.CredentialSlot
	slot1V1       model.CredentialVersion
	slot2V1       model.CredentialVersion
	autoChannel   *model.Channel
	fixedChannel  *model.Channel
}

func setupCredPoolWebTestEnv(t *testing.T) *credPoolWebTestEnv {
	t.Helper()
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)

	db := setupControllerCredPoolDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.UserSession{},
		&model.TwoFA{},
		&model.TwoFABackupCode{},
		&model.PasskeyCredential{},
		&model.AuthFlow{},
		&model.UserOAuthBinding{},
		&model.Option{},
		&model.UserAccessToken{},
	))
	require.NoError(t, model.EnsureLegacyAccessTokenRetireAt(time.Now().Unix()))

	origSessionSecret := common.SessionSecret
	origPasswordLogin := common.PasswordLoginEnabled
	origPasswordEnc := common.PasswordLoginEncryptionEnabled
	origCookieSecure := common.SessionCookieSecure
	origHealthEnforce := common.CredentialPoolHealthEnforce
	origSafeRetry := common.CredentialPoolSafeRetryEnabled

	common.SessionSecret = "test-credpool-web-session-secret-0123456789"
	common.PasswordLoginEnabled = true
	common.PasswordLoginEncryptionEnabled = false
	common.SessionCookieSecure = false
	common.CredentialPoolEnabled = true
	common.CredentialPoolHealthEnforce = true
	common.CredentialPoolSafeRetryEnabled = false

	t.Cleanup(func() {
		common.SessionSecret = origSessionSecret
		common.PasswordLoginEnabled = origPasswordLogin
		common.PasswordLoginEncryptionEnabled = origPasswordEnc
		common.SessionCookieSecure = origCookieSecure
		common.CredentialPoolHealthEnforce = origHealthEnforce
		common.CredentialPoolSafeRetryEnabled = origSafeRetry
	})

	secretDir := t.TempDir()
	common.CredentialPoolSecretDir = secretDir
	writeWebTestSecret := func(name, value string) {
		require.NoError(t, os.WriteFile(filepath.Join(secretDir, name), []byte(value), 0o600))
	}
	writeWebTestSecret("a-01-v1", "sk-pool-a-slot1-v1-secret")
	writeWebTestSecret("a-02-v1", "sk-pool-a-slot2-v1-secret")
	writeWebTestSecret("b-01-v1", "sk-pool-b-slot1-v1-secret")

	rootPassword := "root-step-up-pass-123"
	rootHash, err := common.Password2Hash(rootPassword)
	require.NoError(t, err)
	legacyRaw, err := common.GenerateRandomCharsKey(32)
	require.NoError(t, err)
	rootUser := &model.User{
		Username:    "credpool-root",
		Password:    rootHash,
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AuthVersion: 1,
		AffCode:     "cpr1",
		AccessToken: &legacyRaw,
	}
	require.NoError(t, db.Create(rootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(rootUser.Id))

	adminHash, err := common.Password2Hash("admin-pass-123")
	require.NoError(t, err)
	adminUser := &model.User{
		Username:    "credpool-admin",
		Password:    adminHash,
		Role:        common.RoleAdminUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AuthVersion: 1,
		AffCode:     "cpa1",
	}
	require.NoError(t, db.Create(adminUser).Error)
	require.NoError(t, model.PublishUserAuthCache(adminUser.Id))

	rootSession, err := service.CreateLoginSession(rootUser.Id, "password", "127.0.0.1", "credpool-web-test")
	require.NoError(t, err)
	adminSession, err := service.CreateLoginSession(adminUser.Id, "password", "127.0.0.1", "credpool-web-test")
	require.NoError(t, err)

	patSuffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	scopedPATRaw := model.AccessTokenPrefix + patSuffix
	scopedPAT := &model.UserAccessToken{
		Name:      "root-pat",
		TokenHash: model.AccessTokenFingerprint(scopedPATRaw),
		TokenHint: model.AccessTokenHint(scopedPATRaw),
	}
	require.NoError(t, scopedPAT.SetScopes([]string{"channel:read", "channel:write", "user:write"}))
	require.NoError(t, model.CreateUserAccessToken(rootUser.Id, scopedPAT, service.AccessTokenMaxPerUser))

	baseURL := "https://api.example.test"
	autoChannel := &model.Channel{
		Type:    constant.ChannelTypeOpenAI,
		Name:    "pool-a-auto",
		Status:  common.ChannelStatusEnabled,
		Models:  "gpt-4o,gpt-4o-mini",
		Group:   "default",
		BaseURL: &baseURL,
		Key:     "legacy-unused",
	}
	require.NoError(t, db.Create(autoChannel).Error)
	fixedChannel := &model.Channel{
		Type:    constant.ChannelTypeOpenAI,
		Name:    "pool-a-fixed",
		Status:  common.ChannelStatusEnabled,
		Models:  "gpt-4o",
		Group:   "default",
		BaseURL: &baseURL,
		Key:     "legacy-unused-2",
	}
	require.NoError(t, db.Create(fixedChannel).Error)

	manifest := &service.CredentialPoolManifest{
		Version: 1,
		Pools: []service.CredentialPoolSpec{
			{
				PoolKey:        "pool-a",
				Provider:       "openai",
				Region:         "us-east",
				Scope:          "prod",
				Status:         model.CredentialPoolStatusActive,
				AllowedOrigins: []string{"https://api.example.test"},
				AllowedModels:  []string{"gpt-4o", "gpt-4o-mini"},
				Slots: []service.CredentialSlotSpec{
					{
						SlotKey:    "slot-1",
						AccountRef: "acct-1",
						Label:      "Primary",
						Weight:     50,
						State:      model.CredentialSlotStateActive,
						SecretRef:  "file:a-01-v1",
						Activate:   true,
					},
					{
						SlotKey:    "slot-2",
						AccountRef: "acct-2",
						Label:      "Secondary",
						Weight:     30,
						State:      model.CredentialSlotStateActive,
						SecretRef:  "file:a-02-v1",
						Activate:   true,
					},
				},
			},
			{
				PoolKey:        "pool-b",
				Provider:       "openai",
				Region:         "eu-west",
				Scope:          "staging",
				Status:         model.CredentialPoolStatusActive,
				AllowedOrigins: []string{"https://eu.example.test"},
				Slots: []service.CredentialSlotSpec{
					{
						SlotKey:    "slot-b1",
						AccountRef: "acct-b1",
						Label:      "Single",
						Weight:     10,
						State:      model.CredentialSlotStateActive,
						SecretRef:  "file:b-01-v1",
						Activate:   true,
					},
				},
			},
		},
		ChannelBindings: []service.CredentialChannelBindSpec{
			{ChannelID: autoChannel.Id, PoolKey: "pool-a", RoutingState: model.ChannelRoutingStateActive},
			{ChannelID: fixedChannel.Id, PoolKey: "pool-a", FixedSlotKey: "slot-2", RoutingState: model.ChannelRoutingStateActive},
		},
	}
	_, err = service.ApplyCredentialPoolManifest(manifest, service.DefaultSecretResolver(), "test-setup")
	require.NoError(t, err)

	var poolA model.CredentialPool
	require.NoError(t, db.Where("pool_key = ?", "pool-a").First(&poolA).Error)
	var slot1, slot2 model.CredentialSlot
	require.NoError(t, db.Where("pool_id = ? AND slot_key = ?", poolA.ID, "slot-1").First(&slot1).Error)
	require.NoError(t, db.Where("pool_id = ? AND slot_key = ?", poolA.ID, "slot-2").First(&slot2).Error)
	var slot1V1, slot2V1 model.CredentialVersion
	require.NoError(t, db.Where("id = ?", slot1.ActiveVersionID).First(&slot1V1).Error)
	require.NoError(t, db.Where("id = ?", slot2.ActiveVersionID).First(&slot2V1).Error)

	engine := gin.New()
	api := engine.Group("/api")
	api.Use(middleware.AccessTokenAudit())
	api.GET("/verify/methods", middleware.UserAuth(), middleware.DisableCache(), GetVerificationMethods)
	api.POST("/verify", middleware.UserAuth(), middleware.DisableCache(), UniversalVerify)
	cp := api.Group("/credential-pools")
	cp.Use(middleware.DisableCache(), middleware.RootAuth())
	cp.GET("", GetCredentialPools)
	cp.POST("/action", middleware.SessionCookieOriginGuard(), ManageCredentialPoolAction)

	return &credPoolWebTestEnv{
		db:            db,
		engine:        engine,
		secretDir:     secretDir,
		rootUser:      rootUser,
		rootPassword:  rootPassword,
		rootToken:     rootSession.AccessToken,
		adminToken:    adminSession.AccessToken,
		rootScopedPAT: scopedPATRaw,
		rootLegacyPAT: legacyRaw,
		poolA:         poolA,
		slot1:         slot1,
		slot2:         slot2,
		slot1V1:       slot1V1,
		slot2V1:       slot2V1,
		autoChannel:   autoChannel,
		fixedChannel:  fixedChannel,
	}
}

func (e *credPoolWebTestEnv) doRequest(method, path, bearer, proof, body string, headers ...map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if proof != "" {
		req.Header.Set("X-Security-Proof", proof)
	}
	for _, extra := range headers {
		for k, v := range extra {
			req.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	return rec
}

func (e *credPoolWebTestEnv) issuePasswordProof(t *testing.T, payload service.CredentialPoolActionContext) string {
	t.Helper()
	verifyBody, err := common.Marshal(map[string]any{
		"scope":    service.VerificationScopeCredentialPoolManage,
		"method":   service.VerificationMethodPassword,
		"password": e.rootPassword,
		"context":  payload,
	})
	require.NoError(t, err)
	rec := e.doRequest(http.MethodPost, "/api/verify", e.rootToken, "", string(verifyBody))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			ProofToken string `json:"proof_token"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Success, rec.Body.String())
	require.NotEmpty(t, resp.Data.ProofToken)
	return resp.Data.ProofToken
}

func TestCredentialPoolWebReadAuthAndSafeDTO_PG(t *testing.T) {
	env := setupCredPoolWebTestEnv(t)

	// Stage a valid unique next secret for pool-a/slot-1.
	require.NoError(t, os.WriteFile(filepath.Join(env.secretDir, "a-01-v2"), []byte("sk-pool-a-slot1-v2-staged"), 0o600))
	t.Setenv(common.CredentialPoolWebRotationsJSONEnv, `{"pool-a":{"slot-1":"file:a-01-v2"}}`)

	// Add an active cooldown health record on slot-1 v1 to verify safe projection.
	untilAt := common.GetTimestamp() + 120
	_, err := model.UpsertCredentialHealth(env.slot1V1.ID, model.CredentialHealthScopeVersion, "", model.CredentialHealthStateCooldown, model.CredentialHealthReasonRateLimited, untilAt, false)
	require.NoError(t, err)

	// 1. Auth boundaries: guest, admin, scoped PAT, legacy PAT must all be rejected.
	assert.Equal(t, http.StatusUnauthorized, env.doRequest(http.MethodGet, "/api/credential-pools", "", "", "").Code)
	assert.Equal(t, http.StatusForbidden, env.doRequest(http.MethodGet, "/api/credential-pools", env.adminToken, "", "").Code)

	patRec := env.doRequest(http.MethodGet, "/api/credential-pools", env.rootScopedPAT, "", "")
	assert.Equal(t, http.StatusForbidden, patRec.Code)
	assert.Contains(t, patRec.Body.String(), "AUTH_SESSION_REQUIRED")

	legacyRec := env.doRequest(http.MethodGet, "/api/credential-pools", env.rootLegacyPAT, "", "")
	assert.Equal(t, http.StatusForbidden, legacyRec.Code)
	assert.Contains(t, legacyRec.Body.String(), "AUTH_SESSION_REQUIRED")

	// 2. Root dashboard session gets exact DTO with no-store and zero secret leakage.
	revBefore := env.poolA.Revision
	rec := env.doRequest(http.MethodGet, "/api/credential-pools", env.rootToken, "", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Header().Get("Cache-Control"), "no-store")

	bodyStr := rec.Body.String()
	for _, forbidden := range []string{
		"sk-pool-a-slot1-v1-secret",
		"sk-pool-a-slot1-v2-staged",
		"sk-pool-a-slot2-v1-secret",
		"file:a-01-v1",
		"file:a-01-v2",
		env.secretDir,
		env.slot1V1.SecretFingerprint,
		"secret_ref",
		"fingerprint",
	} {
		assert.NotContains(t, bodyStr, forbidden)
	}
	// Empty slices must be serialized as [] rather than null.
	assert.NotContains(t, bodyStr, `"allowed_models":null`)
	assert.NotContains(t, bodyStr, `"channels":null`)
	assert.NotContains(t, bodyStr, `"health":null`)

	var resp struct {
		Success bool                            `json:"success"`
		Data    service.CredentialPoolWebStatus `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	assert.True(t, resp.Data.Enabled)
	assert.True(t, resp.Data.HealthEnforce)
	assert.False(t, resp.Data.SafeRetry)
	require.Len(t, resp.Data.Pools, 2)

	poolADTO := resp.Data.Pools[0]
	assert.Equal(t, "pool-a", poolADTO.PoolKey)
	assert.Equal(t, revBefore, poolADTO.Revision)
	require.Len(t, poolADTO.Channels, 2)
	assert.Equal(t, int64(0), poolADTO.Channels[0].FixedSlotID)
	assert.Equal(t, []string{"gpt-4o", "gpt-4o-mini"}, poolADTO.Channels[0].Models)
	assert.Equal(t, env.slot2.ID, poolADTO.Channels[1].FixedSlotID)

	require.Len(t, poolADTO.Slots, 2)
	assert.True(t, poolADTO.Slots[0].RotationReady)
	assert.False(t, poolADTO.Slots[1].RotationReady)
	require.Len(t, poolADTO.Slots[0].Versions, 1)
	require.Len(t, poolADTO.Slots[0].Versions[0].Health, 1)
	assert.Equal(t, model.CredentialHealthScopeVersion, poolADTO.Slots[0].Versions[0].Health[0].ScopeType)
	assert.Equal(t, model.CredentialHealthStateCooldown, poolADTO.Slots[0].Versions[0].Health[0].State)
	assert.Equal(t, untilAt, poolADTO.Slots[0].Versions[0].Health[0].UntilAt)

	poolBDTO := resp.Data.Pools[1]
	assert.Empty(t, poolBDTO.AllowedModels)
	assert.Empty(t, poolBDTO.Channels)

	// 3. Read must not produce side effects in DB.
	var reloadedPool model.CredentialPool
	require.NoError(t, env.db.Where("id = ?", env.poolA.ID).First(&reloadedPool).Error)
	assert.Equal(t, revBefore, reloadedPool.Revision)
}

func TestCredentialPoolWebVerificationAndReplay_PG(t *testing.T) {
	env := setupCredPoolWebTestEnv(t)

	// 1. Verification requirements enforce root-only, no-PAT, and password fallback policy.
	methodsRoot := env.doRequest(http.MethodGet, "/api/verify/methods?scope=credential_pool.manage", env.rootToken, "", "")
	require.Equal(t, http.StatusOK, methodsRoot.Code, methodsRoot.Body.String())
	assert.Contains(t, methodsRoot.Body.String(), `"method":"password"`)
	assert.Contains(t, methodsRoot.Body.String(), `"available":true`)

	methodsAdmin := env.doRequest(http.MethodGet, "/api/verify/methods?scope=credential_pool.manage", env.adminToken, "", "")
	assert.Equal(t, http.StatusForbidden, methodsAdmin.Code)
	assert.Contains(t, methodsAdmin.Body.String(), "SECURITY_ACTION_FORBIDDEN")

	methodsPAT := env.doRequest(http.MethodGet, "/api/verify/methods?scope=credential_pool.manage", env.rootScopedPAT, "", "")
	assert.Equal(t, http.StatusForbidden, methodsPAT.Code)
	assert.Contains(t, methodsPAT.Body.String(), "SECURITY_ACTION_FORBIDDEN")

	// 2. Strict 6-field request body validation without leaking raw body parse errors.
	badBodies := []string{
		`{not-json`,
		`{"action":"weight","pool_id":1,"slot_id":1,"version_id":1,"expected_revision":1,"weight":10,"extra":1}`,
		`{"action":"weight","pool_id":1,"slot_id":1,"version_id":1,"expected_revision":1}`,
		`{"action":"drain","pool_id":1,"slot_id":1,"version_id":1,"expected_revision":1,"weight":5}`,
		`{"action":"drain","pool_id":1,"slot_id":1,"version_id":1,"expected_revision":1,"weight":null}`,
		`{"action":"weight","pool_id":1,"slot_id":1,"version_id":1,"expected_revision":1,"weight":0}`,
		`{"action":"weight","pool_id":1,"slot_id":1,"version_id":1,"expected_revision":1,"weight":101}`,
	}
	for _, bad := range badBodies {
		rec := env.doRequest(http.MethodPost, "/api/credential-pools/action", env.rootToken, "", bad)
		assert.Equal(t, http.StatusBadRequest, rec.Code, bad)
		assert.Contains(t, rec.Body.String(), `"code":"POOL_INVALID"`)
		assert.NotContains(t, rec.Body.String(), "invalid character")
	}

	// 3. Proof required, exact whole-body context binding, and single-use replay rejection.
	weightPayload := service.CredentialPoolActionContext{
		Action:           service.CredentialPoolWebActionWeight,
		PoolID:           env.poolA.ID,
		SlotID:           env.slot1.ID,
		VersionID:        env.slot1V1.ID,
		ExpectedRevision: env.poolA.Revision,
		Weight:           75,
	}
	weightBytes, err := common.Marshal(weightPayload)
	require.NoError(t, err)

	noProof := env.doRequest(http.MethodPost, "/api/credential-pools/action", env.rootToken, "", string(weightBytes))
	assert.Equal(t, http.StatusForbidden, noProof.Code)
	assert.Contains(t, noProof.Body.String(), "SECURITY_PROOF_REQUIRED")

	proof := env.issuePasswordProof(t, weightPayload)

	// Tampered weight must fail context verification without consuming proof for the wrong payload.
	tampered := weightPayload
	tampered.Weight = 76
	tamperedBytes, err := common.Marshal(tampered)
	require.NoError(t, err)
	mismatchRec := env.doRequest(http.MethodPost, "/api/credential-pools/action", env.rootToken, proof, string(tamperedBytes))
	assert.Equal(t, http.StatusForbidden, mismatchRec.Code)
	assert.Contains(t, mismatchRec.Body.String(), "SECURITY_PROOF_CONTEXT_MISMATCH")

	// Exact body succeeds once.
	okRec := env.doRequest(http.MethodPost, "/api/credential-pools/action", env.rootToken, proof, string(weightBytes))
	require.Equal(t, http.StatusOK, okRec.Code, okRec.Body.String())
	assert.Contains(t, okRec.Body.String(), `"success":true`)

	// Replaying the consumed proof fails closed.
	replayRec := env.doRequest(http.MethodPost, "/api/credential-pools/action", env.rootToken, proof, string(weightBytes))
	assert.Equal(t, http.StatusForbidden, replayRec.Code)
	assert.Contains(t, replayRec.Body.String(), "SECURITY_PROOF_CONSUMED")

	// 4. PAT cannot call action endpoint; cross-origin blocked when secure cookie mode is enabled.
	patAction := env.doRequest(http.MethodPost, "/api/credential-pools/action", env.rootScopedPAT, proof, string(weightBytes))
	assert.Equal(t, http.StatusForbidden, patAction.Code)
	assert.Contains(t, patAction.Body.String(), "AUTH_SESSION_REQUIRED")

	common.SessionCookieSecure = true
	csrfRec := env.doRequest(http.MethodPost, "/api/credential-pools/action", env.rootToken, proof, string(weightBytes), map[string]string{
		"Origin": "https://evil.example",
	})
	assert.Equal(t, http.StatusForbidden, csrfRec.Code)
	assert.Contains(t, csrfRec.Body.String(), "AUTH_ORIGIN_FORBIDDEN")
	common.SessionCookieSecure = false
}

func TestCredentialPoolWebActionsCASAndAudit_PG(t *testing.T) {
	env := setupCredPoolWebTestEnv(t)

	execAction := func(payload service.CredentialPoolActionContext) *httptest.ResponseRecorder {
		body, err := common.Marshal(payload)
		require.NoError(t, err)
		proof := env.issuePasswordProof(t, payload)
		return env.doRequest(http.MethodPost, "/api/credential-pools/action", env.rootToken, proof, string(body))
	}
	currentRevision := func(poolID int64) int64 {
		var p model.CredentialPool
		require.NoError(t, env.db.Where("id = ?", poolID).First(&p).Error)
		return p.Revision
	}
	latestSyncID := func() int64 {
		ids, err := model.GetLatestSystemTaskIDs([]string{model.SyncTaskType(model.SyncTopicCredentialPools)})
		require.NoError(t, err)
		return ids[model.SyncTaskType(model.SyncTopicCredentialPools)]
	}

	// 1. Rotation staging guards: duplicate ref (non-1:1), identical material, wrong scope.
	require.NoError(t, os.WriteFile(filepath.Join(env.secretDir, "a-01-v2-dup"), []byte("sk-pool-a-slot1-v1-secret"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(env.secretDir, "a-01-v2"), []byte("sk-pool-a-slot1-v2-new"), 0o600))

	t.Setenv(common.CredentialPoolWebRotationsJSONEnv, `{"pool-a":{"slot-1":"file:a-01-v2","slot-2":"file:a-01-v2"}}`)
	dupRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionRotate, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: env.slot1V1.ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	assert.Equal(t, http.StatusBadRequest, dupRec.Code)
	assert.Contains(t, dupRec.Body.String(), `"code":"POOL_INVALID"`)

	t.Setenv(common.CredentialPoolWebRotationsJSONEnv, `{"pool-a":{"slot-1":"file:a-01-v2-dup"}}`)
	sameMatRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionRotate, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: env.slot1V1.ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	assert.Equal(t, http.StatusBadRequest, sameMatRec.Code)
	assert.Contains(t, sameMatRec.Body.String(), `"code":"POOL_INVALID"`)

	t.Setenv(common.CredentialPoolWebRotationsJSONEnv, `{"pool-b":{"slot-1":"file:a-01-v2"}}`)
	wrongScopeRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionRotate, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: env.slot1V1.ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	assert.Equal(t, http.StatusServiceUnavailable, wrongScopeRec.Code)
	assert.Contains(t, wrongScopeRec.Body.String(), `"code":"POOL_UNAVAILABLE"`)

	// Valid one-to-one rotation succeeds, bumps revision + sync topic, moves v1 to draining, reloads snapshot.
	syncBefore := latestSyncID()
	revBefore := currentRevision(env.poolA.ID)
	t.Setenv(common.CredentialPoolWebRotationsJSONEnv, `{"pool-a":{"slot-1":"file:a-01-v2"}}`)
	rotRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionRotate, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: env.slot1V1.ID, ExpectedRevision: revBefore, Weight: 0,
	})
	require.Equal(t, http.StatusOK, rotRec.Code, rotRec.Body.String())
	assert.Equal(t, revBefore+1, currentRevision(env.poolA.ID))
	assert.Greater(t, latestSyncID(), syncBefore)

	var slot1After model.CredentialSlot
	require.NoError(t, env.db.Where("id = ?", env.slot1.ID).First(&slot1After).Error)
	require.NotEqual(t, env.slot1V1.ID, slot1After.ActiveVersionID)
	slot1V2ID := slot1After.ActiveVersionID

	var oldV1 model.CredentialVersion
	require.NoError(t, env.db.Where("id = ?", env.slot1V1.ID).First(&oldV1).Error)
	assert.Equal(t, model.CredentialVersionStateDraining, oldV1.State)

	snap := service.CurrentCredentialPoolSnapshot()
	require.NotNil(t, snap)
	require.NotNil(t, snap.PoolsByID[env.poolA.ID])
	require.NotNil(t, snap.SlotsByID[env.slot1.ID])
	assert.Equal(t, revBefore+1, snap.PoolsByID[env.poolA.ID].Revision)
	assert.Equal(t, slot1V2ID, snap.SlotsByID[env.slot1.ID].ActiveVersionID)

	// Cannot re-use already-deployed staged ref after rotation.
	reuseRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionRotate, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: slot1V2ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	assert.Equal(t, http.StatusBadRequest, reuseRec.Code)
	assert.Contains(t, reuseRec.Body.String(), `"code":"POOL_INVALID"`)

	// 2. Drain guards: fixed-slot active channel blocked; unpinned slot drains; last available slot blocked.
	fixedDrainRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionDrain, PoolID: env.poolA.ID, SlotID: env.slot2.ID,
		VersionID: env.slot2V1.ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	assert.Equal(t, http.StatusConflict, fixedDrainRec.Code)
	assert.Contains(t, fixedDrainRec.Body.String(), `"code":"POOL_BLOCKED"`)

	// The remaining slot can serve gpt-4o but cannot cover gpt-4o-mini.
	require.NoError(t, env.db.Model(&model.CredentialSlot{}).Where("id = ?", env.slot2.ID).Update("allowed_models", `["gpt-4o"]`).Error)
	beforeDrain := currentRevision(env.poolA.ID)
	missingModel := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionDrain, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: slot1V2ID, ExpectedRevision: beforeDrain,
	})
	require.Equal(t, http.StatusConflict, missingModel.Code)
	assert.Contains(t, missingModel.Body.String(), `"code":"POOL_BLOCKED"`)
	assert.Equal(t, beforeDrain, currentRevision(env.poolA.ID))
	require.NoError(t, env.db.Model(&model.CredentialSlot{}).Where("id = ?", env.slot2.ID).Update("allowed_models", env.slot2.AllowedModels).Error)

	drainSlot1Rec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionDrain, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: slot1V2ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	require.Equal(t, http.StatusOK, drainSlot1Rec.Code, drainSlot1Rec.Body.String())

	// Also verify single-slot pool-b blocks draining its last available slot.
	var poolB model.CredentialPool
	require.NoError(t, env.db.Where("pool_key = ?", "pool-b").First(&poolB).Error)
	var slotB1 model.CredentialSlot
	require.NoError(t, env.db.Where("pool_id = ?", poolB.ID).First(&slotB1).Error)
	lastSlotRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionDrain, PoolID: poolB.ID, SlotID: slotB1.ID,
		VersionID: slotB1.ActiveVersionID, ExpectedRevision: poolB.Revision, Weight: 0,
	})
	assert.Equal(t, http.StatusConflict, lastSlotRec.Code)
	assert.Contains(t, lastSlotRec.Body.String(), `"code":"POOL_BLOCKED"`)

	// 3. Resume preserves cooldown health and blocks revoked health.
	cooldownUntil := common.GetTimestamp() + 300
	_, err := model.UpsertCredentialHealth(slot1V2ID, model.CredentialHealthScopeVersion, "", model.CredentialHealthStateCooldown, model.CredentialHealthReasonRateLimited, cooldownUntil, false)
	require.NoError(t, err)

	resumeRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionResume, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: slot1V2ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	require.Equal(t, http.StatusOK, resumeRec.Code, resumeRec.Body.String())

	var preservedHealth model.CredentialHealth
	require.NoError(t, env.db.Where("version_id = ? AND scope_type = ?", slot1V2ID, model.CredentialHealthScopeVersion).First(&preservedHealth).Error)
	assert.Equal(t, model.CredentialHealthStateCooldown, preservedHealth.State)
	assert.Equal(t, cooldownUntil, preservedHealth.UntilAt)

	// Drain slot1 again and mark its active version revoked -> resume must block and preserve revocation.
	require.Equal(t, http.StatusOK, execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionDrain, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: slot1V2ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	}).Code)
	_, err = model.UpsertCredentialHealth(slot1V2ID, model.CredentialHealthScopeVersion, "", model.CredentialHealthStateRevoked, model.CredentialHealthReasonEmergencyRevoke, 0, true)
	require.NoError(t, err)
	revokedResumeRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionResume, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: slot1V2ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	assert.Equal(t, http.StatusConflict, revokedResumeRec.Code)
	assert.Contains(t, revokedResumeRec.Body.String(), `"code":"POOL_BLOCKED"`)

	// 4. Verify requires CAS and allows only active/draining versions; missing material returns POOL_UNAVAILABLE.
	staleRev := currentRevision(env.poolA.ID) - 1
	staleVerifyRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionVerify, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: env.slot1V1.ID, ExpectedRevision: staleRev, Weight: 0,
	})
	assert.Equal(t, http.StatusConflict, staleVerifyRec.Code)
	assert.Contains(t, staleVerifyRec.Body.String(), `"code":"POOL_CONFLICT"`)

	okVerifyRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionVerify, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: env.slot1V1.ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	require.Equal(t, http.StatusOK, okVerifyRec.Code, okVerifyRec.Body.String())

	// Missing file material during verify -> POOL_UNAVAILABLE.
	require.NoError(t, os.Remove(filepath.Join(env.secretDir, "a-02-v1")))
	missingMatRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionVerify, PoolID: env.poolA.ID, SlotID: env.slot2.ID,
		VersionID: env.slot2V1.ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	assert.Equal(t, http.StatusServiceUnavailable, missingMatRec.Code)
	assert.Contains(t, missingMatRec.Body.String(), `"code":"POOL_UNAVAILABLE"`)

	// 5. Retire requires CAS, draining state, and no blockers.
	staleRetireRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionRetire, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: env.slot1V1.ID, ExpectedRevision: staleRev, Weight: 0,
	})
	assert.Equal(t, http.StatusConflict, staleRetireRec.Code)
	assert.Contains(t, staleRetireRec.Body.String(), `"code":"POOL_CONFLICT"`)

	// Active version cannot be retired.
	activeRetireRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionRetire, PoolID: env.poolA.ID, SlotID: env.slot2.ID,
		VersionID: env.slot2V1.ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	assert.Equal(t, http.StatusConflict, activeRetireRec.Code)
	assert.Contains(t, activeRetireRec.Body.String(), `"code":"POOL_BLOCKED"`)

	// Unfinished task blocks retiring draining v1.
	blockerTask := &model.Task{
		TaskID:              "task_block_retire_v1",
		UserId:              env.rootUser.Id,
		ChannelId:           env.autoChannel.Id,
		Status:              model.TaskStatusInProgress,
		CredentialVersionID: env.slot1V1.ID,
	}
	blockerTask.SetData(map[string]any{})
	require.NoError(t, env.db.Create(blockerTask).Error)
	blockedRetireRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionRetire, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: env.slot1V1.ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	assert.Equal(t, http.StatusConflict, blockedRetireRec.Code)
	assert.Contains(t, blockedRetireRec.Body.String(), `"code":"POOL_BLOCKED"`)

	// Clearing blocker allows retiring draining v1 cleanly.
	require.NoError(t, env.db.Delete(blockerTask).Error)
	okRetireRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionRetire, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: env.slot1V1.ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	require.Equal(t, http.StatusOK, okRetireRec.Code, okRetireRec.Body.String())
	var retiredV1 model.CredentialVersion
	require.NoError(t, env.db.Where("id = ?", env.slot1V1.ID).First(&retiredV1).Error)
	assert.Equal(t, model.CredentialVersionStateRetired, retiredV1.State)
	assert.Greater(t, retiredV1.RetiredAt, int64(0))

	// Retired version cannot be verified or retired again.
	retiredVerifyRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionVerify, PoolID: env.poolA.ID, SlotID: env.slot1.ID,
		VersionID: env.slot1V1.ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 0,
	})
	assert.Equal(t, http.StatusBadRequest, retiredVerifyRec.Code)
	assert.Contains(t, retiredVerifyRec.Body.String(), `"code":"POOL_INVALID"`)

	// 6. Feature disabled blocks all writes while read still succeeds.
	common.CredentialPoolEnabled = false
	disabledWriteRec := execAction(service.CredentialPoolActionContext{
		Action: service.CredentialPoolWebActionWeight, PoolID: env.poolA.ID, SlotID: env.slot2.ID,
		VersionID: env.slot2V1.ID, ExpectedRevision: currentRevision(env.poolA.ID), Weight: 40,
	})
	assert.Equal(t, http.StatusServiceUnavailable, disabledWriteRec.Code)
	assert.Contains(t, disabledWriteRec.Body.String(), `"code":"POOL_UNAVAILABLE"`)
	common.CredentialPoolEnabled = true

	// 7. Audit logs record operator ID, redact path, and never contain secrets/refs/paths.
	var audits []model.AuditLog
	require.NoError(t, env.db.Where("action = ?", "credential_pool.manage").Order("id asc").Find(&audits).Error)
	require.NotEmpty(t, audits)
	for _, entry := range audits {
		assert.Equal(t, env.rootUser.Id, entry.UserId)
		assert.Equal(t, "session", entry.AuthMethod)
		require.NotNil(t, entry.Other.AdminInfo)
		assert.Equal(t, env.rootUser.Id, entry.Other.AdminInfo.AdminID)
		require.NotNil(t, entry.Other.AuditInfo)
		assert.Equal(t, "[redacted]", entry.Other.AuditInfo.Path)
		rawAudit, err := common.Marshal(entry)
		require.NoError(t, err)
		auditText := string(rawAudit)
		assert.NotContains(t, auditText, env.secretDir)
		assert.NotContains(t, auditText, "file:a-01")
		assert.NotContains(t, auditText, "sk-pool-a-")
	}
}
