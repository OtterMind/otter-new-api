package router

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	t.Setenv("SALES_ENQUIRY_API_KEY_FILE", "")
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	t.Setenv("SALES_ENQUIRY_API_ORIGIN", "")
	r := gin.New()
	require.NoError(t, r.SetTrustedProxies(nil))
	r.POST("/api/contact", controller.SubmitLandingContact)
	submit := func(origin, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/contact", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		req.RemoteAddr = "192.0.2.12:9000"
		req.Header.Set("X-Real-IP", "203.0.113.5")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	assert.Equal(t, 403, submit("https://example.net", form).Code)
	unavailable := submit(origin, form)
	assert.Equal(t, http.StatusServiceUnavailable, unavailable.Code)
	assert.JSONEq(t, `{"accepted":false}`, unavailable.Body.String())
	assert.Equal(t, "no-store", unavailable.Header().Get("Cache-Control"))
	for _, invalid := range []string{
		form + form,
		strings.Replace(form, "zh-CN", "en-US", 1),
		strings.Replace(form, "api-integration", "unknown", 1),
		strings.Replace(form, "test@example.org", "not-email", 1),
		strings.Replace(form, "企业 API", strings.Repeat("a", 25000), 1),
	} {
		assert.Equal(t, 400, submit(origin, invalid).Code)
	}
	t.Run("production origin and runtime credentials", func(t *testing.T) {
		previous := http.DefaultTransport
		t.Cleanup(func() { http.DefaultTransport = previous })
		var calls int
		expectedKey := "test-only"
		http.DefaultTransport = authEmailTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			assert.Equal(t, "https://ottermind.ai/api/sales-enquiries", req.URL.String())
			assert.Equal(t, "EnquiryKey "+expectedKey, req.Header.Get("Authorization"))
			assert.Equal(t, "192.0.2.12", req.Header.Get("X-Enquiry-Client-IP"))
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(`{"success":true,"data":{"accepted":true}}`))}, nil
		})
		t.Setenv("CONTACT_ORIGIN", "")
		t.Setenv("SALES_ENQUIRY_API_KEY", expectedKey)
		assert.Equal(t, http.StatusCreated, submit(origin, form).Code)
		t.Setenv("CONTACT_ORIGIN", "https://preview.example")
		assert.Equal(t, http.StatusServiceUnavailable, submit("https://preview.example", form).Code)
		t.Setenv("CONTACT_ORIGIN", origin)
		t.Setenv("SALES_ENQUIRY_API_ORIGIN", "http://untrusted.example")
		assert.Equal(t, http.StatusServiceUnavailable, submit(origin, form).Code)
		t.Setenv("SALES_ENQUIRY_API_ORIGIN", "")
		dir := t.TempDir()
		file := filepath.Join(dir, "sales-enquiry-key")
		t.Setenv("SALES_ENQUIRY_API_KEY_FILE", file)
		assert.Equal(t, http.StatusServiceUnavailable, submit(origin, form).Code)
		require.NoError(t, os.WriteFile(file, []byte("\n"), 0o600))
		assert.Equal(t, http.StatusServiceUnavailable, submit(origin, form).Code)
		expectedKey = "file-only"
		require.NoError(t, os.WriteFile(file, []byte(expectedKey+"\n"), 0o600))
		assert.Equal(t, http.StatusCreated, submit(origin, form).Code)
		t.Setenv("SALES_ENQUIRY_API_KEY", "")
		t.Setenv("SALES_ENQUIRY_API_KEY_FILE", "")
		t.Setenv("CREDENTIALS_DIRECTORY", dir)
		expectedKey = "rotated"
		require.NoError(t, os.WriteFile(file, []byte(expectedKey), 0o600))
		assert.Equal(t, http.StatusCreated, submit(origin, form).Code)
		require.NoError(t, os.WriteFile(file, []byte("unsafe\nvalue"), 0o600))
		assert.Equal(t, http.StatusServiceUnavailable, submit(origin, form).Code)
		assert.Equal(t, 3, calls)
	})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, "/api/sales-enquiries", req.URL.Path)
		assert.Equal(t, "EnquiryKey test-only", req.Header.Get("Authorization"))
		var data map[string]string
		assert.NoError(t, common.DecodeJsonBody(req.Body, &data))
		assert.Contains(t, data["message"], "API 接入")
		assert.Equal(t, "contact-sales", data["source"])
		assert.Equal(t, "25034b31-aac3-4424-b581-aa9363f5131c", data["id"])
		switch data["name"] {
		case "未受理":
			_, _ = io.WriteString(w, `{"success":true,"data":{"accepted":false}}`)
			return
		case "跳转":
			http.Redirect(w, req, "/unexpected", http.StatusTemporaryRedirect)
			return
		case "拒绝":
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
	for _, name := range []string{"未受理", "跳转"} {
		failed := submit(origin, strings.Replace(form, "测试", name, 1))
		assert.Equal(t, http.StatusBadGateway, failed.Code)
		assert.JSONEq(t, `{"accepted":false}`, failed.Body.String())
	}
	response = submit(origin, strings.Replace(form, "测试", "拒绝", 1))
	assert.Equal(t, 429, response.Code)
	assert.JSONEq(t, `{"accepted":false}`, response.Body.String())
}
