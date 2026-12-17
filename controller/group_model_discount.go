package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

func GetGroupModelDiscountsByAdmin(c *gin.Context) {
	items, err := model.GetGroupModelDiscounts(c.Query("group"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    items,
	})
}

func UpdateGroupModelDiscountsByAdmin(c *gin.Context) {
	var payload struct {
		Group string            `json:"group"`
		Items common.RawMessage `json:"items"`
	}
	if err := common.DecodeJsonBody(c.Request.Body, &payload); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	inputs, err := model.ParseGroupModelDiscountRulesJSON(payload.Items)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	items, err := model.ReplaceGroupModelDiscounts(payload.Group, inputs)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	recordManageAudit(c, "group.model_discounts_update", map[string]any{
		"group": payload.Group,
		"count": len(items),
	})

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    items,
	})
}

func GetGroupModelDiscountCountsByAdmin(c *gin.Context) {
	counts, err := model.GetGroupModelDiscountCounts()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    counts,
	})
}

func GetGuestDisplayGroup(c *gin.Context) {
	common.ApiSuccess(c, model.GuestDisplayGroup())
}

func UpdateGuestDisplayGroup(c *gin.Context) {
	var req struct {
		Group *string `json:"group"`
	}
	if err := common.DecodeJsonBody(c.Request.Body, &req); err != nil || req.Group == nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := model.UpdateOptionsBulk(map[string]string{model.GuestDisplayGroupOption: *req.Group}); err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "option.update", map[string]any{"key": model.GuestDisplayGroupOption, "group": *req.Group})
	common.ApiSuccess(c, *req.Group)
}
