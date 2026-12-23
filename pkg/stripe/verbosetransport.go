package stripe

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	log "github.com/sirupsen/logrus"

	"github.com/stripe/stripe-cli/pkg/ansi"
)

// inspectHeaders is the default list of headers that will be printed.
var inspectHeaders = []string{
	"Authorization",
	"Content-Type",
	"Date",
	"Idempotency-Key",
	"Idempotency-Replayed",
	"Request-Id",
	"Stripe-Account",
	"Stripe-Context",
	"Stripe-Livemode",
	"Stripe-Version",
}

// DefaultPrintableHeaders returns the headers printed in verbose mode by default.
func DefaultPrintableHeaders() []string {
	return append([]string(nil), inspectHeaders...)
}

// downloadInspectHeaders is what gets printed for a file download rather than a
// Stripe API call: the headers that say what was served and by which hop, which
// is what tells a proxy or CDN problem apart from a bad release.
var downloadInspectHeaders = []string{
	"Content-Length",
	"Content-Type",
	"Date",
	"Location",
	"Request-Id",
	"Via",
}

// DebugRequests reports whether requests that have no --show-headers flag of
// their own to consult should print their request and response headers to
// stderr, which they do under --log-level debug. Plugin management uses it: its
// requests are made several layers below any command, including for
// dependencies installed along the way.
func DebugRequests() bool {
	return log.IsLevelEnabled(log.DebugLevel)
}

// NewVerboseDownloadTransport wraps transport so each request and response of a
// file download is printed to out, one pair per redirect hop. Download URLs are
// often pre-signed, so query strings are left out of everything it prints.
func NewVerboseDownloadTransport(transport http.RoundTripper, out io.Writer) http.RoundTripper {
	return &verboseTransport{
		Transport:        transport,
		Out:              out,
		PrintableHeaders: downloadInspectHeaders,
		RedactQuery:      true,
	}
}

type verboseTransport struct {
	Transport        http.RoundTripper
	Out              io.Writer
	PrintableHeaders []string

	// RedactQuery leaves the query string out of the request line and out of a
	// Location header, for URLs whose query carries a signature.
	RedactQuery bool
}

func (t *verboseTransport) RoundTrip(req *http.Request) (resp *http.Response, err error) {
	t.dumpRequest(req)

	resp, err = t.Transport.RoundTrip(req)

	if err == nil {
		t.dumpResponse(resp)
	}

	return
}

func (t *verboseTransport) dumpRequest(req *http.Request) {
	requestURL := fmt.Sprintf("%s://%s%s", req.URL.Scheme, req.URL.Host, req.URL.RequestURI())
	if t.RedactQuery {
		requestURL = RedactURL(req.URL.String())
	}
	info := fmt.Sprintf("> %s %s", req.Method, requestURL)
	t.verbosePrintln(info)
	t.dumpHeaders(req.Header, ">")
}

func (t *verboseTransport) dumpResponse(resp *http.Response) {
	info := fmt.Sprintf("< HTTP %d", resp.StatusCode)
	t.verbosePrintln(info)
	t.dumpHeaders(resp.Header, "<")
}

func (t *verboseTransport) dumpHeaders(header http.Header, indent string) {
	for _, listed := range t.PrintableHeaders {
		for name, vv := range header {
			if !strings.EqualFold(name, listed) {
				continue
			}

			for _, v := range vv {
				if v != "" {
					r := regexp.MustCompile("(?i)^(basic|bearer) (.+)")
					if r.MatchString(v) {
						v = r.ReplaceAllString(v, "$1 [REDACTED]")
					}

					if t.RedactQuery && strings.EqualFold(name, "Location") {
						v = RedactURL(v)
					}

					info := fmt.Sprintf("%s %s: %s", indent, name, v)
					t.verbosePrintln(info)
				}
			}
		}
	}
}

func (t *verboseTransport) verbosePrintln(msg string) {
	color := ansi.Color(t.Out)
	fmt.Fprintln(t.Out, color.Cyan(msg))
}

// RedactURL drops user info, the query string and the fragment from a download
// URL, any of which can carry a signature, so it is safe to print.
func RedactURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "<unparseable URL>"
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}
