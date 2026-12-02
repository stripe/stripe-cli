// Package releaseapproval builds the Slack message the release workflow posts
// when a release is waiting for approval.
package releaseapproval

import (
	"fmt"
	"regexp"
	"strings"
)

// MaxPullRequests caps how many pull requests the message lists, so a large
// release stays within Slack's message limits.
const MaxPullRequests = 50

// prSubject matches a squash-merged commit subject such as
// "Fold `stripe reauth` into `stripe login` (#1995)".
var prSubject = regexp.MustCompile(`^(.*\S)\s*\(#(\d+)\)$`)

// PullRequest is a pull request included in a release.
type PullRequest struct {
	Number string
	Title  string
}

// Release describes a release that is waiting for approval.
type Release struct {
	ServerURL    string // e.g. https://github.com
	Repository   string // e.g. stripe/stripe-cli
	Tag          string
	Actor        string
	RunURL       string
	PullRequests []PullRequest
}

// ParsePullRequests extracts the pull requests from commit subjects, one per
// line, in the order given. Subjects without a trailing "(#123)" are commits
// pushed without a pull request, and are skipped.
func ParsePullRequests(subjects string) []PullRequest {
	var prs []PullRequest

	for _, line := range strings.Split(subjects, "\n") {
		m := prSubject.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		prs = append(prs, PullRequest{Number: m[2], Title: m[1]})
	}

	return prs
}

// Message returns the Slack mrkdwn text announcing that r is waiting for
// approval, followed by the pull requests it includes.
func Message(r Release) string {
	var b strings.Builder

	fmt.Fprintf(&b, ":hourglass_flowing_sand: Release *%s@%s* is waiting for approval.\n",
		escape(r.Repository), escape(r.Tag))
	fmt.Fprintf(&b, "<%s|Review deployment> · Triggered by `%s`", r.RunURL, escape(r.Actor))

	count := len(r.PullRequests)
	if count == 0 {
		b.WriteString("\n\nNo pull requests found since the previous release.")
		return b.String()
	}

	fmt.Fprintf(&b, "\n\n*Pull requests (%d):*", count)
	for _, pr := range r.PullRequests[:min(count, MaxPullRequests)] {
		fmt.Fprintf(&b, "\n• <%s/%s/pull/%s|#%s> %s",
			r.ServerURL, r.Repository, pr.Number, pr.Number, escape(pr.Title))
	}
	if count > MaxPullRequests {
		fmt.Fprintf(&b, "\n…and %d more", count-MaxPullRequests)
	}

	return b.String()
}

var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\r\n", " ", "\r", " ", "\n", " ")

// escape makes s safe to embed in Slack mrkdwn: Slack requires &, < and > to be
// escaped, and a newline would break the message's layout.
func escape(s string) string {
	return escaper.Replace(s)
}
