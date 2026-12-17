package model

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

const (
	MaxUserModelDiscount     = 100.0
	MaxGroupModelDiscount    = 1.0
	UserModelNameMaxLength   = 255
	UserModelRemarkMaxLength = 255
)

// UserModelDiscount stores an administrator-managed per-user, per-model
// pricing discount multiplier with an optional [EffectiveFrom, EffectiveTo)
// Unix-second validity window (0 means unbounded). A value of 0.8 charges 80%
// of the normal group-adjusted price, 0 makes the model free for that user,
// and values > 1 apply a surcharge up to MaxUserModelDiscount.
type UserModelDiscount struct {
	Id            int               `json:"id"`
	UserId        int               `json:"user_id" gorm:"not null;uniqueIndex:uk_user_model_discounts_user_model,priority:1"`
	ModelName     discountModelName `json:"model_name" gorm:"not null;uniqueIndex:uk_user_model_discounts_user_model,priority:2"`
	Discount      float64           `json:"discount" gorm:"not null"`
	EffectiveFrom int64             `json:"effective_from" gorm:"not null;default:0;column:effective_from"`
	EffectiveTo   int64             `json:"effective_to" gorm:"not null;default:0;column:effective_to"`
	Remark        string            `json:"remark,omitempty" gorm:"type:varchar(255);not null;default:''"`
	CreatedAt     int64             `json:"created_at" gorm:"autoCreateTime;column:created_at"`
	UpdatedAt     int64             `json:"updated_at" gorm:"autoUpdateTime;column:updated_at"`
}

// Match Go's case-sensitive model identifiers even on case-insensitive MySQL databases.
type discountModelName string

func (discountModelName) GormDBDataType(_ *gorm.DB, _ *schema.Field) string {
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		return "VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin"
	}
	return "VARCHAR(255)"
}

// UserModelDiscountInput is the validated payload item accepted by admin APIs.
type UserModelDiscountInput struct {
	ModelName     string  `json:"model_name"`
	Discount      float64 `json:"discount"`
	EffectiveFrom int64   `json:"effective_from"`
	EffectiveTo   int64   `json:"effective_to"`
	Remark        string  `json:"remark,omitempty"`
}

func isValidModelDiscount(discount, maxDiscount float64) bool {
	return !math.IsNaN(discount) && !math.IsInf(discount, 0) && discount >= 0 && discount <= maxDiscount
}

// IsValidUserModelDiscount reports whether discount is a finite value within
// [0, MaxUserModelDiscount].
func IsValidUserModelDiscount(discount float64) bool {
	return isValidModelDiscount(discount, MaxUserModelDiscount)
}

// IsUserModelDiscountActiveAt reports whether a [effectiveFrom, effectiveTo)
// window is active at Unix timestamp now. Zero bounds are treated as unbounded.
func IsUserModelDiscountActiveAt(effectiveFrom, effectiveTo, now int64) bool {
	if effectiveFrom > 0 && now < effectiveFrom {
		return false
	}
	if effectiveTo > 0 && now >= effectiveTo {
		return false
	}
	return true
}

func normalizeAndValidateModelDiscounts(items []UserModelDiscountInput, maxDiscount float64) ([]UserModelDiscountInput, error) {
	if len(items) == 0 {
		return []UserModelDiscountInput{}, nil
	}
	seen := make(map[string]struct{}, len(items))
	normalized := make([]UserModelDiscountInput, 0, len(items))
	for _, item := range items {
		modelName := strings.TrimSpace(item.ModelName)
		if modelName == "" {
			return nil, common.NewMessage("Model name cannot be empty")
		}
		if utf8.RuneCountInString(modelName) > UserModelNameMaxLength {
			return nil, common.NewMessage("Model name is too long (max {{max}} characters)", map[string]any{"max": UserModelNameMaxLength})
		}
		if strings.Contains(modelName, "*") {
			if !strings.HasSuffix(modelName, "*") || strings.Count(modelName, "*") != 1 {
				return nil, common.NewMessage("Wildcard '*' is only allowed at the end of model name: {{model}}", map[string]any{"model": modelName})
			}
		}
		if !isValidModelDiscount(item.Discount, maxDiscount) {
			return nil, common.NewMessage("Discount for model {{model}} must be between 0 and {{max}}", map[string]any{
				"model": modelName,
				"max":   maxDiscount,
			})
		}
		// The admin form accepts Unix seconds through the end of year 9999.
		const maxUnixSeconds = 253402300799
		if item.EffectiveFrom > maxUnixSeconds || item.EffectiveTo > maxUnixSeconds {
			return nil, common.NewMessage("Invalid effective time for model {{model}}", map[string]any{"model": modelName})
		}
		if item.EffectiveFrom < 0 || item.EffectiveTo < 0 {
			return nil, common.NewMessage("Effective time for model {{model}} cannot be negative", map[string]any{"model": modelName})
		}
		if item.EffectiveFrom > 0 && item.EffectiveTo > 0 && item.EffectiveTo <= item.EffectiveFrom {
			return nil, common.NewMessage("End time for model {{model}} must be after start time", map[string]any{"model": modelName})
		}
		remark := strings.TrimSpace(item.Remark)
		if utf8.RuneCountInString(remark) > UserModelRemarkMaxLength {
			return nil, common.NewMessage("Remark for model {{model}} is too long (max {{max}} characters)", map[string]any{
				"model": modelName,
				"max":   UserModelRemarkMaxLength,
			})
		}
		if _, dup := seen[modelName]; dup {
			return nil, common.NewMessage("Duplicate model discount entry: {{model}}", map[string]any{"model": modelName})
		}
		seen[modelName] = struct{}{}
		normalized = append(normalized, UserModelDiscountInput{
			ModelName:     modelName,
			Discount:      item.Discount,
			EffectiveFrom: item.EffectiveFrom,
			EffectiveTo:   item.EffectiveTo,
			Remark:        remark,
		})
	}
	return normalized, nil
}

// NormalizeAndValidateUserModelDiscounts validates a full list of discount
// items for one user, returning normalized copies without duplicate model keys.
func NormalizeAndValidateUserModelDiscounts(items []UserModelDiscountInput) ([]UserModelDiscountInput, error) {
	return normalizeAndValidateModelDiscounts(items, MaxUserModelDiscount)
}

func matchModelDiscount(discounts map[string]float64, maxDiscount float64, candidates ...string) (float64, string, bool) {
	if len(discounts) == 0 || len(candidates) == 0 {
		return 1.0, "", false
	}

	// Pass 1: exact match in candidate priority order.
	for _, name := range candidates {
		if name == "" {
			continue
		}
		if discount, ok := discounts[name]; ok && isValidModelDiscount(discount, maxDiscount) {
			return discount, name, true
		}
	}

	// Pass 2: longest prefix wildcard match (e.g. "claude-sonnet-*", "claude-*", "*").
	bestLen := -1
	bestCandidate := len(candidates)
	bestDiscount := 1.0
	bestPattern := ""
	for pattern, discount := range discounts {
		if !strings.HasSuffix(pattern, "*") || !isValidModelDiscount(discount, maxDiscount) {
			continue
		}
		prefix := strings.TrimSuffix(pattern, "*")
		prefixLen := len(prefix)
		if prefixLen < bestLen {
			continue
		}
		for i, name := range candidates {
			if name == "" {
				continue
			}
			if strings.HasPrefix(name, prefix) && (prefixLen > bestLen || i < bestCandidate) {
				bestCandidate = i
				bestLen = prefixLen
				bestDiscount = discount
				bestPattern = pattern
				break
			}
		}
	}
	if bestLen >= 0 {
		return bestDiscount, bestPattern, true
	}
	return 1.0, "", false
}

// MatchUserModelDiscount resolves a user's model discount map against ordered
// candidate model names (typically OriginModelName, then BillingModelName).
// Exact matches across all candidates take precedence over prefix wildcards;
// among wildcard rules (ending with "*"), the longest matching prefix wins.
func MatchUserModelDiscount(discounts map[string]float64, candidates ...string) (float64, string, bool) {
	return matchModelDiscount(discounts, MaxUserModelDiscount, candidates...)
}

// GetUserModelDiscounts lists all configured model discounts for a user directly from DB.
func GetUserModelDiscounts(userId int) ([]UserModelDiscount, error) {
	if userId <= 0 {
		return nil, common.NewMessage("ID is empty!")
	}
	var items []UserModelDiscount
	err := DB.Where("user_id = ?", userId).Order("model_name ASC").Find(&items).Error
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []UserModelDiscount{}
	}
	return items, nil
}

// Read the authoritative rules once per pricing decision. A cache invalidation
// racing with a stale cache fill must never restore a revoked price.
func GetUserModelDiscountMap(userId int) (map[string]float64, error) {
	return GetUserModelDiscountMapAt(userId, common.GetTimestamp())
}

func GetUserModelDiscountMapAt(userId int, now int64) (map[string]float64, error) {
	if userId <= 0 || DB == nil {
		return nil, nil
	}
	var rows []UserModelDiscount
	if err := DB.Select("model_name", "discount", "effective_from", "effective_to").Where("user_id = ?", userId).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	active := make(map[string]float64, len(rows))
	for _, row := range rows {
		if !IsValidUserModelDiscount(row.Discount) {
			return nil, fmt.Errorf("invalid stored model discount for user %d", userId)
		}
		if IsUserModelDiscountActiveAt(row.EffectiveFrom, row.EffectiveTo, now) {
			active[string(row.ModelName)] = row.Discount
		}
	}
	return active, nil
}

// ReplaceUserModelDiscounts atomically replaces all model discount rules for a
// user using PostgreSQL-safe upsert + deletion within a single transaction.
func ReplaceUserModelDiscounts(userId, targetRole int, items []UserModelDiscountInput) ([]UserModelDiscount, error) {
	if userId <= 0 {
		return nil, common.NewMessage("ID is empty!")
	}
	normalized, err := NormalizeAndValidateUserModelDiscounts(items)
	if err != nil {
		return nil, err
	}

	var saved []UserModelDiscount
	err = DB.Transaction(func(tx *gorm.DB) error {
		// A user always has a row, even when two requests create the first rule.
		var user User
		if err := lockForUpdate(tx).Select("id", "role").First(&user, userId).Error; err != nil {
			return err
		}
		// Reject a stale authorization decision if the target was promoted during the edit.
		if user.Role != targetRole {
			return common.NewMessage("No permission to update users of same or higher permission level")
		}
		now := common.GetTimestamp()
		var existing []UserModelDiscount
		if err := tx.Select("model_name").Where("user_id = ?", userId).Find(&existing).Error; err != nil {
			return err
		}

		keep := make(map[string]struct{}, len(normalized))
		for _, item := range normalized {
			keep[item.ModelName] = struct{}{}
		}

		toDelete := make([]string, 0)
		for _, row := range existing {
			if _, ok := keep[string(row.ModelName)]; !ok {
				toDelete = append(toDelete, string(row.ModelName))
			}
		}
		for batch := range slices.Chunk(toDelete, 500) {
			if err := tx.Where("user_id = ? AND model_name IN ?", userId, batch).Delete(&UserModelDiscount{}).Error; err != nil {
				return err
			}
		}

		if len(normalized) > 0 {
			records := make([]UserModelDiscount, 0, len(normalized))
			for _, item := range normalized {
				records = append(records, UserModelDiscount{
					UserId:        userId,
					ModelName:     discountModelName(item.ModelName),
					Discount:      item.Discount,
					EffectiveFrom: item.EffectiveFrom,
					EffectiveTo:   item.EffectiveTo,
					Remark:        item.Remark,
					CreatedAt:     now,
					UpdatedAt:     now,
				})
			}
			if err := tx.Clauses(clause.OnConflict{
				Columns: []clause.Column{
					{Name: "user_id"},
					{Name: "model_name"},
				},
				DoUpdates: clause.AssignmentColumns([]string{"discount", "effective_from", "effective_to", "remark", "updated_at"}),
			}).CreateInBatches(&records, 100).Error; err != nil {
				return err
			}
		}
		return tx.Where("user_id = ?", userId).Order("model_name ASC").Find(&saved).Error
	})
	if err != nil {
		return nil, fmt.Errorf("failed to replace user model discounts: %w", err)
	}

	return saved, nil
}
