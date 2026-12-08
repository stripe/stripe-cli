// Command release-approval-message reads commit subjects on stdin, one per
// line, and describes the release and its --status.
//
// The release workflow feeds it the first-parent commit subjects between the
// previous release and the commit being released. With --format=slack (the
// default) it writes a Slack message payload, {"text": ...}, for
// chat.postMessage or chat.update; with --format=slack-reply it writes the
// payload posted as a thread reply when the status changes; with
// --format=markdown it writes the summary shown on the workflow run page.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/stripe/stripe-cli/internal/releaseapproval"
)

func main() {
	var r releaseapproval.Release
	var format, status string

	flag.StringVar(&r.ServerURL, "server-url", "https://github.com", "GitHub server url")
	flag.StringVar(&r.Repository, "repository", "", "repository being released, e.g. stripe/stripe-cli")
	flag.StringVar(&r.Tag, "tag", "", "version being released, e.g. v1.55.18")
	flag.StringVar(&r.PreviousTag, "previous-tag", "", "latest release before this one")
	flag.StringVar(&r.Commit, "commit", "", "full sha of the commit being released")
	flag.StringVar(&r.Actor, "actor", "", "user who started the release")
	flag.StringVar(&r.RunURL, "run-url", "", "url of the workflow run awaiting approval")
	flag.StringVar(&r.TestsURL, "tests-url", "", "url of the Test workflow run that passed (optional)")
	flag.StringVar(&status, "status", string(releaseapproval.StatusWaiting), "status of the release, one of "+statuses())
	flag.StringVar(&r.Approver, "approver", "", "who approved or rejected the release, if known")
	flag.StringVar(&r.ApproverGroup, "approver-group", "", "id of the Slack user group to mention once the release is waiting for approval (optional)")
	flag.StringVar(&format, "format", "slack", "output format: slack, slack-reply or markdown")
	flag.Parse()

	r.Status = releaseapproval.Status(status)
	if !r.Status.Valid() {
		failf("unknown --status %q, expected one of %s", status, statuses())
	}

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

	var text string
	switch format {
	case "markdown":
		fmt.Print(releaseapproval.Summary(r))
		return
	case "slack":
		text = releaseapproval.Message(r)
	case "slack-reply":
		text = releaseapproval.Reply(r)
	default:
		failf("unknown --format %q, expected slack, slack-reply or markdown", format)
	}

	enc := json.NewEncoder(os.Stdout)
	// The payload goes to Slack, not into HTML, so keep it readable in the logs.
	enc.SetEscapeHTML(false)
	if err := enc.Encode(map[string]string{"text": text}); err != nil {
		failf("cannot write payload: %v", err)
	}
}

func statuses() string {
	names := make([]string, len(releaseapproval.Statuses))
	for i, s := range releaseapproval.Statuses {
		names[i] = string(s)
	}
	return strings.Join(names, ", ")
}

func failf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "release-approval-message: "+format+"\n", args...)
	os.Exit(1)
}
