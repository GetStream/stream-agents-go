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
	"github.com/stretchr/testify/suite"

	"github.com/GetStream/stream-agents-go/internal/redact"
)

const testKey = "key-for-the-error-tests"

// callAt makes an Edge whose Stream API is at base, and creates a call on it.
func callAt(t *testing.T, ctx context.Context, base string) (Call, error) {
	t.Helper()
	t.Setenv(getstream.EnvStreamBaseUrl, base)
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

// apiKeyInErrorsSuite makes the calls Edge makes to Stream fail, and checks that what the error
// quotes has no API key.
type apiKeyInErrorsSuite struct{ suite.Suite }

func TestAPIKeyInEdgeErrorsSuite(t *testing.T) {
	suite.Run(t, new(apiKeyInErrorsSuite))
}

func (s *apiKeyInErrorsSuite) TestACallThatCannotBeCreatedDoesNotQuoteTheAPIKey() {
	address := closedAddress(s.T())

	_, err := callAt(s.T(), s.T().Context(), "http://"+address)

	s.Require().ErrorIs(err, getstream.ErrTransport)
	var failed *url.Error
	s.Require().ErrorAs(err, &failed)
	s.Require().Equal("http://"+address+"/api/v2/video/call/default/c1", failed.URL)
	s.Require().Contains(err.Error(), `Post "http://`+address+`/api/v2/video/call/default/c1": dial tcp `)
	s.Require().NotContains(err.Error(), testKey)
}

func (s *apiKeyInErrorsSuite) TestACallCancelledBeforeItIsCreatedIsStillCancelledWithoutTheAPIKey() {
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()

	_, err := callAt(s.T(), ctx, "http://"+closedAddress(s.T()))

	s.Require().ErrorIs(err, context.Canceled)
	s.Require().NotContains(err.Error(), testKey)
}

func (s *apiKeyInErrorsSuite) TestACallPastItsDeadlineIsStillADeadlineWithoutTheAPIKey() {
	ctx, cancel := context.WithDeadline(s.T().Context(), time.Now().Add(-time.Second))
	defer cancel()

	_, err := callAt(s.T(), ctx, "http://"+closedAddress(s.T()))

	s.Require().ErrorIs(err, context.DeadlineExceeded)
	s.Require().NotContains(err.Error(), testKey)
}

func (s *apiKeyInErrorsSuite) TestACallStillReachesStreamWithTheAPIKey() {
	seen := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.URL.Query().Get(redact.APIKeyParam)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"duration":"1ms"}`))
	}))
	defer server.Close()

	call, err := callAt(s.T(), s.T().Context(), server.URL)

	s.Require().NoError(err)
	s.Require().Equal(Call{ID: "c1", Type: "default"}, call)
	s.Require().Equal(testKey, <-seen)
}

func (s *apiKeyInErrorsSuite) TestACallStreamRefusesDoesNotQuoteTheAPIKey() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":4,"message":"the call type is not valid","StatusCode":400}`))
	}))
	defer server.Close()

	_, err := callAt(s.T(), s.T().Context(), server.URL)

	s.Require().ErrorContains(err, "the call type is not valid")
	s.Require().NotContains(err.Error(), testKey)
}
