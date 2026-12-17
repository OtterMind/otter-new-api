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

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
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
