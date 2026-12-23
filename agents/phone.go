package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/GetStream/stream-agents-go/acceleration"
	"github.com/GetStream/stream-agents-go/internal/redact"
	"github.com/GetStream/stream-agents-go/stream"
)

// NumberSearch narrows what the vendor is asked to offer.
type NumberSearch = stream.NumberSearch

// Phone reaches the telephony paths on the router this agent talks to.
func (a *Agent) Phone() (*stream.Phone, error) {
	backend, err := a.options.LLM.Backend()
	if err != nil {
		return nil, err
	}
	return stream.NewPhone(backend)
}

// PurchaseAnyNumber buys the cheapest number on offer that matches the search, and returns
// it in E.164.
//
// It starts a monthly charge, so it is not something to call on every run. An agent that
// answers the same number every day should buy it once and pass it to WaitForCall.
func (a *Agent) PurchaseAnyNumber(ctx context.Context, search NumberSearch) (string, error) {
	telephony, err := a.Phone()
	if err != nil {
		return "", err
	}
	if len(search.Tags) == 0 && len(a.options.CostTracking) > 0 {
		search.Tags = a.options.CostTracking
	}

	number, err := telephony.PurchaseAnyNumber(ctx, search)
	if err != nil {
		return "", err
	}
	a.logger.Info("bought a number", "number", number.E164, "vendor", number.Vendor)
	return number.E164, nil
}

// WaitForCall answers the next call to a number.
//
// The number is attached, so every caller lands in a call of their own, and this waits for
// the router to hand the next one over, then blocks until the caller says something. The
// session it returns is the conversation with whoever that was, from their second sentence:
// the one that unblocked this is read here and does not arrive again on Events.
func (a *Agent) WaitForCall(ctx context.Context, number string) (*Session, error) {
	if number == "" {
		return nil, errors.New("agents: there is no number to answer on")
	}

	telephony, err := a.Phone()
	if err != nil {
		return nil, err
	}
	attached, err := telephony.Attach(ctx, number)
	if err != nil {
		return nil, err
	}
	// The router answers these calls itself, so no dispatch would ever arrive.
	if attached.AgentConfigId != nil {
		return nil, fmt.Errorf("agents: %s is answered by agent config %s; remove the agent to answer it with a worker", number, *attached.AgentConfigId)
	}
	backend, err := a.options.LLM.Backend()
	if err != nil {
		return nil, err
	}
	dispatch, err := stream.NewDispatch(stream.DispatchOptions{Backend: backend, Capacity: 1, Logger: a.logger})
	if err != nil {
		return nil, err
	}

	arrived := make(chan InboundCall, 1)
	dispatch.OnCall(func(_ context.Context, call InboundCall) error {
		if call.CalledNumber != number {
			return fmt.Errorf("agents: this agent is waiting on %s, not %s", number, call.CalledNumber)
		}
		select {
		case arrived <- call:
			return nil
		default:
			return errors.New("agents: this agent is already answering a call")
		}
	})
	waiting, stop := context.WithCancel(ctx)
	defer stop()
	failed := make(chan error, 1)
	go func() { failed <- dispatch.Run(waiting) }()

	a.logger.Info("waiting for a call", "number", number)
	var call InboundCall
	select {
	case call = <-arrived:
	case err := <-failed:
		if err == nil {
			err = errors.New("agents: stopped waiting before anybody rang")
		}
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	stop()

	session, err := a.Answer(ctx, call)
	if err != nil {
		return nil, err
	}
	if err := session.waitForCaller(ctx); err != nil {
		_ = session.Close(context.WithoutCancel(ctx))
		return nil, err
	}
	return session, nil
}

// Answer holds the conversation with somebody who rang one of the customer's numbers, on
// the call the router routed them into, which is named for the session opened here.
func (a *Agent) Answer(ctx context.Context, call InboundCall) (*Session, error) {
	if call.SessionID == "" {
		return nil, errors.New("agents: the call names no session; attach its number again")
	}
	return a.join(ctx, stream.Call{
		SessionID: call.SessionID,
		Voice:     true,
		Phone:     &acceleration.SessionPhone{Number: call.CalledNumber},
	})
}

// maxVoicemailRing is the longest a call with a voicemail action may ring: a longer ring is
// past the time the router gives a phone session to start.
const maxVoicemailRing = 60 * time.Second

// CallOption sets how StartCall places a call.
type CallOption func(*callOptions)

type callOptions struct {
	voicemail     *acceleration.SessionVoicemail
	ringTimeout   time.Duration
	initialDigits string
	custom        map[string]string
}

// WithVoicemail sets what the agent does when an answering machine answers:
// stream.HangUp() or stream.LeaveMessage(...). The vendor then reports a machine, or the
// router detects one from the first words when the vendor cannot.
func WithVoicemail(voicemail acceleration.SessionVoicemail) CallOption {
	return func(o *callOptions) { o.voicemail = &voicemail }
}

// WithRingTimeout sets how long the phone rings before the call stops. Without it the
// vendor's default applies, which is long enough to reach voicemail. With a voicemail action
// it must be 60 seconds or less.
func WithRingTimeout(timeout time.Duration) CallOption {
	return func(o *callOptions) { o.ringTimeout = timeout }
}

// WithInitialDigits sets keys to press once the person answers, e.g. "ww1234#" to reach an
// extension behind a menu.
func WithInitialDigits(digits string) CallOption {
	return func(o *callOptions) { o.initialDigits = digits }
}

// WithCustom puts data on the Stream call, where the agent in it can read it.
func WithCustom(custom map[string]string) CallOption {
	return func(o *callOptions) { o.custom = custom }
}

// OutboundCall is a call that StartCall placed, with the session of the agent on it.
type OutboundCall struct {
	// VendorCallID is the call's id at the vendor.
	VendorCallID string
	// Status is what the vendor said of the call when it was placed, e.g. "queued".
	Status string
	// Vendor carries the call.
	Vendor string
	// SessionID is the session that holds the call.
	SessionID string
	// From is the number the person sees.
	From string
	// To is who was called.
	To string
	// Session is the agent's conversation on the call.
	Session *Session

	phone *stream.Phone
}

// PressDigits presses keys on the call, e.g. to get through a phone menu: 0-9, A-D, * and #,
// with w a short pause and W a long one.
func (c *OutboundCall) PressDigits(ctx context.Context, digits string) error {
	return c.phone.PressDigits(ctx, c.Vendor, c.VendorCallID, digits)
}

// Transfer rings to from one of the customer's numbers and routes the answered leg into this
// call. The person on the call stays on it, and if to does not answer, the call goes on.
func (c *OutboundCall) Transfer(ctx context.Context, from, to string) (acceleration.PlacedCall, error) {
	return c.phone.Transfer(ctx, stream.Transfer{From: from, To: to, SessionID: c.SessionID})
}

// StartCall rings somebody and holds the conversation when they answer. It returns the call,
// with the agent's session in its Session field, so the caller can press keys on the call or
// transfer it.
//
// The agent placed this call, so it is told it is navigating: recordings are let finish and
// menus are answered rather than talked over. A call that was busy, or ended otherwise
// unanswered, before the session opened is a *stream.RouterError with Code call_unanswered.
//
// A voicemail action is checked before the call is placed, so the phone does not ring for a
// session the router would refuse.
func (a *Agent) StartCall(ctx context.Context, from, to string, options ...CallOption) (*OutboundCall, error) {
	if from == "" || to == "" {
		return nil, errors.New("agents: a call needs a number to ring from and one to ring")
	}
	var set callOptions
	for _, option := range options {
		option(&set)
	}
	if err := checkVoicemail(set); err != nil {
		return nil, err
	}

	telephony, err := a.Phone()
	if err != nil {
		return nil, err
	}
	// Placing the call makes its own trunk and routing rule, pinned to the call of the
	// session it names, so the answered leg arrives in the call this agent is about to join.
	// Attaching the number first would be a second rule for the same number.
	placed, err := telephony.Place(ctx, stream.OutboundCall{
		From:            from,
		To:              to,
		RingTimeout:     set.ringTimeout,
		InitialDigits:   set.initialDigits,
		Custom:          set.custom,
		Tags:            a.options.CostTracking,
		DetectVoicemail: set.voicemail != nil,
	})
	if err != nil {
		return nil, err
	}
	if placed.SessionId == nil {
		return nil, errors.New("agents: the router placed the call for no session")
	}

	a.logger.Info("ringing",
		"to", redact.Number(to), "from", redact.Number(from), "session", *placed.SessionId)
	phone := &acceleration.SessionPhone{
		Number:       from,
		Vendor:       placed.Vendor,
		VendorCallId: &placed.VendorCallId,
		Voicemail:    set.voicemail,
	}
	session, err := a.join(ctx, stream.Call{
		SessionID:  *placed.SessionId,
		Voice:      true,
		Phone:      phone,
		Navigating: true,
	})
	if err != nil {
		return nil, err
	}
	vendor := ""
	if placed.Vendor != nil {
		vendor = *placed.Vendor
	}
	return &OutboundCall{
		VendorCallID: placed.VendorCallId,
		Status:       placed.Status,
		Vendor:       vendor,
		SessionID:    *placed.SessionId,
		From:         from,
		To:           to,
		Session:      session,
		phone:        telephony,
	}, nil
}

// checkVoicemail refuses what the router would refuse once the phone is already ringing.
func checkVoicemail(set callOptions) error {
	if set.voicemail == nil {
		return nil
	}
	switch set.voicemail.Action {
	case acceleration.VoicemailActionHangUp:
	case acceleration.VoicemailActionLeaveMessage:
		if set.voicemail.Message == nil {
			return errors.New("agents: a voicemail message is missing; build the action with stream.LeaveMessage")
		}
		if _, err := stream.LeaveMessage(*set.voicemail.Message); err != nil {
			return err
		}
	default:
		return fmt.Errorf("agents: the voicemail action must be hang_up or leave_message, not %q", set.voicemail.Action)
	}
	if set.ringTimeout > maxVoicemailRing {
		return fmt.Errorf("agents: a call with a voicemail action can ring for %s or less", maxVoicemailRing)
	}
	return nil
}

// waitForCaller blocks until somebody says something on the call.
//
// A phone call the agent is holding for is not a conversation until it is answered, and
// there is nothing to say to an empty room.
func (s *Session) waitForCaller(ctx context.Context) error {
	events := s.Events()
	for {
		select {
		case event, open := <-events:
			if !open {
				return fmt.Errorf("agents: the call ended before anybody rang")
			}
			if event.Kind == "heard" {
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
