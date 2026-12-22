package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func filterPricingByUsableGroups(pricing []model.Pricing, usableGroup map[string]string, userGroup string) []model.Pricing {
	if len(pricing) == 0 {
		return pricing
	}
	if len(usableGroup) == 0 {
		return []model.Pricing{}
	}

	filtered := make([]model.Pricing, 0, len(pricing))
	policy := model.CurrentModelVisibility()
	for _, item := range pricing {
		if !policy.Allows(item.ModelName, userGroup) {
			continue
		}
		// The pricing cache is shared by all viewers.
		groups := make([]string, 0, len(item.EnableGroup))
		for _, group := range item.EnableGroup {
			if _, ok := usableGroup[group]; ok || group == "all" {
				groups = append(groups, group)
			}
		}
		if len(groups) > 0 {
			item.EnableGroup = groups
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func GetPricing(c *gin.Context) {
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	usableGroup := service.GetUserUsableGroups(userGroup)
	pricing := filterPricingByUsableGroups(model.GetPricing(), usableGroup, userGroup)
	groupRatio := ratio_setting.GetGroupRatioCopy()
	for group := range groupRatio {
		if _, ok := usableGroup[group]; !ok {
			delete(groupRatio, group)
			continue
		}
		if userGroup != "" {
			if ratio, ok := ratio_setting.GetGroupGroupRatio(userGroup, group); ok {
				groupRatio[group] = ratio
			}
		}
	}

	userModelDiscounts := make(map[string]float64)
	modelDiscountSources := make(map[string]string)
	// A guest can preview a group's model discounts without inheriting
	// its model visibility, routing choices, or group-specific ratios.
	userID := c.GetInt("id")
	discountGroup := userGroup
	now := common.GetTimestamp()
	var userDiscounts map[string]float64
	var err error
	if userID > 0 {
		userDiscounts, err = model.GetUserModelDiscountMapAt(userID, now)
		if err != nil {
			common.ApiError(c, err)
			return
		}
	} else {
		discountGroup = model.GuestDisplayGroup()
	}
	groupDiscounts, err := model.GetGroupModelDiscountMapAt(discountGroup, now)
	if err != nil {
		common.SysError(common.LogText("failed to load group model discounts (group=%s): %s", discountGroup, err.Error()))
		common.ApiErrorT(c, "Failed to load model pricing")
		return
	}
	if len(userDiscounts) > 0 || len(groupDiscounts) > 0 {
		for _, item := range pricing {
			resolved := model.MatchEffectiveModelDiscount(userDiscounts, groupDiscounts, discountGroup, item.ModelName, helper.ResolveBillingModelName(item.ModelName))
			if resolved.Matched {
				userModelDiscounts[item.ModelName] = resolved.Discount
				modelDiscountSources[item.ModelName] = resolved.Source
			}
		}
	}

	vendorIDs := make(map[int]bool)
	for _, item := range pricing {
		vendorIDs[item.VendorID] = true
	}
	vendors := make([]model.PricingVendor, 0, len(vendorIDs))
	for _, v := range model.GetVendors() {
		if vendorIDs[v.ID] {
			vendors = append(vendors, v)
		}
	}
	c.JSON(200, gin.H{
		"success":                true,
		"data":                   pricing,
		"vendors":                vendors,
		"group_ratio":            groupRatio,
		"usable_group":           usableGroup,
		"user_model_discounts":   userModelDiscounts,
		"model_discount_sources": modelDiscountSources,
		"guest_reference_prices": userID <= 0 && len(userModelDiscounts) > 0,
		"supported_endpoint":     model.PricingEndpoints(pricing),
		"auto_groups":            service.GetUserAutoGroup(userGroup),
		"model_order":            service.BuildModelSquareOrder(pricing),
		"pricing_version":        "a42d372ccf0b5dd13ecf71203521f9d2",
	})
}

type modelSquareUsage struct {
	ModelName  string `json:"model_name"`
	Icon       string `json:"icon,omitempty"`
	VendorName string `json:"vendor_name,omitempty"`
	VendorIcon string `json:"vendor_icon,omitempty"`
	Requests   int64  `json:"requests"`
	Tokens     int64  `json:"tokens"`
}

// GetModelSquareUsage lists every model of the model square, whichever group
// can see it, with its usage for the order preview.
func GetModelSquareUsage(c *gin.Context) {
	days := c.DefaultQuery("days", "7")
	if err := operation_setting.ValidateModelSquareOption("model_square_setting.sort_days", days); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	dayCount, _ := strconv.Atoi(days)
	totals, err := service.GetModelUsageTotals(dayCount)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	usage := make(map[string]model.ModelUsageTotal, len(totals))
	for _, total := range totals {
		usage[total.ModelName] = total
	}
	pricing := model.GetPricing()
	vendors := make(map[int]model.PricingVendor)
	for _, vendor := range model.GetVendors() {
		vendors[vendor.ID] = vendor
	}
	rows := make([]modelSquareUsage, 0, len(pricing))
	for _, item := range pricing {
		vendor := vendors[item.VendorID]
		total := usage[item.ModelName]
		rows = append(rows, modelSquareUsage{
			ModelName:  item.ModelName,
			Icon:       item.Icon,
			VendorName: vendor.Name,
			VendorIcon: vendor.Icon,
			Requests:   total.Requests,
			Tokens:     total.Tokens,
		})
	}
	common.ApiSuccess(c, rows)
}

func ResetModelRatio(c *gin.Context) {
	defaultStr := ratio_setting.DefaultModelRatio2JSONString()
	err := model.UpdateOption("ModelRatio", defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	err = ratio_setting.UpdateModelRatioByJSONString(defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccessT(c, "Model ratios reset", nil)
}
