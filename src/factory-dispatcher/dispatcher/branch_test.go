package dispatcher

import "testing"

func TestBranchName(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ticket Ticket
		want   string
	}{
		{"enhancement is a feat", Ticket{Number: 1, Title: "greet.sh: add an --upper flag", Labels: []string{"enhancement", "ready-for-agent"}}, "feat/kagent-1-greet-sh-add-an-upper-flag"},
		{"bug is a bugfix", Ticket{Number: 22, Title: "Crash on empty input", Labels: []string{"bug"}}, "bugfix/kagent-22-crash-on-empty-input"},
		{"documentation is docs", Ticket{Number: 3, Title: "Explain setup", Labels: []string{"documentation"}}, "docs/kagent-3-explain-setup"},
		{"no type label is a chore", Ticket{Number: 4, Title: "Bump the linter"}, "chore/kagent-4-bump-the-linter"},
		{"bug wins over enhancement", Ticket{Number: 5, Title: "Fix it", Labels: []string{"enhancement", "bug"}}, "bugfix/kagent-5-fix-it"},
		{"punctuation and case collapse", Ticket{Number: 6, Title: "  Add *Foo*__Bar!!  "}, "chore/kagent-6-add-foo-bar"},
		{"a title with no letters keeps the number", Ticket{Number: 7, Title: "!!!"}, "chore/kagent-7"},
		{"a long title is cut on a word", Ticket{Number: 8, Title: "Replace the hand rolled retry loop in the uploader with the shared backoff helper"},
			"chore/kagent-8-replace-the-hand-rolled-retry-loop-in"},
	} {
		if got := branchName(tc.ticket); got != tc.want {
			t.Errorf("%s: branchName = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestAgentBranchFallsBackForRunsFromBeforeNamedBranches(t *testing.T) {
	if got := agentBranch(Run{TicketNumber: 9}); got != "agent/9" {
		t.Errorf("legacy branch = %q", got)
	}
	if got := agentBranch(Run{TicketNumber: 9, Branch: "feat/kagent-9-x"}); got != "feat/kagent-9-x" {
		t.Errorf("stored branch = %q", got)
	}
}
