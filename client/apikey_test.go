package client

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	getstream "github.com/GetStream/getstream-go/v5"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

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

// apiKeyInErrorsSuite makes the calls of a session's chat and video clients fail, and checks that
// what the error quotes has no API key.
type apiKeyInErrorsSuite struct{ suite.Suite }

func TestAPIKeyInClientErrorsSuite(t *testing.T) {
	suite.Run(t, new(apiKeyInErrorsSuite))
}

func (s *apiKeyInErrorsSuite) TestAChatCallThatCannotConnectDoesNotQuoteTheAPIKey() {
	address := closedStreamAddress(s.T())
	streamAt(s.T(), "http://"+address)
	chat, err := open(s.T(), newRouter(s.T())).Chat()
	s.Require().NoError(err)

	_, err = chat.Channel.Get(s.T().Context(), &getstream.GetChannelRequest{})

	s.Require().ErrorIs(err, getstream.ErrTransport)
	var failed *url.Error
	s.Require().ErrorAs(err, &failed)
	s.Require().Equal("http://"+address+"/api/v2/chat/channels/agent/session-1", failed.URL)
	s.Require().Contains(err.Error(), `"http://`+address+`/api/v2/chat/channels/agent/session-1": dial tcp `)
	s.Require().NotContains(err.Error(), testStreamKey)
}

func (s *apiKeyInErrorsSuite) TestAVideoCallThatCannotConnectDoesNotQuoteTheAPIKey() {
	address := closedStreamAddress(s.T())
	streamAt(s.T(), "http://"+address)
	session := onCall(s.T(), newRouter(s.T()))
	call := session.Voice.call.Load()
	video, err := session.Video()
	s.Require().NoError(err)

	_, err = video.Call.Get(s.T().Context(), nil)

	s.Require().ErrorIs(err, getstream.ErrTransport)
	var failed *url.Error
	s.Require().ErrorAs(err, &failed)
	s.Require().Equal("http://"+address+"/api/v2/video/call/"+call.Type+"/"+call.Id, failed.URL)
	s.Require().Contains(err.Error(), "dial tcp ")
	s.Require().NotContains(err.Error(), testStreamKey)
}

// The key is taken out of what an error quotes, not out of the request.
func (s *apiKeyInErrorsSuite) TestAChatCallStillReachesStreamWithTheAPIKey() {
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
	streamAt(s.T(), server.URL)
	chat, err := open(s.T(), newRouter(s.T())).Chat()
	s.Require().NoError(err)

	_, err = chat.Channel.Get(s.T().Context(), &getstream.GetChannelRequest{})

	s.Require().NoError(err)
	s.Require().Equal(testStreamKey, <-seen)
}

func (s *apiKeyInErrorsSuite) TestAConnectionToStreamThatCannotBeBuiltDoesNotNameTheAPIKey() {
	streamAt(s.T(), "http://127.0.0.1:1")
	s.T().Setenv(getstream.EnvStreamHttpTimeout, "not a number")
	session := open(s.T(), newRouter(s.T()))

	_, err := session.Chat()

	s.Require().ErrorContains(err, "client: connecting to Stream: cannot convert STREAM_HTTP_TIMEOUT")
	s.Require().NotContains(err.Error(), testStreamKey)
}
