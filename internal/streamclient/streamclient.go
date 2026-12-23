// Package streamclient builds the getstream-go client that the SDK and the apps it serves use
// for Stream Chat and Video.
package streamclient

import (
	"io"
	"net/http"

	getstream "github.com/GetStream/getstream-go/v5"

	"github.com/GetStream/stream-agents-go/internal/redact"
)

// New is a getstream-go client whose requests are sent through withoutAPIKey.
func New(apiKey, apiSecret string) (*getstream.Stream, error) {
	// getstream-go sets up its timeouts and connection limits only when no HTTP client is given.
	// This first client is built to lend that default HTTP client to the second.
	defaults, err := getstream.NewClient(apiKey, apiSecret,
		getstream.WithLogger(getstream.NewDefaultLogger(io.Discard, "", 0, getstream.LogLevelError)))
	if err != nil {
		return nil, err
	}
	return getstream.NewClient(apiKey, apiSecret, getstream.WithHTTPClient(withoutAPIKey{defaults.HttpClient()}))
}

// withoutAPIKey sends requests through the client it holds. getstream-go puts the API key in the
// URL of every request and copies the URL of a failed one into its error, so the key is
// taken out of that URL here.
type withoutAPIKey struct{ client getstream.HttpClient }

func (w withoutAPIKey) Do(request *http.Request) (*http.Response, error) {
	response, err := w.client.Do(request)
	return response, redact.URLError(err)
}
