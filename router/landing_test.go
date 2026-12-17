package router

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLandingPageResolution(t *testing.T) {
	r := gin.New()
	r.NoRoute(landingPage, func(c *gin.Context) { c.String(200, c.Request.URL.Path) })
	for _, test := range []struct{ url, want string }{
		{"/?aff=demo", "/landing/home.html"},
		{"/about", "/landing/about.html"},
		{"/about/", "/landing/about.html"},
		{"/about?from=nav", "/landing/about.html"},
		{"/api/about", "/api/about"},
		{"/contact", "/landing/contact.html"},
		{"/contact/", "/landing/contact.html"},
		{"/sign-in?redirect=/dashboard", "/sign-in"},
		{"/sign-up", "/sign-up"},
		{"/docs/zh-CN/", "/docs/zh-CN/"},
		{"/dashboard", "/dashboard"},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", test.url, nil))
		assert.Equal(t, test.want, w.Body.String(), test.url)
	}
	for _, path := range []string{"/docs", "/docs/"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "/docs/zh-CN/", w.Header().Get("Location"))
	}
}

func TestLandingContact(t *testing.T) {
	const form = `{"id":"25034b31-aac3-4424-b581-aa9363f5131c","name":"测试","company":"示例","email":"test@example.org","details":"企业 API","topics":["api-integration"],"locale":"zh-CN"}`
	const origin = "https://llm.nubase.cn"
	t.Setenv("CONTACT_ORIGIN", origin)
	t.Setenv("SALES_ENQUIRY_API_KEY", "")
	t.Setenv("SALES_ENQUIRY_API_ORIGIN", "")
	r := gin.New()
	r.POST("/api/contact", controller.SubmitLandingContact)
	submit := func(origin, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/contact", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	assert.Equal(t, 403, submit("https://example.net", form).Code)
	assert.Equal(t, 503, submit(origin, form).Code)
	for _, invalid := range []string{
		form + form,
		strings.Replace(form, "zh-CN", "en-US", 1),
		strings.Replace(form, "api-integration", "unknown", 1),
		strings.Replace(form, "test@example.org", "not-email", 1),
		strings.Replace(form, "企业 API", strings.Repeat("a", 25000), 1),
	} {
		assert.Equal(t, 400, submit(origin, invalid).Code)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, "/api/sales-enquiries", req.URL.Path)
		assert.Equal(t, "EnquiryKey test-only", req.Header.Get("Authorization"))
		var data map[string]string
		assert.NoError(t, common.DecodeJsonBody(req.Body, &data))
		assert.Contains(t, data["message"], "API 接入")
		assert.Equal(t, "contact-sales", data["source"])
		assert.Equal(t, "25034b31-aac3-4424-b581-aa9363f5131c", data["id"])
		if data["name"] == "拒绝" {
			w.WriteHeader(429)
			return
		}
		_, _ = io.WriteString(w, `{"success":true,"data":{"accepted":true}}`)
	}))
	defer upstream.Close()
	t.Setenv("SALES_ENQUIRY_API_ORIGIN", upstream.URL)
	t.Setenv("SALES_ENQUIRY_API_KEY", "test-only")
	response := submit(origin, form)
	require.Equal(t, 201, response.Code)
	assert.JSONEq(t, `{"accepted":true}`, response.Body.String())
	response = submit(origin, strings.Replace(form, "测试", "拒绝", 1))
	assert.Equal(t, 429, response.Code)
	assert.JSONEq(t, `{"accepted":false}`, response.Body.String())
}
