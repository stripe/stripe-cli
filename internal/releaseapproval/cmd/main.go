// Command release-approval-message reads commit subjects on stdin, one per
// line, and writes the JSON payload for the Slack message announcing that a
// release is waiting for approval.
//
// The release workflow feeds it the first-parent commit subjects between the
// previous tag and the one being released, and posts the result to a Slack
// incoming webhook.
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

	flag.StringVar(&r.ServerURL, "server-url", "https://github.com", "GitHub server url")
	flag.StringVar(&r.Repository, "repository", "", "repository being released, e.g. stripe/stripe-cli")
	flag.StringVar(&r.Tag, "tag", "", "tag being released")
	flag.StringVar(&r.Actor, "actor", "", "user who triggered the release")
	flag.StringVar(&r.RunURL, "run-url", "", "url of the workflow run awaiting approval")
	flag.Parse()

	for _, required := range []struct{ name, value string }{
		{"repository", r.Repository},
		{"tag", r.Tag},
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
