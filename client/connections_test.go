package client

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/GetStream/stream-agents-go/acceleration"
	"github.com/GetStream/stream-agents-go/stream"
)

// standInConnectionsPage is the stand-in's page size, below what List asks for, so a list
// longer than it shows the cursor is followed.
const standInConnectionsPage = 2

// jwtUserID extracts the user_id claim from an Authorization: Bearer <jwt> header without
// verifying the signature, so the test router can inspect both signed and noauth tokens.
func jwtUserID(header http.Header) string {
	raw := strings.TrimPrefix(header.Get(stream.AuthorizationHeader), "Bearer ")
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	u, _ := claims["user_id"].(string)
	return u
}

// serveConnections answers the connection routes with the router's owner rule:
// a user's connection is created and reached only while acting for that user (user_id claim in JWT).
func (r *router) serveConnections(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/agents/connections", func(w http.ResponseWriter, request *http.Request) {
		r.record(request)
		r.mu.Lock()
		defer r.mu.Unlock()
		sent := r.bodies[request.Method+" "+request.URL.Path]
		owner, _ := sent["owner"].(map[string]any)
		userID, named := owner["user_id"].(string)
		switch {
		case owner["type"] == "app" && named:
			refuseConnection(w, "an app-owned connection has no owner.user_id")
			return
		case owner["type"] == "user" && (userID == "" || userID != jwtUserID(request.Header)):
			refuseConnection(w, "owner.user_id must match the JWT user_id claim")
			return
		case owner["type"] != "app" && owner["type"] != "user":
			refuseConnection(w, "owner.type must be app or user")
			return
		}
		connectorID, _ := sent["connector_id"].(string)
		scheme, _ := sent["auth_scheme"].(string)
		created := acceleration.Connection{
			Id:          ptr(fmt.Sprintf("connection-%d", len(r.connections)+1)),
			ConnectorId: connectorID,
			AuthScheme:  cmp.Or(scheme, "oauth2_code"),
			Owner:       acceleration.ConnectionOwner{Type: acceleration.ConnectionOwnerType(owner["type"].(string))},
			Status:      acceleration.ConnectionStatusPending,
			Revision:    ptr(int64(1)),
		}
		if named {
			created.Owner.UserId = &userID
		}
		if label, ok := sent["label"].(string); ok {
			created.Label = &label
		}
		r.connections = append(r.connections, created)
		answer(w, http.StatusCreated, created)
	})

	mux.HandleFunc("GET /v1/agents/connections", func(w http.ResponseWriter, request *http.Request) {
		r.record(request)
		r.mu.Lock()
		defer r.mu.Unlock()
		query := request.URL.Query()
		ownerType := cmp.Or(query.Get("owner_type"), "app")
		acting := jwtUserID(request.Header)
		var matched []acceleration.Connection
		for _, connection := range slices.Backward(r.connections) {
			if string(connection.Owner.Type) != ownerType {
				continue
			}
			if ownerType == "user" && acting != "" && *connection.Owner.UserId != acting {
				continue
			}
			if connector := query.Get("connector_id"); connector != "" && connection.ConnectorId != connector {
				continue
			}
			matched = append(matched, connection)
		}
		from, _ := strconv.Atoi(strings.TrimPrefix(query.Get("cursor"), "after-"))
		to := min(from+standInConnectionsPage, len(matched))
		page := acceleration.ConnectionPage{Items: ptr(matched[from:to]), HasMore: to < len(matched)}
		if page.HasMore {
			page.NextCursor = ptr(fmt.Sprintf("after-%d", to))
		}
		answer(w, http.StatusOK, page)
	})

	mux.HandleFunc("GET /v1/agents/connections/{id}", func(w http.ResponseWriter, request *http.Request) {
		r.record(request)
		r.mu.Lock()
		defer r.mu.Unlock()
		at := r.reachable(request)
		if at < 0 {
			connectionNotFound(w)
			return
		}
		answer(w, http.StatusOK, r.connections[at])
	})

	mux.HandleFunc("DELETE /v1/agents/connections/{id}", func(w http.ResponseWriter, request *http.Request) {
		r.record(request)
		r.mu.Lock()
		defer r.mu.Unlock()
		at := r.reachable(request)
		if at < 0 {
			connectionNotFound(w)
			return
		}
		r.connections = slices.Delete(r.connections, at, at+1)
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("PUT /v1/agents/connections/{id}/credentials", func(w http.ResponseWriter, request *http.Request) {
		r.record(request)
		r.mu.Lock()
		defer r.mu.Unlock()
		at := r.reachable(request)
		if at < 0 {
			connectionNotFound(w)
			return
		}
		sent := r.bodies[request.Method+" "+request.URL.Path]
		connection := &r.connections[at]
		if sent["expected_revision"] != float64(*connection.Revision) {
			answer(w, http.StatusConflict, acceleration.ErrorResponse{Error: acceleration.ErrorDetail{
				Type: "conflict", Code: "conflict", Message: "the revision of the connection is different from expected_revision",
			}})
			return
		}
		values, _ := sent["values"].(map[string]any)
		if !slices.Equal(slices.Sorted(maps.Keys(values)), schemeValues[connection.AuthScheme]) {
			refuseConnection(w, "the values do not match the auth_scheme of the connection")
			return
		}
		connection.Status = acceleration.ConnectionStatusConnected
		connection.Revision = ptr(*connection.Revision + 1)
		answer(w, http.StatusOK, *connection)
	})

	mux.HandleFunc("POST /v1/agents/connections/{id}/authorizations", func(w http.ResponseWriter, request *http.Request) {
		r.record(request)
		r.mu.Lock()
		defer r.mu.Unlock()
		at := r.reachable(request)
		if at < 0 {
			connectionNotFound(w)
			return
		}
		answer(w, http.StatusCreated, acceleration.Authorization{
			Id:           "attempt-1",
			Kind:         acceleration.Consent,
			LaunchUrl:    "https://router.example.com/v1/agents/connections/" + *r.connections[at].Id + "/launch",
			HandoffToken: "handoff-1",
			ExpiresAt:    pinnedAt.Add(10 * time.Minute),
		})
	})
}

// schemeValues are the names of the values each auth scheme takes, sorted, as the router reads
// them on a credentials write.
var schemeValues = map[string][]string{
	"oauth2_client_credentials": {"client_id", "client_secret"},
	"bearer":                    {"token"},
	"api_key":                   {"api_key", "header"},
	"none":                      nil,
}

// reachable is the index of the connection a request names, if the request may reach it, and
// -1 otherwise. The caller holds r.mu.
func (r *router) reachable(request *http.Request) int {
	acting := jwtUserID(request.Header)
	for at, connection := range r.connections {
		if *connection.Id != request.PathValue("id") {
			continue
		}
		if connection.Owner.Type == acceleration.ConnectionOwnerTypeApp ||
			acting != "" && *connection.Owner.UserId == acting {
			return at
		}
	}
	return -1
}

// actingFor is the JWT user_id claim of every request to a path, whatever the query, in order.
func (r *router) actingFor(method, path string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var named []string
	for at, line := range r.asked {
		if before, _, _ := strings.Cut(line, "?"); before == method+" "+path {
			named = append(named, jwtUserID(r.heard[at]))
		}
	}
	return named
}

func refuseConnection(w http.ResponseWriter, message string) {
	answer(w, http.StatusBadRequest, acceleration.ErrorResponse{Error: acceleration.ErrorDetail{
		Type: "invalid_request", Code: "invalid_request", Message: message,
	}})
}

func connectionNotFound(w http.ResponseWriter) {
	answer(w, http.StatusNotFound, acceleration.ErrorResponse{Error: acceleration.ErrorDetail{
		Type: "not_found", Code: "not_found", Message: "no such connection",
	}})
}

// connectFor creates a connection to connector for user, failing the test if it cannot.
func connectFor(t *testing.T, connections *Connections, connector, user string) acceleration.Connection {
	t.Helper()
	created, err := connections.Create(t.Context(), ConnectionRequest{Connector: connector, UserID: user})
	if err != nil {
		t.Fatal(err)
	}
	return created
}

// Catches a user connection whose owner and X-Stream-User-Id differ, or that names no user in
// one of them: the router refuses either.
func TestAUsersConnectionNamesThemAsOwnerAndActingUser(t *testing.T) {
	backend := newRouter(t)

	created, err := backend.client(t).Connections().Create(t.Context(),
		ConnectionRequest{Connector: "linear", Label: "work", UserID: "anya"})
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]any{"connector_id": "linear", "label": "work", "owner": map[string]any{"type": "user", "user_id": "anya"}}
	if sent := backend.body(t, "POST", "/v1/agents/connections"); !reflect.DeepEqual(sent, want) {
		t.Errorf("the router was sent %v", sent)
	}
	if acting := backend.actingFor("POST", "/v1/agents/connections"); !slices.Equal(acting, []string{"anya"}) {
		t.Errorf("the create acted for %q", acting)
	}
	if *created.Owner.UserId != "anya" || created.Status != acceleration.ConnectionStatusPending {
		t.Errorf("the connection came back as %+v", created)
	}
}

// Catches an app connection sent with an owner.user_id, or with the user the client otherwise
// acts for in X-Stream-User-Id, which would make each read depend on who the client was built for.
func TestAnAppConnectionNamesNoUser(t *testing.T) {
	backend := newRouter(t)
	api, err := New(stream.Backend{URL: backend.URL, CustomerID: "acme", ActingFor: "bob"}) //nolint:staticcheck // SA1019: the client acts for a user, which a call that names none must not send
	if err != nil {
		t.Fatal(err)
	}

	created := connectFor(t, api.Connections(), "github", "")
	if _, err := api.Connections().Get(t.Context(), *created.Id, ConnectionOptions{UserID: ""}); err != nil {
		t.Fatal(err)
	}

	want := map[string]any{"connector_id": "github", "owner": map[string]any{"type": "app"}}
	if sent := backend.body(t, "POST", "/v1/agents/connections"); !reflect.DeepEqual(sent, want) {
		t.Errorf("the router was sent %v", sent)
	}
	for _, path := range []string{"POST /v1/agents/connections", "GET /v1/agents/connections/" + *created.Id} {
		method, route, _ := strings.Cut(path, " ")
		if acting := backend.actingFor(method, route); !slices.Equal(acting, []string{""}) {
			t.Errorf("%s acted for %q", path, acting)
		}
	}
}

// Catches an authorization that drops the return URL or the user, or comes back without the
// launch URL, the handoff token or when the attempt ends.
func TestAuthorizingAnswersWhereAndHowLongTheConsentRuns(t *testing.T) {
	backend := newRouter(t)
	connections := backend.client(t).Connections()
	created := connectFor(t, connections, "linear", "anya")
	path := "/v1/agents/connections/" + *created.Id + "/authorizations"

	started, err := connections.Authorize(t.Context(), *created.Id,
		AuthorizeOptions{ReturnURL: "https://app.example.com/settings", UserID: "anya"})
	if err != nil {
		t.Fatal(err)
	}

	if sent := backend.body(t, "POST", path); !reflect.DeepEqual(sent, map[string]any{"return_url": "https://app.example.com/settings"}) {
		t.Errorf("the router was sent %v", sent)
	}
	if acting := backend.actingFor("POST", path); !slices.Equal(acting, []string{"anya"}) {
		t.Errorf("the authorization acted for %q", acting)
	}
	want := acceleration.Authorization{
		Id: "attempt-1", Kind: acceleration.Consent, HandoffToken: "handoff-1", ExpiresAt: pinnedAt.Add(10 * time.Minute),
		LaunchUrl: "https://router.example.com/v1/agents/connections/" + *created.Id + "/launch",
	}
	if !reflect.DeepEqual(started, want) {
		t.Errorf("the authorization came back as %+v", started)
	}

	if _, err := connections.Authorize(t.Context(), *created.Id, AuthorizeOptions{UserID: "anya"}); err != nil {
		t.Fatal(err)
	}
	if sent := backend.body(t, "POST", path); len(sent) != 0 {
		t.Errorf("an authorization with no return URL sent %v", sent)
	}
}

// Catches a read, an authorization or a delete that sends no user, or another than the one
// named: the owner reaches their connection, and anybody else is told it does not exist.
func TestAUsersConnectionIsReachedOnlyAsThem(t *testing.T) {
	backend := newRouter(t)
	connections := backend.client(t).Connections()
	created := connectFor(t, connections, "linear", "anya")

	got, err := connections.Get(t.Context(), *created.Id, ConnectionOptions{UserID: "anya"})
	if err != nil {
		t.Fatal(err)
	}
	if *got.Id != *created.Id || got.Status != acceleration.ConnectionStatusPending {
		t.Errorf("the connection came back as %+v", got)
	}
	for _, user := range []string{"bob", ""} {
		_, read := connections.Get(t.Context(), *created.Id, ConnectionOptions{UserID: user})
		_, authorized := connections.Authorize(t.Context(), *created.Id, AuthorizeOptions{UserID: user})
		deleted := connections.Delete(t.Context(), *created.Id, ConnectionOptions{UserID: user})
		for name, err := range map[string]error{"read": read, "authorized": authorized, "deleted": deleted} {
			var refused *stream.RouterError
			if !errors.As(err, &refused) || refused.Status != http.StatusNotFound || refused.Code != "not_found" {
				t.Errorf("anya's connection %s as %q: %v", name, user, err)
			}
		}
	}
	if _, err := connections.Get(t.Context(), *created.Id, ConnectionOptions{UserID: "anya"}); err != nil {
		t.Errorf("another user deleted anya's connection: %v", err)
	}
}

// Catches a list that reads one page only, lists the app's when a user is named or a user's when
// none is, or drops the connector.
func TestListingReadsTheOwnersConnectionsEveryPage(t *testing.T) {
	backend := newRouter(t)
	connections := backend.client(t).Connections()
	first := connectFor(t, connections, "linear", "anya")
	second := connectFor(t, connections, "github", "anya")
	third := connectFor(t, connections, "linear", "anya")
	connectFor(t, connections, "linear", "bob")
	app := connectFor(t, connections, "linear", "")

	for _, c := range []struct {
		filter ConnectionFilter
		want   []string
		query  url.Values
		acting string
	}{
		{ConnectionFilter{UserID: "anya"}, []string{*third.Id, *second.Id, *first.Id},
			url.Values{"owner_type": {"user"}, "limit": {"200"}}, "anya"},
		{ConnectionFilter{UserID: "anya", Connector: "linear"}, []string{*third.Id, *first.Id},
			url.Values{"owner_type": {"user"}, "connector_id": {"linear"}, "limit": {"200"}}, "anya"},
		{ConnectionFilter{}, []string{*app.Id}, url.Values{"owner_type": {"app"}, "limit": {"200"}}, ""},
	} {
		backend.mu.Lock()
		backend.asked, backend.heard = nil, nil
		backend.mu.Unlock()

		listed, err := connections.List(t.Context(), c.filter)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, connection := range listed {
			ids = append(ids, *connection.Id)
		}
		if !slices.Equal(ids, c.want) {
			t.Errorf("%+v listed %v", c.filter, ids)
		}
		if query := backend.query(t, "GET", "/v1/agents/connections"); !reflect.DeepEqual(query, c.query) {
			t.Errorf("%+v asked %v", c.filter, query)
		}
		pages := (len(c.want) + standInConnectionsPage - 1) / standInConnectionsPage
		if acting := backend.actingFor("GET", "/v1/agents/connections"); !slices.Equal(acting, slices.Repeat([]string{c.acting}, pages)) {
			t.Errorf("%+v acted for %q", c.filter, acting)
		}
	}
}

// Catches a delete that is not sent, is sent as somebody else, or reports success for a refusal.
func TestDeletingAConnectionRemovesIt(t *testing.T) {
	backend := newRouter(t)
	connections := backend.client(t).Connections()
	created := connectFor(t, connections, "linear", "anya")

	if err := connections.Delete(t.Context(), *created.Id, ConnectionOptions{UserID: "anya"}); err != nil {
		t.Fatal(err)
	}

	path := "/v1/agents/connections/" + *created.Id
	if acting := backend.actingFor("DELETE", path); !slices.Equal(acting, []string{"anya"}) {
		t.Errorf("the delete acted for %q", acting)
	}
	if query := backend.query(t, "DELETE", path); len(query) != 0 {
		t.Errorf("the delete asked %v", query)
	}
	var refused *stream.RouterError
	if _, err := connections.Get(t.Context(), *created.Id, ConnectionOptions{UserID: "anya"}); !errors.As(err, &refused) || refused.Status != http.StatusNotFound {
		t.Errorf("the deleted connection was read: %v", err)
	}
	if err := connections.Delete(t.Context(), *created.Id, ConnectionOptions{UserID: "anya"}); !errors.As(err, &refused) || refused.Code != "not_found" {
		t.Errorf("deleting it again answered %v", err)
	}
}

// Catches an empty connection id sent to the router, as /v1/agents/connections/. Counted at the
// server, since no route of the stand-in router matches that path to record it.
func TestAConnectionWithNoIDIsRefusedBeforeTheRouter(t *testing.T) {
	var arrived atomic.Int32
	counting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		arrived.Add(1)
		connectionNotFound(w)
	}))
	t.Cleanup(counting.Close)
	api, err := New(stream.Backend{URL: counting.URL, CustomerID: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	connections := api.Connections()

	if _, err := connections.Get(t.Context(), "", ConnectionOptions{UserID: "anya"}); err == nil {
		t.Error("a connection with no id was read")
	}
	if _, err := connections.Authorize(t.Context(), "", AuthorizeOptions{UserID: "anya"}); err == nil {
		t.Error("a connection with no id was authorized")
	}
	if err := connections.Delete(t.Context(), "", ConnectionOptions{UserID: "anya"}); err == nil {
		t.Error("a connection with no id was deleted")
	}
	for _, connection := range []acceleration.Connection{
		{}, {Revision: ptr(int64(1))}, {Id: ptr("")}, {Id: ptr(""), Revision: ptr(int64(1))}, {Id: ptr("connection-1")},
	} {
		if _, err := connections.SetCredentials(t.Context(), connection, BearerToken{Token: "token-1"}); err == nil {
			t.Errorf("credentials were set for %+v", connection)
		}
	}
	if got := arrived.Load(); got != 0 {
		t.Errorf("the router was asked %d times", got)
	}
}

// Catches a refusal or a failed request that comes back as an empty connection rather than as
// the router's error, or without the context's.
func TestAConnectionRefusalIsTheRoutersError(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		answer(w, http.StatusServiceUnavailable, acceleration.ErrorResponse{Error: acceleration.ErrorDetail{
			Type: "unavailable", Code: "connectors_unavailable", Message: "connections are not configured",
		}})
	}))
	t.Cleanup(refusing.Close)
	api, err := New(stream.Backend{URL: refusing.URL, CustomerID: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	connections := api.Connections()
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	for _, ctx := range []context.Context{t.Context(), cancelled} {
		_, created := connections.Create(ctx, ConnectionRequest{Connector: "linear", UserID: "anya"})
		_, authorized := connections.Authorize(ctx, "connection-1", AuthorizeOptions{UserID: "anya"})
		_, read := connections.Get(ctx, "connection-1", ConnectionOptions{UserID: "anya"})
		_, listed := connections.List(ctx, ConnectionFilter{UserID: "anya"})
		deleted := connections.Delete(ctx, "connection-1", ConnectionOptions{UserID: "anya"})
		_, saved := connections.SetCredentials(ctx, acceleration.Connection{Id: ptr("connection-1"), Revision: ptr(int64(1))}, nil)
		for name, err := range map[string]error{
			"create": created, "authorize": authorized, "get": read, "list": listed, "delete": deleted, "set credentials": saved,
		} {
			var refused *stream.RouterError
			switch {
			case ctx == cancelled && !errors.Is(err, context.Canceled):
				t.Errorf("a cancelled %s answered %v", name, err)
			case ctx != cancelled && (!errors.As(err, &refused) || refused.Status != http.StatusServiceUnavailable || refused.Code != "connectors_unavailable"):
				t.Errorf("a refused %s answered %v", name, err)
			}
		}
	}
}

// Catches docs and code that disagree on reach: a call naming a user reaches the app's
// connections, as the router lets every backend, while its List holds the user's only.
func TestACallNamingAUserReachesAnAppConnectionButListsOnlyTheUsers(t *testing.T) {
	backend := newRouter(t)
	connections := backend.client(t).Connections()
	app := connectFor(t, connections, "github", "")
	connectFor(t, connections, "linear", "alice")

	if _, err := connections.Get(t.Context(), *app.Id, ConnectionOptions{UserID: "alice"}); err != nil {
		t.Errorf("a call naming alice could not read the app's connection: %v", err)
	}
	listed, err := connections.List(t.Context(), ConnectionFilter{UserID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ConnectorId != "linear" {
		t.Errorf("alice's list held %+v, not only her linear connection", listed)
	}
}

// Catches a call that names the user in the owner and not in X-Stream-User-Id (or the reverse),
// reads included, and an app call that sends a header.
func TestEveryCallSendsTheUserItNamesAsTheActingUser(t *testing.T) {
	backend := newRouter(t)
	connections := backend.client(t).Connections()
	app := connectFor(t, connections, "github", "")
	created, err := connections.Create(t.Context(), ConnectionRequest{Connector: "linear", UserID: "alice", AuthScheme: "bearer"})
	if err != nil {
		t.Fatal(err)
	}
	one := "/v1/agents/connections/" + *created.Id
	if _, err := connections.Authorize(t.Context(), *created.Id, AuthorizeOptions{UserID: "alice"}); err != nil {
		t.Fatal(err)
	}
	if _, err := connections.Get(t.Context(), *created.Id, ConnectionOptions{UserID: "alice"}); err != nil {
		t.Fatal(err)
	}
	if _, err := connections.List(t.Context(), ConnectionFilter{UserID: "alice"}); err != nil {
		t.Fatal(err)
	}
	connected, err := connections.SetCredentials(t.Context(), created, BearerToken{Token: "token-1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := connections.Delete(t.Context(), *connected.Id, ConnectionOptions{UserID: "alice"}); err != nil {
		t.Fatal(err)
	}
	for _, call := range []string{"POST /v1/agents/connections", "POST " + one + "/authorizations", "GET " + one, "PUT " + one + "/credentials", "GET /v1/agents/connections", "DELETE " + one} {
		method, path, _ := strings.Cut(call, " ")
		want := []string{"alice"}
		if call == "POST /v1/agents/connections" {
			want = []string{"", "alice"} // the app's connection came first
		}
		if acting := backend.actingFor(method, path); !slices.Equal(acting, want) {
			t.Errorf("%s acted for %q", call, acting)
		}
	}
	if owner := backend.body(t, "POST", "/v1/agents/connections")["owner"]; !reflect.DeepEqual(owner, map[string]any{"type": "user", "user_id": "alice"}) {
		t.Errorf("the owner was %v", owner)
	}

	if _, err := connections.List(t.Context(), ConnectionFilter{}); err != nil {
		t.Fatal(err)
	}
	if err := connections.Delete(t.Context(), *app.Id, ConnectionOptions{UserID: ""}); err != nil {
		t.Fatal(err)
	}
	if acting := backend.actingFor("DELETE", "/v1/agents/connections/"+*app.Id); !slices.Equal(acting, []string{""}) {
		t.Errorf("an app delete acted for %q", acting)
	}
	if acting := backend.actingFor("GET", "/v1/agents/connections"); !slices.Equal(acting, []string{"alice", ""}) {
		t.Errorf("the lists acted for %q", acting)
	}
}

// Catches a credentials write sent to another connection than the one passed.
func TestCredentialsGoToTheConnectionPassed(t *testing.T) {
	backend := newRouter(t)
	connections := backend.client(t).Connections()
	first, err := connections.Create(t.Context(), ConnectionRequest{Connector: "linear", UserID: "alice", AuthScheme: "bearer"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := connections.Create(t.Context(), ConnectionRequest{Connector: "linear", UserID: "alice", AuthScheme: "bearer"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := connections.SetCredentials(t.Context(), second, BearerToken{Token: "token-2"}); err != nil {
		t.Fatal(err)
	}

	if acting := backend.actingFor("PUT", "/v1/agents/connections/"+*second.Id+"/credentials"); !slices.Equal(acting, []string{"alice"}) {
		t.Errorf("the second connection's write acted for %q", acting)
	}
	read, err := connections.Get(t.Context(), *first.Id, ConnectionOptions{UserID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if read.Status != acceleration.ConnectionStatusPending {
		t.Errorf("the first connection became %s", read.Status)
	}
}

// connectionCalls is every connections call naming a user, as a device or a page would make it.
func connectionCalls(connections *Connections) map[string]func() error {
	call := func(_ any, err error) error { return err }
	return map[string]func() error{
		"create": func() error {
			return call(connections.Create(context.Background(), ConnectionRequest{Connector: "linear", UserID: "alice"}))
		},
		"authorize": func() error {
			return call(connections.Authorize(context.Background(), "c-1", AuthorizeOptions{UserID: "alice"}))
		},
		"get": func() error {
			return call(connections.Get(context.Background(), "c-1", ConnectionOptions{UserID: "alice"}))
		},
		"list": func() error {
			return call(connections.List(context.Background(), ConnectionFilter{UserID: "alice"}))
		},
		"delete": func() error {
			return connections.Delete(context.Background(), "c-1", ConnectionOptions{UserID: "alice"})
		},
		"set credentials": func() error {
			return call(connections.SetCredentials(context.Background(), acceleration.Connection{
				Id: ptr("c-1"), Revision: ptr(int64(1)),
				Owner: acceleration.ConnectionOwner{Type: acceleration.ConnectionOwnerTypeUser, UserId: ptr("alice")},
			}, BearerToken{Token: "token-1"}))
		},
	}
}

// Catches a device that names a user on a connections call and gets a late 403 from the router
// instead of an error here, before anything is sent.
func TestADeviceNamingAUserIsRefusedBeforeTheRouter(t *testing.T) {
	backend := newRouter(t)
	app, err := New(stream.Backend{URL: backend.URL, APIKey: "key", APISecret: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	device, err := app.SetUser("jean", "jean-token")
	if err != nil {
		t.Fatal(err)
	}

	for name, call := range connectionCalls(device.Connections()) {
		err := call()
		if err == nil || !strings.Contains(err.Error(), "acts only as that user") {
			t.Errorf("%s answered %v", name, err)
		}
	}

	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.asked) != 0 {
		t.Errorf("the router was sent %v", backend.asked)
	}
}

// Catches a refusal that also hits a device naming no user, or an empty one, or a backend:
// these were sent before and still are, with the device's token and no acting user.
func TestADeviceNamingNoUserAndABackendSendWhatTheyAlwaysDid(t *testing.T) {
	backend := newRouter(t)
	app, err := New(stream.Backend{URL: backend.URL, APIKey: "key", APISecret: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	device, err := app.SetUser("jean", "jean-token")
	if err != nil {
		t.Fatal(err)
	}
	created := connectFor(t, app.Connections(), "github", "")

	if _, err := device.Connections().Get(t.Context(), *created.Id, ConnectionOptions{UserID: ""}); err != nil {
		t.Fatal(err)
	}
	if _, err := device.Connections().List(t.Context(), ConnectionFilter{}); err != nil {
		t.Fatal(err)
	}
	connectFor(t, app.Connections(), "linear", "alice")
	if acting := backend.actingFor("POST", "/v1/agents/connections"); !slices.Equal(acting, []string{"", "alice"}) {
		t.Errorf("a backend's creates acted for %q", acting)
	}

	backend.mu.Lock()
	defer backend.mu.Unlock()
	// The two device requests are the second and third the router heard.
	for _, heard := range backend.heard[1:3] {
		if heard.Get(stream.AuthorizationHeader) != "Bearer jean-token" {
			t.Errorf("the device sent %v", heard)
		}
		if heard.Get("X-Stream-User-Id") != "" {
			t.Errorf("the device sent legacy X-Stream-User-Id: %v", heard)
		}
	}
}

func TestACustomerIDClientStillNamesAUser(t *testing.T) {
	backend := newRouter(t)
	page, err := backend.client(t).SetUser("jean", "jean-token")
	if err != nil {
		t.Fatal(err)
	}

	created := connectFor(t, page.Connections(), "linear", "alice")

	if *created.Owner.UserId != "alice" {
		t.Errorf("the connection came back as %+v", created)
	}
	if acting := backend.actingFor("POST", "/v1/agents/connections"); !slices.Equal(acting, []string{"alice"}) {
		t.Errorf("the create acted for %q", acting)
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if heard := backend.heard[0]; heard.Get("X-Customer-Id") != "" || !strings.HasPrefix(heard.Get(stream.AuthorizationHeader), "Bearer ") {
		t.Errorf("the noauth client sent %v", heard)
	}
}

// claimsHeard are the claims of the token each request the router heard carried, signed with
// secret, without the times they were minted at.
func claimsHeard(t *testing.T, backend *router, secret string) []jwt.MapClaims {
	t.Helper()
	backend.mu.Lock()
	defer backend.mu.Unlock()
	var heard []jwt.MapClaims
	for _, header := range backend.heard {
		raw := strings.TrimPrefix(header.Get(stream.AuthorizationHeader), "Bearer ")
		claims := jwt.MapClaims{}
		if _, err := jwt.ParseWithClaims(raw, claims,
			func(*jwt.Token) (any, error) { return []byte(secret), nil }); err != nil {
			t.Fatal(err)
		}
		delete(claims, "iat")
		delete(claims, "exp")
		heard = append(heard, claims)
	}
	return heard
}

func TestABackendBuiltForAUserActsForTheUserACallNames(t *testing.T) {
	backend := newRouter(t)
	app, err := New(stream.Backend{URL: backend.URL, APIKey: "key", APISecret: "secret", UserID: "ada"})
	if err != nil {
		t.Fatal(err)
	}
	connections := app.Connections()

	created, err := connections.Create(t.Context(), ConnectionRequest{Connector: "linear", UserID: "alice", AuthScheme: "bearer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connections.Authorize(t.Context(), *created.Id, AuthorizeOptions{UserID: "alice", Email: "alice@example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := connections.Get(t.Context(), *created.Id, ConnectionOptions{UserID: "alice"}); err != nil {
		t.Fatal(err)
	}
	if _, err := connections.SetCredentials(t.Context(), created, BearerToken{Token: "token-1"}); err != nil {
		t.Fatal(err)
	}
	if listed, err := connections.List(t.Context(), ConnectionFilter{UserID: "alice"}); err != nil || len(listed) != 1 {
		t.Fatalf("the list answered %v, %v", listed, err)
	}
	if err := connections.Delete(t.Context(), *created.Id, ConnectionOptions{UserID: "alice"}); err != nil {
		t.Fatal(err)
	}

	for at, claims := range claimsHeard(t, backend, "secret") {
		if !reflect.DeepEqual(claims, jwt.MapClaims{"kind": "server", "user_id": "alice"}) {
			t.Errorf("request %d carried %v", at, claims)
		}
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.heard) != 6 {
		t.Fatalf("the router heard %v", backend.asked)
	}
	for at, heard := range backend.heard {
		if heard.Get("X-Stream-User-Id") != "" || heard.Get("Stream-Auth-Type") != "" {
			t.Errorf("request %d sent legacy headers: %v", at, heard)
		}
	}
}

func TestABackendBuiltForAUserNamingNoUserSendsWhatItAlwaysDid(t *testing.T) {
	backend := newRouter(t)
	app, err := New(stream.Backend{URL: backend.URL, APIKey: "key", APISecret: "secret", UserID: "ada"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := app.Connections().List(t.Context(), ConnectionFilter{}); err != nil {
		t.Fatal(err)
	}

	if claims := claimsHeard(t, backend, "secret"); !reflect.DeepEqual(claims, []jwt.MapClaims{{"kind": "authenticated", "user_id": "ada"}}) {
		t.Errorf("the list carried %v", claims)
	}
}

// Catches a create that sends fixed inputs, or only some of those it was given.
func TestCreateSendsEveryInputItIsGiven(t *testing.T) {
	backend := newRouter(t)
	connections := backend.client(t).Connections()

	if _, err := connections.Create(t.Context(), ConnectionRequest{
		Connector: "custom", Inputs: map[string]string{"environment": "production", "region": "eu-1"},
	}); err != nil {
		t.Fatal(err)
	}

	sent := backend.body(t, "POST", "/v1/agents/connections")
	if want := map[string]any{"environment": "production", "region": "eu-1"}; !reflect.DeepEqual(sent["inputs"], want) {
		t.Errorf("the create sent inputs %v", sent["inputs"])
	}
}

// Catches a create that drops the auth scheme or the inputs. Also catches a credentials write
// that sends wrong values or another revision, or acts for a user other than the owner.
func TestClientCredentialsConnectASalesforceConnection(t *testing.T) {
	backend := newRouter(t)
	connections := backend.client(t).Connections()

	created, err := connections.Create(t.Context(), ConnectionRequest{
		Connector: "salesforce", UserID: "anya",
		AuthScheme: "oauth2_client_credentials", Inputs: map[string]string{"environment": "sandbox"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"connector_id": "salesforce", "auth_scheme": "oauth2_client_credentials",
		"inputs": map[string]any{"environment": "sandbox"}, "owner": map[string]any{"type": "user", "user_id": "anya"},
	}
	if sent := backend.body(t, "POST", "/v1/agents/connections"); !reflect.DeepEqual(sent, want) {
		t.Errorf("the create sent %v", sent)
	}

	connected, err := connections.SetCredentials(t.Context(), created,
		ClientCredentials{ClientID: "client-1", ClientSecret: "secret-1"})
	if err != nil {
		t.Fatal(err)
	}

	path := "/v1/agents/connections/" + *created.Id + "/credentials"
	want = map[string]any{"expected_revision": float64(1), "values": map[string]any{"client_id": "client-1", "client_secret": "secret-1"}}
	if sent := backend.body(t, "PUT", path); !reflect.DeepEqual(sent, want) {
		t.Errorf("the credentials write sent %v", sent)
	}
	if acting := backend.actingFor("PUT", path); !slices.Equal(acting, []string{"anya"}) {
		t.Errorf("the credentials write acted for %q", acting)
	}
	if connected.Status != acceleration.ConnectionStatusConnected || *connected.Revision != 2 || *connected.Id != *created.Id {
		t.Errorf("the connection came back as %+v", connected)
	}
}

// sentForScheme creates an app connection with scheme, stores credentials on it and returns the
// JSON body of that write. It fails the test if the write acted for a user or did not connect.
func sentForScheme(t *testing.T, scheme string, credentials Credentials) map[string]any {
	t.Helper()
	backend := newRouter(t)
	connections := backend.client(t).Connections()
	created, err := connections.Create(t.Context(), ConnectionRequest{Connector: "custom", AuthScheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	connected, err := connections.SetCredentials(t.Context(), created, credentials)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/agents/connections/" + *created.Id + "/credentials"
	if acting := backend.actingFor("PUT", path); !slices.Equal(acting, []string{""}) {
		t.Errorf("the app's write acted for %q", acting)
	}
	if connected.Status != acceleration.ConnectionStatusConnected {
		t.Errorf("the connection came back as %+v", connected)
	}
	return backend.body(t, "PUT", path)
}

// Catches a bearer token sent under another scheme's value names.
func TestABearerTokenIsSentAsToken(t *testing.T) {
	sent := sentForScheme(t, "bearer", BearerToken{Token: "token-1"})

	if want := map[string]any{"expected_revision": float64(1), "values": map[string]any{"token": "token-1"}}; !reflect.DeepEqual(sent, want) {
		t.Errorf("the write sent %v", sent)
	}
}

// Catches an API key sent without its header, or under another scheme's value names.
func TestAnAPIKeyIsSentWithItsHeader(t *testing.T) {
	sent := sentForScheme(t, "api_key", APIKeyCredentials{Key: "key-1", Header: "X-Api-Key"})

	want := map[string]any{"expected_revision": float64(1), "values": map[string]any{"api_key": "key-1", "header": "X-Api-Key"}}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("the write sent %v", sent)
	}
}

// Catches nil credentials that panic or send values. The none scheme refuses values.
func TestNilCredentialsSendNoValues(t *testing.T) {
	sent := sentForScheme(t, "none", nil)

	if want := map[string]any{"expected_revision": float64(1)}; !reflect.DeepEqual(sent, want) {
		t.Errorf("the write sent %v", sent)
	}
}

// Catches a typed nil pointer to credentials that panics or sends values. Plain nil credentials already send none.
func TestATypedNilCredentialsPointerIsNoCredentials(t *testing.T) {
	for name, credentials := range map[string]Credentials{
		"client credentials": (*ClientCredentials)(nil), "bearer token": (*BearerToken)(nil), "api key": (*APIKeyCredentials)(nil),
	} {
		t.Run(name, func(t *testing.T) {
			sent := sentForScheme(t, "none", credentials)

			if want := map[string]any{"expected_revision": float64(1)}; !reflect.DeepEqual(sent, want) {
				t.Errorf("the write sent %v", sent)
			}
		})
	}
}

// Catches a pointer to credentials that is dropped as if it were nil.
func TestAPointerToCredentialsIsSentLikeTheValue(t *testing.T) {
	sent := sentForScheme(t, "bearer", &BearerToken{Token: "token-2"})

	if want := map[string]any{"expected_revision": float64(1), "values": map[string]any{"token": "token-2"}}; !reflect.DeepEqual(sent, want) {
		t.Errorf("the write sent %v", sent)
	}
}

// Catches credentials that print their secret with fmt (%v, %+v, %#v, %s, %q, %x) as a value, a
// pointer, in an exported field or in a list, or that log it through slog (text and JSON) as a
// value, in a list, in a map or in an exported field, while the ID and header stay readable.
func TestCredentialsNeverPrintTheirSecret(t *testing.T) {
	const secret = "s3cr3t-value"
	for name, c := range map[string]struct {
		credentials Credentials
		shown       string
		fields      []string // what slog's text handler writes for the credentials as a value
	}{
		"client credentials": {ClientCredentials{ClientID: "client-7", ClientSecret: secret}, "client-7",
			[]string{"credentials.client_id=client-7", "credentials.client_secret=[redacted]"}},
		"bearer token": {BearerToken{Token: secret}, "redacted", []string{"credentials.token=[redacted]"}},
		"api key": {APIKeyCredentials{Key: secret, Header: "X-Key-7"}, "X-Key-7",
			[]string{"credentials.api_key=[redacted]", "credentials.header=X-Key-7"}},
	} {
		t.Run(name, func(t *testing.T) {
			held := reflect.New(reflect.TypeOf(c.credentials))
			held.Elem().Set(reflect.ValueOf(c.credentials))
			outputs := map[string]string{}
			for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
				outputs[verb] = fmt.Sprintf(verb, c.credentials)
				outputs["pointer "+verb] = fmt.Sprintf(verb, held.Interface())
				outputs["nested "+verb] = fmt.Sprintf(verb, struct{ Credentials Credentials }{c.credentials})
				outputs["list "+verb] = fmt.Sprintf(verb, []Credentials{c.credentials})
			}
			for verb, out := range outputs {
				if strings.Contains(out, secret) || strings.Contains(out, hex.EncodeToString([]byte(secret))) {
					t.Errorf("%s printed the secret: %s", verb, out)
				}
				if !strings.HasSuffix(verb, "%x") && !strings.Contains(out, c.shown) {
					t.Errorf("%s hid more than the secret: %s", verb, out)
				}
			}
			for _, handler := range []string{"text", "json"} {
				var logged bytes.Buffer
				logger := slog.New(slog.NewTextHandler(&logged, nil))
				if handler == "json" {
					logger = slog.New(slog.NewJSONHandler(&logged, nil))
				}
				logger.Info("saving", "credentials", c.credentials, "pointer", held.Interface())
				if out := logged.String(); strings.Contains(out, secret) || !strings.Contains(out, c.shown) {
					t.Errorf("slog %s as a value logged %s", handler, out)
				}
				for _, field := range c.fields {
					if handler == "text" && !strings.Contains(logged.String(), field) {
						t.Errorf("slog text did not log %s: %s", field, logged.String())
					}
				}
				logged.Reset()
				logger.Info("saving", "list", []Credentials{c.credentials}, "map", map[string]any{"c": c.credentials},
					"any", []any{c.credentials}, "nested", struct{ Credentials Credentials }{c.credentials})
				if strings.Contains(logged.String(), secret) {
					t.Errorf("slog %s in a list, map or exported field logged the secret: %s", handler, logged.String())
				}
			}
		})
	}
}

// Catches a write from a stale read that the router does not refuse with a 409 conflict. The
// caller must be able to tell that error from other refusals.
func TestAStaleConnectionIsRefusedUntilItIsReadAgain(t *testing.T) {
	backend := newRouter(t)
	connections := backend.client(t).Connections()
	created, err := connections.Create(t.Context(), ConnectionRequest{Connector: "linear", UserID: "anya", AuthScheme: "bearer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connections.SetCredentials(t.Context(), created, BearerToken{Token: "first"}); err != nil {
		t.Fatal(err)
	}

	_, err = connections.SetCredentials(t.Context(), created, BearerToken{Token: "second"})

	var refused *stream.RouterError
	if !errors.As(err, &refused) || refused.Status != http.StatusConflict || refused.Code != "conflict" {
		t.Fatalf("a stale write answered %v", err)
	}
	read, err := connections.Get(t.Context(), *created.Id, ConnectionOptions{UserID: "anya"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connections.SetCredentials(t.Context(), read, BearerToken{Token: "second"}); err != nil {
		t.Errorf("the write after a new read answered %v", err)
	}
}

// Catches credentials of another scheme, or a write to a deleted connection, that return a
// connection instead of the router's error.
func TestCredentialsTheRouterRefusesAreItsError(t *testing.T) {
	backend := newRouter(t)
	connections := backend.client(t).Connections()
	created, err := connections.Create(t.Context(), ConnectionRequest{Connector: "salesforce", AuthScheme: "oauth2_client_credentials"})
	if err != nil {
		t.Fatal(err)
	}

	_, wrongScheme := connections.SetCredentials(t.Context(), created, BearerToken{Token: "token-1"})
	if err := connections.Delete(t.Context(), *created.Id, ConnectionOptions{}); err != nil {
		t.Fatal(err)
	}
	_, deleted := connections.SetCredentials(t.Context(), created, ClientCredentials{ClientID: "client-1", ClientSecret: "secret-1"})

	var refused *stream.RouterError
	if !errors.As(wrongScheme, &refused) || refused.Status != http.StatusBadRequest || refused.Code != "invalid_request" {
		t.Errorf("credentials of another scheme answered %v", wrongScheme)
	}
	if !errors.As(deleted, &refused) || refused.Status != http.StatusNotFound || refused.Code != "not_found" {
		t.Errorf("a deleted connection's write answered %v", deleted)
	}
}
