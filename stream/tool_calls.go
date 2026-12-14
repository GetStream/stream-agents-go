package stream

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/GetStream/stream-agents-go/acceleration"
)

// listeners are the handlers On and OnAny registered, and the last
// state of every tool call the session reported.
type listeners struct {
	mu        sync.Mutex
	next      int
	by        map[string]map[int]func(Event)
	all       map[int]anyListener
	closed    bool
	toolCalls map[string]acceleration.ToolCallState
}

type anyListener struct {
	handle  func(Event)
	onClose func()
}

// On calls handle with every event of kind the session reports, such as "tool_call.finished"
// or "responded", until off is called. Handlers run one at a time on the goroutine reading
// the session, before the event reaches Events, so a slow one holds up the rest.
func (p *Pipeline) On(kind string, handle func(Event)) (off func()) {
	p.listeners.mu.Lock()
	defer p.listeners.mu.Unlock()
	if p.listeners.by == nil {
		p.listeners.by = map[string]map[int]func(Event){}
	}
	if p.listeners.by[kind] == nil {
		p.listeners.by[kind] = map[int]func(Event){}
	}
	id := p.listeners.next
	p.listeners.next++
	p.listeners.by[kind][id] = handle
	return func() {
		p.listeners.mu.Lock()
		defer p.listeners.mu.Unlock()
		delete(p.listeners.by[kind], id)
	}
}

// OnAny calls handle on the socket reader before each event reaches Events. It calls
// onClose when the session ends (immediately if already closed), unless removed with off.
func (p *Pipeline) OnAny(handle func(Event), onClose func()) (off func()) {
	l := &p.listeners
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		if onClose != nil {
			onClose()
		}
		return func() {}
	}
	if l.all == nil {
		l.all = make(map[int]anyListener)
	}
	id := l.next
	l.next++
	l.all[id] = anyListener{handle, onClose}
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		delete(l.all, id)
		l.mu.Unlock()
	}
}

func (l *listeners) close() {
	l.mu.Lock()
	l.closed = true
	closing := l.all
	l.all = nil
	l.mu.Unlock()
	for _, listener := range closing {
		if listener.onClose != nil {
			listener.onClose()
		}
	}
}

// ToolCall is the last state the session reported for the tool call id, whichever process
// runs it, reporting false for a call it has reported nothing about.
func (p *Pipeline) ToolCall(id string) (acceleration.ToolCallState, bool) {
	p.listeners.mu.Lock()
	defer p.listeners.mu.Unlock()
	state, ok := p.listeners.toolCalls[id]
	return state, ok
}

// ToolCalls is the last state of every tool call the session reported, finished ones too.
func (p *Pipeline) ToolCalls() []acceleration.ToolCallState {
	p.listeners.mu.Lock()
	defer p.listeners.mu.Unlock()
	states := make([]acceleration.ToolCallState, 0, len(p.listeners.toolCalls))
	for _, state := range p.listeners.toolCalls {
		states = append(states, state)
	}
	return states
}

// observe keeps the state event carries and hands event to its kind's handlers.
func (p *Pipeline) observe(event Event) {
	p.listeners.mu.Lock()
	if event.ToolCall != nil {
		if p.listeners.toolCalls == nil {
			p.listeners.toolCalls = map[string]acceleration.ToolCallState{}
		}
		p.listeners.toolCalls[event.ToolCall.ToolCallId] = *event.ToolCall
	}
	handlers := make([]func(Event), 0, len(p.listeners.by[event.Kind])+len(p.listeners.all))
	for _, handle := range p.listeners.by[event.Kind] {
		handlers = append(handlers, handle)
	}
	for _, listener := range p.listeners.all {
		if listener.handle != nil {
			handlers = append(handlers, listener.handle)
		}
	}
	p.listeners.mu.Unlock()
	for _, handle := range handlers {
		handle(event)
	}
}

// toolCallOf reads a tool_call.started, tool_call.progress or tool_call.finished frame,
// reporting false for any other.
func toolCallOf(frame Frame) (*acceleration.ToolCallState, bool) {
	if !strings.HasPrefix(frame.Type(), "tool_call.") {
		return nil, false
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		return nil, false
	}
	var state acceleration.ToolCallState
	if json.Unmarshal(raw, &state) != nil || state.ToolCallId == "" {
		return nil, false
	}
	return &state, true
}
