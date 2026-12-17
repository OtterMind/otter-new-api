package channel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	common2 "github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewTaskAPIRequestInheritsClientCancellation(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	requestContext, cancel := context.WithCancel(context.Background())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(requestContext)

	upstream, err := newTaskAPIRequest(c, "https://provider.example/tasks", nil)
	require.NoError(t, err)
	cancel()

	require.ErrorIs(t, upstream.Context().Err(), context.Canceled)
}

func TestProcessHeaderOverride_ChannelTestSkipsPassthroughRules(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: true,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"*": "",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Empty(t, headers)
}

func TestProcessHeaderOverride_ChannelTestSkipsClientHeaderPlaceholder(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: true,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"X-Upstream-Trace": "{client_header:X-Trace-Id}",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	_, ok := headers["x-upstream-trace"]
	require.False(t, ok)
}

func TestProcessHeaderOverride_NonTestKeepsClientHeaderPlaceholder(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: false,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"X-Upstream-Trace": "{client_header:X-Trace-Id}",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "trace-123", headers["x-upstream-trace"])
}

func TestProcessHeaderOverride_RuntimeOverrideIsFinalHeaderMap(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		IsChannelTest:             false,
		UseRuntimeHeadersOverride: true,
		RuntimeHeadersOverride: map[string]any{
			"x-static":  "runtime-value",
			"x-runtime": "runtime-only",
		},
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"X-Static": "legacy-value",
				"X-Legacy": "legacy-only",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "runtime-value", headers["x-static"])
	require.Equal(t, "runtime-only", headers["x-runtime"])
	_, exists := headers["x-legacy"]
	require.False(t, exists)
}

func TestProcessHeaderOverride_PassthroughSkipsAcceptEncoding(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")
	ctx.Request.Header.Set("Accept-Encoding", "gzip")

	info := &relaycommon.RelayInfo{
		IsChannelTest: false,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"*": "",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "trace-123", headers["x-trace-id"])

	_, hasAcceptEncoding := headers["accept-encoding"]
	require.False(t, hasAcceptEncoding)
}

func TestProcessHeaderOverride_PassHeadersTemplateSetsRuntimeHeaders(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	ctx.Request.Header.Set("Originator", "Codex CLI")
	ctx.Request.Header.Set("Session_id", "sess-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: false,
		RequestHeaders: map[string]string{
			"Originator": "Codex CLI",
			"Session_id": "sess-123",
		},
		ChannelMeta: &relaycommon.ChannelMeta{
			ParamOverride: map[string]any{
				"operations": []any{
					map[string]any{
						"mode":  "pass_headers",
						"value": []any{"Originator", "Session_id", "X-Codex-Beta-Features"},
					},
				},
			},
			HeadersOverride: map[string]any{
				"X-Static": "legacy-value",
			},
		},
	}

	_, err := relaycommon.ApplyParamOverrideWithRelayInfo([]byte(`{"model":"gpt-4.1"}`), info)
	require.NoError(t, err)
	require.True(t, info.UseRuntimeHeadersOverride)
	require.Equal(t, "Codex CLI", info.RuntimeHeadersOverride["originator"])
	require.Equal(t, "sess-123", info.RuntimeHeadersOverride["session_id"])
	_, exists := info.RuntimeHeadersOverride["x-codex-beta-features"]
	require.False(t, exists)
	require.Equal(t, "legacy-value", info.RuntimeHeadersOverride["x-static"])

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "Codex CLI", headers["originator"])
	require.Equal(t, "sess-123", headers["session_id"])
	_, exists = headers["x-codex-beta-features"]
	require.False(t, exists)

	upstreamReq := httptest.NewRequest(http.MethodPost, "https://example.com/v1/responses", nil)
	applyHeaderOverrideToRequest(upstreamReq, headers)
	require.Equal(t, "Codex CLI", upstreamReq.Header.Get("Originator"))
	require.Equal(t, "sess-123", upstreamReq.Header.Get("Session_id"))
	require.Empty(t, upstreamReq.Header.Get("X-Codex-Beta-Features"))
}

func TestToWebSocketURL(t *testing.T) {
	for input, want := range map[string]string{
		"https://api.openai.com/v1/responses":             "wss://api.openai.com/v1/responses",
		"http://127.0.0.1:3000/v1/responses":              "ws://127.0.0.1:3000/v1/responses",
		"wss://chatgpt.com/backend-api/codex/responses":   "wss://chatgpt.com/backend-api/codex/responses",
		"ws://127.0.0.1:3000/backend-api/codex/responses": "ws://127.0.0.1:3000/backend-api/codex/responses",
	} {
		assert.Equal(t, want, toWebSocketURL(input), input)
	}
}

type pooledStubAdaptor struct {
	Adaptor
	requestURL string
}

func (a *pooledStubAdaptor) GetRequestURL(_ *relaycommon.RelayInfo) (string, error) {
	return a.requestURL, nil
}

func (a *pooledStubAdaptor) SetupRequestHeader(_ *gin.Context, _ *http.Header, _ *relaycommon.RelayInfo) error {
	return nil
}

type pooledStubSigningAdaptor struct {
	pooledStubAdaptor
	signFunc func(target *url.URL, header http.Header) error
}

func (a *pooledStubSigningAdaptor) SignUpstreamRequest(_ *gin.Context, _ *relaycommon.RelayInfo, _ string, target *url.URL, header http.Header) error {
	if a.signFunc != nil {
		return a.signFunc(target, header)
	}
	return nil
}

func newPooledTestGinContext(ctx context.Context, method, path string) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := httptest.NewRequest(method, path, nil)
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	c.Request = req
	return c
}

func TestPooledHTTPRequestsEnforceFinalOriginHostAndTLS(t *testing.T) {
	var allowedHits atomic.Int32
	allowedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		allowedHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer allowedServer.Close()

	var deniedHits atomic.Int32
	deniedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deniedHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer deniedServer.Close()

	deniedParsed, err := url.Parse(deniedServer.URL)
	require.NoError(t, err)
	deniedHost := deniedParsed.Host

	t.Run("DoApiRequest allows authorized origin and preserves cancellation semantics", func(t *testing.T) {
		allowedHits.Store(0)
		reqCtx, cancel := context.WithCancel(service.WithPooledAllowedOrigins(context.Background(), []string{allowedServer.URL}))
		cancel()
		c := newPooledTestGinContext(reqCtx, http.MethodPost, "/v1/chat/completions")
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}

		resp, reqErr := DoApiRequest(&pooledStubAdaptor{requestURL: allowedServer.URL + "/v1/chat/completions"}, c, info, strings.NewReader(`{}`))
		require.NoError(t, reqErr)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, int32(1), allowedHits.Load())
	})

	t.Run("DoApiRequest blocks disallowed origin before network", func(t *testing.T) {
		deniedHits.Store(0)
		c := newPooledTestGinContext(service.WithPooledAllowedOrigins(context.Background(), []string{allowedServer.URL}), http.MethodPost, "/v1/chat/completions")
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}

		resp, reqErr := DoApiRequest(&pooledStubAdaptor{requestURL: deniedServer.URL + "/v1/chat/completions"}, c, info, strings.NewReader(`{}`))
		require.Error(t, reqErr)
		require.Nil(t, resp)
		assert.ErrorIs(t, reqErr, service.ErrCredentialPoolOriginDenied)
		assert.Equal(t, int32(0), deniedHits.Load())
	})

	t.Run("DoApiRequest blocks mismatched Host override before network", func(t *testing.T) {
		allowedHits.Store(0)
		c := newPooledTestGinContext(service.WithPooledAllowedOrigins(context.Background(), []string{allowedServer.URL}), http.MethodPost, "/v1/chat/completions")
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				HeadersOverride: map[string]any{"Host": deniedHost},
			},
		}

		resp, reqErr := DoApiRequest(&pooledStubAdaptor{requestURL: allowedServer.URL + "/v1/chat/completions"}, c, info, strings.NewReader(`{}`))
		require.Error(t, reqErr)
		require.Nil(t, resp)
		assert.ErrorIs(t, reqErr, service.ErrCredentialPoolOriginDenied)
		assert.Equal(t, int32(0), allowedHits.Load())
	})

	t.Run("DoFormRequest blocks disallowed origin before network", func(t *testing.T) {
		deniedHits.Store(0)
		c := newPooledTestGinContext(service.WithPooledAllowedOrigins(context.Background(), []string{allowedServer.URL}), http.MethodPost, "/v1/audio/transcriptions")
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}

		resp, reqErr := DoFormRequest(&pooledStubAdaptor{requestURL: deniedServer.URL + "/v1/audio/transcriptions"}, c, info, strings.NewReader("body"))
		require.Error(t, reqErr)
		require.Nil(t, resp)
		assert.ErrorIs(t, reqErr, service.ErrCredentialPoolOriginDenied)
		assert.Equal(t, int32(0), deniedHits.Load())
	})

	t.Run("Direct DoRequest enforces origin, Host header, and pool ID fallback", func(t *testing.T) {
		deniedHits.Store(0)
		allowedHits.Store(0)

		c := newPooledTestGinContext(service.WithPooledAllowedOrigins(context.Background(), []string{allowedServer.URL}), http.MethodPost, "/v1/chat/completions")
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}

		disallowedReq, newErr := http.NewRequest(http.MethodPost, deniedServer.URL+"/v1/chat/completions", nil)
		require.NoError(t, newErr)
		resp, reqErr := DoRequest(c, disallowedReq, info)
		require.Error(t, reqErr)
		require.Nil(t, resp)
		assert.ErrorIs(t, reqErr, service.ErrCredentialPoolOriginDenied)
		assert.Equal(t, int32(0), deniedHits.Load())

		spoofedHostReq, newErr := http.NewRequest(http.MethodPost, allowedServer.URL+"/v1/chat/completions", nil)
		require.NoError(t, newErr)
		spoofedHostReq.Header.Set("Host", deniedHost)
		resp, reqErr = DoRequest(c, spoofedHostReq, info)
		require.Error(t, reqErr)
		require.Nil(t, resp)
		assert.ErrorIs(t, reqErr, service.ErrCredentialPoolOriginDenied)
		assert.Equal(t, int32(0), allowedHits.Load())

		service.ResetCredentialPoolRuntimeState()
		poolOnlyCtx := newPooledTestGinContext(context.Background(), http.MethodPost, "/v1/chat/completions")
		poolOnlyInfo := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{CredentialPoolID: 999999}}
		poolReq, newErr := http.NewRequest(http.MethodPost, allowedServer.URL+"/v1/chat/completions", nil)
		require.NoError(t, newErr)
		resp, reqErr = DoRequest(poolOnlyCtx, poolReq, poolOnlyInfo)
		require.Error(t, reqErr)
		require.Nil(t, resp)
		assert.ErrorIs(t, reqErr, service.ErrCredentialPoolUnavailable)
		assert.Equal(t, int32(0), allowedHits.Load())
	})

	t.Run("Pooled TLSInsecureSkipVerify is rejected before network", func(t *testing.T) {
		allowedHits.Store(0)
		c := newPooledTestGinContext(service.WithPooledAllowedOrigins(context.Background(), []string{allowedServer.URL}), http.MethodPost, "/v1/chat/completions")
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelSetting: dto.ChannelSettings{TLSInsecureSkipVerify: true},
			},
		}

		resp, reqErr := DoApiRequest(&pooledStubAdaptor{requestURL: allowedServer.URL + "/v1/chat/completions"}, c, info, strings.NewReader(`{}`))
		require.Error(t, reqErr)
		require.Nil(t, resp)
		var apiErr *types.NewAPIError
		require.ErrorAs(t, reqErr, &apiErr)
		assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
		assert.True(t, types.IsSkipRetryError(apiErr))
		assert.Equal(t, int32(0), allowedHits.Load())

		prevGlobalTLS := common2.TLSInsecureSkipVerify
		common2.TLSInsecureSkipVerify = true
		t.Cleanup(func() { common2.TLSInsecureSkipVerify = prevGlobalTLS })
		infoNoChannelFlag := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
		resp, reqErr = DoApiRequest(&pooledStubAdaptor{requestURL: allowedServer.URL + "/v1/chat/completions"}, c, infoNoChannelFlag, strings.NewReader(`{}`))
		require.Error(t, reqErr)
		require.Nil(t, resp)
		assert.Equal(t, int32(0), allowedHits.Load())
	})

	t.Run("Non-pooled DoApiRequest behavior remains unchanged", func(t *testing.T) {
		deniedHits.Store(0)
		reqCtx, cancel := context.WithCancel(context.Background())
		cancel()
		c := newPooledTestGinContext(reqCtx, http.MethodPost, "/v1/chat/completions")
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}

		resp, reqErr := DoApiRequest(&pooledStubAdaptor{requestURL: deniedServer.URL + "/v1/chat/completions"}, c, info, strings.NewReader(`{}`))
		require.NoError(t, reqErr)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, int32(1), deniedHits.Load())
	})
}

func TestPooledDoWssRequestEnforcesSignedOriginHostAndTLS(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	var allowedHits atomic.Int32
	allowedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		allowedHits.Add(1)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer allowedServer.Close()

	var deniedHits atomic.Int32
	deniedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deniedHits.Add(1)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer deniedServer.Close()

	deniedParsed, err := url.Parse(deniedServer.URL)
	require.NoError(t, err)
	deniedHost := deniedParsed.Host

	t.Run("allows ws URL mapped to allowed http origin", func(t *testing.T) {
		allowedHits.Store(0)
		c := newPooledTestGinContext(service.WithPooledAllowedOrigins(context.Background(), []string{allowedServer.URL}), http.MethodGet, "/v1/realtime")
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}

		conn, dialErr := DoWssRequest(&pooledStubAdaptor{requestURL: allowedServer.URL + "/v1/realtime"}, c, info, nil)
		require.NoError(t, dialErr)
		require.NoError(t, conn.Close())
		assert.Equal(t, int32(1), allowedHits.Load())
	})

	t.Run("rejects disallowed origin and scheme downgrade before dial", func(t *testing.T) {
		deniedHits.Store(0)
		allowedHits.Store(0)

		c := newPooledTestGinContext(service.WithPooledAllowedOrigins(context.Background(), []string{allowedServer.URL}), http.MethodGet, "/v1/realtime")
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
		conn, dialErr := DoWssRequest(&pooledStubAdaptor{requestURL: deniedServer.URL + "/v1/realtime"}, c, info, nil)
		require.Error(t, dialErr)
		require.Nil(t, conn)
		assert.ErrorIs(t, dialErr, service.ErrCredentialPoolOriginDenied)
		assert.Equal(t, int32(0), deniedHits.Load())

		httpsOnlyOrigin := strings.Replace(allowedServer.URL, "http://", "https://", 1)
		downgradeCtx := newPooledTestGinContext(service.WithPooledAllowedOrigins(context.Background(), []string{httpsOnlyOrigin}), http.MethodGet, "/v1/realtime")
		conn, dialErr = DoWssRequest(&pooledStubAdaptor{requestURL: allowedServer.URL + "/v1/realtime"}, downgradeCtx, info, nil)
		require.Error(t, dialErr)
		require.Nil(t, conn)
		assert.ErrorIs(t, dialErr, service.ErrCredentialPoolOriginDenied)
		assert.Equal(t, int32(0), allowedHits.Load())
	})

	t.Run("rejects signed URL host rewrite and mismatched Host header before dial", func(t *testing.T) {
		allowedHits.Store(0)
		deniedHits.Store(0)

		c := newPooledTestGinContext(service.WithPooledAllowedOrigins(context.Background(), []string{allowedServer.URL}), http.MethodGet, "/v1/realtime")
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
		signerAdaptor := &pooledStubSigningAdaptor{
			pooledStubAdaptor: pooledStubAdaptor{requestURL: allowedServer.URL + "/v1/realtime"},
			signFunc: func(target *url.URL, _ http.Header) error {
				target.Host = deniedHost
				return nil
			},
		}
		conn, dialErr := DoWssRequest(signerAdaptor, c, info, nil)
		require.Error(t, dialErr)
		require.Nil(t, conn)
		assert.ErrorIs(t, dialErr, service.ErrCredentialPoolOriginDenied)
		assert.Equal(t, int32(0), allowedHits.Load())
		assert.Equal(t, int32(0), deniedHits.Load())

		hostOverrideInfo := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				HeadersOverride: map[string]any{"Host": deniedHost},
			},
		}
		conn, dialErr = DoWssRequest(&pooledStubAdaptor{requestURL: allowedServer.URL + "/v1/realtime"}, c, hostOverrideInfo, nil)
		require.Error(t, dialErr)
		require.Nil(t, conn)
		assert.ErrorIs(t, dialErr, service.ErrCredentialPoolOriginDenied)
		assert.Equal(t, int32(0), allowedHits.Load())
	})

	t.Run("rejects pooled TLSInsecureSkipVerify and unloaded pool ID before dial", func(t *testing.T) {
		allowedHits.Store(0)
		c := newPooledTestGinContext(service.WithPooledAllowedOrigins(context.Background(), []string{allowedServer.URL}), http.MethodGet, "/v1/realtime")
		insecureInfo := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelSetting: dto.ChannelSettings{TLSInsecureSkipVerify: true},
			},
		}
		conn, dialErr := DoWssRequest(&pooledStubAdaptor{requestURL: allowedServer.URL + "/v1/realtime"}, c, insecureInfo, nil)
		require.Error(t, dialErr)
		require.Nil(t, conn)
		var apiErr *types.NewAPIError
		require.ErrorAs(t, dialErr, &apiErr)
		assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
		assert.Equal(t, int32(0), allowedHits.Load())

		service.ResetCredentialPoolRuntimeState()
		poolOnlyCtx := newPooledTestGinContext(context.Background(), http.MethodGet, "/v1/realtime")
		poolOnlyInfo := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{CredentialPoolID: 999999}}
		conn, dialErr = DoWssRequest(&pooledStubAdaptor{requestURL: allowedServer.URL + "/v1/realtime"}, poolOnlyCtx, poolOnlyInfo, nil)
		require.Error(t, dialErr)
		require.Nil(t, conn)
		assert.ErrorIs(t, dialErr, service.ErrCredentialPoolUnavailable)
		assert.Equal(t, int32(0), allowedHits.Load())
	})
}
