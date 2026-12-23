package controller

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type listModelsResponse struct {
	Success bool               `json:"success"`
	Data    []dto.OpenAIModels `json:"data"`
	Object  string             `json:"object"`
}

type userModelsResponse struct {
	Success bool     `json:"success"`
	Data    []string `json:"data"`
}

func setupModelListControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	initModelListColumnNames(t)

	gin.SetMode(gin.TestMode)
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db

	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Channel{}, &model.Ability{}, &model.Model{}, &model.Vendor{}))

	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	return db
}

func initModelListColumnNames(t *testing.T) {
	t.Helper()

	originalIsMasterNode := common.IsMasterNode
	originalSQLitePath := common.SQLitePath
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalSQLDSN, hadSQLDSN := os.LookupEnv("SQL_DSN")
	defer func() {
		common.IsMasterNode = originalIsMasterNode
		common.SQLitePath = originalSQLitePath
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		if hadSQLDSN {
			require.NoError(t, os.Setenv("SQL_DSN", originalSQLDSN))
		} else {
			require.NoError(t, os.Unsetenv("SQL_DSN"))
		}
	}()

	common.IsMasterNode = false
	common.SQLitePath = fmt.Sprintf("file:%s_init?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, os.Setenv("SQL_DSN", "local"))

	require.NoError(t, model.InitDB())
	if model.DB != nil {
		sqlDB, err := model.DB.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	}
}

func withTieredBillingConfig(t *testing.T, modes map[string]string, exprs map[string]string) {
	t.Helper()

	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		if strings.HasPrefix(key, "billing_setting.") {
			saved[key] = value
		}
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
		model.InvalidatePricingCache()
	})

	modeBytes, err := common.Marshal(modes)
	require.NoError(t, err)
	exprBytes, err := common.Marshal(exprs)
	require.NoError(t, err)

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": string(modeBytes),
		"billing_setting.billing_expr": string(exprBytes),
	}))
	model.InvalidatePricingCache()
}

func withSelfUseModeDisabled(t *testing.T) {
	t.Helper()

	original := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = false
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = original
	})
}

func withSelfUseModeEnabled(t *testing.T) {
	t.Helper()

	original := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = original
	})
}

func decodeListModelsPayload(t *testing.T, recorder *httptest.ResponseRecorder) listModelsResponse {
	t.Helper()

	require.Equal(t, http.StatusOK, recorder.Code)
	var payload listModelsResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	require.Equal(t, "list", payload.Object)
	return payload
}

func decodeListModelsResponse(t *testing.T, recorder *httptest.ResponseRecorder) map[string]struct{} {
	t.Helper()

	payload := decodeListModelsPayload(t, recorder)
	ids := make(map[string]struct{}, len(payload.Data))
	for _, item := range payload.Data {
		ids[item.Id] = struct{}{}
	}
	return ids
}

func pricingByModelName(pricings []model.Pricing) map[string]model.Pricing {
	byName := make(map[string]model.Pricing, len(pricings))
	for _, pricing := range pricings {
		byName[pricing.ModelName] = pricing
	}
	return byName
}

func modelSquareData[T any](t *testing.T, handler gin.HandlerFunc, path, userGroup string) T {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, path, nil)
	if userGroup != "" {
		common.SetContextKey(ctx, constant.ContextKeyUserGroup, userGroup)
	}
	handler(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool `json:"success"`
		Data    T    `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	return response.Data
}

func TestModelSquareGroupVisibility(t *testing.T) {
	originalGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})

	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Public"}`))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"internal":2}`))
			require.NoError(t, db.Create(&[]model.Ability{
				{Model: "shared", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "shared", Group: "internal", ChannelId: 1, Enabled: true},
				{Model: "private-only", Group: "internal", ChannelId: 1, Enabled: true},
				{Model: "wildcard", Group: "all", ChannelId: 1, Enabled: true},
				{Model: "wildcard", Group: "internal", ChannelId: 1, Enabled: true},
			}).Error)
			model.InvalidatePricingCache()
			t.Cleanup(model.InvalidatePricingCache)

			require.NoError(t, db.AutoMigrate(&model.UserModelDiscount{}, &model.GroupModelDiscountSet{}, &model.SystemTask{}, &model.QuotaData{}))
			require.NoError(t, db.Create(&[]model.UserModelDiscount{
				{UserId: 42, ModelName: "sh*", Discount: 0},
				{UserId: 42, ModelName: "private-only", Discount: 0.4},
			}).Error)
			_, err := model.ReplaceGroupModelDiscounts("default", []model.UserModelDiscountInput{
				{ModelName: "shared", Discount: 0.75},
				{ModelName: "private-only", Discount: 0.25},
			})
			require.NoError(t, err)
			_, err = model.ReplaceGroupModelDiscounts("internal", []model.UserModelDiscountInput{
				{ModelName: "sh*", Discount: 0.6, Remark: "private terms"},
				{ModelName: "wildcard", Discount: 0},
				{ModelName: "private-only", Discount: 0.1},
			})
			require.NoError(t, err)
			const guestPath = "/api/group/guest_display_group"
			saveGroup := func(body any, wantSuccess bool) {
				var response struct {
					Success bool `json:"success"`
				}
				modelManagementRequest(t, UpdateGuestDisplayGroup, http.MethodPut, guestPath, body, &response)
				require.Equal(t, wantSuccess, response.Success)
			}
			type prices struct {
				Success   bool               `json:"success"`
				Data      []model.Pricing    `json:"data"`
				Discounts map[string]float64 `json:"user_model_discounts"`
				Sources   map[string]string  `json:"model_discount_sources"`
				Reference bool               `json:"guest_reference_prices"`
				Ratios    map[string]float64 `json:"group_ratio"`
				Usable    map[string]string  `json:"usable_group"`
			}
			readPrices := func(id int) prices {
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing?group=internal", nil)
				if id > 0 {
					ctx.Set("id", id)
					common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
				}
				GetPricing(ctx)
				var response prices
				require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
				require.True(t, response.Success)
				assert.NotContains(t, recorder.Body.String(), "private terms")
				return response
			}
			before := readPrices(0)
			assert.Empty(t, before.Discounts)
			assert.Empty(t, before.Sources)
			assert.False(t, before.Reference)
			saveGroup(gin.H{"group": "internal"}, true)
			for _, invalid := range []any{gin.H{}, gin.H{"group": nil}, gin.H{"group": "auto"}, gin.H{"group": "missing"}} {
				saveGroup(invalid, false)
			}
			var selected struct {
				Data string `json:"data"`
			}
			modelManagementRequest(t, GetGuestDisplayGroup, http.MethodGet, guestPath, nil, &selected)
			require.Equal(t, "internal", selected.Data)
			var persisted model.Option
			require.NoError(t, db.First(&persisted, &model.Option{Key: model.GuestDisplayGroupOption}).Error)
			assert.Equal(t, "internal", persisted.Value)
			preview := readPrices(0)
			assert.True(t, preview.Reference)
			assert.Equal(t, map[string]float64{"shared": 0.6, "wildcard": 0}, preview.Discounts)
			assert.Equal(t, map[string]string{"shared": "group", "wildcard": "group"}, preview.Sources)
			assert.Equal(t, before.Usable, preview.Usable)
			assert.Equal(t, before.Ratios, preview.Ratios)
			guest := pricingByModelName(preview.Data)
			assert.Equal(t, []string{"default"}, guest["shared"].EnableGroup)
			assert.Equal(t, []string{"all"}, guest["wildcard"].EnableGroup)
			assert.NotContains(t, guest, "private-only")
			personal := readPrices(42)
			assert.False(t, personal.Reference)
			assert.Equal(t, map[string]float64{"shared": 0}, personal.Discounts)
			assert.Equal(t, map[string]string{"shared": "user"}, personal.Sources)
			account := readPrices(43)
			assert.False(t, account.Reference)
			assert.Equal(t, map[string]float64{"shared": 0.75}, account.Discounts)
			assert.Equal(t, map[string]string{"shared": "group"}, account.Sources)
			saveGroup(gin.H{"group": "default"}, true)
			assert.Equal(t, account.Discounts, readPrices(0).Discounts)
			saveGroup(gin.H{"group": ""}, true)
			assert.Empty(t, readPrices(0).Discounts)
			member := pricingByModelName(modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", "internal"))
			assert.ElementsMatch(t, []string{"default", "internal"}, member["shared"].EnableGroup)
			assert.Equal(t, []string{"internal"}, member["private-only"].EnableGroup)

			require.NoError(t, db.AutoMigrate(&model.PerfMetric{}))
			ts := time.Now().Add(-time.Hour).Unix()
			require.NoError(t, db.Create(&[]model.PerfMetric{
				{ModelName: "shared", Group: "default", BucketTs: ts, RequestCount: 1, SuccessCount: 1},
				{ModelName: "shared", Group: "internal", BucketTs: ts, RequestCount: 1},
				{ModelName: "private-only", Group: "internal", BucketTs: ts, RequestCount: 1},
			}).Error)
			const detailPath = "/api/perf-metrics?model=shared"
			const summaryPath = "/api/perf-metrics/summary?recent_model=private-only"
			detail := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath, "")
			require.Len(t, detail.Groups, 1)
			assert.Equal(t, "default", detail.Groups[0].Group)
			denied := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath+"&group=internal", "")
			assert.Empty(t, denied.Groups)
			summary := modelSquareData[perfmetrics.SummaryAllResult](t, GetPerfMetricsSummary, summaryPath, "")
			require.Len(t, summary.Models, 1)
			assert.Equal(t, "shared", summary.Models[0].ModelName)
			assert.Equal(t, 100.0, summary.Models[0].SuccessRate)
			assert.NotContains(t, summary.RecentSuccessSeries, "private-only")
			allowed := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath+"&group=internal", "internal")
			require.Len(t, allowed.Groups, 1)
			assert.Equal(t, "internal", allowed.Groups[0].Group)

			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{}`))
			assert.Empty(t, modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", ""))
			assert.Empty(t, modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath, "").Groups)
			assert.Empty(t, modelSquareData[perfmetrics.SummaryAllResult](t, GetPerfMetricsSummary, summaryPath, "").Models)
			dashboard := modelSquareData[perfmetrics.SummaryAllResult](t, GetDashboardPerfMetricsSummary, "/api/data/perf-metrics/summary", "")
			assert.Len(t, dashboard.Models, 2)
			require.NotNil(t, dashboard.Summary)
			assert.Equal(t, 33.33, dashboard.Summary.SuccessRate)
		})
	}
}

func TestModelSquareOrderFollowsSavedSetting(t *testing.T) {
	originalGroups := setting.UserUsableGroups2JSONString()
	originalOrder := *operation_setting.GetModelSquareSetting()
	originalDataExport := common.DataExportEnabled
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups))
		*operation_setting.GetModelSquareSetting() = originalOrder
		common.DataExportEnabled = originalDataExport
	})

	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			// The service caches usage across databases, so usage ordering is
			// covered in the service tests and the query is checked directly below.
			common.DataExportEnabled = false
			*operation_setting.GetModelSquareSetting() = operation_setting.ModelSquareSetting{SortMode: "manual", SortMetric: "tokens", SortDays: 7, SortModels: []string{}}
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Public"}`))
			vendor := model.Vendor{Name: "Acme", Icon: "Acme.Color"}
			require.NoError(t, db.Create(&vendor).Error)
			require.NoError(t, db.Create(&model.Model{ModelName: "vip-only", Icon: "Vip.Color", VendorID: vendor.Id, Status: 1}).Error)
			require.NoError(t, db.Create(&[]model.Ability{
				{Model: "alpha", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "gamma", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "vip-only", Group: "vip", ChannelId: 1, Enabled: true},
			}).Error)
			model.InvalidatePricingCache()
			t.Cleanup(model.InvalidatePricingCache)

			manual := []string{"gamma", "alpha"}
			for _, step := range []struct {
				key, value string
				rejected   bool
				want       []string
			}{
				{want: []string{}},
				{key: "model_square_setting.sort_models", value: `["gamma","vip-only","alpha","gamma"]`, want: manual},
				{key: "model_square_setting.sort_mode", value: "random", rejected: true, want: manual},
				{key: "model_square_setting.sort_metric", value: "cost", rejected: true, want: manual},
				{key: "model_square_setting.sort_days", value: "3", rejected: true, want: manual},
				{key: "model_square_setting.sort_models", value: `"gamma"`, rejected: true, want: manual},
			} {
				if step.key != "" {
					err := model.UpdateOption(step.key, step.value)
					if step.rejected {
						require.Error(t, err, step.key)
					} else {
						require.NoError(t, err, step.key)
					}
				}
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)
				GetPricing(ctx)
				require.Equal(t, http.StatusOK, recorder.Code)
				var response struct {
					ModelOrder map[string][]string `json:"model_order"`
				}
				require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
				assert.Equal(t, map[string][]string{"recommended": step.want, "requests": {}, "tokens": {}}, response.ModelOrder, step.key)
			}

			// The admin preview offers the models of every group.
			assert.ElementsMatch(t, []modelSquareUsage{
				{ModelName: "alpha"},
				{ModelName: "gamma"},
				{ModelName: "vip-only", Icon: "Vip.Color", VendorName: "Acme", VendorIcon: "Acme.Color"},
			}, modelSquareData[[]modelSquareUsage](t, GetModelSquareUsage, "/api/models/square_usage?days=7", ""))

			require.NoError(t, db.AutoMigrate(&model.QuotaData{}))
			now := time.Now().Unix()
			require.NoError(t, db.Create(&[]model.QuotaData{
				{UserID: 1, Username: "a", ModelName: "alpha", CreatedAt: now - 3600, Count: 3, TokenUsed: 100},
				{UserID: 2, Username: "b", ModelName: "alpha", CreatedAt: now - 7200, Count: 2},
				{UserID: 1, Username: "a", ModelName: "vip-only", CreatedAt: now - 3600, Count: 1},
				{UserID: 1, Username: "a", ModelName: "gamma", CreatedAt: now - 8*24*3600, Count: 9, TokenUsed: 900},
				{UserID: 1, Username: "a", ModelName: "", CreatedAt: now - 3600, Count: 4, TokenUsed: 40},
			}).Error)
			totals, err := model.GetModelUsageTotals(now-7*24*3600, now)
			require.NoError(t, err)
			assert.ElementsMatch(t, []model.ModelUsageTotal{
				{ModelName: "alpha", Requests: 5, Tokens: 100},
				{ModelName: "vip-only", Requests: 1},
			}, totals)
		})
	}
}

func decodeUserModelsResponse(t *testing.T, recorder *httptest.ResponseRecorder) []string {
	t.Helper()

	require.Equal(t, http.StatusOK, recorder.Code)
	var payload userModelsResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	return payload.Data
}

func TestGetUserModelsFiltersByRequestedGroup(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       1002,
		Username: "playground-model-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "zz-default-only-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-disabled-model", ChannelId: 1, Enabled: false},
	}).Error)

	defaultRecorder := httptest.NewRecorder()
	defaultContext, _ := gin.CreateTestContext(defaultRecorder)
	defaultContext.Request = httptest.NewRequest(http.MethodGet, "/api/user/models?group=default", nil)
	defaultContext.Set("id", 1002)

	GetUserModels(defaultContext)

	defaultModels := decodeUserModelsResponse(t, defaultRecorder)
	require.ElementsMatch(t, []string{"zz-default-only-model"}, defaultModels)

	vipRecorder := httptest.NewRecorder()
	vipContext, _ := gin.CreateTestContext(vipRecorder)
	vipContext.Request = httptest.NewRequest(http.MethodGet, "/api/user/models?group=vip", nil)
	vipContext.Set("id", 1002)

	GetUserModels(vipContext)

	require.Empty(t, decodeUserModelsResponse(t, vipRecorder))
}

func TestGetUserModelsExpandsAutoGroupsInConfiguredOrder(t *testing.T) {
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalSpecialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup.ReadAll()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		specialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
		specialGroups.Clear()
		specialGroups.AddAll(originalSpecialGroups)
	})

	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["vip","default","unavailable"]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"auto":"自动分组","default":"默认分组","unavailable":"不可用分组"}`))
	specialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	specialGroups.Clear()
	specialGroups.Set("default", map[string]string{
		"+:vip":         "VIP 分组",
		"-:unavailable": "",
	})

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       1003,
		Username: "playground-auto-model-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "vip", Model: "zz-vip-model", ChannelId: 1, Enabled: true},
		{Group: "vip", Model: "zz-shared-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-default-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-shared-model", ChannelId: 2, Enabled: true},
		{Group: "unavailable", Model: "zz-unavailable-model", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodGet, "/api/user/models?group=auto", nil)
	context.Set("id", 1003)

	GetUserModels(context)

	models := decodeUserModelsResponse(t, recorder)
	require.Len(t, models, 3)
	assert.ElementsMatch(t, []string{"zz-vip-model", "zz-shared-model"}, models[:2])
	assert.Equal(t, "zz-default-model", models[2])
}

func TestListModelsIncludesTieredBillingModel(t *testing.T) {
	withSelfUseModeDisabled(t)
	withTieredBillingConfig(t, map[string]string{
		"zz-tiered-visible-model":      "tiered_expr",
		"zz-tiered-empty-expr-model":   "tiered_expr",
		"zz-tiered-missing-expr-model": "tiered_expr",
	}, map[string]string{
		"zz-tiered-visible-model":    `tier("base", p * 1 + c * 2)`,
		"zz-tiered-empty-expr-model": "   ",
	})

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       1001,
		Username: "model-list-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "zz-tiered-visible-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-tiered-empty-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-tiered-missing-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-unpriced-model", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	ctx.Set("id", 1001)

	ListModels(ctx, constant.ChannelTypeOpenAI)

	ids := decodeListModelsResponse(t, recorder)
	require.Contains(t, ids, "zz-tiered-visible-model")
	require.NotContains(t, ids, "zz-tiered-empty-expr-model")
	require.NotContains(t, ids, "zz-tiered-missing-expr-model")
	require.NotContains(t, ids, "zz-unpriced-model")

	pricingByName := pricingByModelName(model.GetPricing())
	visiblePricing, ok := pricingByName["zz-tiered-visible-model"]
	require.True(t, ok)
	require.Equal(t, "tiered_expr", visiblePricing.BillingMode)
	require.NotEmpty(t, visiblePricing.BillingExpr)

	emptyExprPricing, ok := pricingByName["zz-tiered-empty-expr-model"]
	require.True(t, ok)
	require.Empty(t, emptyExprPricing.BillingMode)
	require.Empty(t, emptyExprPricing.BillingExpr)

	missingExprPricing, ok := pricingByName["zz-tiered-missing-expr-model"]
	require.True(t, ok)
	require.Empty(t, missingExprPricing.BillingMode)
	require.Empty(t, missingExprPricing.BillingExpr)
}

func TestListModelsUsesAdvancedCustomEndpointTypesFromPricingCache(t *testing.T) {
	withSelfUseModeEnabled(t)
	db := setupModelListControllerTestDB(t)

	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() {
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		model.InvalidatePricingCache()
	})

	require.NoError(t, db.Create(&model.User{
		Id:       1003,
		Username: "advanced-custom-model-list-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)

	channel := &model.Channel{
		Id:     701,
		Type:   constant.ChannelTypeAdvancedCustom,
		Key:    "advanced-custom-key",
		Status: common.ChannelStatusEnabled,
		Name:   "advanced-custom-channel",
		Group:  "default",
		Models: "gemini-3.5-flash",
	}
	channel.SetOtherSettings(dto.ChannelOtherSettings{
		AdvancedCustom: &dto.AdvancedCustomConfig{
			Routes: []dto.AdvancedCustomRoute{
				{
					IncomingPath: "/v1/chat/completions",
					UpstreamPath: "/v1/chat/completions",
				},
				{
					IncomingPath: "/v1/responses",
					UpstreamPath: "/v1beta/models/{model}:generateContent",
					Converter:    "openai_responses_to_gemini_generate_content",
					Models:       []string{"re:^gemini-"},
				},
			},
		},
	})
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "default",
		Model:     "gemini-3.5-flash",
		ChannelId: 701,
		Enabled:   true,
	}).Error)

	model.InitChannelCache()
	model.GetPricing()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	ctx.Set("id", 1003)

	ListModels(ctx, constant.ChannelTypeOpenAI)

	payload := decodeListModelsPayload(t, recorder)
	require.Len(t, payload.Data, 1)
	require.Equal(t, "gemini-3.5-flash", payload.Data[0].Id)
	require.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
	}, payload.Data[0].SupportedEndpointTypes)
}

func TestListModelsTokenLimitIncludesTieredBillingModel(t *testing.T) {
	withSelfUseModeDisabled(t)
	withTieredBillingConfig(t, map[string]string{
		"zz-token-tiered-visible-model":      "tiered_expr",
		"zz-token-tiered-empty-expr-model":   "tiered_expr",
		"zz-token-tiered-missing-expr-model": "tiered_expr",
	}, map[string]string{
		"zz-token-tiered-visible-model":    `tier("base", p * 1 + c * 2)`,
		"zz-token-tiered-empty-expr-model": "",
	})
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "zz-token-tiered-visible-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-token-tiered-empty-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-token-tiered-missing-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-token-unpriced-model", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimit, map[string]bool{
		"zz-token-tiered-visible-model":      true,
		"zz-token-tiered-empty-expr-model":   true,
		"zz-token-tiered-missing-expr-model": true,
		"zz-token-unpriced-model":            true,
	})

	ListModels(ctx, constant.ChannelTypeOpenAI)

	ids := decodeListModelsResponse(t, recorder)
	require.Contains(t, ids, "zz-token-tiered-visible-model")
	require.NotContains(t, ids, "zz-token-tiered-empty-expr-model")
	require.NotContains(t, ids, "zz-token-tiered-missing-expr-model")
	require.NotContains(t, ids, "zz-token-unpriced-model")
}

func TestListModelsTokenLimitUsesResolvedCustomAutoGroups(t *testing.T) {
	withSelfUseModeEnabled(t)
	originalMax := setting.GetMaxTokenAutoGroups()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("5"))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", originalMax)))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "vip", Model: "zz-vip-allowed", ChannelId: 1, Enabled: true},
		{Group: "vip", Model: "zz-vip-denied", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-default-outside-snapshot", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenGroup, "auto")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip"})
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimit, map[string]bool{
		"zz-vip-allowed":              true,
		"zz-default-outside-snapshot": true,
		"zz-not-enabled":              true,
	})

	ListModels(ctx, constant.ChannelTypeOpenAI)
	ids := decodeListModelsResponse(t, recorder)
	require.Equal(t, map[string]struct{}{"zz-vip-allowed": {}}, ids)

	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`))
	emptyRecorder := httptest.NewRecorder()
	emptyCtx, _ := gin.CreateTestContext(emptyRecorder)
	emptyCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	common.SetContextKey(emptyCtx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenGroup, "auto")
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenAutoGroups, []string{"vip"})
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenModelLimit, map[string]bool{"zz-vip-allowed": true})

	require.NotPanics(t, func() {
		ListModels(emptyCtx, constant.ChannelTypeAnthropic)
	})
	var anthropicResponse struct {
		Data    []dto.AnthropicModel `json:"data"`
		FirstID string               `json:"first_id"`
		LastID  string               `json:"last_id"`
	}
	require.NoError(t, common.Unmarshal(emptyRecorder.Body.Bytes(), &anthropicResponse))
	require.Empty(t, anthropicResponse.Data)
	require.Empty(t, anthropicResponse.FirstID)
	require.Empty(t, anthropicResponse.LastID)
}

func TestSetupLoginDoesNotTouchPasswordWhenPasswordFieldOmitted(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.AuditLog{}, &model.UserSession{}, &model.TwoFA{}, &model.PasskeyCredential{}))

	hashedPassword, err := common.Password2Hash("CurrentPassword123")
	require.NoError(t, err)
	user := &model.User{
		Username: "twofa-user",
		Password: hashedPassword,
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
	}
	require.NoError(t, db.Create(user).Error)

	router := gin.New()
	router.GET("/", func(c *gin.Context) {
		setupLogin(&model.User{
			Id:          user.Id,
			AuthVersion: user.AuthVersion,
			Username:    user.Username,
			Role:        user.Role,
			Status:      user.Status,
			Group:       user.Group,
		}, nil, c)
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Equal(t, hashedPassword, stored.Password)
}

func TestModelVisibilityBatchAndAccess(t *testing.T) {
	require.NoError(t, i18n.Init())
	withSelfUseModeEnabled(t)
	originalGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})
	for _, d := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(d.kind, func(t *testing.T) {
			if d.env != "" && os.Getenv(d.env) == "" {
				t.Skip("set " + d.env)
			}
			db := modelManagementDB(t, d.kind, os.Getenv(d.env))
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.QuotaData{}, &model.GroupModelDiscountSet{}, &model.UserModelDiscount{}, &model.PerfMetric{}))
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Public"}`))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"partner":0.8}`))
			names := []string{"gpt-4o", "private-b"}
			t.Cleanup(func() {
				require.NoError(t, model.UpdateModelVisibility(names, model.ModelVisibility{Mode: "public"}))
				model.InvalidatePricingCache()
			})
			require.NoError(t, db.Create(&model.Channel{Id: 1, Name: "mixed", Type: constant.ChannelTypeOpenAI, Key: "test-channel", Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-4o,private-b,shared"}).Error)
			require.NoError(t, db.Create(&[]model.Ability{
				{Model: "gpt-4o", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "private-b", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "shared", Group: "default", ChannelId: 1, Enabled: true},
			}).Error)
			require.NoError(t, db.Create(&model.Model{ModelName: "gpt-4o", Endpoints: fmt.Sprintf(`{"%s":"/restricted/path"}`, constant.EndpointTypeOpenAI)}).Error)
			model.InvalidatePricingCache()
			_, err := model.ReplaceGroupModelDiscounts("partner", []model.UserModelDiscountInput{{ModelName: "gpt-4o", Discount: 0.6}})
			require.NoError(t, err)
			require.NoError(t, db.Create(&model.QuotaData{ModelName: "gpt-4o", CreatedAt: common.GetTimestamp(), TokenUsed: 100}).Error)
			before, err := service.GetRankingsSnapshot("week")
			require.NoError(t, err)
			require.NotEmpty(t, before.Models)
			save := func(models []string, mode string, groups []string, want bool) {
				var result struct {
					Success bool `json:"success"`
				}
				res := modelManagementRequest(t, UpdateModelVisibility, http.MethodPut, "/api/models/visibility", gin.H{"models": models, "visibility": gin.H{"mode": mode, "groups": groups}}, &result)
				require.Equal(t, want, result.Success, res.Body.String())
			}
			save(names, "groups", []string{"partner"}, true)
			save(names, "groups", nil, false)
			save(names, "groups", []string{"default", "missing"}, false)
			save([]string{"gpt-4o", ""}, "public", nil, false)
			require.NoError(t, model.LoadOptionsFromDatabase())
			assert.Error(t, model.UpdateOption("ModelVisibility", "{}"))
			if d.kind == "mysql" {
				assert.False(t, model.CurrentModelVisibility().Allows("GPT-4O ", "default"))
				assert.True(t, model.CurrentModelVisibility().Allows("GPT-4O", "partner"))
			}
			after, err := service.GetRankingsSnapshot("week")
			require.NoError(t, err)
			assert.Empty(t, after.Models)
			rows, _, err := model.SearchModelsWithChannels("", "", "", "", 0, -1)
			require.NoError(t, err)
			require.NoError(t, enrichModels(rows))
			require.Len(t, rows, 3)
			for _, row := range rows {
				if row.ModelName != "shared" {
					require.NotNil(t, row.Visibility)
					assert.Equal(t, []string{"partner"}, row.Visibility.Groups)
				}
			}
			for _, account := range []string{"", "default", "partner"} {
				var catalog struct {
					Data      []model.Pricing                `json:"data"`
					Endpoints map[string]common.EndpointInfo `json:"supported_endpoint"`
				}
				modelManagementRequest(t, func(ctx *gin.Context) {
					common.SetContextKey(ctx, constant.ContextKeyUserGroup, account)
					GetPricing(ctx)
				}, http.MethodGet, "/api/pricing?group=partner", nil, &catalog)
				prices := pricingByModelName(catalog.Data)
				assert.Contains(t, prices, "shared")
				path := "/v1/chat/completions"
				if account == "partner" {
					path = "/restricted/path"
				}
				assert.Equal(t, path, catalog.Endpoints[string(constant.EndpointTypeOpenAI)].Path)
				for _, name := range names {
					_, ok := prices[name]
					assert.Equal(t, account == "partner", ok)
				}
				if account == "" {
					continue
				}
				rr := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rr)
				common.SetContextKey(c, constant.ContextKeyUserGroup, account)
				common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
				ListModels(c, constant.ChannelTypeOpenAI)
				ids := decodeListModelsResponse(t, rr)
				assert.Contains(t, ids, "shared")
				_, ok := ids["gpt-4o"]
				assert.Equal(t, account == "partner", ok)
				detail := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(detail)
				ctx.Params = gin.Params{{Key: "model", Value: "gpt-4o"}}
				common.SetContextKey(ctx, constant.ContextKeyUserGroup, account)
				common.SetContextKey(ctx, constant.ContextKeyTokenGroup, "default")
				RetrieveModel(ctx, constant.ChannelTypeOpenAI)
				if account == "partner" {
					assert.Contains(t, detail.Body.String(), `"id":"gpt-4o"`)
				} else {
					assert.Contains(t, detail.Body.String(), "model_not_found")
				}
			}
			rr := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rr)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)
			common.SetContextKey(c, constant.ContextKeyUserGroup, "partner")
			c.Set("id", 42)
			GetPricing(c)
			var prices struct {
				Discounts map[string]float64 `json:"user_model_discounts"`
			}
			require.NoError(t, common.Unmarshal(rr.Body.Bytes(), &prices))
			assert.Equal(t, 0.6, prices.Discounts["gpt-4o"])
			assert.Equal(t, 0.8, ratio_setting.GetGroupRatio("partner"))
			assert.ElementsMatch(t, []string{"shared", "private-b", "gpt-4o"}, model.GetGroupEnabledModels("default"))
			require.NoError(t, db.Create(&model.PerfMetric{ModelName: "gpt-4o", Group: "default", BucketTs: time.Now().Add(-time.Hour).Unix(), RequestCount: 1, SuccessCount: 1}).Error)
			summary := modelSquareData[perfmetrics.SummaryAllResult](t, GetPerfMetricsSummary, "/api/perf-metrics/summary?recent_model=gpt-4o", "default")
			assert.Empty(t, summary.Models)
			assert.Empty(t, summary.RecentSuccessSeries)
			assert.Len(t, modelSquareData[perfmetrics.SummaryAllResult](t, GetPerfMetricsSummary, "/api/perf-metrics/summary", "partner").Models, 1)
			exposed := ratio_setting.IsExposeRatioEnabled()
			t.Cleanup(func() { ratio_setting.SetExposeRatioEnabled(exposed); ratio_setting.InvalidateExposedDataCache() })
			ratio_setting.SetExposeRatioEnabled(true)
			require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":2,"shared":1}`))
			ratio_setting.InvalidateExposedDataCache()
			ratios := modelSquareData[map[string]map[string]any](t, GetRatioConfig, "/api/ratio_config", "")
			assert.Contains(t, ratios["model_ratio"], "shared")
			for _, values := range ratios {
				assert.NotContains(t, values, "gpt-4o")
			}
			require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 1).Update("model_mapping", `{"shared":"bridge","bridge":"gpt-4o","gpt-4o":"upstream"}`).Error)
			save([]string{"gpt-4-gizmo-special"}, "hidden", nil, true)
			assert.False(t, model.CurrentModelVisibility().Allows("gpt-4-gizmo-special@temperature:0.2", "partner"))
			save([]string{"gpt-4-gizmo-special"}, "public", nil, true)
			for _, tc := range []struct {
				name, account, route string
				allowed              bool
			}{
				{"private-b", "default", "partner", false},
				{"gpt-4o@temperature:0.2", "default", "default", false},
				{"gpt-4o", "partner", "default", true},
				{"shared", "default", "default", false},
				{"shared", "partner", "default", true},
			} {
				rec := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(rec)
				ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(fmt.Sprintf(`{"model":%q}`, tc.name)))
				ctx.Request.Header.Set("Content-Type", "application/json")
				common.SetContextKey(ctx, constant.ContextKeyUserGroup, tc.account)
				common.SetContextKey(ctx, constant.ContextKeyUsingGroup, tc.route)
				middleware.Distribute()(ctx)
				if tc.allowed {
					assert.False(t, ctx.IsAborted(), rec.Body.String())
					assert.Equal(t, 1, common.GetContextKeyInt(ctx, constant.ContextKeyChannelId))
					assert.Equal(t, tc.route, common.GetContextKeyString(ctx, constant.ContextKeyUsingGroup))
					continue
				}
				assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
				assert.True(t, ctx.IsAborted())
			}
			save(names[:1], "hidden", nil, true)
			save(names[1:], "authenticated", nil, true)
			assert.False(t, model.CurrentModelVisibility().Allows("gpt-4o", "partner"))
			assert.False(t, model.CurrentModelVisibility().Allows("private-b", ""))
			assert.True(t, model.CurrentModelVisibility().Allows("private-b", "default"))
			save(names, "public", nil, true)
			ratios = modelSquareData[map[string]map[string]any](t, GetRatioConfig, "/api/ratio_config", "")
			assert.Contains(t, ratios["model_ratio"], "gpt-4o")
			assert.True(t, model.CurrentModelVisibility().Allows("gpt-4o", ""))
		})
	}
}

func TestSharedDefaultChannels(t *testing.T) {
	require.NoError(t, i18n.Init())
	withSelfUseModeEnabled(t)
	originalShared := common.ShareDefaultChannels
	originalGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		common.ShareDefaultChannels = originalShared
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})
	for _, d := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(d.kind, func(t *testing.T) {
			if d.env != "" && os.Getenv(d.env) == "" {
				t.Skip("set " + d.env)
			}
			db := modelManagementDB(t, d.kind, os.Getenv(d.env))
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.GroupModelDiscountSet{}, &model.UserModelDiscount{}))
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Public","partner":"Partner"}`))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"partner":0.8,"other":1}`))
			names := []string{"public-model", "partner-only", "default-only"}
			require.NoError(t, db.Create(&model.Channel{Id: 1, Name: "shared", Type: constant.ChannelTypeOpenAI, Key: "test", Status: common.ChannelStatusEnabled, Group: "default", Models: strings.Join(names, ",")}).Error)
			for _, name := range names {
				require.NoError(t, db.Create(&model.Ability{Model: name, Group: "default", ChannelId: 1, Enabled: true}).Error)
			}
			t.Cleanup(func() {
				require.NoError(t, model.UpdateModelVisibility(names, model.ModelVisibility{Mode: "public"}))
				model.InvalidatePricingCache()
			})
			for _, group := range []string{"partner", "default"} {
				require.NoError(t, model.UpdateModelVisibility([]string{group + "-only"}, model.ModelVisibility{Mode: "groups", Groups: []string{group}}))
			}
			_, err := model.ReplaceGroupModelDiscounts("partner", []model.UserModelDiscountInput{{ModelName: "public-model", Discount: 0.6}})
			require.NoError(t, err)
			for _, tc := range []struct {
				account, token  string
				shared, limited bool
				want            []string
			}{
				{"partner", "", false, false, nil},
				{"partner", "", true, false, names[:2]},
				{"partner", "partner", true, true, names[:1]},
				{"partner", "auto", true, false, names[:2]},
				{"other", "", true, false, names[:1]},
				{"default", "partner", true, false, []string{"public-model", "default-only"}},
				{"removed", "", true, false, nil},
			} {
				common.ShareDefaultChannels = tc.shared
				route := tc.token
				if route == "" {
					route = tc.account
				}
				setup := func(ctx *gin.Context) {
					common.SetContextKey(ctx, constant.ContextKeyUserGroup, tc.account)
					common.SetContextKey(ctx, constant.ContextKeyTokenGroup, tc.token)
					common.SetContextKey(ctx, constant.ContextKeyUsingGroup, route)
					if tc.token == "auto" {
						common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"partner", "default"})
					}
					if tc.limited {
						common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, true)
						common.SetContextKey(ctx, constant.ContextKeyTokenModelLimit, map[string]bool{"public-model": true})
					}
				}
				rec := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(rec)
				setup(ctx)
				ListModels(ctx, constant.ChannelTypeOpenAI)
				ids := decodeListModelsResponse(t, rec)
				assert.ElementsMatch(t, tc.want, slices.Collect(maps.Keys(ids)), "%+v", tc)
				for _, name := range names {
					detail := httptest.NewRecorder()
					lookup, _ := gin.CreateTestContext(detail)
					setup(lookup)
					lookup.Params = gin.Params{{Key: "model", Value: name}}
					RetrieveModel(lookup, constant.ChannelTypeOpenAI)
					if slices.Contains(tc.want, name) {
						assert.Contains(t, detail.Body.String(), fmt.Sprintf(`"id":%q`, name))
					} else {
						assert.Contains(t, detail.Body.String(), "model_not_found")
					}

					res := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(res)
					setup(c)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(fmt.Sprintf(`{"model":%q}`, name)))
					c.Request.Header.Set("Content-Type", "application/json")
					middleware.Distribute()(c)
					if !slices.Contains(tc.want, name) {
						want := http.StatusForbidden
						if len(tc.want) == 0 && (name == "public-model" || name == tc.account+"-only") {
							want = http.StatusNotFound
						}
						assert.Equal(t, want, res.Code, "%+v %s", tc, name)
						continue
					}
					require.False(t, c.IsAborted(), res.Body.String())
					assert.Equal(t, 1, common.GetContextKeyInt(c, constant.ContextKeyChannelId))
					if tc.account == "partner" && name == "public-model" {
						info := &relaycommon.RelayInfo{
							UserId:          42,
							UserGroup:       common.GetContextKeyString(c, constant.ContextKeyUserGroup),
							UsingGroup:      common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
							OriginModelName: name,
						}
						assert.Equal(t, 0.8, helper.HandleGroupRatio(c, info).GroupRatio)
						discount, err := helper.ResolveModelDiscount(info)
						require.NoError(t, err)
						assert.Equal(t, 0.6, discount.Discount)
					}
				}
			}
		})
	}
}
