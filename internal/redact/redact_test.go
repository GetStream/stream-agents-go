package redact

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/stretchr/testify/suite"
)

type NumberSuite struct {
	suite.Suite
}

func TestNumberSuite(t *testing.T) {
	suite.Run(t, new(NumberSuite))
}

func (s *NumberSuite) TestANumberKeepsOnlyItsLastFourDigits() {
	s.Equal("***0111", Number("+13035550111"))
}

func (s *NumberSuite) TestAShortCodeIsHiddenWhole() {
	s.Equal("***", Number("911"))
	s.Equal("***", Number("4357"))
}

func (s *NumberSuite) TestNoNumberStaysEmpty() {
	s.Empty(Number(""))
}

func (s *NumberSuite) TestASIPAddressIsCutByCharacterNotByByte() {
	s.Equal("***é.fr", Number("sip:zoé@café.fr"))
}

// outer quotes its cause when it is printed, the way a wrapper that is not made by fmt.Errorf does.
type outer struct{ cause error }

func (o *outer) Error() string { return "outer: " + o.cause.Error() }
func (o *outer) Unwrap() error { return o.cause }

type APIKeySuite struct {
	suite.Suite
}

func TestAPIKeySuite(t *testing.T) {
	suite.Run(t, new(APIKeySuite))
}

func (s *APIKeySuite) TestTheKeyGoesAndTheRestOfTheURLStays() {
	s.Equal("wss://host:8080/v1/x?active=0&capacity=3",
		WithoutAPIKey("wss://host:8080/v1/x?active=0&api_key=key-1&capacity=3"))
	s.Equal("http://host/v1/x", WithoutAPIKey("http://host/v1/x?api_key=key-1"))
}

func (s *APIKeySuite) TestAURLWithoutAKeyIsReturnedAsItWas() {
	s.Equal("ws://host/a b?x=1", WithoutAPIKey("ws://host/a b?x=1"))
}

func (s *APIKeySuite) TestAURLThatDoesNotParseKeepsNothingAfterItsQuestionMark() {
	s.Equal("ws://host\x7f/x", WithoutAPIKey("ws://host\x7f/x?api_key=key-1"))
}

func (s *APIKeySuite) TestAnErrorWithoutAURLErrorIsReturnedAsItWas() {
	plain := errors.New("api_key=key-1")

	s.Same(plain, URLError(plain))
	s.NoError(URLError(nil))
}

func (s *APIKeySuite) TestAURLErrorInsideAnotherErrorLosesTheKeyAndKeepsItsCause() {
	failed := &url.Error{Op: "Get", URL: "http://host/v1/x?api_key=key-1&limit=5", Err: context.Canceled}
	wrapped := &outer{cause: failed}

	err := URLError(wrapped)

	s.Equal(`outer: Get "http://host/v1/x?limit=5": context canceled`, err.Error())
	s.ErrorIs(err, context.Canceled)
}
