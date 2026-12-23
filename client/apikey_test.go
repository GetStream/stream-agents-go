package client

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	getstream "github.com/GetStream/getstream-go/v5"
	"github.com/stretchr/testify/require"

	"github.com/GetStream/stream-agents-go/internal/redact"
	"github.com/GetStream/stream-agents-go/stream"
)

const testStreamKey = "key-for-the-error-tests"

// streamAt points chat and video at a Stream API at base, as an app's environment does.
func streamAt(t *testing.T, base string) {
	t.Helper()
	t.Setenv(getstream.EnvStreamBaseUrl, base)
	t.Setenv(stream.APIKeyEnv, testStreamKey)
	t.Setenv(stream.APISecretEnv, "secret123")
}

// closedStreamAddress is a local address nothing listens on.
func closedStreamAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())
	return address
}

func TestAChatCallThatCannotConnectDoesNotQuoteTheAPIKey(t *testing.T) {
	address := closedStreamAddress(t)
	streamAt(t, "http://"+address)
	chat, err := open(t, newRouter(t)).Chat()
	require.NoError(t, err)

	_, err = chat.Channel.Get(t.Context(), &getstream.GetChannelRequest{})

	require.ErrorIs(t, err, getstream.ErrTransport)
	var failed *url.Error
	require.ErrorAs(t, err, &failed)
	require.Equal(t, "http://"+address+"/api/v2/chat/channels/agent/session-1", failed.URL)
	require.Contains(t, err.Error(), `"http://`+address+`/api/v2/chat/channels/agent/session-1": dial tcp `)
	require.NotContains(t, err.Error(), testStreamKey)
}

func TestAVideoCallThatCannotConnectDoesNotQuoteTheAPIKey(t *testing.T) {
	address := closedStreamAddress(t)
	streamAt(t, "http://"+address)
	session := onCall(t, newRouter(t))
	call := session.Voice.call.Load()
	video, err := session.Video()
	require.NoError(t, err)

	_, err = video.Call.Get(t.Context(), nil)

	require.ErrorIs(t, err, getstream.ErrTransport)
	var failed *url.Error
	require.ErrorAs(t, err, &failed)
	require.Equal(t, "http://"+address+"/api/v2/video/call/"+call.Type+"/"+call.Id, failed.URL)
	require.Contains(t, err.Error(), "dial tcp ")
	require.NotContains(t, err.Error(), testStreamKey)
}

// The key is taken out of what an error quotes, not out of the request.
func TestAChatCallStillReachesStreamWithTheAPIKey(t *testing.T) {
	seen := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case seen <- r.URL.Query().Get(redact.APIKeyParam):
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	streamAt(t, server.URL)
	chat, err := open(t, newRouter(t)).Chat()
	require.NoError(t, err)

	_, err = chat.Channel.Get(t.Context(), &getstream.GetChannelRequest{})

	require.NoError(t, err)
	require.Equal(t, testStreamKey, <-seen)
}

func TestAConnectionToStreamThatCannotBeBuiltDoesNotNameTheAPIKey(t *testing.T) {
	streamAt(t, "http://127.0.0.1:1")
	t.Setenv(getstream.EnvStreamHttpTimeout, "not a number")
	session := open(t, newRouter(t))

	_, err := session.Chat()

	require.ErrorContains(t, err, "client: connecting to Stream: cannot convert STREAM_HTTP_TIMEOUT")
	require.NotContains(t, err.Error(), testStreamKey)
}
