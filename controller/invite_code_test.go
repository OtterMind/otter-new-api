package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupInviteCodeTestEnv(t *testing.T) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, dialect := openTaskDialectDatabase(t, &model.InviteCode{}, &model.User{}, &model.Log{})
	// Verify second AutoMigrate is idempotent.
	require.NoError(t, db.AutoMigrate(&model.InviteCode{}))

	// Allow multiple connections on Postgres for concurrency tests.
	if dialect != common.DatabaseTypeSQLite {
		sqlDB, err := db.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(10)
	}

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	oldRedis, oldRegister, oldPasswordRegister, oldEmailVerify :=
		common.RedisEnabled, common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled
	oldQuotaNew := common.QuotaForNewUser
	oldToken := constant.GenerateDefaultToken
	constant.GenerateDefaultToken = false
	oldRatios := ratio_setting.GroupRatio2JSONString()

	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(dialect, dialect)
	common.RedisEnabled = false
	common.RegisterEnabled = true
	common.PasswordRegisterEnabled = true
	common.EmailVerificationEnabled = false
	common.QuotaForNewUser = 0
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1,"svip":0.8}`))

	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMain, oldLog)
		common.RedisEnabled = oldRedis
		common.RegisterEnabled = oldRegister
		common.PasswordRegisterEnabled = oldPasswordRegister
		common.EmailVerificationEnabled = oldEmailVerify
		common.QuotaForNewUser = oldQuotaNew
		constant.GenerateDefaultToken = oldToken
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
	})
}

func newInviteCodeAdminRouter() *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("role", common.RoleAdminUser)
		c.Set("username", "admin")
		c.Next()
	})
	group := r.Group("/api/invite_code")
	{
		group.GET("/", SearchInviteCodes)
		group.GET("/search", SearchInviteCodes)
		group.GET("/:id", GetInviteCode)
		group.POST("/", AddInviteCode)
		group.POST("/batch", DeleteInviteCodeBatch)
		group.PUT("/", UpdateInviteCode)
		group.DELETE("/:id", DeleteInviteCode)
	}
	r.POST("/api/user/register", Register)
	return r
}

func doJSONRequest(t *testing.T, router *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		raw, err := common.Marshal(body)
		require.NoError(t, err)
		buf.Write(raw)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestInviteCodeAdminCRUD(t *testing.T) {
	setupInviteCodeTestEnv(t)
	// Audit writes use a fixed table name, outside the dialect fixture's prefix.
	auditDB, _ := newAuditTestDatabase(t, "sqlite", "")
	require.NoError(t, auditDB.AutoMigrate(&model.AuditLog{}))
	conn, err := auditDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	model.LOG_DB = auditDB
	common.SetLogDatabaseType(common.DatabaseTypeSQLite)
	router := newInviteCodeAdminRouter()

	// 1. Reject invalid user group and "auto".
	for _, invalidGroup := range []string{"", "auto", "nonexistent"} {
		rec := doJSONRequest(t, router, http.MethodPost, "/api/invite_code/", map[string]any{
			"code":  "VIP2026",
			"name":  "Bad Group",
			"group": invalidGroup,
		})
		var resp struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		assert.False(t, resp.Success, "group=%q should be rejected", invalidGroup)
		assert.Equal(t, "Invalid user group", resp.Message)
	}

	// 2. Create custom code bound to "vip".
	rec := doJSONRequest(t, router, http.MethodPost, "/api/invite_code/", map[string]any{
		"code":     "VIP-2026",
		"name":     "VIP Beta",
		"group":    "vip",
		"max_uses": 5,
	})
	var createResp struct {
		Success bool               `json:"success"`
		Message string             `json:"message"`
		Data    []model.InviteCode `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &createResp))
	require.True(t, createResp.Success, createResp.Message)
	require.Len(t, createResp.Data, 1)
	created := createResp.Data[0]
	assert.Equal(t, "VIP-2026", created.Code)
	assert.Equal(t, "vip", created.Group)
	assert.Equal(t, 5, created.MaxUses)
	assert.Equal(t, common.InviteCodeStatusEnabled, created.Status)

	// 3. Reject duplicate code.
	dupRec := doJSONRequest(t, router, http.MethodPost, "/api/invite_code/", map[string]any{
		"code":  "VIP-2026",
		"group": "vip",
	})
	var dupResp struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(dupRec.Body.Bytes(), &dupResp))
	assert.False(t, dupResp.Success)
	assert.Equal(t, "Invitation code already exists", dupResp.Message)

	// 4. Batch generate random codes.
	batchRec := doJSONRequest(t, router, http.MethodPost, "/api/invite_code/", map[string]any{
		"name":  "SVIP Batch",
		"group": "svip",
		"count": 2,
	})
	var batchResp struct {
		Success bool               `json:"success"`
		Data    []model.InviteCode `json:"data"`
	}
	require.NoError(t, common.Unmarshal(batchRec.Body.Bytes(), &batchResp))
	require.True(t, batchResp.Success)
	require.Len(t, batchResp.Data, 2)
	assert.NotEqual(t, batchResp.Data[0].Code, batchResp.Data[1].Code)

	// 5. Search by group & keyword.
	searchRec := doJSONRequest(t, router, http.MethodGet, "/api/invite_code/search?keyword=vip-2026&group=vip&status=1", nil)
	var searchResp struct {
		Success bool `json:"success"`
		Data    struct {
			Items []model.InviteCode `json:"items"`
			Total int                `json:"total"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(searchRec.Body.Bytes(), &searchResp))
	require.True(t, searchResp.Success)
	assert.Equal(t, 1, searchResp.Data.Total)
	require.Len(t, searchResp.Data.Items, 1)
	assert.Equal(t, created.Id, searchResp.Data.Items[0].Id)

	// 6. Get single code by ID.
	getRec := doJSONRequest(t, router, http.MethodGet, fmt.Sprintf("/api/invite_code/%d", created.Id), nil)
	var getResp struct {
		Success bool             `json:"success"`
		Data    model.InviteCode `json:"data"`
	}
	require.NoError(t, common.Unmarshal(getRec.Body.Bytes(), &getResp))
	require.True(t, getResp.Success)
	assert.Equal(t, "VIP-2026", getResp.Data.Code)

	// 7. Update group & name.
	updateRec := doJSONRequest(t, router, http.MethodPut, "/api/invite_code/", map[string]any{
		"id":       created.Id,
		"code":     "VIP-2026-NEW",
		"name":     "SVIP Updated",
		"group":    "svip",
		"max_uses": 10,
	})
	var updateResp struct {
		Success bool             `json:"success"`
		Data    model.InviteCode `json:"data"`
	}
	require.NoError(t, common.Unmarshal(updateRec.Body.Bytes(), &updateResp))
	require.True(t, updateResp.Success)
	assert.NotContains(t, updateRec.Body.String(), "VIP-2026-NEW")
	persisted, err := model.GetInviteCodeById(created.Id)
	require.NoError(t, err)
	assert.Equal(t, "VIP-2026-NEW", persisted.Code)
	assert.Equal(t, "svip", persisted.Group)
	assert.Equal(t, 10, persisted.MaxUses)

	// 8. Toggle status via status_only=true.
	statusRec := doJSONRequest(t, router, http.MethodPut, "/api/invite_code/?status_only=true", map[string]any{
		"id":     created.Id,
		"status": common.InviteCodeStatusDisabled,
	})
	var statusResp struct {
		Success bool             `json:"success"`
		Data    model.InviteCode `json:"data"`
	}
	require.NoError(t, common.Unmarshal(statusRec.Body.Bytes(), &statusResp))
	require.True(t, statusResp.Success)
	assert.Equal(t, common.InviteCodeStatusDisabled, statusResp.Data.Status)
	assert.NotContains(t, statusRec.Body.String(), "VIP-2026-NEW")

	// 9. Delete by ID and verify re-creating the same custom code succeeds (hard delete).
	delRec := doJSONRequest(t, router, http.MethodDelete, fmt.Sprintf("/api/invite_code/%d", created.Id), nil)
	var delResp struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(delRec.Body.Bytes(), &delResp))
	require.True(t, delResp.Success)

	recreateRec := doJSONRequest(t, router, http.MethodPost, "/api/invite_code/", map[string]any{
		"code":  "VIP-2026-NEW",
		"group": "vip",
	})
	var recreateResp struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(recreateRec.Body.Bytes(), &recreateResp))
	assert.True(t, recreateResp.Success)

	// 10. Batch delete.
	batchDelRec := doJSONRequest(t, router, http.MethodPost, "/api/invite_code/batch", map[string]any{
		"ids": []int{batchResp.Data[0].Id, batchResp.Data[1].Id},
	})
	var batchDelResp struct {
		Success bool  `json:"success"`
		Data    int64 `json:"data"`
	}
	require.NoError(t, common.Unmarshal(batchDelRec.Body.Bytes(), &batchDelResp))
	require.True(t, batchDelResp.Success)
	assert.Equal(t, int64(2), batchDelResp.Data)
	var audits []model.AuditLog
	require.NoError(t, auditDB.Find(&audits).Error)
	require.NotEmpty(t, audits)
	raw, err := common.Marshal(audits)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "invite_code.create")
	assert.NotContains(t, string(raw), "VIP-2026")
	assert.NotContains(t, string(raw), batchResp.Data[0].Code)
}

func TestRegisterWithInviteCode(t *testing.T) {
	setupInviteCodeTestEnv(t)
	router := newInviteCodeAdminRouter()

	now := common.GetTimestamp()
	vipCode := &model.InviteCode{
		Code:    "JOIN-VIP",
		Name:    "VIP Invite",
		Group:   "vip",
		Status:  common.InviteCodeStatusEnabled,
		MaxUses: 2,
	}
	require.NoError(t, model.CreateInviteCodes([]*model.InviteCode{vipCode}))

	disabledCode := &model.InviteCode{
		Code:   "DISABLED-1",
		Group:  "vip",
		Status: common.InviteCodeStatusDisabled,
	}
	require.NoError(t, model.CreateInviteCodes([]*model.InviteCode{disabledCode}))

	expiredCode := &model.InviteCode{
		Code:        "EXPIRED-1",
		Group:       "vip",
		Status:      common.InviteCodeStatusEnabled,
		ExpiredTime: now - 60,
	}
	require.NoError(t, model.CreateInviteCodes([]*model.InviteCode{expiredCode}))

	exhaustedCode := &model.InviteCode{
		Code:      "EXHAUSTED-1",
		Group:     "vip",
		Status:    common.InviteCodeStatusEnabled,
		MaxUses:   1,
		UsedCount: 1,
	}
	require.NoError(t, model.CreateInviteCodes([]*model.InviteCode{exhaustedCode}))

	deletedGroupCode := &model.InviteCode{
		Code:   "DELETED-GRP",
		Group:  "removed-group",
		Status: common.InviteCodeStatusEnabled,
	}
	require.NoError(t, model.CreateInviteCodes([]*model.InviteCode{deletedGroupCode}))

	// 1. Register without invite code -> default group (client-supplied "group" ignored).
	rec := doJSONRequest(t, router, http.MethodPost, "/api/user/register", map[string]any{
		"username": "plainuser",
		"password": "password123",
		"group":    "svip",
	})
	var resp struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Success, resp.Message)
	var plainUser model.User
	require.NoError(t, model.DB.Where("username = ?", "plainuser").First(&plainUser).Error)
	assert.Equal(t, "default", plainUser.Group)

	// 2. Register with valid invite code -> assigned to bound group, used_count incremented.
	rec = doJSONRequest(t, router, http.MethodPost, "/api/user/register", map[string]any{
		"username":    "vipuser1",
		"password":    "password123",
		"invite_code": " join-vip ",
	})
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Success, resp.Message)
	var vipUser model.User
	require.NoError(t, model.DB.Where("username = ?", "vipuser1").First(&vipUser).Error)
	assert.Equal(t, "vip", vipUser.Group)

	refreshed, err := model.GetInviteCodeById(vipCode.Id)
	require.NoError(t, err)
	assert.Equal(t, 1, refreshed.UsedCount)

	// 3. Failed registration (duplicate username) must not consume invite code usage.
	rec = doJSONRequest(t, router, http.MethodPost, "/api/user/register", map[string]any{
		"username":    "vipuser1",
		"password":    "password123",
		"invite_code": "JOIN-VIP",
	})
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
	assert.False(t, resp.Success)
	refreshed, err = model.GetInviteCodeById(vipCode.Id)
	require.NoError(t, err)
	assert.Equal(t, 1, refreshed.UsedCount)

	// 4. All invalid/disabled/expired/exhausted/deleted-group codes return the same unified error.
	for _, tc := range []struct {
		name string
		code string
	}{
		{"unknown", "DOES-NOT-EXIST"},
		{"disabled", "DISABLED-1"},
		{"expired", "EXPIRED-1"},
		{"exhausted", "EXHAUSTED-1"},
		{"deleted_group", "DELETED-GRP"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doJSONRequest(t, router, http.MethodPost, "/api/user/register", map[string]any{
				"username":    "fail_" + tc.name,
				"password":    "password123",
				"invite_code": tc.code,
			})
			var r struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &r))
			assert.False(t, r.Success)
			assert.Equal(t, "Invalid or unavailable invitation code", r.Message)
			var count int64
			require.NoError(t, model.DB.Model(&model.User{}).Where("username = ?", "fail_"+tc.name).Count(&count).Error)
			assert.Zero(t, count)
		})
	}

	// 5. Concurrent registrations competing for a single-use invite code.
	singleCode := &model.InviteCode{
		Code:    "SINGLE-RACE",
		Group:   "svip",
		Status:  common.InviteCodeStatusEnabled,
		MaxUses: 1,
	}
	require.NoError(t, model.CreateInviteCodes([]*model.InviteCode{singleCode}))

	var wg sync.WaitGroup
	results := make([]bool, 4)
	for i := range 4 {
		wg.Go(func() {
			rec := doJSONRequest(t, router, http.MethodPost, "/api/user/register", map[string]any{
				"username":    fmt.Sprintf("raceuser%d", i),
				"password":    "password123",
				"invite_code": "SINGLE-RACE",
			})
			var r struct {
				Success bool `json:"success"`
			}
			if err := common.Unmarshal(rec.Body.Bytes(), &r); err == nil {
				results[i] = r.Success
			}
		})
	}
	wg.Wait()

	successes := 0
	for _, ok := range results {
		if ok {
			successes++
		}
	}
	assert.Equal(t, 1, successes, "exactly one concurrent registration may claim a single-use invite code")
	finalCode, err := model.GetInviteCodeById(singleCode.Id)
	require.NoError(t, err)
	assert.Equal(t, 1, finalCode.UsedCount)
	var raceUsers int64
	require.NoError(t, model.DB.Model(&model.User{}).Where("username LIKE ?", "raceuser%").Count(&raceUsers).Error)
	assert.EqualValues(t, 1, raceUsers)
	rejected, err := model.GetInviteCodeById(deletedGroupCode.Id)
	require.NoError(t, err)
	assert.Zero(t, rejected.UsedCount)
}

func TestInviteCodeRegistrationRollback(t *testing.T) {
	setupInviteCodeTestEnv(t)
	router := newInviteCodeAdminRouter()
	invite := model.InviteCode{Code: "LIMITED", Group: "vip", MaxUses: 1}
	require.NoError(t, model.CreateInviteCodes([]*model.InviteCode{&invite}))
	// This fixture deliberately has no token table. Token creation must
	// fail without leaving a user or spending the last invitation.
	require.NoError(t, i18n.Init())
	constant.GenerateDefaultToken = true
	payload := gin.H{"username": "retryuser", "password": "Password123", "invite_code": invite.Code}
	rec := doJSONRequest(t, router, http.MethodPost, "/api/user/register", payload)
	var response struct {
		Success bool
		Message string
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
	require.False(t, response.Success)
	assert.Equal(t, "Failed to create default token", response.Message)
	var users int64
	require.NoError(t, model.DB.Model(&model.User{}).Where("username = ?", "retryuser").Count(&users).Error)
	assert.Zero(t, users)
	persisted, err := model.GetInviteCodeById(invite.Id)
	require.NoError(t, err)
	assert.Zero(t, persisted.UsedCount)
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}))
	t.Cleanup(func() { require.NoError(t, model.DB.Migrator().DropTable(&model.Token{})) })
	rec = doJSONRequest(t, router, http.MethodPost, "/api/user/register", payload)
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
	require.True(t, response.Success, response.Message)
	var token model.Token
	require.NoError(t, model.DB.First(&token).Error)
	var user model.User
	require.NoError(t, model.DB.First(&user).Error)
	assert.Equal(t, user.Id, token.UserId)
	assert.Equal(t, "vip", user.Group)
}

func TestInviteCodeRejectsInvalidCodeWithoutConsumingEmailChallenge(t *testing.T) {
	setupInviteCodeTestEnv(t)
	common.EmailVerificationEnabled = true
	const email = "invite@example.org"
	common.RegisterVerificationCodeWithKey(email, "123456", common.EmailVerificationPurpose)
	t.Cleanup(func() { common.DeleteKey(email, common.EmailVerificationPurpose) })
	router := newInviteCodeAdminRouter()
	payload := gin.H{"username": "emailuser", "email": email, "password": "Password123", "invite_code": "MISSING", "verification_code": "123456"}
	rec := doJSONRequest(t, router, http.MethodPost, "/api/user/register", payload)
	assert.Contains(t, rec.Body.String(), "Invalid or unavailable invitation code")
	assert.True(t, common.VerifyCodeWithKey(email, "123456", common.EmailVerificationPurpose))
}

func TestInviteCodeAccessControls(t *testing.T) {
	admin, _ := setupAccessTokenAudit(t)
	require.NoError(t, model.DB.AutoMigrate(&model.InviteCode{}))
	code := &model.InviteCode{Code: "PRIVATE", Group: "default"}
	require.NoError(t, model.CreateInviteCodes([]*model.InviteCode{code}))
	read, _ := createScopedAccessToken(t, admin.Id, 0, "invite_code:read")
	write, _ := createScopedAccessToken(t, admin.Id, 0, "invite_code:write")
	user := &model.User{Username: "member", Role: common.RoleCommonUser, AffCode: "member", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(user).Error)
	member, _ := createScopedAccessToken(t, user.Id, 0, "invite_code:read")
	router := gin.New()
	group := router.Group("/api/invite_code", middleware.DisableCache(), middleware.AdminAuth())
	group.GET("/", SearchInviteCodes)
	group.PUT("/", UpdateInviteCode)
	const path = "/api/invite_code/"
	for _, credential := range []string{member, write} {
		resp := accessTokenRequest(router, http.MethodGet, path, credential, "", "")
		assert.Equal(t, http.StatusForbidden, resp.Code)
		assert.NotContains(t, resp.Body.String(), code.Code)
	}
	resp := accessTokenRequest(router, http.MethodGet, path, read, "", "")
	assert.Equal(t, http.StatusOK, resp.Code)
	assert.Contains(t, resp.Header().Get("Cache-Control"), "no-store")
	assert.Contains(t, resp.Body.String(), code.Code)
	body := fmt.Sprintf(`{"id":%d,"status":2}`, code.Id)
	resp = accessTokenRequest(router, http.MethodPut, path+"?status_only=true", read, "", body)
	assert.Equal(t, http.StatusForbidden, resp.Code)
	resp = accessTokenRequest(router, http.MethodPut, path+"?status_only=true", write, "", body)
	assert.Equal(t, http.StatusOK, resp.Code)
	assert.NotContains(t, resp.Body.String(), code.Code)
	persisted, err := model.GetInviteCodeById(code.Id)
	require.NoError(t, err)
	assert.Equal(t, common.InviteCodeStatusDisabled, persisted.Status)
}

func TestInviteCodeBatchAndLimits(t *testing.T) {
	setupInviteCodeTestEnv(t)
	code := &model.InviteCode{Code: "BOUND", Group: "vip", UsedCount: 3, MaxUses: 4}
	require.NoError(t, model.CreateInviteCodes([]*model.InviteCode{code}))
	err := model.CreateInviteCodes([]*model.InviteCode{{Code: "FIRST", Group: "vip"}, {Code: code.Code, Group: "vip"}})
	require.ErrorIs(t, err, model.ErrDuplicateInviteCode)
	var count int64
	require.NoError(t, model.DB.Model(&model.InviteCode{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	_, err = model.UpdateInviteCode(model.InviteCode{Id: code.Id, Group: "vip", MaxUses: 2}, false)
	require.Error(t, err)
	updated, err := model.UpdateInviteCode(model.InviteCode{Id: code.Id, Status: common.InviteCodeStatusDisabled}, true)
	require.NoError(t, err)
	assert.Equal(t, 4, updated.MaxUses)
	assert.Equal(t, 3, updated.UsedCount)
	assert.Equal(t, "vip", updated.Group)
	assert.Equal(t, code.Code, updated.Code)
}

func TestApplyInviteCodeSession(t *testing.T) {
	admin, legacy := setupAccessTokenAudit(t)
	cache := miniredis.RunT(t)
	oldRedis, oldRDB, oldFrequency := common.RedisEnabled, common.RDB, common.SyncFrequency
	common.RedisEnabled, common.SyncFrequency = true, 60
	common.RDB = redis.NewClient(&redis.Options{Addr: cache.Addr()})
	t.Cleanup(func() {
		_ = common.RDB.Close()
		common.RedisEnabled, common.RDB, common.SyncFrequency = oldRedis, oldRDB, oldFrequency
	})
	require.NoError(t, model.DB.AutoMigrate(&model.InviteCode{}))
	oldRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios)) })
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	user := model.User{Username: "member", Role: common.RoleCommonUser, AffCode: "member", Status: common.UserStatusEnabled, AuthVersion: 1, Quota: 17, InviterId: admin.Id}
	require.NoError(t, model.DB.Create(&user).Error)
	code := &model.InviteCode{Code: "VIP-2026", Group: "vip"}
	require.NoError(t, model.CreateInviteCodes([]*model.InviteCode{code}))
	token, _ := createScopedAccessToken(t, user.Id, 0, "profile:write")
	_, session := createAccessTokenTestSession(t, user.Id, "invite-member")
	_, adminSession := createAccessTokenTestSession(t, admin.Id, "invite-admin")
	const path = "/api/user/self/invite_code"
	router := gin.New()
	router.POST(path, middleware.UserAuth(), ApplyInviteCode)

	payload := fmt.Sprintf(`{"invite_code":" vip-2026 ","group":"other","user_id":%d}`, admin.Id)
	before, err := model.GetUserCache(user.Id)
	require.NoError(t, err)
	require.Equal(t, "default", before.Group)
	for _, credential := range []string{"", token, legacy} {
		resp := accessTokenRequest(router, http.MethodPost, path, credential, "", payload)
		assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, resp.Code)
	}
	for _, tc := range []struct{ credential, body string }{
		{adminSession, payload}, {session, `{"invite_code":"bad!"}`}, {session, `{"invite_code":"MISSING"}`},
	} {
		resp := accessTokenRequest(router, http.MethodPost, path, tc.credential, "", tc.body)
		assert.Contains(t, resp.Body.String(), "Invalid or unavailable invitation code")
	}
	resp := accessTokenRequest(router, http.MethodPost, path, session, "", payload)
	require.JSONEq(t, `{"success":true,"message":"","data":{"group":"vip"}}`, resp.Body.String())
	after, err := model.GetUserCache(user.Id)
	require.NoError(t, err)
	require.Equal(t, "vip", after.Group)
	resp = accessTokenRequest(router, http.MethodPost, path, session, "", payload)
	assert.Contains(t, resp.Body.String(), "Invalid or unavailable invitation code")
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	assert.Equal(t, "vip", user.Group)
	assert.Equal(t, 17, user.Quota)
	assert.Equal(t, admin.Id, user.InviterId)
	stored, err := model.GetInviteCodeById(code.Id)
	require.NoError(t, err)
	assert.Equal(t, 1, stored.UsedCount)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ? AND type = ?", user.Id, model.LogTypeSystem).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.NotContains(t, logs[0].Content+logs[0].Other, code.Code)
}

func TestApplyInviteCodeAtomicGroupChange(t *testing.T) {
	setupInviteCodeTestEnv(t)
	user := model.User{Username: "member", Role: common.RoleCommonUser, AffCode: "member", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&user).Error)
	codes := []*model.InviteCode{
		{Code: "NOOP", Group: "default"},
		{Code: "EXPIRED", Group: "vip", ExpiredTime: common.GetTimestamp() - 1},
		{Code: "DISABLED", Group: "vip", Status: common.InviteCodeStatusDisabled},
		{Code: "REMOVED", Group: "removed"},
		{Code: "FULL", Group: "vip", MaxUses: 1, UsedCount: 1},
		{Code: "FIRST", Group: "vip"},
		{Code: "SECOND", Group: "svip"},
	}
	require.NoError(t, model.CreateInviteCodes(codes))
	for _, other := range []model.User{
		{Username: "disabled", Role: common.RoleCommonUser, AffCode: "disabled", Status: common.UserStatusDisabled},
		{Username: "custom", Role: common.RoleCommonUser, AffCode: "custom", Group: "DEFAULT", Status: common.UserStatusEnabled},
	} {
		require.NoError(t, model.DB.Create(&other).Error)
		_, err := model.ApplyInviteCode(other.Id, "FIRST")
		require.ErrorIs(t, err, model.ErrInvalidInviteCode)
	}
	for _, code := range codes[:5] {
		_, err := model.ApplyInviteCode(user.Id, code.Code)
		require.ErrorIs(t, err, model.ErrInvalidInviteCode)
		stored, err := model.GetInviteCodeById(code.Id)
		require.NoError(t, err)
		assert.Equal(t, code.UsedCount, stored.UsedCount)
	}
	var wg sync.WaitGroup
	results := make([]error, 2)
	for i, code := range codes[5:] {
		wg.Go(func() {
			_, results[i] = model.ApplyInviteCode(user.Id, code.Code)
		})
	}
	wg.Wait()
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	successes := 0
	for i, code := range codes[5:] {
		stored, err := model.GetInviteCodeById(code.Id)
		require.NoError(t, err)
		if results[i] == nil {
			successes++
			assert.Equal(t, code.Group, user.Group)
			assert.Equal(t, 1, stored.UsedCount)
		} else {
			assert.ErrorIs(t, results[i], model.ErrInvalidInviteCode)
			assert.Zero(t, stored.UsedCount)
		}
	}
	assert.Equal(t, 1, successes)
}
