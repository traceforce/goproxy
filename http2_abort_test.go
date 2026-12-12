package goproxy_test

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/elazarl/goproxy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An upstream body that breaks off must reach the HTTP/2 client as a reset
// stream, after every byte the upstream sent, rather than as a clean end that
// makes the prefix look like the whole body.
func TestMitmHTTP2UpstreamBodyErrorResetsStream(t *testing.T) {
	const prefix = "data: first event\n\n"
	for _, streaming := range []bool{true, false} {
		t.Run("streaming="+strconv.FormatBool(streaming), func(t *testing.T) {
			read := make(chan struct{})
			origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if streaming {
					w.Header().Set("Content-Type", "text/event-stream")
				} else {
					w.Header().Set("Content-Length", strconv.Itoa(len(prefix)+64<<10))
				}
				_, _ = io.WriteString(w, prefix)
				_ = http.NewResponseController(w).Flush()
				if streaming {
					// A stream reaches the client chunk by chunk, before it breaks off.
					select {
					case <-read:
					case <-r.Context().Done():
					}
				}
				panic(http.ErrAbortHandler)
			}))
			t.Cleanup(origin.Close)
			proxy := goproxy.NewProxyHttpServer()
			proxy.AllowHTTP2 = true
			proxy.Tr = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
			proxy.OnRequest().HandleConnect(goproxy.AlwaysMitm)
			proxySrv := httptest.NewServer(proxy)
			t.Cleanup(proxySrv.Close)

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin.URL, nil)
			require.NoError(t, err)
			resp, err := createProxyClientH2(t, proxySrv.URL).Do(req)
			require.NoError(t, err, "the response head should arrive before the reset")
			defer resp.Body.Close()
			require.Equal(t, 2, resp.ProtoMajor)

			got := make([]byte, len(prefix))
			_, err = io.ReadFull(resp.Body, got)
			require.NoError(t, err, "the proxy held back bytes the upstream sent")
			close(read)
			rest, err := io.ReadAll(resp.Body)
			// A short known-length body fails to read even without a reset.
			require.ErrorContains(t, err, "INTERNAL_ERROR")
			assert.Equal(t, prefix, string(got)+string(rest))
		})
	}
}
