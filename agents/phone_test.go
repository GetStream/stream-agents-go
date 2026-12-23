package agents

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/GetStream/stream-agents-go/acceleration"
	"github.com/GetStream/stream-agents-go/stream"
)

func TestWaitingForCallsOnANumberWithAnAgentFailsAtOnce(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.EscapedPath())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"e164": "+15125551234", "agent_config_id": "cfg_1"}`))
	}))
	t.Cleanup(server.Close)
	agent, err := New(Options{Name: "jean", LLM: stream.Accelerated(stream.Config{
		Backend: stream.Backend{URL: server.URL, CustomerID: "acme"},
	})})
	require.NoError(t, err)

	_, err = agent.WaitForCall(t.Context(), "+15125551234")
	require.EqualError(t, err, "agents: +15125551234 is answered by agent config cfg_1; remove the agent to answer it with a worker")
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"POST /v1/phone/numbers/+15125551234/attach"}, requests)
}

func TestACallAnsweredIsInTheAgentsTimezone(t *testing.T) {
	router := newWorked(t, nil)
	agent, err := New(Options{Name: "jean", Timezone: "Europe/Lisbon", LLM: stream.Accelerated(stream.Config{
		Backend: stream.Backend{URL: router.URL, CustomerID: "acme"},
	})})
	require.NoError(t, err)

	session, err := agent.Answer(t.Context(), InboundCall{SessionID: "session-a", CalledNumber: "+15125551234"})
	require.NoError(t, err)
	defer session.Close(context.WithoutCancel(t.Context()))

	require.Equal(t, "Europe/Lisbon", zoneOf(t, router))
}

func TestACallPlacedIsInTheAgentsTimezone(t *testing.T) {
	router := newWorked(t, nil)
	// The stand-in router opens sessions but places no calls, so placing one is answered in
	// front of it and everything else is passed through, the session's socket included.
	placed := "session-a"
	placing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/phone/calls" {
			reply(w, http.StatusAccepted, acceleration.PlacedCall{SessionId: &placed, Status: "queued", VendorCallId: "CA1"})
			return
		}
		router.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(placing.Close)
	agent, err := New(Options{Name: "jean", Timezone: "Europe/Lisbon", LLM: stream.Accelerated(stream.Config{
		Backend: stream.Backend{URL: placing.URL, CustomerID: "acme"},
	})})
	require.NoError(t, err)

	call, err := agent.StartCall(t.Context(), "+15125551234", "+351210000000")
	require.NoError(t, err)
	defer call.Session.Close(context.WithoutCancel(t.Context()))

	require.Equal(t, "Europe/Lisbon", zoneOf(t, router))
}

// placingRouter answers placing a call and pressing keys in front of a stand-in router, which
// opens sessions but places no calls, and keeps the bodies it was sent.
func placingRouter(t *testing.T) (*worked, string, func(path string) []map[string]any) {
	t.Helper()
	router := newWorked(t, nil)
	var mu sync.Mutex
	sent := map[string][]map[string]any{}
	session := "session-a"
	vendor := "telnyx"
	placing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/v1/phone/") {
			router.Config.Handler.ServeHTTP(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		sent[r.URL.Path] = append(sent[r.URL.Path], body)
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/phone/calls":
			reply(w, http.StatusAccepted, acceleration.PlacedCall{SessionId: &session, Status: "queued", VendorCallId: "CA1", Vendor: &vendor})
		case "/v1/phone/calls/transfer":
			reply(w, http.StatusAccepted, acceleration.PlacedCall{Status: "queued", VendorCallId: "CA2"})
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(placing.Close)
	return router, placing.URL, func(path string) []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return sent[path]
	}
}

func TestACallPlacedWithAVoicemailActionHasTheVendorDetectAMachine(t *testing.T) {
	router, url, sent := placingRouter(t)
	agent, err := New(Options{Name: "jean", LLM: stream.Accelerated(stream.Config{
		Backend: stream.Backend{URL: url, CustomerID: "acme"},
	})})
	require.NoError(t, err)
	message, err := stream.LeaveMessage("Please call us back.")
	require.NoError(t, err)

	call, err := agent.StartCall(t.Context(), "+15125551234", "+15125550123",
		WithVoicemail(message),
		WithRingTimeout(45*time.Second),
		WithInitialDigits("ww1#"),
		WithCustom(map[string]string{"order": "42"}),
	)
	require.NoError(t, err)
	defer call.Session.Close(context.WithoutCancel(t.Context()))

	require.Equal(t, []map[string]any{{
		"from": "+15125551234", "to": "+15125550123",
		"ring_timeout_seconds": float64(45), "initial_digits": "ww1#",
		"custom": map[string]any{"order": "42"}, "detect_voicemail": true,
	}}, sent("/v1/phone/calls"))
	router.mu.Lock()
	phone := router.opened[0].Phone
	router.mu.Unlock()
	require.NotNil(t, phone)
	require.Equal(t, "+15125551234", phone.Number)
	require.Equal(t, "telnyx", *phone.Vendor)
	require.Equal(t, "CA1", *phone.VendorCallId)
	require.Equal(t, message, *phone.Voicemail)
}

func TestStartCallReturnsTheCallToPressKeysOnAndTransfer(t *testing.T) {
	_, url, sent := placingRouter(t)
	agent, err := New(Options{Name: "jean", LLM: stream.Accelerated(stream.Config{
		Backend: stream.Backend{URL: url, CustomerID: "acme"},
	})})
	require.NoError(t, err)

	call, err := agent.StartCall(t.Context(), "+15125551234", "+15125550123")
	require.NoError(t, err)
	defer call.Session.Close(context.WithoutCancel(t.Context()))

	require.Equal(t, "CA1", call.VendorCallID)
	require.Equal(t, "telnyx", call.Vendor)
	require.Equal(t, "session-a", call.SessionID)
	require.Equal(t, "session-a", call.Session.ID())
	require.NotContains(t, sent("/v1/phone/calls")[0], "detect_voicemail")

	require.NoError(t, call.PressDigits(t.Context(), "1#"))
	require.Equal(t, []map[string]any{{"digits": "1#", "vendor": "telnyx"}}, sent("/v1/phone/calls/CA1/digits"))

	second, err := call.Transfer(t.Context(), "+15125551234", "+15125550199")
	require.NoError(t, err)
	require.Equal(t, "CA2", second.VendorCallId)
	require.Equal(t, "session-a", sent("/v1/phone/calls/transfer")[0]["session_id"])
}

func TestStartCallRefusesAVoicemailActionTheRouterWouldRefuseBeforeThePhoneRings(t *testing.T) {
	empty := ""
	for name, options := range map[string][]CallOption{
		"a message with no text": {WithVoicemail(acceleration.SessionVoicemail{Action: acceleration.VoicemailActionLeaveMessage, Message: &empty})},
		"a message left out":     {WithVoicemail(acceleration.SessionVoicemail{Action: acceleration.VoicemailActionLeaveMessage})},
		"an unknown action":      {WithVoicemail(acceleration.SessionVoicemail{Action: "call_back"})},
		"a ring over 60 seconds": {WithVoicemail(stream.HangUp()), WithRingTimeout(61 * time.Second)},
	} {
		t.Run(name, func(t *testing.T) {
			_, url, sent := placingRouter(t)
			agent, err := New(Options{Name: "jean", LLM: stream.Accelerated(stream.Config{
				Backend: stream.Backend{URL: url, CustomerID: "acme"},
			})})
			require.NoError(t, err)

			_, err = agent.StartCall(t.Context(), "+15125551234", "+15125550123", options...)
			require.Error(t, err)
			require.Empty(t, sent("/v1/phone/calls"))
		})
	}
}
