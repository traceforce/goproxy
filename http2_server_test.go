package goproxy_test

import (
	"bytes"
	"crypto/tls"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/elazarl/goproxy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// HTTP2BaseConfig is the base config of the MITM HTTP/2 server: x/net's
// server logs, here a recovered handler panic, go to its ErrorLog.
func TestMitmHTTP2BaseConfigErrorLog(t *testing.T) {
	const panicMsg = "panic for the HTTP/2 error log"
	var errorLog lockedBuffer
	proxy := goproxy.NewProxyHttpServer()
	proxy.AllowHTTP2 = true
	proxy.Tr = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	proxy.OnRequest().HandleConnect(goproxy.AlwaysMitm)
	proxy.HTTP2BaseConfig = &http.Server{ErrorLog: log.New(&errorLog, "", 0), ReadHeaderTimeout: 10 * time.Second}
	proxy.OnRequest().DoFunc(func(*http.Request, *goproxy.ProxyCtx) (*http.Request, *http.Response) {
		panic(panicMsg)
	})
	proxySrv := httptest.NewServer(proxy)
	t.Cleanup(proxySrv.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.test/", nil)
	require.NoError(t, err)
	_, err = createProxyClientH2(t, proxySrv.URL).Do(req) //nolint:bodyclose // no response
	require.Error(t, err, "x/net resets the stream of a panicking handler")
	// x/net logs the panic right after resetting the stream.
	assert.Eventually(t, func() bool {
		return strings.Contains(errorLog.String(), "http2: panic serving") &&
			strings.Contains(errorLog.String(), panicMsg)
	}, 5*time.Second, 10*time.Millisecond)
}

// lockedBuffer is a bytes.Buffer safe to write from the proxy while a test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
