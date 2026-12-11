package goproxy_test

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/elazarl/goproxy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"
)

func answerFromProxy(req *http.Request, _ *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	return req, goproxy.NewResponse(req, goproxy.ContentTypeText, http.StatusOK, "ok")
}

// HTTP2Server is the server that speaks HTTP/2 to MITM clients: its settings
// reach the client in the server's SETTINGS frame. Nil means the defaults.
func TestMitmHTTP2ServerSettings(t *testing.T) {
	require.NotNil(t, goproxy.NewProxyHttpServer().HTTP2Server)

	for _, tc := range []struct {
		name   string
		server *http2.Server
	}{
		{name: "configured", server: &http2.Server{MaxConcurrentStreams: 7}},
		{name: "nil"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proxy := newH2MitmProxy()
			proxy.HTTP2Server = tc.server
			proxy.OnRequest().DoFunc(answerFromProxy)
			proxySrv := httptest.NewServer(proxy)
			t.Cleanup(proxySrv.Close)
			h2conn := dialMitmH2(t, proxySrv.URL, "example.test:443")

			// The server sends SETTINGS first, so a finished round trip has seen it.
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.test/", nil)
			require.NoError(t, err)
			resp, err := h2conn.RoundTrip(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			assert.Equal(t, "ok", string(body))

			maxStreams := h2conn.State().MaxConcurrentStreams
			if tc.server != nil {
				assert.Equal(t, tc.server.MaxConcurrentStreams, maxStreams)
			} else {
				assert.NotZero(t, maxStreams)
			}
		})
	}
}

// HTTP2BaseConfig is the base config of the MITM HTTP/2 server: x/net's
// server logs, here a recovered handler panic, go to its ErrorLog.
func TestMitmHTTP2BaseConfigErrorLog(t *testing.T) {
	const panicMsg = "panic for the HTTP/2 error log"
	var errorLog lockedBuffer
	proxy := newH2MitmProxy()
	proxy.HTTP2BaseConfig = &http.Server{ErrorLog: log.New(&errorLog, "", 0), ReadHeaderTimeout: 10 * time.Second}
	proxy.OnRequest().DoFunc(func(*http.Request, *goproxy.ProxyCtx) (*http.Request, *http.Response) {
		panic(panicMsg)
	})
	proxySrv := httptest.NewServer(proxy)
	t.Cleanup(proxySrv.Close)
	h2conn := dialMitmH2(t, proxySrv.URL, "example.test:443")

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.test/", nil)
	require.NoError(t, err)
	_, err = h2conn.RoundTrip(req)
	require.Error(t, err, "x/net resets the stream of a panicking handler")
	// x/net logs the panic right after resetting the stream.
	assert.Eventually(t, func() bool {
		return strings.Contains(errorLog.String(), "http2: panic serving") &&
			strings.Contains(errorLog.String(), panicMsg)
	}, 5*time.Second, 10*time.Millisecond)
}
