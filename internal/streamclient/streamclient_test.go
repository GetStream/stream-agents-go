package streamclient

import (
	"bytes"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	getstream "github.com/GetStream/getstream-go/v5"
	"github.com/stretchr/testify/suite"
)

type clientSuite struct{ suite.Suite }

func TestClientSuite(t *testing.T) {
	suite.Run(t, new(clientSuite))
}

// getstream-go gives its own client a 30 second timeout and five connections per host. Wrapping
// the client must not lose them.
func (s *clientSuite) TestTheClientCallsAreMadeWithGetstreamsOwnTimeoutAndConnectionLimits() {
	client, err := New("key123", "secret123")
	s.Require().NoError(err)

	sender, ok := client.HttpClient().(withoutAPIKey)
	s.Require().True(ok)
	inner, ok := sender.client.(*http.Client)
	s.Require().True(ok)
	s.Require().Equal(30*time.Second, inner.Timeout)
	tuned, ok := inner.Transport.(*http.Transport)
	s.Require().True(ok)
	s.Require().Equal(5, tuned.MaxConnsPerHost)
	s.Require().Equal(55*time.Second, tuned.IdleConnTimeout)
}

// getstream-go writes one line when it builds a client. The client lent for its HTTP defaults
// must not write a second one.
func (s *clientSuite) TestBuildingAClientWritesOneStartLineAsGetstreamDoes() {
	var written bytes.Buffer
	kept := getstream.DefaultLoggerInstance
	getstream.DefaultLoggerInstance = getstream.NewDefaultLogger(&written, "", log.LstdFlags, getstream.LogLevelInfo)
	s.T().Cleanup(func() { getstream.DefaultLoggerInstance = kept })

	_, err := New("key123", "secret123")

	s.Require().NoError(err)
	s.Require().Equal(1, strings.Count(written.String(), "client.initialized"))
}
