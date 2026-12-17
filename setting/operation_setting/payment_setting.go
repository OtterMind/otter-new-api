package operation_setting

import (
	"strings"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/smartwalle/alipay/v3"
	"github.com/smartwalle/ncrypto"
	wechatutils "github.com/wechatpay-apiv3/wechatpay-go/utils"
)

type PaymentSetting struct {
	AmountOptions  []int           `json:"amount_options"`
	AmountDiscount map[int]float64 `json:"amount_discount"` // 充值金额对应的折扣，例如 100 元 0.9 表示 100 元充值享受 9 折优惠

	ComplianceConfirmed    bool   `json:"compliance_confirmed"`
	ComplianceTermsVersion string `json:"compliance_terms_version"`
	ComplianceConfirmedAt  int64  `json:"compliance_confirmed_at"`
	ComplianceConfirmedBy  int    `json:"compliance_confirmed_by"`
	ComplianceConfirmedIP  string `json:"compliance_confirmed_ip"`

	// 易支付签名方式：MD5 使用 EpayKey；RSA 使用商户私钥签名请求、平台公钥验证回调。
	EpaySignType           string `json:"epay_sign_type"`
	EpayMerchantPrivateKey string `json:"epay_merchant_private_key"`
	EpayPlatformPublicKey  string `json:"epay_platform_public_key"`

	// 微信支付官方直连（API v3 Native 扫码，平台证书自动下载）。
	WechatPayEnabled       bool   `json:"wechat_pay_enabled"`
	WechatPayAppID         string `json:"wechat_pay_app_id"`
	WechatPayMchID         string `json:"wechat_pay_mch_id"`
	WechatPayMchSerialNo   string `json:"wechat_pay_mch_serial_no"`
	WechatPayMchPrivateKey string `json:"wechat_pay_mch_private_key"`
	WechatPayAPIv3Secret   string `json:"wechat_pay_api_v3_secret"`

	// 支付宝官方直连（当面付预下单扫码，RSA2 公钥模式）。
	AlipayEnabled       bool   `json:"alipay_enabled"`
	AlipaySandbox       bool   `json:"alipay_sandbox"`
	AlipayAppID         string `json:"alipay_app_id"`
	AlipayAppPrivateKey string `json:"alipay_app_private_key"`
	AlipayPublicKey     string `json:"alipay_public_key"`
}

const CurrentComplianceTermsVersion = "v1"

const (
	EpaySignTypeMD5 = "MD5"
	EpaySignTypeRSA = "RSA"

	EpaySignTypeOptionKey           = "payment_setting.epay_sign_type"
	EpayMerchantPrivateKeyOptionKey = "payment_setting.epay_merchant_private_key"
	EpayPlatformPublicKeyOptionKey  = "payment_setting.epay_platform_public_key"
)

// 默认配置
var paymentSetting = PaymentSetting{
	AmountOptions:  []int{10, 20, 50, 100, 200, 500},
	AmountDiscount: map[int]float64{},
	// 没有保存过签名方式的站点按 MD5 运行，升级后行为不变。
	EpaySignType: EpaySignTypeMD5,
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("payment_setting", &paymentSetting)
}

func GetPaymentSetting() *PaymentSetting {
	return &paymentSetting
}

func IsPaymentComplianceConfirmed() bool {
	return paymentSetting.ComplianceConfirmed &&
		paymentSetting.ComplianceTermsVersion == CurrentComplianceTermsVersion
}

// ValidateEpaySignOption checks a change to the Epay signing settings against
// the saved ones. While RSA is active, both keys must parse; under MD5 only a
// newly entered key is checked.
func ValidateEpaySignOption(key, value string) error {
	if key != EpaySignTypeOptionKey && key != EpayMerchantPrivateKeyOptionKey && key != EpayPlatformPublicKeyOptionKey {
		return nil
	}
	// Saved values are written under OptionMapRWMutex by the option update path.
	common.OptionMapRWMutex.RLock()
	signType := paymentSetting.EpaySignType
	privateKey := paymentSetting.EpayMerchantPrivateKey
	publicKey := paymentSetting.EpayPlatformPublicKey
	common.OptionMapRWMutex.RUnlock()
	switch key {
	case EpaySignTypeOptionKey:
		if value != EpaySignTypeMD5 && value != EpaySignTypeRSA {
			return common.NewMessage("Epay signature type must be MD5 or RSA")
		}
		signType = value
	case EpayMerchantPrivateKeyOptionKey:
		privateKey = value
	case EpayPlatformPublicKeyOptionKey:
		publicKey = value
	}
	rsaActive := signType == EpaySignTypeRSA
	if rsaActive || (key == EpayMerchantPrivateKeyOptionKey && strings.TrimSpace(value) != "") {
		if _, err := epay.ParseRSAPrivateKey(privateKey); err != nil {
			return common.NewMessage("The Epay merchant private key is missing or invalid")
		}
	}
	if rsaActive || (key == EpayPlatformPublicKeyOptionKey && strings.TrimSpace(value) != "") {
		if _, err := epay.ParseRSAPublicKey(publicKey); err != nil {
			return common.NewMessage("The Epay platform public key is missing or invalid")
		}
	}
	return nil
}

const (
	WechatPayMchPrivateKeyOptionKey = "payment_setting.wechat_pay_mch_private_key"
	WechatPayAPIv3SecretOptionKey   = "payment_setting.wechat_pay_api_v3_secret"
	AlipayAppPrivateKeyOptionKey    = "payment_setting.alipay_app_private_key"
	AlipayPublicKeyOptionKey        = "payment_setting.alipay_public_key"
)

// ValidateOfficialPayOption rejects WeChat Pay and Alipay credentials that
// the payment SDKs cannot load, so a bad paste fails on save instead of at
// the first checkout. An empty value clears the credential.
func ValidateOfficialPayOption(key, value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	switch key {
	case WechatPayMchPrivateKeyOptionKey:
		if _, err := wechatutils.LoadPrivateKey(value); err != nil {
			return common.NewMessage("The WeChat Pay merchant private key is invalid")
		}
	case WechatPayAPIv3SecretOptionKey:
		if len(value) != 32 {
			return common.NewMessage("The WeChat Pay APIv3 key must be 32 characters")
		}
	case AlipayAppPrivateKeyOptionKey:
		if _, err := alipay.New("validate", value, true); err != nil {
			return common.NewMessage("The Alipay application private key is invalid")
		}
	case AlipayPublicKeyOptionKey:
		if _, err := ncrypto.DecodePublicKey([]byte(value)).PKIX().RSAPublicKey(); err != nil {
			return common.NewMessage("The Alipay public key is invalid")
		}
	}
	return nil
}
