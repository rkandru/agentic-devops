package dispatcher

import (
	"fmt"
	"strings"
)

// maxSlug bounds the title-derived part of a branch name.
const maxSlug = 40

// branchName names the branch a Ticket's work goes on: <type>/kagent-<n>-<slug>,
// for example feat/kagent-1-add-upper-flag. The type comes from the Ticket's
// labels, the number keeps the name unique, and `kagent` marks it as the
// factory's so branch rules and clean-ups can tell it from a human's.
func branchName(t Ticket) string {
	name := fmt.Sprintf("%s/kagent-%d", branchType(t), t.Number)
	if slug := slugify(t.Title, maxSlug); slug != "" {
		name += "-" + slug
	}
	return name
}

func branchType(t Ticket) string {
	switch {
	case t.HasLabel("bug"):
		return "bugfix"
	case t.HasLabel("enhancement"):
		return "feat"
	case t.HasLabel("documentation"):
		return "docs"
	}
	return "chore"
}

// slugify lowercases s to letters, digits and single dashes, cut at max
// characters on a word boundary where it can.
func slugify(s string, max int) string {
	var b strings.Builder
	dash := true // swallows leading separators
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.TrimRight(b.String(), "-")
	if len(slug) > max {
		slug = slug[:max]
		if i := strings.LastIndexByte(slug, '-'); i > max/2 {
			slug = slug[:i]
		}
		slug = strings.TrimRight(slug, "-")
	}
	return slug
}

// agentBranch is the branch a Run's work is on. Runs from before branches were
// named after their Ticket have none stored, and used agent/<n>.
func agentBranch(run Run) string {
	if run.Branch != "" {
		return run.Branch
	}
	return fmt.Sprintf("agent/%d", run.TicketNumber)
}
