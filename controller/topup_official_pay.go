package controller

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type OfficialPayRequest struct {
	Amount int64 `json:"amount"`
}

func RequestWechatOfficialPay(c *gin.Context) {
	requestOfficialPay(c, model.PaymentProviderWechatOfficial)
}

func RequestAlipayOfficialPay(c *gin.Context) {
	requestOfficialPay(c, model.PaymentProviderAlipayOfficial)
}

// requestOfficialPay creates a WeChat Pay Native or Alipay precreate order
// and answers the QR code content. Pricing, minimum and quota checks are the
// same as the Epay top-up, so both channels charge the same CNY amount.
func requestOfficialPay(c *gin.Context, provider string) {
	enabled := isWechatOfficialTopUpEnabled()
	if provider == model.PaymentProviderAlipayOfficial {
		enabled = isAlipayOfficialTopUpEnabled()
	}
	if !enabled {
		paymentError(c, common.NewMessage("Payment information has not been configured by administrator"))
		return
	}

	var req OfficialPayRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		paymentError(c, common.NewMessage("Invalid parameters"))
		return
	}
	if req.Amount < getMinTopup() {
		paymentError(c, common.NewMessage("Top-up amount cannot be less than {{min}}", map[string]any{"min": getMinTopup()}))
		return
	}
	id := c.GetInt("id")
	if rejectInvalidTopUpQuota(c, id, req.Amount) {
		return
	}
	group, err := model.GetUserGroup(id, true)
	if err != nil {
		paymentError(c, common.NewMessage("Failed to get the user group"))
		return
	}
	amount := req.Amount
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		// TopUp.Amount holds whole units, so a partial unit would be charged
		// but never credited.
		units := decimal.NewFromInt(amount).Div(decimal.NewFromFloat(common.QuotaPerUnit))
		if !units.IsInteger() {
			paymentError(c, common.NewMessage("Invalid top-up quota"))
			return
		}
		amount = units.IntPart()
	}
	payCents := decimal.NewFromFloat(getPayMoney(req.Amount, group)).Shift(2).Round(0).IntPart()
	if payCents < 1 {
		paymentError(c, common.NewMessage("Payment amount is too low"))
		return
	}
	tradeNo := fmt.Sprintf("USR%dNO%s%d", id, common.GetRandomString(6), time.Now().Unix())
	topUp := &model.TopUp{
		UserId:          id,
		Amount:          amount,
		Money:           decimal.NewFromInt(payCents).Shift(-2).InexactFloat64(),
		TradeNo:         tradeNo,
		PaymentMethod:   provider,
		PaymentProvider: provider,
		CreateTime:      time.Now().Unix(),
		Status:          common.TopUpStatusPending,
	}
	// The order exists before the gateway sees it, so a notification can
	// never arrive for an unknown trade_no.
	if err := topUp.Insert(); err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Official payment failed to create top-up order user_id=%d trade_no=%s provider=%s amount=%d error=%q", id, tradeNo, provider, req.Amount, err.Error()))
		paymentError(c, common.NewMessage("Failed to create order"))
		return
	}

	subject := fmt.Sprintf("TUC%d", req.Amount)
	callbackAddress := service.GetCallbackAddress()
	var qrCode string
	if provider == model.PaymentProviderWechatOfficial {
		qrCode, err = service.CreateWechatNativeOrder(c.Request.Context(), tradeNo, subject, payCents, callbackAddress+"/api/user/wechat/notify")
	} else {
		qrCode, err = service.CreateAlipayPrecreateOrder(c.Request.Context(), tradeNo, subject, payCents, callbackAddress+"/api/user/alipay/notify")
	}
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Official payment failed to start payment user_id=%d trade_no=%s provider=%s amount=%d error=%q", id, tradeNo, provider, req.Amount, err.Error()))
		if markErr := model.UpdatePendingTopUpStatus(tradeNo, provider, common.TopUpStatusFailed); markErr != nil {
			logger.LogError(c.Request.Context(), common.LogText("Official payment failed to mark order failed trade_no=%s error=%q", tradeNo, markErr.Error()))
		}
		paymentError(c, common.NewMessage("Failed to start payment"))
		return
	}

	logger.LogInfo(c.Request.Context(), common.LogText("Official payment top-up order created user_id=%d trade_no=%s provider=%s amount=%d money=%.2f", id, tradeNo, provider, req.Amount, topUp.Money))
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": gin.H{
		"trade_no": tradeNo,
		"qr_code":  qrCode,
		"money":    decimal.NewFromInt(payCents).Shift(-2).StringFixed(2),
	}})
}

// settleOfficialPayNotification credits a verified paid notification and
// reports whether the gateway should treat it as handled.
func settleOfficialPayNotification(c *gin.Context, provider string, notification *service.OfficialPayNotification) bool {
	if !notification.Paid {
		logger.LogInfo(c.Request.Context(), common.LogText("Official payment notification ignored trade_no=%s provider=%s", notification.TradeNo, provider))
		return true
	}
	LockOrder(notification.TradeNo)
	defer UnlockOrder(notification.TradeNo)
	alreadyDone, err := model.RechargeOfficialPay(notification.TradeNo, provider, notification.PaidCents, c.ClientIP())
	if err != nil {
		switch {
		case errors.Is(err, model.ErrTopUpNotFound), errors.Is(err, model.ErrPaymentMethodMismatch),
			errors.Is(err, model.ErrTopUpStatusInvalid), errors.Is(err, model.ErrPaidAmountMismatch):
			logger.LogWarn(c.Request.Context(), common.LogText("Official payment notification rejected trade_no=%s provider=%s paid_cents=%d reason=%q", notification.TradeNo, provider, notification.PaidCents, err.Error()))
		default:
			logger.LogError(c.Request.Context(), common.LogText("Official payment top-up processing failed trade_no=%s provider=%s error=%q", notification.TradeNo, provider, err.Error()))
		}
		return false
	}
	if alreadyDone {
		logger.LogInfo(c.Request.Context(), common.LogText("Official payment duplicate notification ignored trade_no=%s provider=%s", notification.TradeNo, provider))
	}
	return true
}

// WechatOfficialNotify handles WeChat Pay v3 payment notifications. WeChat
// treats any 2xx as handled and retries on 4xx/5xx.
//
// Only the credentials are required here, not the enable switch: an order
// paid before the admin turned the channel off must still be credited.
func WechatOfficialNotify(c *gin.Context) {
	if !service.WechatPayConfigured() {
		logger.LogWarn(c.Request.Context(), common.LogText("Official payment webhook rejected reason=webhook_disabled provider=%s client_ip=%s", model.PaymentProviderWechatOfficial, c.ClientIP()))
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "FAIL", "message": "disabled"})
		return
	}
	notification, err := service.ParseWechatPayNotification(c.Request.Context(), c.Request)
	if err != nil {
		logger.LogWarn(c.Request.Context(), common.LogText("Official payment notification verification failed provider=%s client_ip=%s error=%q", model.PaymentProviderWechatOfficial, c.ClientIP(), err.Error()))
		c.JSON(http.StatusUnauthorized, gin.H{"code": "FAIL", "message": "verification failed"})
		return
	}
	if !settleOfficialPayNotification(c, model.PaymentProviderWechatOfficial, notification) {
		c.JSON(http.StatusInternalServerError, gin.H{"code": "FAIL", "message": "processing failed"})
		return
	}
	c.Status(http.StatusNoContent)
}

// AlipayOfficialNotify handles Alipay asynchronous notifications. Alipay
// stops retrying only when the body is exactly "success". Like WeChat Pay,
// it needs only the credentials so orders paid before a disable still settle.
func AlipayOfficialNotify(c *gin.Context) {
	if !service.AlipayConfigured() {
		logger.LogWarn(c.Request.Context(), common.LogText("Official payment webhook rejected reason=webhook_disabled provider=%s client_ip=%s", model.PaymentProviderAlipayOfficial, c.ClientIP()))
		c.String(http.StatusOK, "fail")
		return
	}
	if err := c.Request.ParseForm(); err != nil {
		c.String(http.StatusOK, "fail")
		return
	}
	notification, err := service.DecodeAlipayNotification(c.Request.Context(), c.Request.PostForm)
	if err != nil {
		logger.LogWarn(c.Request.Context(), common.LogText("Official payment notification verification failed provider=%s client_ip=%s error=%q", model.PaymentProviderAlipayOfficial, c.ClientIP(), err.Error()))
		c.String(http.StatusOK, "fail")
		return
	}
	if !settleOfficialPayNotification(c, model.PaymentProviderAlipayOfficial, notification) {
		c.String(http.StatusOK, "fail")
		return
	}
	c.String(http.StatusOK, "success")
}

// GetUserTopUpStatus lets the wallet poll a QR-code order it created.
func GetUserTopUpStatus(c *gin.Context) {
	tradeNo := c.Query("trade_no")
	if tradeNo == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	topUp := model.GetTopUpByTradeNo(tradeNo)
	if topUp == nil || topUp.UserId != c.GetInt("id") {
		common.ApiErrorT(c, "Order not found")
		return
	}
	common.ApiSuccess(c, gin.H{"trade_no": topUp.TradeNo, "status": topUp.Status})
}
