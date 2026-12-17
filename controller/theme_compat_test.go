package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateOptionRejectsRetiredFrontendTheme(t *testing.T) {
	response := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(response)
	context.Request = httptest.NewRequest(
		http.MethodPut,
		"/api/option/",
		strings.NewReader(`{"key":"theme.frontend","value":"classic"}`),
	)

	UpdateOption(context)

	assert.Equal(t, http.StatusOK, response.Code)
	assert.JSONEq(t, `{"success":false,"message":"The Classic frontend has been removed. The theme can only be set to default","message_key":"The Classic frontend has been removed. The theme can only be set to default"}`, response.Body.String())
}

func TestGetStatusAdvertisesDefaultDashboard(t *testing.T) {
	previousMap := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = previousMap })
	response := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(response)
	context.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)

	GetStatus(context)

	var payload struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
	assert.True(t, payload.Success)
	assert.Equal(t, "default", payload.Data["theme"])
}

func TestStatusSiteBranding(t *testing.T) {
	oldName, oldLogo := common.SystemName, common.Logo
	t.Cleanup(func() { common.SystemName, common.Logo = oldName, oldLogo })

	for _, tc := range []struct {
		name, systemName, logo, wantName, wantLogo string
	}{
		{"default installation", "New API", "", "Nubase", "/landing/assets/nubase-mark.webp"},
		{"legacy asset", "Nubase", "/logo.png", "Nubase", "/landing/assets/nubase-mark.webp"},
		{"configured brand", "Partner", "https://example.org/mark.svg", "Partner", "https://example.org/mark.svg"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common.SystemName, common.Logo = tc.systemName, tc.logo
			response := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(response)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)
			GetStatus(ctx)

			var result struct {
				Data map[string]any `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, tc.wantName, result.Data["system_name"])
			assert.Equal(t, tc.wantLogo, result.Data["logo"])
		})
	}
}
