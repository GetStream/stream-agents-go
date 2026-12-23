package streamclient

import (
	"bytes"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	getstream "github.com/GetStream/getstream-go/v5"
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

// getstream-go writes one line when it builds a client. The client lent for its HTTP defaults
// must not write a second one.
func TestBuildingAClientWritesOneStartLineAsGetstreamDoes(t *testing.T) {
	var written bytes.Buffer
	kept := getstream.DefaultLoggerInstance
	getstream.DefaultLoggerInstance = getstream.NewDefaultLogger(&written, "", log.LstdFlags, getstream.LogLevelInfo)
	t.Cleanup(func() { getstream.DefaultLoggerInstance = kept })

	_, err := New("key123", "secret123")

	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(written.String(), "client.initialized"))
}
