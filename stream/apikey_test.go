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

// dialling starts the error of a socket that could not be opened.
const dialling = "stream: dialling "

// APIKeyInErrorsSuite makes requests and sockets fail for an app that sends its API key in the
// URL, and checks which part of the URL each error quotes.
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

// listCredits asks backend for a page of credits. The request has a query of its own, so a test
// can see that the other parameters stay.
func (s *APIKeyInErrorsSuite) listCredits(ctx context.Context, backend Backend) error {
	api, err := backend.Client()
	s.Require().NoError(err)
	limit := int64(5)
	_, err = api.ListCreditsWithResponse(ctx, &acceleration.ListCreditsParams{Limit: &limit})
	s.Require().Error(err)
	return err
}

// creditsURL is the URL of listCredits without the API key.
func (s *APIKeyInErrorsSuite) creditsURL() string {
	return "http://" + s.closed + "/v1/account/credits?limit=5"
}

// requireQuoted checks that err is the *url.Error of a failed listCredits, that it quotes
// creditsURL and that it does not hold the API key.
func (s *APIKeyInErrorsSuite) requireQuoted(err error) *url.Error {
	var failed *url.Error
	s.Require().ErrorAs(err, &failed)
	s.Equal(fmt.Sprintf("Get %q: %s", s.creditsURL(), failed.Err), err.Error())
	s.NotContains(err.Error(), s.key)
	return failed
}

func (s *APIKeyInErrorsSuite) TestARequestThatCannotConnectDoesNotQuoteTheAPIKey() {
	err := s.listCredits(s.T().Context(), s.backend(nil))

	s.requireQuoted(err)
}

func (s *APIKeyInErrorsSuite) TestARequestOnAnHTTPClientWithNoTransportDoesNotQuoteTheAPIKey() {
	err := s.listCredits(s.T().Context(), s.backend(&http.Client{}))

	s.requireQuoted(err)
}

func (s *APIKeyInErrorsSuite) TestARequestOnTheAppsOwnTransportDoesNotQuoteTheAPIKey() {
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("connection refused")
	}}

	err := s.listCredits(s.T().Context(), s.backend(&http.Client{Transport: transport}))

	s.Equal(`Get "`+s.creditsURL()+`": connection refused`, err.Error())
}

func (s *APIKeyInErrorsSuite) TestARequestPastItsDeadlineIsStillADeadlineWithoutTheAPIKey() {
	ctx, cancel := context.WithDeadline(s.T().Context(), time.Now().Add(-time.Second))
	defer cancel()

	err := s.listCredits(ctx, s.backend(nil))

	failed := s.requireQuoted(err)
	s.ErrorIs(err, context.DeadlineExceeded)
	s.True(failed.Timeout())
}

func (s *APIKeyInErrorsSuite) TestACancelledRequestIsStillCancelledWithoutTheAPIKey() {
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()

	err := s.listCredits(ctx, s.backend(nil))

	s.requireQuoted(err)
	s.ErrorIs(err, context.Canceled)
}

func (s *APIKeyInErrorsSuite) TestARequestWithoutAnAPIKeyQuotesItsURLAsItWas() {
	err := s.listCredits(s.T().Context(), Backend{URL: "http://" + s.closed, CustomerID: "acme"})

	s.requireQuoted(err)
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

	s.Equal(dialling+"ws://"+s.closed+DispatchPath+"?active=0&capacity=3: "+errors.Unwrap(err).Error(), err.Error())
	s.NotContains(err.Error(), s.key)
}

func (s *APIKeyInErrorsSuite) TestASocketWithoutAnAPIKeyQuotesItsURLAsItWas() {
	err := s.dial(Backend{URL: "http://" + s.closed, CustomerID: "acme"})

	s.Equal(dialling+"ws://"+s.closed+DispatchPath+"?capacity=3&active=0: "+errors.Unwrap(err).Error(), err.Error())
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
		// The router stops listening, so every later connection attempt from the worker is refused.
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

	s.Contains(logged.String(), dialling+"ws://"+strings.TrimPrefix(router.URL, "http://")+DispatchPath+"?")
	s.NotContains(logged.String(), s.key)
}

func (s *APIKeyInErrorsSuite) TestAnAddressThatDoesNotParseDoesNotQuoteTheAPIKey() {
	err := NewSocket("ws://ho st/v1/x?api_key="+s.key, nil, nil, discarded()).Open(s.T().Context())

	s.Require().Error(err)
	s.Equal(dialling+`ws://ho st/v1/x: parse "ws://ho st/v1/x": invalid character " " in host name`, err.Error())
	s.NotContains(err.Error(), s.key)
}
