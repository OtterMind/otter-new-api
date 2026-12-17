package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

type updateUserModelDiscountsRequest struct {
	Items []struct {
		ModelName     string   `json:"model_name"`
		Discount      *float64 `json:"discount"`
		EffectiveFrom int64    `json:"effective_from"`
		EffectiveTo   int64    `json:"effective_to"`
		Remark        string   `json:"remark"`
	} `json:"items"`
}

func GetUserModelDiscountsByAdmin(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	user, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, user.Role) {
		common.ApiErrorT(c, "No permission to access users of same or higher level")
		return
	}

	items, err := model.GetUserModelDiscounts(id)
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

func UpdateUserModelDiscountsByAdmin(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	user, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, user.Role) {
		common.ApiErrorT(c, "No permission to update users of same or higher permission level")
		return
	}

	var req updateUserModelDiscountsRequest
	if err := common.DecodeJsonBody(c.Request.Body, &req); err != nil || req.Items == nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	inputs := make([]model.UserModelDiscountInput, len(req.Items))
	for i, item := range req.Items {
		if item.Discount == nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		inputs[i] = model.UserModelDiscountInput{
			ModelName: item.ModelName, Discount: *item.Discount,
			EffectiveFrom: item.EffectiveFrom, EffectiveTo: item.EffectiveTo,
			Remark: item.Remark,
		}
	}
	items, err := model.ReplaceUserModelDiscounts(id, user.Role, inputs)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	recordManageAuditFor(c, user.Id, "user.model_discounts_update", map[string]any{
		"id":       user.Id,
		"username": user.Username,
		"count":    len(items),
	})

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    items,
	})
}
