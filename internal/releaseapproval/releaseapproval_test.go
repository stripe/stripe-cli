package releaseapproval

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func lines(l ...string) string {
	return strings.Join(l, "\n")
}

func TestParsePullRequests(t *testing.T) {
	tests := []struct {
		name     string
		subjects string
		want     []PullRequest
	}{
		{
			name: "keeps squash-merged subjects in order",
			subjects: lines(
				"Notify #stripe-cli-dev for release approvals (#2228)",
				"Restrict npm platform package resolution to installation paths (#2226)",
				"",
			),
			want: []PullRequest{
				{Number: "2228", Title: "Notify #stripe-cli-dev for release approvals"},
				{Number: "2226", Title: "Restrict npm platform package resolution to installation paths"},
			},
		},
		{
			name: "skips commits without a pull request",
			subjects: lines(
				"Direct commit to master",
				"Mentions #12 but not at the end",
				"Fix the thing (#7)",
			),
			want: []PullRequest{{Number: "7", Title: "Fix the thing"}},
		},
		{
			name:     "uses only the trailing pull request reference",
			subjects: "Revert \"Add a flag (#100)\" (#101)",
			want:     []PullRequest{{Number: "101", Title: "Revert \"Add a flag (#100)\""}},
		},
		{
			name:     "tolerates surrounding whitespace and CRLF",
			subjects: "  Fix the thing   (#7)\r\n",
			want:     []PullRequest{{Number: "7", Title: "Fix the thing"}},
		},
		{
			name:     "returns nothing for empty input",
			subjects: "",
			want:     nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ParsePullRequests(tt.subjects))
		})
	}
}

func release(prs ...PullRequest) Release {
	return Release{
		ServerURL:    "https://github.com",
		Repository:   "stripe/stripe-cli",
		Tag:          "v1.55.17",
		PreviousTag:  "v1.55.16",
		Commit:       "a02fbe7d0123456789abcdef0123456789abcdef",
		Actor:        "vcheung-stripe",
		RunURL:       "https://github.com/stripe/stripe-cli/actions/runs/1",
		Status:       StatusWaiting,
		PullRequests: prs,
	}
}

const header = ":hourglass_flowing_sand: Release *stripe/stripe-cli@v1.55.17* is waiting for approval.\n" +
	"<https://github.com/stripe/stripe-cli/actions/runs/1|Review deployment> · Triggered by `vcheung-stripe`"

func TestStatusValid(t *testing.T) {
	for _, s := range Statuses {
		assert.True(t, s.Valid(), s)
	}
	assert.False(t, Status("").Valid())
	assert.False(t, Status("Waiting").Valid())
}

func TestHeadline(t *testing.T) {
	tests := []struct {
		status   Status
		approver string
		want     string
	}{
		{StatusTesting, "", ":test_tube: Release *stripe/stripe-cli@v1.55.17* is running canary tests."},
		{StatusWaiting, "", ":hourglass_flowing_sand: Release *stripe/stripe-cli@v1.55.17* is waiting for approval."},
		{StatusApproved, "octocat", ":rocket: Release *stripe/stripe-cli@v1.55.17* was approved by `octocat` and is publishing."},
		{StatusApproved, "", ":rocket: Release *stripe/stripe-cli@v1.55.17* was approved and is publishing."},
		{StatusReleased, "octocat", ":white_check_mark: Release *stripe/stripe-cli@v1.55.17* was published."},
		{StatusFailed, "", ":x: Release *stripe/stripe-cli@v1.55.17* failed."},
		{StatusRejected, "octocat", ":no_entry_sign: Release *stripe/stripe-cli@v1.55.17* was rejected by `octocat`."},
		{StatusRejected, "", ":no_entry_sign: Release *stripe/stripe-cli@v1.55.17* was rejected."},
		{StatusCanceled, "", ":heavy_minus_sign: Release *stripe/stripe-cli@v1.55.17* was canceled."},
		{Status("bogus"), "", ":grey_question: Release *stripe/stripe-cli@v1.55.17* is in an unknown state."},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s by %q", tt.status, tt.approver), func(t *testing.T) {
			r := release()
			r.Status = tt.status
			r.Approver = tt.approver

			assert.Equal(t, tt.want, Headline(r))
		})
	}

	t.Run("escapes the approver", func(t *testing.T) {
		r := release()
		r.Status = StatusApproved
		r.Approver = "a<b>"

		assert.Contains(t, Headline(r), "by `a&lt;b&gt;`")
	})
}

func TestReply(t *testing.T) {
	t.Run("mentions the approver group once the release is waiting", func(t *testing.T) {
		r := release()
		r.ApproverGroup = "S0123ABCD"

		assert.Equal(t, Headline(r)+" <!subteam^S0123ABCD> please review the deployment: "+
			"<https://github.com/stripe/stripe-cli/actions/runs/1|Review deployment>", Reply(r))
	})

	t.Run("is the headline without an approver group", func(t *testing.T) {
		assert.Equal(t, Headline(release()), Reply(release()))
	})

	t.Run("mentions no one for other statuses", func(t *testing.T) {
		for _, s := range Statuses {
			if s == StatusWaiting {
				continue
			}
			r := release()
			r.Status = s
			r.ApproverGroup = "S0123ABCD"

			assert.Equal(t, Headline(r), Reply(r), s)
		}
	})
}

func TestMessageLinks(t *testing.T) {
	const run = "<https://github.com/stripe/stripe-cli/actions/runs/1|View run> · Triggered by `vcheung-stripe`"

	tests := []struct {
		status Status
		want   string
	}{
		{StatusWaiting, "<https://github.com/stripe/stripe-cli/actions/runs/1|Review deployment> · Triggered by `vcheung-stripe`"},
		{StatusTesting, run},
		{StatusApproved, run},
		{StatusReleased, "<https://github.com/stripe/stripe-cli/releases/tag/v1.55.17|Release notes> · " + run},
		{StatusFailed, run},
		{StatusRejected, run},
		{StatusCanceled, run},
	}

	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			r := release(PullRequest{Number: "1", Title: "Fix"})
			r.Status = tt.status

			got := strings.Split(Message(r), "\n")

			assert.Equal(t, Headline(r), got[0])
			assert.Equal(t, tt.want, got[1])
			assert.Equal(t, "*Pull requests (1):*", got[3])
		})
	}
}

func TestMessage(t *testing.T) {
	t.Run("lists the pull requests", func(t *testing.T) {
		got := Message(release(
			PullRequest{Number: "2228", Title: "Notify #stripe-cli-dev for release approvals"},
			PullRequest{Number: "2226", Title: "Restrict npm platform package resolution"},
		))

		assert.Equal(t, lines(
			header,
			"",
			"*Pull requests (2):*",
			"• <https://github.com/stripe/stripe-cli/pull/2228|#2228> Notify #stripe-cli-dev for release approvals",
			"• <https://github.com/stripe/stripe-cli/pull/2226|#2226> Restrict npm platform package resolution",
		), got)
	})

	t.Run("says when there are no pull requests", func(t *testing.T) {
		assert.Equal(t, lines(header, "", "No pull requests found since the previous release."), Message(release()))
	})

	t.Run("escapes Slack control characters", func(t *testing.T) {
		r := release(PullRequest{Number: "1", Title: "Handle <b> & </b>"})
		r.Actor = "a<b>"

		got := Message(r)

		assert.Contains(t, got, "Triggered by `a&lt;b&gt;`")
		assert.Contains(t, got, "|#1> Handle &lt;b&gt; &amp; &lt;/b&gt;")
	})

	t.Run("uses the server url for pull request links", func(t *testing.T) {
		r := release(PullRequest{Number: "1", Title: "Fix"})
		r.ServerURL = "https://ghe.example.com"

		assert.Contains(t, Message(r), "<https://ghe.example.com/stripe/stripe-cli/pull/1|#1>")
	})

	t.Run("caps the list", func(t *testing.T) {
		var prs []PullRequest
		for i := 1; i <= MaxPullRequests+3; i++ {
			prs = append(prs, PullRequest{Number: fmt.Sprint(i), Title: fmt.Sprintf("PR %d", i)})
		}

		got := Message(release(prs...))

		assert.Contains(t, got, fmt.Sprintf("*Pull requests (%d):*", MaxPullRequests+3))
		assert.Contains(t, got, fmt.Sprintf("|#%d> PR %d\n…and 3 more", MaxPullRequests, MaxPullRequests))
		assert.NotContains(t, got, fmt.Sprintf("|#%d>", MaxPullRequests+1))
	})
}

func TestSummary(t *testing.T) {
	t.Run("lists every pull request", func(t *testing.T) {
		r := release(
			PullRequest{Number: "2234", Title: "List pull requests in the release approval Slack notification"},
			PullRequest{Number: "2228", Title: "Notify #stripe-cli-dev for release approvals"},
		)
		r.TestsURL = "https://github.com/stripe/stripe-cli/actions/runs/2"

		assert.Equal(t, lines(
			"### Releasing v1.55.17",
			"",
			"- Previous release: v1.55.16",
			"- Commit: [`a02fbe7`](https://github.com/stripe/stripe-cli/commit/a02fbe7d0123456789abcdef0123456789abcdef) on master",
			"- Requested by: @vcheung-stripe",
			"- Tests: [passed](https://github.com/stripe/stripe-cli/actions/runs/2)",
			"",
			"#### Pull requests (2)",
			"",
			"- [#2234](https://github.com/stripe/stripe-cli/pull/2234) List pull requests in the release approval Slack notification",
			"- [#2228](https://github.com/stripe/stripe-cli/pull/2228) Notify #stripe-cli-dev for release approvals",
			"",
		), Summary(r))
	})

	t.Run("omits the tests line without a url", func(t *testing.T) {
		assert.NotContains(t, Summary(release()), "Tests:")
	})

	t.Run("says when there are no pull requests", func(t *testing.T) {
		assert.True(t, strings.HasSuffix(Summary(release()), "\nNo pull requests found since the previous release.\n"))
	})

	t.Run("does not cap the list", func(t *testing.T) {
		var prs []PullRequest
		for i := 1; i <= MaxPullRequests+3; i++ {
			prs = append(prs, PullRequest{Number: fmt.Sprint(i), Title: "PR"})
		}

		got := Summary(release(prs...))

		assert.Contains(t, got, fmt.Sprintf("[#%d]", MaxPullRequests+3))
		assert.NotContains(t, got, "more")
	})

	t.Run("stops titles from opening raw HTML", func(t *testing.T) {
		got := Summary(release(PullRequest{Number: "1", Title: "Handle <img src=x> & more"}))

		assert.Contains(t, got, ") Handle &lt;img src=x&gt; &amp; more\n")
	})
}
