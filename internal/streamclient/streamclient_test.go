package streamclient

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// getstream-go gives its own client a 30 second timeout and five connections per host. Wrapping
// the client must not lose them.
func TestTheClientCallsAreMadeWithGetstreamsOwnTimeoutAndConnectionLimits(t *testing.T) {
	client, err := New("key123", "secret123")
	require.NoError(t, err)

	sender, ok := client.HttpClient().(withoutAPIKey)
	require.True(t, ok)
	inner, ok := sender.client.(*http.Client)
	require.True(t, ok)
	require.Equal(t, 30*time.Second, inner.Timeout)
	tuned, ok := inner.Transport.(*http.Transport)
	require.True(t, ok)
	require.Equal(t, 5, tuned.MaxConnsPerHost)
	require.Equal(t, 55*time.Second, tuned.IdleConnTimeout)
}
