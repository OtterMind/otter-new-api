package controller

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// signAlipayNotification signs values the way Alipay signs asynchronous
// notifications: sorted non-empty k=v pairs without sign/sign_type, RSA2.
func signAlipayNotification(t *testing.T, key *rsa.PrivateKey, values url.Values) {
	t.Helper()
	keys := make([]string, 0, len(values))
	for k := range values {
		if k != "sign" && k != "sign_type" && values.Get(k) != "" {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, k+"="+values.Get(k))
	}
	digest := sha256.Sum256([]byte(strings.Join(pairs, "&")))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	require.NoError(t, err)
	values.Set("sign", base64.StdEncoding.EncodeToString(signature))
	values.Set("sign_type", "RSA2")
}

func TestAlipayOfficialNotifySettlesOnlyVerifiedExactPayments(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TopUp{}, &model.Log{}))

	appKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	alipayKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	// Alipay's console hands out both keys as bare base64 (PKCS8 / PKIX).
	appKeyDER, err := x509.MarshalPKCS8PrivateKey(appKey)
	require.NoError(t, err)
	alipayPublicDER, err := x509.MarshalPKIXPublicKey(&alipayKey.PublicKey)
	require.NoError(t, err)

	paymentSetting := operation_setting.GetPaymentSetting()
	previousSetting := *paymentSetting
	previousQuotaPerUnit := common.QuotaPerUnit
	previousDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	previousMinTopUp := operation_setting.MinTopUp
	t.Cleanup(func() {
		*paymentSetting = previousSetting
		common.QuotaPerUnit = previousQuotaPerUnit
		operation_setting.GetGeneralSetting().QuotaDisplayType = previousDisplayType
		operation_setting.MinTopUp = previousMinTopUp
	})
	common.QuotaPerUnit = 500000
	paymentSetting.ComplianceConfirmed = true
	paymentSetting.ComplianceTermsVersion = operation_setting.CurrentComplianceTermsVersion
	// The admin switched the channel off after the order was paid; a
	// verified notification must still credit it.
	paymentSetting.AlipayEnabled = false
	paymentSetting.AlipayAppID = "2021000000000001"
	paymentSetting.AlipayAppPrivateKey = base64.StdEncoding.EncodeToString(appKeyDER)
	paymentSetting.AlipayPublicKey = base64.StdEncoding.EncodeToString(alipayPublicDER)
	require.NoError(t, operation_setting.ValidateOfficialPayOption(operation_setting.AlipayAppPrivateKeyOptionKey, paymentSetting.AlipayAppPrivateKey))
	require.NoError(t, operation_setting.ValidateOfficialPayOption(operation_setting.AlipayPublicKeyOptionKey, paymentSetting.AlipayPublicKey))

	require.NoError(t, db.Create(&model.User{Id: 7, Username: "alipay_payer", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, (&model.TopUp{
		UserId:          7,
		Amount:          2,
		Money:           14.6,
		TradeNo:         "USR7NOALIPAY",
		PaymentMethod:   model.PaymentMethodAlipayOfficial,
		PaymentProvider: model.PaymentProviderAlipayOfficial,
		CreateTime:      common.GetTimestamp(),
		Status:          common.TopUpStatusPending,
	}).Insert())

	testCases := []struct {
		name       string
		appID      string
		amount     string
		signer     *rsa.PrivateKey
		wantBody   string
		wantStatus string
		wantQuota  int
	}{
		{name: "signature from another key", appID: "2021000000000001", amount: "14.60", signer: appKey, wantBody: "fail", wantStatus: common.TopUpStatusPending},
		{name: "notification for another app", appID: "2021000000000002", amount: "14.60", signer: alipayKey, wantBody: "fail", wantStatus: common.TopUpStatusPending},
		{name: "paid amount differs from order", appID: "2021000000000001", amount: "0.01", signer: alipayKey, wantBody: "fail", wantStatus: common.TopUpStatusPending},
		{name: "verified exact payment", appID: "2021000000000001", amount: "14.60", signer: alipayKey, wantBody: "success", wantStatus: common.TopUpStatusSuccess, wantQuota: 1_000_000},
		{name: "duplicate notification", appID: "2021000000000001", amount: "14.60", signer: alipayKey, wantBody: "success", wantStatus: common.TopUpStatusSuccess, wantQuota: 1_000_000},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			values := url.Values{
				"app_id":       {tc.appID},
				"notify_type":  {"trade_status_sync"},
				"out_trade_no": {"USR7NOALIPAY"},
				"trade_no":     {"2026121722001400000000000001"},
				"trade_status": {"TRADE_SUCCESS"},
				"total_amount": {tc.amount},
				"charset":      {"utf-8"},
			}
			signAlipayNotification(t, tc.signer, values)

			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/alipay/notify", strings.NewReader(values.Encode()))
			ctx.Request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			AlipayOfficialNotify(ctx)

			assert.Equal(t, tc.wantBody, recorder.Body.String())
			topUp := model.GetTopUpByTradeNo("USR7NOALIPAY")
			require.NotNil(t, topUp)
			assert.Equal(t, tc.wantStatus, topUp.Status)
			user, err := model.GetUserById(7, false)
			require.NoError(t, err)
			assert.Equal(t, tc.wantQuota, user.Quota)
		})
	}

	t.Run("partial token unit is rejected before ordering", func(t *testing.T) {
		paymentSetting.AlipayEnabled = true
		operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
		operation_setting.MinTopUp = 1

		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/alipay/pay", strings.NewReader(`{"amount":750000}`))
		ctx.Request.Header.Set("Content-Type", "application/json")
		ctx.Set("id", 7)
		RequestAlipayOfficialPay(ctx)

		assert.Contains(t, recorder.Body.String(), "Invalid top-up quota")
		var orders int64
		require.NoError(t, db.Model(&model.TopUp{}).Where("user_id = ?", 7).Count(&orders).Error)
		assert.Equal(t, int64(1), orders)
	})
}
