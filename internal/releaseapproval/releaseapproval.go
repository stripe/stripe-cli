// Package releaseapproval describes a release as it moves through the release
// workflow: the Slack message the workflow posts and keeps up to date, and the
// summary it shows on the workflow run page.
package releaseapproval

import (
	"fmt"
	"net/url"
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

// Status is where a release is in the release workflow.
type Status string

// The statuses a release moves through. A release starts out testing, while
// canary tests run, then waits for approval, is approved or rejected, and an
// approved release ends up released. It can fail or be canceled at any point.
const (
	StatusTesting  Status = "testing"
	StatusWaiting  Status = "waiting"
	StatusApproved Status = "approved"
	StatusReleased Status = "released"
	StatusFailed   Status = "failed"
	StatusRejected Status = "rejected"
	StatusCanceled Status = "canceled"
)

// Statuses lists every valid Status, in the order a release moves through them.
var Statuses = []Status{StatusTesting, StatusWaiting, StatusApproved, StatusReleased, StatusFailed, StatusRejected, StatusCanceled}

// Valid reports whether s is one of Statuses.
func (s Status) Valid() bool {
	for _, status := range Statuses {
		if s == status {
			return true
		}
	}
	return false
}

// Release describes a release and where it is in the release workflow.
type Release struct {
	ServerURL   string // e.g. https://github.com
	Repository  string // e.g. stripe/stripe-cli
	Tag         string
	PreviousTag string // the latest release before this one
	Commit      string // full sha of the commit being released
	Actor       string
	RunURL      string
	TestsURL    string // optional: the Test workflow run that passed on Commit
	Status      Status
	Approver    string // who approved or rejected the release, if known
	// ApproverGroup is the id of the Slack user group that approves releases,
	// e.g. S0123ABCD. If set, Reply mentions it once the release is waiting.
	ApproverGroup string
	PullRequests  []PullRequest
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

// Headline returns a one-line Slack mrkdwn description of r's status. It opens
// Message, and on its own is the thread reply posted when the status changes.
func Headline(r Release) string {
	name := fmt.Sprintf("*%s@%s*", escape(r.Repository), escape(r.Tag))
	by := ""
	if r.Approver != "" {
		by = fmt.Sprintf(" by `%s`", escape(r.Approver))
	}

	switch r.Status {
	case StatusTesting:
		return fmt.Sprintf(":test_tube: Release %s is running canary tests.", name)
	case StatusWaiting:
		return fmt.Sprintf(":hourglass_flowing_sand: Release %s is waiting for approval.", name)
	case StatusApproved:
		return fmt.Sprintf(":rocket: Release %s was approved%s and is publishing.", name, by)
	case StatusReleased:
		return fmt.Sprintf(":white_check_mark: Release %s was published.", name)
	case StatusFailed:
		return fmt.Sprintf(":x: Release %s failed.", name)
	case StatusRejected:
		return fmt.Sprintf(":no_entry_sign: Release %s was rejected%s.", name, by)
	case StatusCanceled:
		return fmt.Sprintf(":heavy_minus_sign: Release %s was canceled.", name)
	default:
		return fmt.Sprintf(":grey_question: Release %s is in an unknown state.", name)
	}
}

// Reply returns the thread reply posted when r's status changes: its Headline,
// mentioning the ApproverGroup once the release is waiting for approval. The
// message itself is edited, and edits notify no one, so this mention is what
// tells approvers they are needed.
func Reply(r Release) string {
	if r.Status == StatusWaiting && r.ApproverGroup != "" {
		return fmt.Sprintf("%s <!subteam^%s> please review the deployment: <%s|Review deployment>",
			Headline(r), escape(r.ApproverGroup), r.RunURL)
	}
	return Headline(r)
}

// Message returns the Slack mrkdwn text describing r and its status, followed
// by the pull requests it includes. The workflow posts it once and then edits
// it as the status changes.
func Message(r Release) string {
	var b strings.Builder

	b.WriteString(Headline(r))
	b.WriteString("\n")
	switch r.Status {
	case StatusWaiting:
		fmt.Fprintf(&b, "<%s|Review deployment>", r.RunURL)
	case StatusReleased:
		fmt.Fprintf(&b, "<%s/%s/releases/tag/%s|Release notes> · <%s|View run>",
			r.ServerURL, r.Repository, url.PathEscape(r.Tag), r.RunURL)
	default:
		fmt.Fprintf(&b, "<%s|View run>", r.RunURL)
	}
	fmt.Fprintf(&b, " · Triggered by `%s`", escape(r.Actor))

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

// Summary returns the GitHub-flavored markdown shown on the workflow run page,
// so approvers can see exactly what they are approving. Unlike Message, it
// lists every pull request.
func Summary(r Release) string {
	var b strings.Builder

	fmt.Fprintf(&b, "### Releasing %s\n\n", escape(r.Tag))
	fmt.Fprintf(&b, "- Previous release: %s\n", escape(r.PreviousTag))
	fmt.Fprintf(&b, "- Commit: [`%s`](%s/%s/commit/%s) on master\n", shortSHA(r.Commit), r.ServerURL, r.Repository, r.Commit)
	fmt.Fprintf(&b, "- Requested by: @%s\n", escape(r.Actor))
	if r.TestsURL != "" {
		fmt.Fprintf(&b, "- Tests: [passed](%s)\n", r.TestsURL)
	}

	if len(r.PullRequests) == 0 {
		b.WriteString("\nNo pull requests found since the previous release.\n")
		return b.String()
	}

	fmt.Fprintf(&b, "\n#### Pull requests (%d)\n\n", len(r.PullRequests))
	for _, pr := range r.PullRequests {
		fmt.Fprintf(&b, "- [#%s](%s/%s/pull/%s) %s\n",
			pr.Number, r.ServerURL, r.Repository, pr.Number, escape(pr.Title))
	}

	return b.String()
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\r\n", " ", "\r", " ", "\n", " ")

// escape makes s safe to embed in Slack mrkdwn, where &, < and > must be
// escaped, and in the markdown summary, where < would otherwise open raw HTML.
// Newlines become spaces so they cannot break either layout.
func escape(s string) string {
	return escaper.Replace(s)
}
