package model

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm/clause"
)

const maxDiscountGroupNameLength = 64

// GroupModelDiscountSet stores all administrator-managed model discount rules
// for one user group as a single atomic JSON array row keyed by case-sensitive
// group_name.
type GroupModelDiscountSet struct {
	GroupName string `json:"group_name" gorm:"column:group_name;type:varchar(64);primaryKey"`
	RulesJSON string `json:"rules_json" gorm:"column:rules_json;type:text;not null"`
	CreatedAt int64  `json:"created_at" gorm:"autoCreateTime;column:created_at"`
	UpdatedAt int64  `json:"updated_at" gorm:"autoUpdateTime;column:updated_at"`
}

// NormalizeAndValidateGroupModelDiscounts validates a full list of discount
// items for one group, enforcing [0, 1] discount bounds and returning
// normalized copies without duplicate model keys.
func NormalizeAndValidateGroupModelDiscounts(items []UserModelDiscountInput) ([]UserModelDiscountInput, error) {
	return normalizeAndValidateModelDiscounts(items, MaxGroupModelDiscount)
}

// validateDiscountGroup validates that groupName refers to an
// existing non-auto group within the primary key length bound.
func validateDiscountGroup(groupName string) error {
	if groupName == "" || strings.TrimSpace(groupName) != groupName {
		return common.NewMessage("Invalid parameters")
	}
	if groupName == "auto" {
		return common.NewMessage("Auto group does not support model discounts")
	}
	if utf8.RuneCountInString(groupName) > maxDiscountGroupNameLength {
		return common.NewMessage("Group name is too long (max {{max}} characters)", map[string]any{"max": maxDiscountGroupNameLength})
	}
	if !ratio_setting.ContainsGroupRatio(groupName) {
		return common.NewMessage("Group {{group}} does not exist", map[string]any{"group": groupName})
	}
	return nil
}

// ParseGroupModelDiscountRulesJSON applies the same checks to admin writes
// and stored rows. Omitting a discount must never silently grant free access.
// Explicit nulls cannot clear a validity bound or the entire list.
func ParseGroupModelDiscountRulesJSON(raw []byte) ([]UserModelDiscountInput, error) {
	var rules []struct {
		ModelName     string            `json:"model_name"`
		Discount      *float64          `json:"discount"`
		EffectiveFrom common.RawMessage `json:"effective_from"`
		EffectiveTo   common.RawMessage `json:"effective_to"`
		Remark        common.RawMessage `json:"remark"`
	}
	if err := common.DecodeJsonBody(bytes.NewReader(raw), &rules); err != nil || rules == nil {
		return nil, common.NewMessage("Invalid parameters")
	}
	items := make([]UserModelDiscountInput, len(rules))
	for i, rule := range rules {
		item := &items[i]
		if rule.Discount == nil ||
			!decodeOptionalDiscountField(rule.EffectiveFrom, &item.EffectiveFrom) ||
			!decodeOptionalDiscountField(rule.EffectiveTo, &item.EffectiveTo) ||
			!decodeOptionalDiscountField(rule.Remark, &item.Remark) {
			return nil, common.NewMessage("Invalid parameters")
		}
		item.ModelName = rule.ModelName
		item.Discount = *rule.Discount
	}
	return NormalizeAndValidateGroupModelDiscounts(items)
}

func decodeOptionalDiscountField(raw common.RawMessage, target any) bool {
	return raw == nil || (!bytes.Equal(bytes.TrimSpace(raw), []byte("null")) && common.Unmarshal(raw, target) == nil)
}

// Most groups have no discount row. A miss is normal, not a database error.
func loadGroupModelDiscounts(groupName string) ([]UserModelDiscountInput, error) {
	var row GroupModelDiscountSet
	result := DB.Select("rules_json").Where("group_name = ?", groupName).Limit(1).Find(&row)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return []UserModelDiscountInput{}, nil
	}
	rules, err := ParseGroupModelDiscountRulesJSON([]byte(row.RulesJSON))
	if err != nil {
		return nil, fmt.Errorf("invalid stored group model discounts for group %s: %w", groupName, err)
	}
	return rules, nil
}

// GetGroupModelDiscounts lists all configured model discounts for a validated
// group directly from DB, sorted by model_name ascending.
func GetGroupModelDiscounts(groupName string) ([]UserModelDiscountInput, error) {
	if err := validateDiscountGroup(groupName); err != nil {
		return nil, err
	}
	items, err := loadGroupModelDiscounts(groupName)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b UserModelDiscountInput) int {
		return cmp.Compare(a.ModelName, b.ModelName)
	})
	return items, nil
}

// GetGroupModelDiscountCounts returns the count of configured discount rules
// per group directly from DB.
func GetGroupModelDiscountCounts() (map[string]int, error) {
	var rows []GroupModelDiscountSet
	if err := DB.Select("group_name", "rules_json").Find(&rows).Error; err != nil {
		return nil, err
	}
	// Include saved groups without rules so the first discount can be added.
	groups := ratio_setting.GetGroupRatioCopy()
	counts := make(map[string]int, len(groups))
	for group := range groups {
		if group != "" && group != "auto" {
			counts[group] = 0
		}
	}
	for _, row := range rows {
		if _, ok := counts[row.GroupName]; !ok {
			continue
		}
		items, err := ParseGroupModelDiscountRulesJSON([]byte(row.RulesJSON))
		if err != nil {
			return nil, fmt.Errorf("invalid stored group model discounts for group %s: %w", row.GroupName, err)
		}
		counts[row.GroupName] = len(items)
	}
	return counts, nil
}

// ReplaceGroupModelDiscounts atomically upserts or clears all model discount
// rules for a single validated group.
func ReplaceGroupModelDiscounts(groupName string, items []UserModelDiscountInput) ([]UserModelDiscountInput, error) {
	if err := validateDiscountGroup(groupName); err != nil {
		return nil, err
	}
	normalized, err := NormalizeAndValidateGroupModelDiscounts(items)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(normalized, func(a, b UserModelDiscountInput) int {
		return cmp.Compare(a.ModelName, b.ModelName)
	})

	if len(normalized) == 0 {
		if err := DB.Where("group_name = ?", groupName).Delete(&GroupModelDiscountSet{}).Error; err != nil {
			return nil, fmt.Errorf("failed to clear group model discounts: %w", err)
		}
		return []UserModelDiscountInput{}, nil
	}

	rulesJSON, err := common.Marshal(normalized)
	if err != nil {
		return nil, fmt.Errorf("failed to serialize group model discounts: %w", err)
	}
	now := common.GetTimestamp()
	record := GroupModelDiscountSet{
		GroupName: groupName,
		RulesJSON: string(rulesJSON),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "group_name"}},
		DoUpdates: clause.AssignmentColumns([]string{"rules_json", "updated_at"}),
	}).Create(&record).Error; err != nil {
		return nil, fmt.Errorf("failed to replace group model discounts: %w", err)
	}
	return normalized, nil
}

// GetGroupModelDiscountMapAt reads the authoritative active discount map for a
// group at Unix timestamp now directly from DB.
func GetGroupModelDiscountMapAt(groupName string, now int64) (map[string]float64, error) {
	if groupName == "" || groupName == "auto" || !ratio_setting.ContainsGroupRatio(groupName) || DB == nil {
		return nil, nil
	}
	rules, err := loadGroupModelDiscounts(groupName)
	if err != nil {
		return nil, err
	}
	if len(rules) == 0 {
		return nil, nil
	}
	active := make(map[string]float64, len(rules))
	for _, rule := range rules {
		if IsUserModelDiscountActiveAt(rule.EffectiveFrom, rule.EffectiveTo, now) {
			active[rule.ModelName] = rule.Discount
		}
	}
	return active, nil
}

// MatchEffectiveModelDiscount resolves the effective model discount with
// precedence: user overrides > group > 1.
func MatchEffectiveModelDiscount(userDiscounts, groupDiscounts map[string]float64, userGroup string, candidates ...string) types.ResolvedModelDiscount {
	if discount, _, ok := MatchUserModelDiscount(userDiscounts, candidates...); ok {
		return types.ResolvedModelDiscount{
			Discount: discount,
			Matched:  true,
			Source:   types.ModelDiscountSourceUser,
		}
	}
	if discount, _, ok := matchModelDiscount(groupDiscounts, MaxGroupModelDiscount, candidates...); ok {
		return types.ResolvedModelDiscount{
			Discount:      discount,
			Matched:       true,
			Source:        types.ModelDiscountSourceGroup,
			DiscountGroup: userGroup,
		}
	}
	return types.ResolvedModelDiscount{
		Discount: 1.0,
	}
}
