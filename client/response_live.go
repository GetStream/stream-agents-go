package client

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/GetStream/stream-agents-go/stream"
)

// ErrUnwatchedSession means a response was created by ID without a live session socket.
var ErrUnwatchedSession = errors.New("client: open or resume a session to follow its response, or read response.Items")

// ErrResponseStreamBehind means the reader missed events outside the replay window.
// Wait and Text still return the full result.
var ErrResponseStreamBehind = errors.New("client: the response stream fell behind the replay window")

// FinalResponse is the settled answer, including any text before an interruption.
type FinalResponse struct {
	Text        string
	Reasoning   string
	Blocked     bool
	Interrupted bool
	Items       *Items
}

// Wait returns a copy of the settled answer. Cancelling ctx stops only this wait.
func (r *AgentResponse) Wait(ctx context.Context) (*FinalResponse, error) {
	w := r.watcher
	if w == nil {
		return nil, ErrUnwatchedSession
	}
	select {
	case <-w.done:
		if w.err != nil {
			return nil, w.err
		}
		final := w.final
		final.Items = r.Items
		return &final, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Text waits for the full answer, with a newline between nonempty steps.
func (r *AgentResponse) Text(ctx context.Context) (string, error) {
	final, err := r.Wait(ctx)
	if err != nil {
		return "", err
	}
	return final.Text, nil
}

// TextStream yields chunks until the response settles. Cancel the context if you stop early.
type TextStream struct{ responseStream[string] }

// Chunks yields text as it arrives. Read Err after the channel closes.
func (s *TextStream) Chunks() <-chan string { return s.out }

// EventStream yields events until the response settles. Cancel the context if you stop early.
type EventStream struct{ responseStream[stream.Event] }

// Events yields the events in socket order. Read Err after the channel closes.
func (s *EventStream) Events() <-chan stream.Event { return s.out }

// Events follows this answer from its first event, independently of Session.Events.
func (r *AgentResponse) Events(ctx context.Context) *EventStream {
	s := &EventStream{}
	s.start(ctx, r.watcher, func(event stream.Event) (stream.Event, bool) { return event, true })
	return s
}

// TextStream yields deltas, or the final text of a step if it had no deltas.
// For replacements use Events, which also carries the Replace flag.
func (r *AgentResponse) TextStream(ctx context.Context) *TextStream {
	s := &TextStream{}
	sent := false
	s.start(ctx, r.watcher, func(event stream.Event) (string, bool) {
		switch event.Kind {
		case "response_delta":
			if event.Text != "" {
				sent = true
				return event.Text, true
			}
		case "responded":
			yield := !sent && event.Text != ""
			sent = false
			return event.Text, yield
		}
		return "", false
	})
	return s
}

type responseStream[T any] struct {
	out    chan T
	failed error
}

// Err reports why the stream stopped early, or nil after a normal end.
func (s *responseStream[T]) Err() error { return s.failed }

func (s *responseStream[T]) start(ctx context.Context, w *turnWatcher, project func(stream.Event) (T, bool)) {
	s.out = make(chan T)
	if w == nil {
		s.failed = ErrUnwatchedSession
		close(s.out)
		return
	}
	go func() {
		defer close(s.out)
		for index := 0; ; index++ {
			event, ok, err := w.next(ctx, index)
			if !ok {
				s.failed = err
				return
			}
			if value, yield := project(event); yield {
				select {
				case s.out <- value:
				case <-ctx.Done():
					s.failed = ctx.Err()
					return
				}
			}
		}
	}()
}

// Keep replay bounded even if the caller uses only Wait, or never reads the handle.
const replayEvents = 16384

type turnWatcher struct {
	mu      sync.Mutex
	events  []stream.Event
	count   int
	changed chan struct{}
	done    chan struct{}
	settled bool
	remove  func()

	step, answer, reasoning strings.Builder
	final                   FinalResponse
	err                     error
}

func newTurnWatcher(p *stream.Pipeline) *turnWatcher {
	w := &turnWatcher{done: make(chan struct{})}
	remove := p.OnAny(w.push, w.closed)
	w.mu.Lock()
	// OnAny can report closure or a complete reply before it returns.
	if w.settled {
		remove()
	} else {
		w.remove = remove
	}
	w.mu.Unlock()
	return w
}

func (w *turnWatcher) next(ctx context.Context, index int) (stream.Event, bool, error) {
	for {
		w.mu.Lock()
		if index < w.count-len(w.events) {
			w.mu.Unlock()
			return stream.Event{}, false, ErrResponseStreamBehind
		}
		if index < w.count {
			event := w.events[index%replayEvents]
			w.mu.Unlock()
			return event, true, nil
		}
		if w.settled {
			w.mu.Unlock()
			return stream.Event{}, false, w.err
		}
		if w.changed == nil {
			w.changed = make(chan struct{})
		}
		changed := w.changed
		w.mu.Unlock()
		select {
		case <-changed:
		case <-w.done:
		case <-ctx.Done():
			return stream.Event{}, false, ctx.Err()
		}
	}
}

func (w *turnWatcher) push(event stream.Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.settled {
		return
	}
	if len(w.events) < replayEvents {
		w.events = append(w.events, event)
	} else {
		w.events[w.count%replayEvents] = event
	}
	w.count++
	if w.changed != nil {
		close(w.changed)
		w.changed = nil
	}

	switch event.Kind {
	case "response_delta":
		if event.Replace {
			w.step.Reset()
		}
		w.step.WriteString(event.Text)
		return
	case "reasoning_delta":
		w.reasoning.WriteString(event.Text)
		return
	case "responded":
		w.completeStep(event.Text)
		if event.PendingWork {
			return
		}
		w.final.Interrupted = event.Interrupted
	case "interrupted":
		w.final.Interrupted = true
	case "blocked":
		w.final.Blocked = true
	case "error":
		message := event.Error
		if message == "" {
			message = "the router reported an error"
		}
		w.err = &stream.RouterError{Message: message, Code: event.ErrorCode,
			Type: event.Frame.String("error_type"), DocURL: event.Frame.String("doc_url")}
	default:
		return
	}
	w.settle()
}

func (w *turnWatcher) completeStep(text string) {
	if text == "" {
		text = w.step.String()
	}
	w.step.Reset()
	if text != "" {
		if w.answer.Len() > 0 {
			w.answer.WriteByte('\n')
		}
		w.answer.WriteString(text)
	}
}

func (w *turnWatcher) closed() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.settled {
		w.final.Interrupted = true
		w.settle()
	}
}

func (w *turnWatcher) settle() {
	w.settled = true
	w.completeStep("")
	w.final.Text = w.answer.String()
	w.final.Reasoning = w.reasoning.String()
	if w.remove != nil {
		w.remove()
		w.remove = nil
	}
	close(w.done)
}
