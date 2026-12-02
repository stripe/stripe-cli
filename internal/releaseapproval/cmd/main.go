// Command release-approval-message reads commit subjects on stdin, one per
// line, and describes the release that is waiting for approval.
//
// The release workflow feeds it the first-parent commit subjects between the
// previous release and the commit being released. With --format=slack (the
// default) it writes the JSON payload for a Slack incoming webhook; with
// --format=markdown it writes the summary shown on the workflow run page.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/stripe/stripe-cli/internal/releaseapproval"
)

func main() {
	var r releaseapproval.Release
	var format string

	flag.StringVar(&r.ServerURL, "server-url", "https://github.com", "GitHub server url")
	flag.StringVar(&r.Repository, "repository", "", "repository being released, e.g. stripe/stripe-cli")
	flag.StringVar(&r.Tag, "tag", "", "version being released, e.g. v1.55.18")
	flag.StringVar(&r.PreviousTag, "previous-tag", "", "latest release before this one")
	flag.StringVar(&r.Commit, "commit", "", "full sha of the commit being released")
	flag.StringVar(&r.Actor, "actor", "", "user who started the release")
	flag.StringVar(&r.RunURL, "run-url", "", "url of the workflow run awaiting approval")
	flag.StringVar(&format, "format", "slack", "output format: slack or markdown")
	flag.Parse()

	for _, required := range []struct{ name, value string }{
		{"repository", r.Repository},
		{"tag", r.Tag},
		{"previous-tag", r.PreviousTag},
		{"commit", r.Commit},
		{"actor", r.Actor},
		{"run-url", r.RunURL},
	} {
		if required.value == "" {
			failf("--%s is required", required.name)
		}
	}

	subjects, err := io.ReadAll(os.Stdin)
	if err != nil {
		failf("cannot read stdin: %v", err)
	}
	r.PullRequests = releaseapproval.ParsePullRequests(string(subjects))

	switch format {
	case "markdown":
		fmt.Print(releaseapproval.Summary(r))
		return
	case "slack":
	default:
		failf("unknown --format %q, expected slack or markdown", format)
	}

	enc := json.NewEncoder(os.Stdout)
	// The payload goes to Slack, not into HTML, so keep it readable in the logs.
	enc.SetEscapeHTML(false)
	if err := enc.Encode(map[string]string{"text": releaseapproval.Message(r)}); err != nil {
		failf("cannot write payload: %v", err)
	}
}

func failf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "release-approval-message: "+format+"\n", args...)
	os.Exit(1)
}
