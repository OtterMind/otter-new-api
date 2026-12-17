package model

import (
	"math"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestNormalizeAndValidateUserModelDiscounts(t *testing.T) {
	tests := []struct {
		name    string
		items   []UserModelDiscountInput
		wantErr bool
		wantLen int
	}{
		{
			name:    "empty list allowed",
			items:   nil,
			wantLen: 0,
		},
		{
			name: "valid exact, zero free, surcharge, trailing wildcard, and time windows",
			items: []UserModelDiscountInput{
				{ModelName: " gpt-4o ", Discount: 0.8, EffectiveFrom: 1000, EffectiveTo: 2000, Remark: " vip discount "},
				{ModelName: "gpt-4o-mini", Discount: 0, EffectiveFrom: 1000, Remark: "free tier"},
				{ModelName: "claude-*", Discount: 0.75, EffectiveTo: 2000},
				{ModelName: "*", Discount: 1.2},
			},
			wantLen: 4,
		},
		{
			name:    "milliseconds rejected",
			items:   []UserModelDiscountInput{{ModelName: "gpt-4o", Discount: 0.8, EffectiveTo: 1893456000000}},
			wantErr: true,
		},
		{
			name:    "negative effective_from rejected",
			items:   []UserModelDiscountInput{{ModelName: "gpt-4o", Discount: 0.8, EffectiveFrom: -1}},
			wantErr: true,
		},
		{
			name:    "negative effective_to rejected",
			items:   []UserModelDiscountInput{{ModelName: "gpt-4o", Discount: 0.8, EffectiveTo: -10}},
			wantErr: true,
		},
		{
			name:    "effective_to equal to effective_from rejected",
			items:   []UserModelDiscountInput{{ModelName: "gpt-4o", Discount: 0.8, EffectiveFrom: 1000, EffectiveTo: 1000}},
			wantErr: true,
		},
		{
			name:    "effective_to before effective_from rejected",
			items:   []UserModelDiscountInput{{ModelName: "gpt-4o", Discount: 0.8, EffectiveFrom: 2000, EffectiveTo: 1000}},
			wantErr: true,
		},
		{
			name:    "empty model name rejected",
			items:   []UserModelDiscountInput{{ModelName: "   ", Discount: 0.8}},
			wantErr: true,
		},
		{
			name:    "model name over max length rejected",
			items:   []UserModelDiscountInput{{ModelName: strings.Repeat("a", UserModelNameMaxLength+1), Discount: 0.8}},
			wantErr: true,
		},
		{
			name:    "middle wildcard rejected",
			items:   []UserModelDiscountInput{{ModelName: "gpt-*-mini", Discount: 0.8}},
			wantErr: true,
		},
		{
			name:    "multiple wildcards rejected",
			items:   []UserModelDiscountInput{{ModelName: "gpt-**", Discount: 0.8}},
			wantErr: true,
		},
		{
			name:    "negative discount rejected",
			items:   []UserModelDiscountInput{{ModelName: "gpt-4o", Discount: -0.1}},
			wantErr: true,
		},
		{
			name:    "discount above max rejected",
			items:   []UserModelDiscountInput{{ModelName: "gpt-4o", Discount: MaxUserModelDiscount + 0.01}},
			wantErr: true,
		},
		{
			name:    "NaN discount rejected",
			items:   []UserModelDiscountInput{{ModelName: "gpt-4o", Discount: math.NaN()}},
			wantErr: true,
		},
		{
			name:    "Inf discount rejected",
			items:   []UserModelDiscountInput{{ModelName: "gpt-4o", Discount: math.Inf(1)}},
			wantErr: true,
		},
		{
			name: "duplicate model names rejected after trimming",
			items: []UserModelDiscountInput{
				{ModelName: "gpt-4o", Discount: 0.8},
				{ModelName: " gpt-4o ", Discount: 0.7},
			},
			wantErr: true,
		},
		{
			name:    "overlong remark rejected",
			items:   []UserModelDiscountInput{{ModelName: "gpt-4o", Discount: 0.8, Remark: strings.Repeat("x", UserModelRemarkMaxLength+1)}},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeAndValidateUserModelDiscounts(tc.items)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, got, tc.wantLen)
		})
	}
}

func TestMatchUserModelDiscount(t *testing.T) {
	discounts := map[string]float64{
		"claude-sonnet-4-5":          0.7,
		"claude-sonnet-4-5-thinking": 0.6,
		"claude-sonnet-*":            0.8,
		"claude-*":                   0.9,
		"*":                          0.95,
		"free-model":                 0,
		"foo-*":                      0.1, "bar-*": 0.2,
	}

	tests := []struct {
		name         string
		candidates   []string
		wantDiscount float64
		wantPattern  string
		wantOK       bool
	}{
		{"equal prefixes prefer the origin", []string{"bar-a", "foo-b"}, 0.2, "bar-*", true},
		{
			name:         "exact origin match wins over exact billing match",
			candidates:   []string{"claude-sonnet-4-5-thinking", "claude-sonnet-4-5"},
			wantDiscount: 0.6,
			wantPattern:  "claude-sonnet-4-5-thinking",
			wantOK:       true,
		},
		{
			name:         "exact billing match beats wildcard on origin",
			candidates:   []string{"claude-sonnet-4-5-high", "claude-sonnet-4-5"},
			wantDiscount: 0.7,
			wantPattern:  "claude-sonnet-4-5",
			wantOK:       true,
		},
		{
			name:         "longest prefix wildcard wins",
			candidates:   []string{"claude-sonnet-4-6"},
			wantDiscount: 0.8,
			wantPattern:  "claude-sonnet-*",
			wantOK:       true,
		},
		{
			name:         "shorter prefix wildcard matches other family member",
			candidates:   []string{"claude-opus-4"},
			wantDiscount: 0.9,
			wantPattern:  "claude-*",
			wantOK:       true,
		},
		{
			name:         "catch-all wildcard matches unrelated model",
			candidates:   []string{"gpt-5"},
			wantDiscount: 0.95,
			wantPattern:  "*",
			wantOK:       true,
		},
		{
			name:         "explicit zero free discount preserved",
			candidates:   []string{"free-model"},
			wantDiscount: 0,
			wantPattern:  "free-model",
			wantOK:       true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, pattern, ok := MatchUserModelDiscount(discounts, tc.candidates...)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantPattern, pattern)
			assert.InDelta(t, tc.wantDiscount, got, 1e-9)
		})
	}
}

func TestUserModelDiscountCRUD(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	// Verify AutoMigrate is idempotent across repeated startup calls.
	require.NoError(t, db.AutoMigrate(&UserModelDiscount{}, &User{}))
	require.NoError(t, db.AutoMigrate(&UserModelDiscount{}))

	previousDB, previousType := DB, common.MainDatabaseType()
	DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		DB = previousDB
		common.SetMainDatabaseType(previousType)
	})
	const userID = 4201
	require.NoError(t, db.Create(&User{Id: userID, Username: "discount-user", Role: common.RoleCommonUser}).Error)
	resolveAt := func(userID int, now int64, name string) (float64, string, bool) {
		rules, err := GetUserModelDiscountMapAt(userID, now)
		require.NoError(t, err)
		return MatchUserModelDiscount(rules, name)
	}
	discount, _, ok := resolveAt(userID, common.GetTimestamp(), "gpt-4o")
	assert.False(t, ok)
	assert.Equal(t, 1.0, discount)

	// 2. Create initial discount rules.
	saved, err := ReplaceUserModelDiscounts(userID, common.RoleCommonUser, []UserModelDiscountInput{
		{ModelName: "gpt-4o", Discount: 0.8, Remark: "vip"},
		{ModelName: "claude-*", Discount: 0.75, Remark: "claude family"},
		{ModelName: "free-test", Discount: 0},
	})
	require.NoError(t, err)
	require.Len(t, saved, 3)

	_, err = ReplaceUserModelDiscounts(userID, common.RoleAdminUser, nil)
	require.Error(t, err, "role changes invalidate an earlier authorization decision")

	// New values are immediately visible.
	discount, pattern, ok := resolveAt(userID, common.GetTimestamp(), "gpt-4o")
	require.True(t, ok)
	assert.Equal(t, "gpt-4o", pattern)
	assert.InDelta(t, 0.8, discount, 1e-9)

	discount, pattern, ok = resolveAt(userID, common.GetTimestamp(), "claude-opus-4")
	require.True(t, ok)
	assert.Equal(t, "claude-*", pattern)
	assert.InDelta(t, 0.75, discount, 1e-9)

	discount, _, ok = resolveAt(userID, common.GetTimestamp(), "free-test")
	require.True(t, ok)
	assert.Equal(t, 0.0, discount)

	// 3. Unique constraint prevents duplicate (user_id, model_name) insert.
	dupErr := db.Create(&UserModelDiscount{UserId: userID, ModelName: "gpt-4o", Discount: 0.5}).Error
	require.Error(t, dupErr)

	// 4. Replace updates existing via ON CONFLICT (including effective window),
	// adds new, and deletes omitted rows.
	updated, err := ReplaceUserModelDiscounts(userID, common.RoleCommonUser, []UserModelDiscountInput{
		{ModelName: "gpt-4o", Discount: 0.65, EffectiveFrom: 1000, EffectiveTo: 2000, Remark: "promo window"},
		{ModelName: "gpt-*", Discount: 0.9, EffectiveFrom: 500, EffectiveTo: 3000},
		{ModelName: "o3", Discount: 1.25},
	})
	require.NoError(t, err)
	require.Len(t, updated, 3)

	// Verify exact-second window transitions at both boundaries.
	// Before window (t=400): neither gpt-4o nor gpt-* is active.
	_, _, ok = resolveAt(userID, 400, "gpt-4o")
	assert.False(t, ok)

	// At t=500: gpt-* becomes active while gpt-4o is still scheduled.
	discount, pattern, ok = resolveAt(userID, 500, "gpt-4o")
	require.True(t, ok)
	assert.Equal(t, "gpt-*", pattern)
	assert.InDelta(t, 0.9, discount, 1e-9)

	// At t=1000 (inclusive start): exact gpt-4o activates and beats wildcard.
	discount, pattern, ok = resolveAt(userID, 1000, "gpt-4o")
	require.True(t, ok)
	assert.Equal(t, "gpt-4o", pattern)
	assert.InDelta(t, 0.65, discount, 1e-9)

	// At t=2000 (exclusive end): exact gpt-4o expires and falls back to active gpt-*.
	discount, pattern, ok = resolveAt(userID, 2000, "gpt-4o")
	require.True(t, ok)
	assert.Equal(t, "gpt-*", pattern)
	assert.InDelta(t, 0.9, discount, 1e-9)

	// At t=3000: both rules expired.
	_, _, ok = resolveAt(userID, 3000, "gpt-4o")
	assert.False(t, ok)

	_, _, ok = resolveAt(userID, common.GetTimestamp(), "claude-opus-4")
	assert.False(t, ok, "removed wildcard rule must no longer match")

	discount, _, ok = resolveAt(userID, common.GetTimestamp(), "o3")
	require.True(t, ok)
	assert.InDelta(t, 1.25, discount, 1e-9)

	// 5. Replacing with empty list clears all rules.
	cleared, err := ReplaceUserModelDiscounts(userID, common.RoleCommonUser, []UserModelDiscountInput{})
	require.NoError(t, err)
	require.Empty(t, cleared)

	_, _, ok = resolveAt(userID, common.GetTimestamp(), "gpt-4o")
	assert.False(t, ok)
}
