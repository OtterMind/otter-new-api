package controller

import (
	"bytes"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

var enquiryClient = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

var enquiryID = regexp.MustCompile(`(?i)^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)
var enquiryEmail = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

type landingContact struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Company string   `json:"company"`
	Email   string   `json:"email"`
	Role    string   `json:"role"`
	Details string   `json:"details"`
	Topics  []string `json:"topics"`
	Locale  string   `json:"locale"`
}

// Convert the public form to the sales service's contract. Only the server
// selects the destination, source and category.
func (f landingContact) enquiry() (map[string]string, bool) {
	topics := map[string]string{
		"model-selection":     "模型选型",
		"concurrency-pricing": "并发与定价",
		"api-integration":     "API 接入",
		"other":               "其他需求",
	}
	if !enquiryID.MatchString(f.ID) || f.Locale != "zh-CN" || f.Topics == nil || len(f.Topics) > len(topics) {
		return nil, false
	}
	f.Name = strings.TrimSpace(f.Name)
	f.Email = strings.TrimSpace(f.Email)
	f.Company = strings.TrimSpace(f.Company)
	f.Role = strings.TrimSpace(f.Role)
	f.Details = strings.TrimSpace(f.Details)
	if f.Name == "" || f.Company == "" || f.Details == "" || !enquiryEmail.MatchString(f.Email) ||
		utf8.RuneCountInString(f.Name) > 120 || utf8.RuneCountInString(f.Company) > 120 || len(f.Email) > 254 ||
		utf8.RuneCountInString(f.Role) > 120 || utf8.RuneCountInString(f.Details) > 4500 ||
		strings.ContainsAny(f.Name+f.Company+f.Role+f.Email, "\r\n") {
		return nil, false
	}
	lines := []string{"[Nubase]", "公司：" + f.Company}
	if f.Role != "" {
		lines = append(lines, "职位："+f.Role)
	}
	var selected []string
	for _, topic := range f.Topics {
		label, ok := topics[topic]
		if !ok {
			return nil, false
		}
		selected = append(selected, label)
		delete(topics, topic)
	}
	if len(selected) > 0 {
		lines = append(lines, "咨询主题："+strings.Join(selected, "、"))
	}
	return map[string]string{
		"id": f.ID, "name": f.Name, "email": f.Email, "industry": "Other", "interest": "Something else",
		"message": strings.Join(lines, "\n") + "\n\n" + f.Details, "locale": f.Locale, "source": "contact-sales",
	}, true
}

const nubaseContactOrigin = "https://llm.nubase.cn"

// An explicitly mounted secret takes precedence. Never silently fall back to
// a stale environment key when a configured secret file cannot be read.
func salesEnquiryKey() string {
	keyFile := strings.TrimSpace(os.Getenv("SALES_ENQUIRY_API_KEY_FILE"))
	if keyFile == "" {
		if key := strings.TrimSpace(os.Getenv("SALES_ENQUIRY_API_KEY")); key != "" {
			return key
		}
		dir := os.Getenv("CREDENTIALS_DIRECTORY")
		if dir == "" {
			return ""
		}
		keyFile = filepath.Join(dir, "sales-enquiry-key")
	}
	data, err := os.ReadFile(keyFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func SubmitLandingContact(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	reply := func(status int) { c.JSON(status, gin.H{"accepted": status == http.StatusCreated}) }
	origin := strings.TrimRight(strings.TrimSpace(os.Getenv("CONTACT_ORIGIN")), "/")
	if origin == "" {
		origin = nubaseContactOrigin
	}
	if c.GetHeader("Origin") != origin {
		reply(http.StatusForbidden)
		return
	}
	if c.ContentType() != "application/json" {
		reply(http.StatusUnsupportedMediaType)
		return
	}
	var form landingContact
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 24<<10), &form); err != nil {
		reply(http.StatusBadRequest)
		return
	}
	enquiry, ok := form.enquiry()
	if !ok {
		reply(http.StatusBadRequest)
		return
	}
	// Only the official NuBase form defaults to production. Preview sites
	// must explicitly select their upstream to keep test enquiries isolated.
	upstream := strings.TrimSpace(os.Getenv("SALES_ENQUIRY_API_ORIGIN"))
	if upstream == "" && origin == nubaseContactOrigin {
		upstream = "https://ottermind.ai"
	}
	endpoint, err := url.Parse(upstream)
	key := salesEnquiryKey()
	if key == "" || strings.ContainsAny(key, "\r\n") || err != nil || endpoint.Hostname() == "" || endpoint.User != nil ||
		(endpoint.Scheme != "https" && !(endpoint.Scheme == "http" && endpoint.Hostname() == "127.0.0.1")) {
		reply(http.StatusServiceUnavailable)
		return
	}
	payload, err := common.Marshal(enquiry)
	if err != nil {
		reply(http.StatusInternalServerError)
		return
	}
	target := endpoint.ResolveReference(&url.URL{Path: "/api/sales-enquiries"})
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, target.String(), bytes.NewReader(payload))
	if err != nil {
		reply(http.StatusServiceUnavailable)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "EnquiryKey "+key)
	// The sales service rate-limits by visitor. Use Gin's trusted-proxy
	// resolution rather than relaying an IP supplied directly by the client.
	if ip, err := netip.ParseAddr(c.ClientIP()); err == nil {
		req.Header.Set("X-Enquiry-Client-IP", ip.String())
	}
	response, err := enquiryClient.Do(req)
	if err != nil {
		reply(http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests {
		reply(http.StatusTooManyRequests)
		return
	}
	var result struct {
		Success bool `json:"success"`
		Data    struct {
			Accepted bool `json:"accepted"`
		} `json:"data"`
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 || common.DecodeJsonBody(io.LimitReader(response.Body, 64<<10), &result) != nil || !result.Success || !result.Data.Accepted {
		reply(http.StatusBadGateway)
		return
	}
	reply(http.StatusCreated)
}
