package edge

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	getstream "github.com/GetStream/getstream-go/v5"
	"github.com/stretchr/testify/require"

	"github.com/GetStream/stream-agents-go/internal/redact"
)

const testKey = "key-for-the-error-tests"

// callAt makes an Edge whose Stream API is at base, and creates a call on it.
func callAt(t *testing.T, ctx context.Context, base string) (Call, error) {
	t.Helper()
	t.Setenv("STREAM_BASE_URL", base)
	transport, err := New(Options{APIKey: testKey, APISecret: "secret123"})
	require.NoError(t, err)
	return transport.CreateCall(ctx, Call{ID: "c1", Type: "default"}, User{ID: "owner"})
}

// closedAddress is a local address nothing listens on.
func closedAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())
	return address
}

func TestACallThatCannotBeCreatedDoesNotQuoteTheAPIKey(t *testing.T) {
	address := closedAddress(t)

	_, err := callAt(t, t.Context(), "http://"+address)

	require.ErrorIs(t, err, getstream.ErrTransport)
	var failed *url.Error
	require.ErrorAs(t, err, &failed)
	require.Equal(t, "http://"+address+"/api/v2/video/call/default/c1", failed.URL)
	require.Contains(t, err.Error(), `Post "http://`+address+`/api/v2/video/call/default/c1": dial tcp `)
	require.NotContains(t, err.Error(), testKey)
}

func TestACallCancelledBeforeItIsCreatedIsStillCancelledWithoutTheAPIKey(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := callAt(t, ctx, "http://"+closedAddress(t))

	require.ErrorIs(t, err, context.Canceled)
	require.NotContains(t, err.Error(), testKey)
}

func TestACallPastItsDeadlineIsStillADeadlineWithoutTheAPIKey(t *testing.T) {
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()

	_, err := callAt(t, ctx, "http://"+closedAddress(t))

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NotContains(t, err.Error(), testKey)
}

func TestACallStillReachesStreamWithTheAPIKey(t *testing.T) {
	seen := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.URL.Query().Get(redact.APIKeyParam)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"duration":"1ms"}`))
	}))
	defer server.Close()

	call, err := callAt(t, t.Context(), server.URL)

	require.NoError(t, err)
	require.Equal(t, Call{ID: "c1", Type: "default"}, call)
	require.Equal(t, testKey, <-seen)
}

func TestACallStreamRefusesDoesNotQuoteTheAPIKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":4,"message":"the call type is not valid","StatusCode":400}`))
	}))
	defer server.Close()

	_, err := callAt(t, t.Context(), server.URL)

	require.ErrorContains(t, err, "the call type is not valid")
	require.NotContains(t, err.Error(), testKey)
}

// getstream-go gives its own client a 30 second timeout and five connections per host. Wrapping
// the client must not lose them.
func TestTheClientCallsAreMadeWithGetstreamsOwnTimeoutAndConnectionLimits(t *testing.T) {
	transport := credentials(t)

	sender, ok := transport.client.HttpClient().(withoutAPIKey)
	require.True(t, ok)
	inner, ok := sender.client.(*http.Client)
	require.True(t, ok)
	require.Equal(t, 30*time.Second, inner.Timeout)
	tuned, ok := inner.Transport.(*http.Transport)
	require.True(t, ok)
	require.Equal(t, 5, tuned.MaxConnsPerHost)
	require.Equal(t, 55*time.Second, tuned.IdleConnTimeout)
}
