package goproxy_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An upstream that announces trailers and sends only some of them, or none,
// must still end the HTTP/2 client's stream, with the trailers it did send.
func TestMitmHTTP2AnnouncedTrailerNotSent(t *testing.T) {
	for _, tc := range []struct {
		name string
		sent map[string]string
	}{
		{name: "none-sent", sent: nil},
		{name: "one-of-two-sent", sent: map[string]string{"X-Checksum": "abc"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Trailer", "X-Checksum, X-Status")
				_, _ = io.WriteString(w, "body")
				for k, v := range tc.sent {
					w.Header().Set(k, v)
				}
			}))
			t.Cleanup(origin.Close)
			proxySrv := httptest.NewServer(newH2MitmProxy())
			t.Cleanup(proxySrv.Close)
			h2conn := dialMitmH2(t, proxySrv.URL, origin.Listener.Addr().String())

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin.URL, nil)
			require.NoError(t, err)
			resp, err := h2conn.RoundTrip(req)
			require.NoError(t, err)
			defer resp.Body.Close()

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err, "the stream did not end")
			assert.Equal(t, "body", string(body))
			for _, k := range []string{"X-Checksum", "X-Status"} {
				assert.Equal(t, tc.sent[k], resp.Trailer.Get(k), k)
			}
		})
	}
}
