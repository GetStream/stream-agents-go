package client

import (
	"context"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/suite"

	"github.com/GetStream/stream-agents-go/stream"
)

type ResponseHelperSuite struct {
	suite.Suite
	ctx     context.Context
	session *Session
	socket  *websocket.Conn
}

func TestResponseHelperSuite(t *testing.T) {
	suite.Run(t, new(ResponseHelperSuite))
}

func (s *ResponseHelperSuite) SetupTest() {
	ctx, cancel := context.WithTimeout(s.T().Context(), 5*time.Second)
	s.T().Cleanup(cancel)
	s.ctx = ctx
	backend := newRouter(s.T())
	backend.socket = make(chan *websocket.Conn, 1)
	s.session = open(s.T(), backend)
	select {
	case s.socket = <-backend.socket:
	case <-ctx.Done():
		s.T().Fatal(ctx.Err())
	}
}

func (s *ResponseHelperSuite) ask() *AgentResponse {
	response, err := s.session.Responses.Create(s.ctx, "How much is bread?")
	s.Require().NoError(err)
	return response
}

func (s *ResponseHelperSuite) send(frame stream.Frame) {
	s.Require().NoError(s.socket.WriteJSON(frame))
}

func (s *ResponseHelperSuite) TestTextAndEventsStreamBeforeSettlementAndLeaveTheSessionEventsIntact() {
	response := s.ask()
	nextChunk, stopChunks := iter.Pull2(response.Stream(s.ctx))
	defer stopChunks()
	nextEvent, stopEvents := iter.Pull2(response.Events(s.ctx))
	defer stopEvents()

	s.send(stream.Frame{"type": "response_delta", "text": "Checking"})
	chunk, err, ok := nextChunk()
	s.Require().True(ok)
	s.Require().NoError(err)
	s.Equal("Checking", chunk)

	event, err, ok := nextEvent()
	s.Require().True(ok)
	s.Require().NoError(err)
	s.Equal("Checking", event.Text)

	s.send(stream.Frame{"type": "responded", "text": "Checking prices.", "pending_work": true})
	s.send(stream.Frame{"type": "tool_call.started", "tool_call_id": "search"})
	s.send(stream.Frame{"type": "reasoning_delta", "text": "Found the price."})
	s.send(stream.Frame{"type": "responded", "text": "Bread is $4."})

	var chunks []string
	for {
		chunk, err, ok := nextChunk()
		if !ok {
			break
		}
		s.Require().NoError(err)
		chunks = append(chunks, chunk)
	}
	s.Equal([]string{"Bread is $4."}, chunks)

	var kinds []string
	for {
		event, err, ok := nextEvent()
		if !ok {
			break
		}
		s.Require().NoError(err)
		kinds = append(kinds, event.Kind)
	}
	s.Equal([]string{"responded", "tool_call.started", "reasoning_delta", "responded"}, kinds)

	for _, kind := range append([]string{"response_delta"}, kinds...) {
		select {
		case event := <-s.session.Events():
			s.Equal(kind, event.Kind)
		case <-s.ctx.Done():
			s.T().Fatal(s.ctx.Err())
		}
	}
	final, err := response.Wait(s.ctx)
	s.Require().NoError(err)
	s.Equal("Checking prices.\nBread is $4.", final.Text)
	s.Equal("Found the price.", final.Reasoning)
	s.False(final.Blocked)
	s.False(final.Interrupted)
	s.Same(response.Items, final.Items)
}

func (s *ResponseHelperSuite) TestWaitingForLongAnswersDoesNotRequireDrainingSessionEvents() {
	response := s.ask()
	for range 150 {
		s.send(stream.Frame{"type": "response_delta", "text": "x"})
	}
	s.send(stream.Frame{"type": "responded"})
	text, err := response.Text(s.ctx)
	s.Require().NoError(err)
	s.Equal(strings.Repeat("x", 150), text)
	for range 150 {
		select {
		case event := <-s.session.Events():
			s.Equal("x", event.Text)
		case <-s.ctx.Done():
			s.T().Fatal(s.ctx.Err())
		}
	}
}

func (s *ResponseHelperSuite) TestLateReadersKnowWhenReplayIsIncompleteButTextIsStillComplete() {
	response := s.ask()
	for range replayEvents {
		s.send(stream.Frame{"type": "response_delta", "text": "x"})
	}
	s.send(stream.Frame{"type": "responded"})
	text, err := response.Text(s.ctx)
	s.Require().NoError(err)
	s.Equal(strings.Repeat("x", replayEvents), text)
	var streamErr error
	for _, err := range response.Events(s.ctx) {
		streamErr = err
	}
	s.ErrorIs(streamErr, ErrResponseStreamBehind)
}

func (s *ResponseHelperSuite) TestAnInterruptedAnswerKeepsOnlyTheLatestRevisionAndReplaysAfterTheNextTurn() {
	first := s.ask()
	s.send(stream.Frame{"type": "response_delta", "text": "old"})
	s.send(stream.Frame{"type": "response_delta", "text": "new", "replace": true})
	s.send(stream.Frame{"type": "response_delta", "text": " price"})
	s.send(stream.Frame{"type": "interrupted"})
	final, err := first.Wait(s.ctx)
	s.Require().NoError(err)
	s.True(final.Interrupted)
	s.Equal("new price", final.Text)

	next := s.ask()
	s.send(stream.Frame{"type": "blocked"})
	final, err = next.Wait(s.ctx)
	s.Require().NoError(err)
	s.True(final.Blocked)
	s.Empty(final.Text)
	text, err := first.Text(s.ctx)
	s.Require().NoError(err)
	s.Equal("new price", text)
	var kinds []string
	for event, err := range first.Events(s.ctx) {
		s.Require().NoError(err)
		kinds = append(kinds, event.Kind)
	}
	s.Equal([]string{"response_delta", "response_delta", "response_delta", "interrupted"}, kinds)
}

func (s *ResponseHelperSuite) TestARefusalReachesWaitAndBothStreamsAfterTheirPartialOutput() {
	response := s.ask()
	s.send(stream.Frame{"type": "response_delta", "text": "Look"})
	s.send(stream.Frame{"type": "error", "error": "provider unavailable", "code": "model_failed", "error_type": "unavailable"})
	_, err := response.Wait(s.ctx)
	var refusal *stream.RouterError
	s.Require().ErrorAs(err, &refusal)
	s.Equal("model_failed", refusal.Code)
	s.Equal("unavailable", refusal.Type)
	s.Equal("provider unavailable", refusal.Message)

	var chunks []string
	var textErr error
	for delta, err := range response.Stream(s.ctx) {
		if err != nil {
			textErr = err
			break
		}
		chunks = append(chunks, delta)
	}
	s.Equal([]string{"Look"}, chunks)
	s.ErrorIs(textErr, refusal)

	var kinds []string
	var eventsErr error
	for event, err := range response.Events(s.ctx) {
		if err != nil {
			eventsErr = err
			break
		}
		kinds = append(kinds, event.Kind)
	}
	s.Equal([]string{"response_delta", "error"}, kinds)
	s.ErrorIs(eventsErr, refusal)
}

func (s *ResponseHelperSuite) TestCancellingOrBreakingEarlyDoesNotCancelTheTurnAndClosureInterruptsIt() {
	response := s.ask()
	ctx, cancel := context.WithCancel(s.ctx)
	cancel()
	_, err := response.Wait(ctx)
	s.ErrorIs(err, context.Canceled)
	var streamErr error
	for _, err := range response.Stream(ctx) {
		streamErr = err
	}
	s.ErrorIs(streamErr, context.Canceled)

	s.send(stream.Frame{"type": "response_delta", "text": "Still"})
	s.send(stream.Frame{"type": "response_delta", "text": " here"})
	var firstChunk string
	for delta, err := range response.Stream(s.ctx) {
		s.Require().NoError(err)
		firstChunk = delta
		break
	}
	s.Equal("Still", firstChunk)

	s.Require().NoError(s.session.Close(s.ctx))
	final, err := response.Wait(s.ctx)
	s.Require().NoError(err)
	s.True(final.Interrupted)
	s.Equal("Still here", final.Text)
}

func (s *ResponseHelperSuite) TestAStoredSessionHasNoLiveResponse() {
	response, err := s.session.agent.Sessions.Responses(s.session.ID()).Create(s.ctx, "Hi")
	s.Require().NoError(err)
	_, err = response.Text(s.ctx)
	s.ErrorIs(err, ErrUnwatchedSession)

	var streamErr error
	for _, err := range response.Stream(s.ctx) {
		streamErr = err
	}
	s.ErrorIs(streamErr, ErrUnwatchedSession)

	var eventsErr error
	for _, err := range response.Events(s.ctx) {
		eventsErr = err
	}
	s.ErrorIs(eventsErr, ErrUnwatchedSession)
}
