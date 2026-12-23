// Package redact shortens what a log line or an error may say about a person or an account.
package redact

import (
	"errors"
	"net/url"
	"strings"
)

// APIKeyParam is the query parameter that carries the API key.
const APIKeyParam = "api_key"

// Number is a phone number as a log carries it: its last four characters, enough to tell
// one line from another without naming whose it is. A number of four characters or fewer
// would be shown whole, so none of it is.
func Number(number string) string {
	if number == "" {
		return ""
	}
	// By rune, since a SIP trunk may hand over a URI rather than digits.
	runes := []rune(number)
	if len(runes) <= 4 {
		return "***"
	}
	return "***" + string(runes[len(runes)-4:])
}

// WithoutAPIKey returns raw without its api_key parameter, so that an error can quote the URL.
// A URL that does not parse keeps nothing after its "?", since the key could be anywhere in the
// query.
func WithoutAPIKey(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		before, _, _ := strings.Cut(raw, "?")
		return before
	}
	query := parsed.Query()
	if !query.Has(APIKeyParam) {
		return raw
	}
	query.Del(APIKeyParam)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// URLError removes the api_key from the URL that a *url.Error quotes, and returns err. The
// *url.Error may sit inside other errors. Only its URL changes, so errors.Is, errors.As and
// Timeout() give the same answers.
func URLError(err error) error {
	var failed *url.Error
	if errors.As(err, &failed) {
		failed.URL = WithoutAPIKey(failed.URL)
	}
	return err
}
