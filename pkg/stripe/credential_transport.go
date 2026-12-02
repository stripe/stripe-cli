package stripe

import (
	"net/http"
	"strings"
)

// Destination names the set of hosts a CredentialTransport may send
// credentials to.
type Destination int

const (
	// APIDestination allows the hosts ValidateAPIBaseURL accepts.
	APIDestination Destination = iota
	// GraphQLDestination allows the Stripe GraphQL gateways.
	GraphQLDestination
)

// allows reports whether req may carry credentials for d. Only the request's
// origin is checked, since the path is whatever endpoint is being called.
func (d Destination) allows(req *http.Request) bool {
	u := req.URL
	if u == nil || u.User != nil || u.Hostname() == "" {
		return false
	}
	origin := u.Scheme + "://" + u.Host

	switch d {
	case APIDestination:
		// ValidateAPIBaseURL accepts files.stripe.com only with its trailing
		// slash, so check both forms of the origin.
		return ValidateAPIBaseURL(origin) == nil || ValidateAPIBaseURL(origin+"/") == nil
	case GraphQLDestination:
		host := strings.ToLower(u.Hostname())
		switch {
		case u.Scheme == "https" && u.Port() == "" && (host == "graphql.stripe.com" || host == "qa-graphql.stripe.com"):
			return true
		case isLoopbackHost(host):
			return true
		}
	}
	return false
}

// CredentialTransport is an http.RoundTripper that adds credentials to
// requests whose origin is allowed for its Destination and sends every other
// request without them. Because it checks each request, including each hop
// of a redirect, a client using it can't send credentials to another host
// even if it builds a URL from untrusted input.
type CredentialTransport struct {
	destination Destination
	credentials Credentials
	base        http.RoundTripper
}

// NewCredentialTransport returns a CredentialTransport that sends creds to
// destination over base. A nil base uses http.DefaultTransport.
func NewCredentialTransport(destination Destination, creds Credentials, base http.RoundTripper) *CredentialTransport {
	if base == nil {
		base = http.DefaultTransport
	}
	return &CredentialTransport{destination: destination, credentials: creds, base: base}
}

// RoundTrip implements http.RoundTripper.
func (t *CredentialTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !t.destination.allows(req) {
		return t.base.RoundTrip(req)
	}
	// Add credentials to a clone: http.Client builds redirect requests from
	// the original, so they reach this check again without credentials.
	req = req.Clone(req.Context())
	t.credentials.setRequestHeaders(req)
	return t.base.RoundTrip(req)
}
