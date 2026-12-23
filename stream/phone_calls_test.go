package stream

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/GetStream/stream-agents-go/acceleration"
)

// recorded is one request a test router received.
type recorded struct {
	method, path string
	body         map[string]any
}

// recording answers every request with status and body, and keeps what it was sent.
func recording(t *testing.T, status int, body string) (*Phone, func() []recorded) {
	t.Helper()
	var mu sync.Mutex
	var seen []recorded
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := recorded{method: r.Method, path: r.URL.EscapedPath()}
		_ = json.NewDecoder(r.Body).Decode(&got.body)
		mu.Lock()
		seen = append(seen, got)
		mu.Unlock()
		if body == "" {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	phone, err := NewPhone(Backend{URL: server.URL, CustomerID: "acme"})
	require.NoError(t, err)
	return phone, func() []recorded {
		mu.Lock()
		defer mu.Unlock()
		return append([]recorded(nil), seen...)
	}
}

func TestPlaceAsksTheVendorToDetectVoicemail(t *testing.T) {
	phone, seen := recording(t, http.StatusAccepted, `{"status": "queued", "vendor_call_id": "CA1", "vendor": "telnyx", "session_id": "s1"}`)

	_, err := phone.Place(t.Context(), OutboundCall{From: "+15125550100", To: "+15125550123", DetectVoicemail: true})
	require.NoError(t, err)

	require.Equal(t, map[string]any{"from": "+15125550100", "to": "+15125550123", "detect_voicemail": true}, seen()[0].body)
}

func TestPlaceSendsNoVoicemailDetectionUnlessAsked(t *testing.T) {
	phone, seen := recording(t, http.StatusAccepted, `{"status": "queued", "vendor_call_id": "CA1"}`)

	_, err := phone.Place(t.Context(), OutboundCall{From: "+15125550100", To: "+15125550123"})
	require.NoError(t, err)

	require.NotContains(t, seen()[0].body, "detect_voicemail")
}

func TestPressDigitsFindsTheCallByItsVendor(t *testing.T) {
	phone, seen := recording(t, http.StatusNoContent, "")

	require.NoError(t, phone.PressDigits(t.Context(), "telnyx", "CA1", "ww1#"))

	got := seen()[0]
	require.Equal(t, http.MethodPost, got.method)
	require.Equal(t, "/v1/phone/calls/CA1/digits", got.path)
	require.Equal(t, map[string]any{"digits": "ww1#", "vendor": "telnyx"}, got.body)
}

func TestPressDigitsSaysWhyTheRouterRefusedWithoutTheDigits(t *testing.T) {
	phone, _ := recording(t, http.StatusBadRequest, `{"error": {"message": "the router cannot press digits on calls of the vendor \"twilio\"", "type": "bad_request", "code": "not_configured"}}`)

	err := phone.PressDigits(t.Context(), "twilio", "CA1", "4321")

	var refused *RouterError
	require.True(t, errors.As(err, &refused))
	require.Equal(t, "not_configured", refused.Code)
	require.NotContains(t, err.Error(), "4321", "keys pressed can be a PIN")
}

func TestPressDigitsRefusesACallWithNoVendorBeforeAnyRequest(t *testing.T) {
	phone, seen := recording(t, http.StatusNoContent, "")

	require.Error(t, phone.PressDigits(t.Context(), "", "CA1", "1"))
	require.Error(t, phone.PressDigits(t.Context(), "telnyx", "CA1", ""))
	require.Empty(t, seen())
}

func TestTransferRoutesTheNewLegIntoTheSession(t *testing.T) {
	phone, seen := recording(t, http.StatusAccepted, `{"status": "queued", "vendor_call_id": "CA2"}`)

	placed, err := phone.Transfer(t.Context(), Transfer{From: "+15125550100", To: "+15125550199", SessionID: "s1", Tags: map[string]string{"team": "sales"}})
	require.NoError(t, err)

	require.Equal(t, "CA2", placed.VendorCallId)
	got := seen()[0]
	require.Equal(t, "/v1/phone/calls/transfer", got.path)
	require.Equal(t, map[string]any{"from": "+15125550100", "to": "+15125550199", "session_id": "s1", "tags": map[string]any{"team": "sales"}}, got.body)
}

func TestTransferRefusesWithoutASessionBeforeAnyRequest(t *testing.T) {
	phone, seen := recording(t, http.StatusAccepted, `{}`)

	_, err := phone.Transfer(t.Context(), Transfer{From: "+15125550100", To: "+15125550199"})
	require.Error(t, err)
	require.Empty(t, seen())
}

func TestReleaseGivesTheNumberBack(t *testing.T) {
	phone, seen := recording(t, http.StatusNoContent, "")

	require.NoError(t, phone.Release(t.Context(), "+15125551234"))

	got := seen()[0]
	require.Equal(t, http.MethodDelete, got.method)
	require.Equal(t, "/v1/phone/numbers/+15125551234", got.path)
}

func TestLeaveMessageTakesOneToAThousandCharacters(t *testing.T) {
	left, err := LeaveMessage("Please call us back.")
	require.NoError(t, err)
	require.Equal(t, acceleration.VoicemailActionLeaveMessage, left.Action)
	require.Equal(t, "Please call us back.", *left.Message)

	_, err = LeaveMessage(strings.Repeat("é", MaxVoicemailMessage))
	require.NoError(t, err, "the limit counts characters, not bytes")

	for _, message := range []string{"", "   ", strings.Repeat("a", MaxVoicemailMessage+1)} {
		_, err := LeaveMessage(message)
		require.Error(t, err, "%q", message)
	}
	require.Equal(t, acceleration.VoicemailActionHangUp, HangUp().Action)
}
