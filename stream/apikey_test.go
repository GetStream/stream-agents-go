package stream

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/suite"

	"github.com/GetStream/stream-agents-go/acceleration"
)

// APIKeyInErrorsSuite fails requests and sockets of an app that sends its API key in the URL,
// and reads what the returned error quotes of that URL.
type APIKeyInErrorsSuite struct {
	suite.Suite
	key string
	// closed is a local address nothing listens on.
	closed string
}

func TestAPIKeyInErrorsSuite(t *testing.T) {
	suite.Run(t, new(APIKeyInErrorsSuite))
}

func (s *APIKeyInErrorsSuite) SetupTest() {
	s.key = "key-" + rand.Text()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	s.Require().NoError(err)
	s.closed = listener.Addr().String()
	s.Require().NoError(listener.Close())
}

func (s *APIKeyInErrorsSuite) backend(httpClient *http.Client) Backend {
	return Backend{URL: "http://" + s.closed, APIKey: s.key, APISecret: "test-secret", Authenticate: true,
		HTTPClient: httpClient}
}

// listCredits asks backend for a page of credits, a request with a query of its own.
func (s *APIKeyInErrorsSuite) listCredits(ctx context.Context, backend Backend) error {
	api, err := backend.Client()
	s.Require().NoError(err)
	limit := int64(5)
	_, err = api.ListCreditsWithResponse(ctx, &acceleration.ListCreditsParams{Limit: &limit})
	s.Require().Error(err)
	return err
}

// requireQuoted checks that err is the *url.Error of a failed GET that quotes want as its URL
// and nothing more of the request.
func (s *APIKeyInErrorsSuite) requireQuoted(err error, want string) *url.Error {
	var failed *url.Error
	s.Require().ErrorAs(err, &failed)
	s.Equal(fmt.Sprintf("Get %q: %s", want, failed.Err), err.Error())
	s.NotContains(err.Error(), s.key)
	return failed
}

func (s *APIKeyInErrorsSuite) TestARequestThatCannotConnectDoesNotQuoteTheAPIKey() {
	err := s.listCredits(s.T().Context(), s.backend(nil))

	s.requireQuoted(err, "http://"+s.closed+"/v1/account/credits?limit=5")
}

func (s *APIKeyInErrorsSuite) TestARequestOnAnHTTPClientWithNoTransportDoesNotQuoteTheAPIKey() {
	err := s.listCredits(s.T().Context(), s.backend(&http.Client{}))

	s.requireQuoted(err, "http://"+s.closed+"/v1/account/credits?limit=5")
}

func (s *APIKeyInErrorsSuite) TestARequestOnTheAppsOwnTransportDoesNotQuoteTheAPIKey() {
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("connection refused")
	}}

	err := s.listCredits(s.T().Context(), s.backend(&http.Client{Transport: transport}))

	s.Equal(`Get "http://`+s.closed+`/v1/account/credits?limit=5": connection refused`, err.Error())
}

func (s *APIKeyInErrorsSuite) TestARequestPastItsDeadlineIsStillADeadlineWithoutTheAPIKey() {
	ctx, cancel := context.WithDeadline(s.T().Context(), time.Now().Add(-time.Second))
	defer cancel()

	err := s.listCredits(ctx, s.backend(nil))

	failed := s.requireQuoted(err, "http://"+s.closed+"/v1/account/credits?limit=5")
	s.ErrorIs(err, context.DeadlineExceeded)
	s.True(failed.Timeout())
}

func (s *APIKeyInErrorsSuite) TestACancelledRequestIsStillCancelledWithoutTheAPIKey() {
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()

	err := s.listCredits(ctx, s.backend(nil))

	s.requireQuoted(err, "http://"+s.closed+"/v1/account/credits?limit=5")
	s.ErrorIs(err, context.Canceled)
}

func (s *APIKeyInErrorsSuite) TestARequestWithoutAnAPIKeyQuotesItsURLAsItWas() {
	err := s.listCredits(s.T().Context(), Backend{URL: "http://" + s.closed, CustomerID: "acme"})

	s.requireQuoted(err, "http://"+s.closed+"/v1/account/credits?limit=5")
}

// dial opens a dispatch socket of backend and returns why it failed.
func (s *APIKeyInErrorsSuite) dial(backend Backend) error {
	socket := NewSocket(backend.SocketURL(DispatchPath+"?capacity=3&active=0"), nil, nil, discarded())
	err := socket.Open(s.T().Context())
	s.Require().Error(err)
	return err
}

func (s *APIKeyInErrorsSuite) TestASocketThatCannotConnectDoesNotQuoteTheAPIKey() {
	err := s.dial(s.backend(nil))

	s.Equal("stream: dialling ws://"+s.closed+DispatchPath+"?active=0&capacity=3: "+errors.Unwrap(err).Error(), err.Error())
	s.NotContains(err.Error(), s.key)
}

func (s *APIKeyInErrorsSuite) TestASocketWithoutAnAPIKeyQuotesItsURLAsItWas() {
	err := s.dial(Backend{URL: "http://" + s.closed, CustomerID: "acme"})

	s.Equal("stream: dialling ws://"+s.closed+DispatchPath+"?capacity=3&active=0: "+errors.Unwrap(err).Error(), err.Error())
}

func (s *APIKeyInErrorsSuite) TestASocketTheRouterRefusesDoesNotQuoteTheAPIKey() {
	server := refusing(s.T(), http.StatusUnauthorized, "application/json",
		`{"error": {"message": "the API key is not valid", "type": "authentication", "code": "unauthenticated"}}`)
	backend := s.backend(nil)
	backend.URL = server.URL

	err := s.dial(backend)

	s.Equal("stream: the router refused the socket with 401 Unauthorized: the API key is not valid", err.Error())
}

func (s *APIKeyInErrorsSuite) TestAWorkerThatCannotReconnectLogsTheRouterWithoutTheAPIKey() {
	var router *pool
	router = newPool(s.T(), func(connection *websocket.Conn) {
		// The router goes away for good: the worker's next dials are refused.
		_ = router.Listener.Close()
		_ = connection.UnderlyingConn().Close()
	})
	logged := &captured{}
	worker, err := NewDispatch(DispatchOptions{
		Backend: Backend{URL: router.URL, APIKey: s.key, APISecret: "test-secret", Authenticate: true},
		Logger:  logged.logger(slog.LevelWarn),
	})
	s.Require().NoError(err)
	worker.firstRetry = 10 * time.Millisecond
	worker.OnMessage(func(context.Context, InboundMessage) error { return nil })
	ctx, stop := context.WithCancel(s.T().Context())
	defer stop()
	stopped := run(s.T(), ctx, worker)

	s.Eventually(func() bool { return strings.Contains(logged.String(), "could not reach the router") },
		3*time.Second, 10*time.Millisecond)
	stop()
	_ = stopped()

	s.Contains(logged.String(), "stream: dialling ws://"+strings.TrimPrefix(router.URL, "http://")+DispatchPath+"?")
	s.NotContains(logged.String(), s.key)
}

func (s *APIKeyInErrorsSuite) TestAURLThatDoesNotParseKeepsNothingAfterItsQuestionMark() {
	s.Equal("ws://host\x7f/x", withoutAPIKey("ws://host\x7f/x?api_key="+s.key))
}

func (s *APIKeyInErrorsSuite) TestAURLWithoutAnAPIKeyIsQuotedExactlyAsItWas() {
	s.Equal("ws://host/a b?x=1", withoutAPIKey("ws://host/a b?x=1"))
}
