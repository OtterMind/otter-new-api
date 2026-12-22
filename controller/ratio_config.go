package controller

import (
	"maps"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func GetRatioConfig(c *gin.Context) {
	if !ratio_setting.IsExposeRatioEnabled() {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("The ratio config API is not enabled"))
		return
	}

	data := billing_setting.GetPricingSyncData(map[string]any(ratio_setting.GetExposedData()))
	policy := model.CurrentModelVisibility()
	for key, raw := range data {
		switch values := raw.(type) {
		case map[string]float64:
			filtered := maps.Clone(values)
			maps.DeleteFunc(filtered, func(name string, _ float64) bool { return !policy.Allows(name, "") })
			data[key] = filtered
		case map[string]string:
			maps.DeleteFunc(values, func(name string, _ string) bool { return !policy.Allows(name, "") })
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    data,
	})
}
