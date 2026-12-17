package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/samber/lo"
	"github.com/shopspring/decimal"
	"github.com/smartwalle/alipay/v3"
	"github.com/wechatpay-apiv3/wechatpay-go/core"
	"github.com/wechatpay-apiv3/wechatpay-go/core/auth/verifiers"
	"github.com/wechatpay-apiv3/wechatpay-go/core/downloader"
	"github.com/wechatpay-apiv3/wechatpay-go/core/notify"
	"github.com/wechatpay-apiv3/wechatpay-go/core/option"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments/native"
	wechatutils "github.com/wechatpay-apiv3/wechatpay-go/utils"
)

const (
	officialPayRequestTimeout = 15 * time.Second
	// wechatPayRetryInterval is how long a failed client build is reused, so
	// bad credentials do not cost a certificate download per notify request.
	wechatPayRetryInterval = time.Minute
)

// OfficialPayNotification is a verified WeChat Pay or Alipay payment
// notification reduced to what top-up settlement needs.
type OfficialPayNotification struct {
	TradeNo   string
	Paid      bool
	PaidCents int64
}

type wechatPayCredentials struct {
	AppID      string
	MchID      string
	SerialNo   string
	PrivateKey string
	APIv3Key   string
}

func currentWechatPayCredentials() wechatPayCredentials {
	s := operation_setting.GetPaymentSetting()
	return wechatPayCredentials{
		AppID:      strings.TrimSpace(s.WechatPayAppID),
		MchID:      strings.TrimSpace(s.WechatPayMchID),
		SerialNo:   strings.TrimSpace(s.WechatPayMchSerialNo),
		PrivateKey: strings.TrimSpace(s.WechatPayMchPrivateKey),
		APIv3Key:   strings.TrimSpace(s.WechatPayAPIv3Secret),
	}
}

// WechatPayConfigured reports whether every credential WeChat Pay needs is set.
func WechatPayConfigured() bool {
	c := currentWechatPayCredentials()
	return c.AppID != "" && c.MchID != "" && c.SerialNo != "" && c.PrivateKey != "" && c.APIv3Key != ""
}

type wechatPaySession struct {
	fingerprint [32]byte
	mchID       string
	client      *core.Client
	notify      *notify.Handler
}

type wechatPayFailure struct {
	fingerprint [32]byte
	at          time.Time
	err         error
}

var (
	wechatPayMu          sync.Mutex
	wechatPayCurrent     *wechatPaySession
	wechatPayLastFailure *wechatPayFailure
)

// getWechatPaySession returns a client bound to the saved credentials. The
// SDK keeps one platform-certificate downloader per merchant in a global
// manager and never replaces it on its own, so a credential change removes
// the old downloader before registering the new one.
func getWechatPaySession(ctx context.Context) (*wechatPaySession, error) {
	creds := currentWechatPayCredentials()
	if !WechatPayConfigured() {
		return nil, errors.New("wechat pay is not configured")
	}
	fingerprint := sha256.Sum256([]byte(strings.Join([]string{creds.AppID, creds.MchID, creds.SerialNo, creds.PrivateKey, creds.APIv3Key}, "\x00")))

	wechatPayMu.Lock()
	defer wechatPayMu.Unlock()
	if wechatPayCurrent != nil && wechatPayCurrent.fingerprint == fingerprint {
		return wechatPayCurrent, nil
	}
	if f := wechatPayLastFailure; f != nil && f.fingerprint == fingerprint && time.Since(f.at) < wechatPayRetryInterval {
		return nil, f.err
	}
	session, err := newWechatPaySession(ctx, creds, fingerprint)
	if err != nil {
		wechatPayLastFailure = &wechatPayFailure{fingerprint: fingerprint, at: time.Now(), err: err}
		return nil, err
	}
	wechatPayLastFailure = nil
	return session, nil
}

// newWechatPaySession builds the client and notify handler for creds and
// installs them as the current session. The caller holds wechatPayMu.
func newWechatPaySession(ctx context.Context, creds wechatPayCredentials, fingerprint [32]byte) (*wechatPaySession, error) {
	privateKey, err := wechatutils.LoadPrivateKey(creds.PrivateKey)
	if err != nil {
		return nil, fmt.Errorf("load wechat pay merchant private key: %w", err)
	}
	mgr := downloader.MgrInstance()
	if wechatPayCurrent != nil {
		mgr.RemoveDownloader(ctx, wechatPayCurrent.mchID)
	}
	mgr.RemoveDownloader(ctx, creds.MchID)
	wechatPayCurrent = nil

	client, err := core.NewClient(ctx,
		option.WithWechatPayAutoAuthCipher(creds.MchID, creds.SerialNo, privateKey, creds.APIv3Key),
		option.WithHTTPClient(&http.Client{Timeout: officialPayRequestTimeout}),
	)
	if err != nil {
		mgr.RemoveDownloader(ctx, creds.MchID)
		return nil, fmt.Errorf("create wechat pay client: %w", err)
	}
	handler, err := notify.NewRSANotifyHandler(creds.APIv3Key, verifiers.NewSHA256WithRSAVerifier(mgr.GetCertificateVisitor(creds.MchID)))
	if err != nil {
		mgr.RemoveDownloader(ctx, creds.MchID)
		return nil, fmt.Errorf("create wechat pay notify handler: %w", err)
	}
	wechatPayCurrent = &wechatPaySession{fingerprint: fingerprint, mchID: creds.MchID, client: client, notify: handler}
	return wechatPayCurrent, nil
}

// CreateWechatNativeOrder places a Native (QR code) order and returns the
// code_url the payer scans.
func CreateWechatNativeOrder(ctx context.Context, tradeNo string, description string, cents int64, notifyURL string) (string, error) {
	session, err := getWechatPaySession(ctx)
	if err != nil {
		return "", err
	}
	creds := currentWechatPayCredentials()
	api := native.NativeApiService{Client: session.client}
	resp, _, err := api.Prepay(ctx, native.PrepayRequest{
		Appid:       core.String(creds.AppID),
		Mchid:       core.String(creds.MchID),
		Description: core.String(description),
		OutTradeNo:  core.String(tradeNo),
		NotifyUrl:   core.String(notifyURL),
		Amount:      &native.Amount{Total: core.Int64(cents), Currency: core.String("CNY")},
	})
	if err != nil {
		return "", err
	}
	if resp == nil || resp.CodeUrl == nil || *resp.CodeUrl == "" {
		return "", errors.New("wechat pay returned no code_url")
	}
	return *resp.CodeUrl, nil
}

// ParseWechatPayNotification verifies the notification signature, decrypts
// the resource and checks it belongs to the configured merchant and app.
func ParseWechatPayNotification(ctx context.Context, req *http.Request) (*OfficialPayNotification, error) {
	session, err := getWechatPaySession(ctx)
	if err != nil {
		return nil, err
	}
	var transaction payments.Transaction
	if _, err := session.notify.ParseNotifyRequest(ctx, req, &transaction); err != nil {
		return nil, err
	}
	creds := currentWechatPayCredentials()
	if lo.FromPtr(transaction.Mchid) != creds.MchID || lo.FromPtr(transaction.Appid) != creds.AppID {
		return nil, fmt.Errorf("wechat pay notification is for mchid=%q appid=%q", lo.FromPtr(transaction.Mchid), lo.FromPtr(transaction.Appid))
	}
	result := &OfficialPayNotification{
		TradeNo: lo.FromPtr(transaction.OutTradeNo),
		Paid:    lo.FromPtr(transaction.TradeState) == "SUCCESS",
	}
	if transaction.Amount != nil {
		result.PaidCents = lo.FromPtr(transaction.Amount.Total)
	}
	return result, nil
}

// AlipayConfigured reports whether every credential Alipay needs is set.
func AlipayConfigured() bool {
	s := operation_setting.GetPaymentSetting()
	return strings.TrimSpace(s.AlipayAppID) != "" &&
		strings.TrimSpace(s.AlipayAppPrivateKey) != "" &&
		strings.TrimSpace(s.AlipayPublicKey) != ""
}

func newAlipayClient() (*alipay.Client, error) {
	if !AlipayConfigured() {
		return nil, errors.New("alipay is not configured")
	}
	s := operation_setting.GetPaymentSetting()
	client, err := alipay.New(
		strings.TrimSpace(s.AlipayAppID),
		strings.TrimSpace(s.AlipayAppPrivateKey),
		!s.AlipaySandbox,
		alipay.WithHTTPClient(&http.Client{Timeout: officialPayRequestTimeout}),
	)
	if err != nil {
		return nil, fmt.Errorf("create alipay client: %w", err)
	}
	if err := client.LoadAliPayPublicKey(strings.TrimSpace(s.AlipayPublicKey)); err != nil {
		return nil, fmt.Errorf("load alipay public key: %w", err)
	}
	return client, nil
}

// CreateAlipayPrecreateOrder places a face-to-face precreate order and
// returns the qr_code the payer scans.
func CreateAlipayPrecreateOrder(ctx context.Context, tradeNo string, subject string, cents int64, notifyURL string) (string, error) {
	client, err := newAlipayClient()
	if err != nil {
		return "", err
	}
	resp, err := client.TradePreCreate(ctx, alipay.TradePreCreate{
		Trade: alipay.Trade{
			NotifyURL:   notifyURL,
			Subject:     subject,
			OutTradeNo:  tradeNo,
			TotalAmount: decimal.NewFromInt(cents).Shift(-2).StringFixed(2),
			ProductCode: "FACE_TO_FACE_PAYMENT",
		},
	})
	if err != nil {
		return "", err
	}
	if resp.IsFailure() {
		return "", resp.Error
	}
	if resp.QRCode == "" {
		return "", errors.New("alipay returned no qr_code")
	}
	return resp.QRCode, nil
}

// DecodeAlipayNotification verifies the RSA2 signature of an asynchronous
// notification and checks it belongs to the configured app.
func DecodeAlipayNotification(ctx context.Context, values url.Values) (*OfficialPayNotification, error) {
	client, err := newAlipayClient()
	if err != nil {
		return nil, err
	}
	// Public-key mode only: without this, a forged alipay_cert_sn makes the
	// SDK fetch a certificate from Alipay for every bogus request.
	values = maps.Clone(values)
	values.Del("alipay_cert_sn")
	notification, err := client.DecodeNotification(ctx, values)
	if err != nil {
		return nil, err
	}
	appID := strings.TrimSpace(operation_setting.GetPaymentSetting().AlipayAppID)
	if notification.AppId != appID {
		return nil, fmt.Errorf("alipay notification is for app_id=%q", notification.AppId)
	}
	totalAmount, err := decimal.NewFromString(notification.TotalAmount)
	if err != nil {
		return nil, fmt.Errorf("alipay notification total_amount=%q: %w", notification.TotalAmount, err)
	}
	paidCents := totalAmount.Shift(2)
	if !paidCents.IsInteger() {
		return nil, fmt.Errorf("alipay notification total_amount=%q has more than two decimals", notification.TotalAmount)
	}
	return &OfficialPayNotification{
		TradeNo:   notification.OutTradeNo,
		Paid:      notification.TradeStatus == alipay.TradeStatusSuccess || notification.TradeStatus == alipay.TradeStatusFinished,
		PaidCents: paidCents.IntPart(),
	}, nil
}
