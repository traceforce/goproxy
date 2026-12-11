package goproxy_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/elazarl/goproxy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"
)

const h2AbortPrefix = "data: first event\n\n"

// h2AbortOrigin answers 200 with h2AbortPrefix and then drops the connection,
// or sends the whole body when complete is set. A streaming reply is an event
// stream without a Content-Length; otherwise Content-Length covers the whole body.
func h2AbortOrigin(t *testing.T, streaming, complete bool) *httptest.Server {
	t.Helper()
	full := h2AbortPrefix + strings.Repeat("x", 64<<10)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if streaming {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(full)))
		}
		w.WriteHeader(http.StatusOK)
		if complete {
			_, _ = io.WriteString(w, full)
			return
		}
		_, _ = io.WriteString(w, h2AbortPrefix)
		_ = http.NewResponseController(w).Flush()
		// Closes the connection without finishing the body.
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(origin.Close)
	return origin
}

// newH2MitmProxy returns a proxy that MITMs every CONNECT, speaks HTTP/2 to
// clients that offer it and HTTP/1.1 to the (self-signed) upstream.
func newH2MitmProxy() *goproxy.ProxyHttpServer {
	proxy := goproxy.NewProxyHttpServer()
	proxy.AllowHTTP2 = true
	proxy.Tr = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	proxy.OnRequest().HandleConnect(goproxy.AlwaysMitm)
	return proxy
}

// dialMitmH2 opens a CONNECT tunnel to host through the proxy at proxyURL and
// returns an HTTP/2 client connection to the proxy's MITM server inside it.
func dialMitmH2(t *testing.T, proxyURL, host string) *http2.ClientConn {
	t.Helper()
	parsed, err := url.Parse(proxyURL)
	require.NoError(t, err)
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", parsed.Host)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	connectReq, err := http.NewRequestWithContext(t.Context(), http.MethodConnect, "//"+host, nil)
	require.NoError(t, err)
	require.NoError(t, connectReq.Write(conn))
	br := bufio.NewReader(conn)
	connectResp, err := http.ReadResponse(br, connectReq)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, connectResp.StatusCode)

	tlsConn := tls.Client(&buffConn{Conn: conn, r: br}, &tls.Config{
		InsecureSkipVerify: true,
		NextProtos:         []string{"h2"},
	})
	require.NoError(t, tlsConn.HandshakeContext(t.Context()))
	require.Equal(t, "h2", tlsConn.ConnectionState().NegotiatedProtocol)

	h2conn, err := (&http2.Transport{}).NewClientConn(tlsConn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = h2conn.Close() })
	return h2conn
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

func h2AbortCaseName(streaming bool) string {
	if streaming {
		return "event-stream"
	}
	return "content-length"
}

// An upstream body that breaks off must reach the HTTP/2 client as a reset
// stream, after the response head and every byte the upstream sent, rather
// than as a clean END_STREAM that makes the prefix look like the whole body.
func TestMitmHTTP2UpstreamBodyErrorResetsStream(t *testing.T) {
	for _, streaming := range []bool{true, false} {
		t.Run(h2AbortCaseName(streaming), func(t *testing.T) {
			origin := h2AbortOrigin(t, streaming, false)
			proxySrv := httptest.NewServer(newH2MitmProxy())
			t.Cleanup(proxySrv.Close)
			h2conn := dialMitmH2(t, proxySrv.URL, origin.Listener.Addr().String())

			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, origin.URL, nil)
			require.NoError(t, err)
			resp, err := h2conn.RoundTrip(req)
			require.NoError(t, err, "the response head should arrive before the reset")
			defer resp.Body.Close()
			assert.Equal(t, http.StatusOK, resp.StatusCode)

			body, err := io.ReadAll(resp.Body)
			var streamErr http2.StreamError
			require.ErrorAs(t, err, &streamErr, "got %d body bytes and a clean or unexpected end", len(body))
			assert.Equal(t, http2.ErrCodeInternal, streamErr.Code)
			assert.Equal(t, h2AbortPrefix, string(body))
		})
	}

	// A request filter may put the upstream request on a context of its own;
	// when that context ends, the client is still reading.
	t.Run("filter-cancel", func(t *testing.T) {
		origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, h2AbortPrefix)
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		}))
		t.Cleanup(origin.Close)

		upstreamCtx, cancelUpstream := context.WithCancel(t.Context())
		t.Cleanup(cancelUpstream)
		proxy := newH2MitmProxy()
		proxy.OnRequest().DoFunc(func(req *http.Request, _ *goproxy.ProxyCtx) (*http.Request, *http.Response) {
			return req.WithContext(upstreamCtx), nil
		})
		proxySrv := httptest.NewServer(proxy)
		t.Cleanup(proxySrv.Close)
		h2conn := dialMitmH2(t, proxySrv.URL, origin.Listener.Addr().String())

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, origin.URL, nil)
		require.NoError(t, err)
		resp, err := h2conn.RoundTrip(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		_, err = io.ReadFull(resp.Body, make([]byte, len(h2AbortPrefix)))
		require.NoError(t, err)

		cancelUpstream()
		_, err = io.ReadAll(resp.Body)
		var streamErr http2.StreamError
		require.ErrorAs(t, err, &streamErr, "the stream ended cleanly after the cancel")
		assert.Equal(t, http2.ErrCodeInternal, streamErr.Code)
	})
}

// A body that ends normally must not turn into a reset, and a client that
// cancels its stream must not cause a logged upstream failure or lose the
// connection.
func TestMitmHTTP2UpstreamBodyNotReset(t *testing.T) {
	for _, streaming := range []bool{true, false} {
		t.Run(h2AbortCaseName(streaming)+"/complete", func(t *testing.T) {
			origin := h2AbortOrigin(t, streaming, true)
			proxySrv := httptest.NewServer(newH2MitmProxy())
			t.Cleanup(proxySrv.Close)
			h2conn := dialMitmH2(t, proxySrv.URL, origin.Listener.Addr().String())

			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, origin.URL, nil)
			require.NoError(t, err)
			resp, err := h2conn.RoundTrip(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			assert.Len(t, body, len(h2AbortPrefix)+64<<10)
		})
	}

	t.Run("client-cancel", func(t *testing.T) {
		upstreamCanceled := make(chan struct{})
		origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/events" {
				_, _ = io.WriteString(w, "ok")
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, h2AbortPrefix)
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
			close(upstreamCanceled)
		}))
		t.Cleanup(origin.Close)

		var logs lockedBuffer
		eventsDone := make(chan struct{})
		proxy := newH2MitmProxy()
		proxy.Logger = log.New(&logs, "", 0)
		proxy.OnResponse().DoFunc(func(resp *http.Response, _ *goproxy.ProxyCtx) *http.Response {
			if resp.Request.URL.Path == "/events" {
				// The proxy closes the body when it is done with the stream.
				resp.Body = closeHookBody{ReadCloser: resp.Body, onClose: func() { close(eventsDone) }}
			}
			return resp
		})
		proxySrv := httptest.NewServer(proxy)
		t.Cleanup(proxySrv.Close)
		h2conn := dialMitmH2(t, proxySrv.URL, origin.Listener.Addr().String())

		ctx, cancel := context.WithCancel(t.Context())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin.URL+"/events", nil)
		require.NoError(t, err)
		resp, err := h2conn.RoundTrip(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		_, err = io.ReadFull(resp.Body, make([]byte, len(h2AbortPrefix)))
		require.NoError(t, err)

		cancel()
		_, err = io.ReadAll(resp.Body)
		require.ErrorIs(t, err, context.Canceled)
		for _, done := range []chan struct{}{upstreamCanceled, eventsDone} {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the cancel should reach the upstream and end the proxy's stream")
			}
		}
		assert.NotContains(t, logs.String(), "error reading response body",
			"a client cancel is not an upstream failure")

		req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, origin.URL+"/ok", nil)
		require.NoError(t, err)
		resp, err = h2conn.RoundTrip(req)
		require.NoError(t, err, "the connection should outlive the cancelled stream")
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.Equal(t, "ok", string(body))
	})
}

type closeHookBody struct {
	io.ReadCloser
	onClose func()
}

func (b closeHookBody) Close() error {
	defer b.onClose()
	return b.ReadCloser.Close()
}
