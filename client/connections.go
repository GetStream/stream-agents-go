package client

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"

	"github.com/GetStream/stream-agents-go/acceleration"
)

// connectionsPage is the page size List reads in, the most the router answers.
const connectionsPage = 200

// Connections are the accounts the app and its users hold at connectors, such as a user's
// Linear: what an agent's tools reach that account through. Only a backend may ask, and a device
// holding a user's token (SetUser) is refused when it names a user.
//
// Every method takes the user as a parameter, named once per call. The user goes to the router
// as the owner and in the token as the user the call acts for, so the two never differ. A user-owned connection
// is reached only naming that user; an app-owned one is reached by every call of a backend,
// one naming a user included. No user is the app's own connection.
type Connections struct {
	client *Client
}

// Connections is the app's and its users' connections.
func (c *Client) Connections() *Connections { return &Connections{client: c} }

// ConnectionRequest is a connection to create, pending until an account is connected.
type ConnectionRequest struct {
	// Connector is a built-in, such as linear, or one of the app's own.
	Connector string
	// Label tells the owner's connections to the same connector apart. Empty is none.
	Label string
	// UserID is the app's user the connection is for. Empty is the app's own.
	UserID string
	// AuthScheme is how the connection signs in at the provider, one of the connector's schemes,
	// such as oauth2_client_credentials. Empty is the connector's default scheme. A connector
	// with several schemes, such as salesforce, may have none: then name one.
	AuthScheme string
	// Inputs are values for the connector's inputs, such as {"environment": "sandbox"} for
	// salesforce. An optional input left out is not sent. An input left out that is not optional
	// gets its default value; one with no default must be set.
	Inputs map[string]string
}

// Credentials are what SetCredentials stores for a connection: ClientCredentials, a BearerToken
// or APIKeyCredentials, matching the connection's auth scheme.
type Credentials interface {
	values() map[string]string
}

// redacted stands for a secret where credentials are printed or logged.
const redacted = "[redacted]"

// The names of the values the router stores, which are also the keys of a log record.
const (
	keyClientID     = "client_id"
	keyClientSecret = "client_secret"
	keyToken        = "token"
	keyAPIKey       = "api_key"
	keyHeader       = "header"
)

// isNil is true for nil credentials and for a nil pointer to one, which both mean no values.
func isNil(credentials Credentials) bool {
	if credentials == nil {
		return true
	}
	v := reflect.ValueOf(credentials)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

// ClientCredentials are an OAuth client's ID and secret, for an oauth2_client_credentials
// connection such as salesforce. The router gets a token with them when they are stored.
type ClientCredentials struct {
	ClientID     string
	ClientSecret string `json:"-"`
}

func (c ClientCredentials) values() map[string]string {
	return map[string]string{keyClientID: c.ClientID, keyClientSecret: c.ClientSecret}
}

// String hides the secret when fmt prints the credentials with %v, %+v, %#v, %s, %q or %x, as a
// value, a pointer, a list element or an exported field. The secret still shows with %d or %t, and
// in an unexported field. The json tag keeps it out of JSON, which is how slog's JSON handler
// writes a list or map.
func (c ClientCredentials) String() string {
	return fmt.Sprintf("ClientCredentials{ClientID: %s, ClientSecret: %s}", c.ClientID, redacted)
}

// GoString is String for %#v.
func (c ClientCredentials) GoString() string { return c.String() }

// LogValue hides the secret in a log record.
func (c ClientCredentials) LogValue() slog.Value {
	return slog.GroupValue(slog.String(keyClientID, c.ClientID), slog.String(keyClientSecret, redacted))
}

// BearerToken is the token of a bearer connection.
type BearerToken struct {
	Token string `json:"-"`
}

func (b BearerToken) values() map[string]string {
	return map[string]string{keyToken: b.Token}
}

// String hides the token when fmt prints it with %v, %+v, %#v, %s, %q or %x, as a value, a pointer,
// a list element or an exported field. The token still shows with %d or %t, and in an unexported
// field. The json tag keeps it out of JSON, which is how slog's JSON handler writes a list or map.
func (b BearerToken) String() string { return "BearerToken{Token: " + redacted + "}" }

// GoString is String for %#v.
func (b BearerToken) GoString() string { return b.String() }

// LogValue hides the token in a log record.
func (b BearerToken) LogValue() slog.Value {
	return slog.GroupValue(slog.String(keyToken, redacted))
}

// APIKeyCredentials are the key of an api_key connection, and the HTTP header the provider
// reads it from.
type APIKeyCredentials struct {
	Key    string `json:"-"`
	Header string
}

func (k APIKeyCredentials) values() map[string]string {
	return map[string]string{keyAPIKey: k.Key, keyHeader: k.Header}
}

// String hides the key when fmt prints the credentials with %v, %+v, %#v, %s, %q or %x, as a value,
// a pointer, a list element or an exported field. The key still shows with %d or %t, and in an
// unexported field. The json tag keeps it out of JSON, which is how slog's JSON handler writes a
// list or map.
func (k APIKeyCredentials) String() string {
	return fmt.Sprintf("APIKeyCredentials{Key: %s, Header: %s}", redacted, k.Header)
}

// GoString is String for %#v.
func (k APIKeyCredentials) GoString() string { return k.String() }

// LogValue hides the key in a log record.
func (k APIKeyCredentials) LogValue() slog.Value {
	return slog.GroupValue(slog.String(keyAPIKey, redacted), slog.String(keyHeader, k.Header))
}

// ConnectionOptions is whose connection Get and Delete reach.
type ConnectionOptions struct {
	// UserID is the user the connection belongs to. Empty is an app connection.
	UserID string
}

// AuthorizeOptions is what starting a consent asks.
type AuthorizeOptions struct {
	// ReturnURL is the app's page the browser goes back to when the consent ends, with
	// connection_id and status added to its query. Empty goes back to the dashboard.
	ReturnURL string
	// UserID is the user the connection belongs to. Empty is an app connection.
	UserID string
	// Email is the optional owner email checked against connector domain rules.
	Email string
}

// ConnectionFilter is which connections List reads.
type ConnectionFilter struct {
	// UserID reads that user's connections. Empty reads the app's own.
	UserID string
	// Connector keeps one connector's. Empty is every connector's.
	Connector string
}

// Create stores a pending connection to Connector, owned by UserID or else by the app.
func (c *Connections) Create(ctx context.Context, request ConnectionRequest) (acceleration.Connection, error) {
	owner := acceleration.ConnectionOwner{Type: acceleration.ConnectionOwnerTypeApp}
	if request.UserID != "" {
		owner = acceleration.ConnectionOwner{Type: acceleration.ConnectionOwnerTypeUser, UserId: &request.UserID}
	}
	api, err := c.api(request.UserID)
	if err != nil {
		return acceleration.Connection{}, err
	}
	what := "creating a connection to " + request.Connector
	sent := acceleration.ConnectionRequest{
		ConnectorId: request.Connector, Label: pointer(request.Label), Owner: owner,
		AuthScheme: pointer(request.AuthScheme),
	}
	if len(request.Inputs) > 0 {
		inputs := request.Inputs
		sent.Inputs = &inputs
	}
	created, err := api.CreateConnectionWithResponse(ctx, sent)
	if err != nil {
		return acceleration.Connection{}, fmt.Errorf("client: %s: %w", what, err)
	}
	if created.JSON201 == nil {
		return acceleration.Connection{}, failure(what, created.HTTPResponse, created.Body)
	}
	return *created.JSON201, nil
}

// Authorize starts the provider's consent for a connection: a first one for a pending
// connection, a reconnect for one connected before. Open the LaunchUrl it returns in a popup
// from a page of ReturnURL's origin and post it the HandoffToken; the attempt ends at
// ExpiresAt.
func (c *Connections) Authorize(ctx context.Context, id string, options AuthorizeOptions) (acceleration.Authorization, error) {
	api, err := c.reach(id, options.UserID)
	if err != nil {
		return acceleration.Authorization{}, err
	}
	what := "authorizing the connection " + id
	started, err := api.CreateAuthorizationWithResponse(ctx, id, acceleration.AuthorizationRequest{
		ReturnUrl: pointer(options.ReturnURL),
		Email:     pointer(options.Email),
	})
	if err != nil {
		return acceleration.Authorization{}, fmt.Errorf("client: %s: %w", what, err)
	}
	if started.JSON201 == nil {
		return acceleration.Authorization{}, failure(what, started.HTTPResponse, started.Body)
	}
	return *started.JSON201, nil
}

// SetCredentials stores credentials for a connection that Create, Get or List returned, and
// connects it. It acts for the connection's owner. Pass nil for a connection with the none scheme.
// A 409 means the connection changed since you read it: read it again with Get and retry. It
// also means the connector no longer takes the connection's owner type, which a retry does not fix.
// A 400 is the router's refusal: its message says the cause.
func (c *Connections) SetCredentials(ctx context.Context, connection acceleration.Connection, credentials Credentials) (acceleration.Connection, error) {
	if connection.Id == nil || connection.Revision == nil {
		return acceleration.Connection{}, errors.New("client: SetCredentials needs the connection's id and revision: " +
			"pass the connection that Create, Get or List returned")
	}
	var userID string
	if connection.Owner.UserId != nil {
		userID = *connection.Owner.UserId
	}
	api, err := c.reach(*connection.Id, userID)
	if err != nil {
		return acceleration.Connection{}, err
	}
	sent := acceleration.ConnectionCredentials{ExpectedRevision: *connection.Revision}
	if !isNil(credentials) {
		values := credentials.values()
		sent.Values = &values
	}
	what := "setting the credentials of the connection " + *connection.Id
	saved, err := api.PutConnectionCredentialsWithResponse(ctx, *connection.Id, sent)
	if err != nil {
		return acceleration.Connection{}, fmt.Errorf("client: %s: %w", what, err)
	}
	if saved.JSON200 == nil {
		return acceleration.Connection{}, failure(what, saved.HTTPResponse, saved.Body)
	}
	return *saved.JSON200, nil
}

// Get is one connection of options.UserID's, or of the app's when it is empty. Another user's is
// not found, the same as one that does not exist. An app's is reached with any user named too.
func (c *Connections) Get(ctx context.Context, id string, options ConnectionOptions) (acceleration.Connection, error) {
	api, err := c.reach(id, options.UserID)
	if err != nil {
		return acceleration.Connection{}, err
	}
	what := "reading the connection " + id
	got, err := api.GetConnectionWithResponse(ctx, id)
	if err != nil {
		return acceleration.Connection{}, fmt.Errorf("client: %s: %w", what, err)
	}
	if got.JSON200 == nil {
		return acceleration.Connection{}, failure(what, got.HTTPResponse, got.Body)
	}
	return *got.JSON200, nil
}

// List is every connection the filter matches, newest first, read page by page. With a UserID it
// holds only that user's connections, not the app's.
func (c *Connections) List(ctx context.Context, filter ConnectionFilter) ([]acceleration.Connection, error) {
	owner := acceleration.ConnectionOwnerTypeApp
	if filter.UserID != "" {
		owner = acceleration.ConnectionOwnerTypeUser
	}
	params := acceleration.ListConnectionsParams{
		OwnerType: &owner, ConnectorId: pointer(filter.Connector), Limit: pointer(int64(connectionsPage)),
	}
	api, err := c.api(filter.UserID)
	if err != nil {
		return nil, err
	}
	var connections []acceleration.Connection
	for {
		page, err := api.ListConnectionsWithResponse(ctx, &params)
		if err != nil {
			return nil, fmt.Errorf("client: listing connections: %w", err)
		}
		if page.JSON200 == nil {
			return nil, failure("listing connections", page.HTTPResponse, page.Body)
		}
		if page.JSON200.Items != nil {
			connections = append(connections, *page.JSON200.Items...)
		}
		if !page.JSON200.HasMore || page.JSON200.NextCursor == nil || *page.JSON200.NextCursor == "" {
			return connections, nil
		}
		params.Cursor = page.JSON200.NextCursor
	}
}

// Delete disconnects a connection of options.UserID's, or of the app's when it is empty, and drops
// its credentials. One an agent config binds as its fixed connection is refused with a 409.
func (c *Connections) Delete(ctx context.Context, id string, options ConnectionOptions) error {
	api, err := c.reach(id, options.UserID)
	if err != nil {
		return err
	}
	what := "deleting the connection " + id
	deleted, err := api.DeleteConnectionWithResponse(ctx, id, &acceleration.DeleteConnectionParams{})
	if err != nil {
		return fmt.Errorf("client: %s: %w", what, err)
	}
	if deleted.StatusCode() != http.StatusNoContent {
		return failure(what, deleted.HTTPResponse, deleted.Body)
	}
	return nil
}

// reach is the generated client for one connection's requests. An empty id is refused before
// anything is sent: it would ask for /v1/agents/connections/, which names no connection.
func (c *Connections) reach(id, userID string) (*acceleration.ClientWithResponses, error) {
	if id == "" {
		return nil, errors.New("client: a connection needs its id")
	}
	return c.api(userID)
}

// api is the generated client acting for userID, or for nobody when userID is empty, whoever this
// client acts for otherwise.
func (c *Connections) api(userID string) (*acceleration.ClientWithResponses, error) {
	backend := c.client.backend
	// The customer id path sends no token and is left as it was.
	if userID != "" && backend.Authenticate && backend.UserID != "" {
		// A device holds its user's token, which the router answers with 403 on any connection call.
		if backend.Token != "" {
			return nil, errors.New("client: a user's connections keep the app's credential, which only a backend " +
				"holds; a device holds its user's token (SetUser) and acts only as that user, so leave the user off")
		}
		// A backend built for one user still holds the secret: this call is the app's, acting for
		// the user it names, as in every other SDK. A token signed for its own user would be refused.
		backend.UserID = ""
	}
	backend.ActingFor = userID //nolint:staticcheck // SA1019: a call names its user here, replacing the one the client acts for
	return backend.Client()
}
