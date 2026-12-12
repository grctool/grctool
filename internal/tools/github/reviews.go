// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

func reviewTool() *Tool {
	return &Tool{
		name:        "github-review-analyzer",
		description: "Read the pull requests of a period with their reviews and checks, and compare them with the review rules",
		cached:      true,
		properties: map[string]any{
			"analysis_period":      choiceProperty("Pull requests that were opened, closed or merged in this period", "90d", "30d", "90d", "180d", "1y"),
			"state":                choiceProperty("Only pull requests in this state", "all", "open", "closed", "merged", "all"),
			"include_security_prs": withDefault(property("boolean", "List the security-related pull requests in a section of their own"), true),
			"detailed_metrics":     withDefault(property("boolean", "Include figures for each reviewer and the time to the first review"), true),
			"check_compliance":     withDefault(property("boolean", "Compare merged pull requests with the review rules of their branch"), true),
			"max_prs":              withDefault(property("integer", "Most pull requests to read, newest change first (1 to 1000)"), 200),
		},
		run: runReviews,
	}
}

type pullRequest struct {
	Number    int        `json:"number"`
	Title     string     `json:"title"`
	State     string     `json:"state"`
	Draft     bool       `json:"draft"`
	User      account    `json:"user"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	ClosedAt  *time.Time `json:"closed_at"`
	MergedAt  *time.Time `json:"merged_at"`
	Head      struct {
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`

	mergedBy string
	reviews  []review
	checks   string
	security string
}

type review struct {
	User        account   `json:"user"`
	State       string    `json:"state"`
	SubmittedAt time.Time `json:"submitted_at"`
}

func (p *pullRequest) status() string {
	switch {
	case p.MergedAt != nil:
		return "merged"
	case p.Draft && p.State == "open":
		return "draft"
	}
	return p.State
}

// standing is the review state of each person when the pull request was merged,
// or now. A comment does not change an earlier approval. The author is left out.
func (p *pullRequest) standing() (approved, blocked []string) {
	last := map[string]string{}
	for _, one := range p.reviews {
		if one.User.Login == p.User.Login || one.State == "COMMENTED" || one.State == "PENDING" ||
			p.MergedAt != nil && one.SubmittedAt.After(*p.MergedAt) {
			continue
		}
		last[one.User.Login] = one.State
	}
	for name, state := range last {
		switch state {
		case "APPROVED":
			approved = append(approved, name)
		case "CHANGES_REQUESTED":
			blocked = append(blocked, name)
		}
	}
	slices.Sort(approved)
	slices.Sort(blocked)
	return approved, blocked
}

// firstReview is the first review by somebody else.
func (p *pullRequest) firstReview() (time.Time, bool) {
	for _, one := range p.reviews {
		if one.User.Login != p.User.Login && one.State != "PENDING" {
			return one.SubmittedAt, true
		}
	}
	return time.Time{}, false
}

var securityTitle = regexp.MustCompile(`(?i)\b(security|vulnerabilit(y|ies)|vuln|cve-\d{4}-\d+|ghsa-[a-z0-9-]+|exploit|xss|csrf|ssrf|sqli|sql injection|auth(entication|orization)?|credentials?|secrets?|encrypt(ion|ed|s)?|tls)\b`)

// securityReason says why a pull request counts as security-related.
func (p *pullRequest) securityReason() string {
	for _, label := range p.Labels {
		lower := strings.ToLower(label.Name)
		if strings.Contains(lower, "security") || strings.Contains(lower, "vulnerab") {
			return "label " + label.Name
		}
	}
	if word := securityTitle.FindString(p.Title); word != "" {
		return "title: " + word
	}
	return ""
}

func runReviews(s *session, given params) (*report, error) {
	period, err := given.choice("analysis_period", "90d", "30d", "90d", "180d", "1y")
	if err != nil {
		return nil, err
	}
	state, err := given.choice("state", "all", "open", "closed", "merged", "all")
	if err != nil {
		return nil, err
	}
	withSecurity, err := given.boolean("include_security_prs", true)
	if err != nil {
		return nil, err
	}
	withMetrics, err := given.boolean("detailed_metrics", true)
	if err != nil {
		return nil, err
	}
	withCompliance, err := given.boolean("check_compliance", true)
	if err != nil {
		return nil, err
	}
	limit, err := given.number("max_prs", 200, 1, 1000)
	if err != nil {
		return nil, err
	}
	since := s.started.AddDate(0, 0, -map[string]int{"30d": 30, "90d": 90, "180d": 180, "1y": 365}[period])

	r := newReport("GitHub pull request reviews")
	info, err := s.readRepository()
	if err != nil {
		return nil, err
	}
	r.sections += 2
	// GitHub knows no state "merged": a merged pull request is a closed one.
	asked := state
	if state == "merged" {
		asked = "closed"
	}
	var list []*pullRequest
	more := false
	err = pages(s, s.repoPath("pulls")+"?state="+asked+"&sort=updated&direction=desc", "", func(items []*pullRequest) (bool, error) {
		for _, p := range items {
			if p.UpdatedAt.Before(since) {
				return false, nil
			}
			within := !p.CreatedAt.Before(since) || p.ClosedAt != nil && !p.ClosedAt.Before(since)
			if !within || state == "merged" && p.MergedAt == nil || state == "closed" && p.MergedAt != nil {
				continue
			}
			if len(list) == limit {
				more = true
				return false, nil
			}
			list = append(list, p)
		}
		return true, nil
	})
	if err != nil {
		return nil, fmt.Errorf("the pull requests cannot be read: %w", err)
	}

	for _, p := range list {
		number := fmt.Sprint(p.Number)
		if p.reviews, err = all[review](s, s.repoPath("pulls", number, "reviews"), ""); err != nil {
			return nil, fmt.Errorf("the reviews of pull request #%d cannot be read: %w", p.Number, err)
		}
		slices.SortStableFunc(p.reviews, func(a, b review) int { return a.SubmittedAt.Compare(b.SubmittedAt) })
		if withSecurity {
			p.security = p.securityReason()
		}
		if p.MergedAt != nil {
			var detail struct {
				MergedBy *account `json:"merged_by"`
			}
			if err := s.read(s.repoPath("pulls", number), &detail); err != nil {
				return nil, fmt.Errorf("pull request #%d cannot be read: %w", p.Number, err)
			}
			if detail.MergedBy != nil {
				p.mergedBy = detail.MergedBy.Login
			}
			if withCompliance {
				if err := r.readChecks(s, p); err != nil {
					return nil, err
				}
			}
		}
	}

	var shownBranches []branch
	branchesOK := false
	if withCompliance {
		var bases []string
		for _, p := range list {
			if p.MergedAt != nil {
				bases = append(bases, p.Base.Ref)
			}
		}
		if shownBranches, _, branchesOK, err = r.branches(s, info, bases...); err != nil {
			return nil, err
		}
	}

	merged, open, closed, reviewed := 0, 0, 0, 0
	for _, p := range list {
		switch {
		case p.MergedAt != nil:
			merged++
		case p.State == "open":
			open++
		default:
			closed++
		}
		if _, ok := p.firstReview(); ok {
			reviewed++
		}
	}
	r.facts["analysis_period"] = period
	r.facts["state"] = state
	r.facts["pr_count"] = len(list)
	r.facts["merged_prs"] = merged
	r.facts["truncated"] = more

	r.heading("Summary")
	r.repository(info)
	r.line("Period: %s to %s (%s), pull requests opened, closed or merged in it", day(since), day(s.started), period)
	r.line("State asked for: %s", state)
	r.line("Pull requests read: %d (%d merged, %d open, %d closed without merging)", len(list), merged, open, closed)
	if more {
		r.line("INCOMPLETE: the limit of %d pull requests was reached and the period has more. Raise --max-prs to read them.", limit)
	}
	r.line("Reviewed by somebody other than the author: %d", reviewed)

	r.heading("Pull requests")
	rows := make([][]string, 0, len(list))
	for _, p := range list {
		approved, blocked := p.standing()
		rows = append(rows, []string{"#" + fmt.Sprint(p.Number), p.Title, nameOr(p.User.Login), p.status(), p.Base.Ref, day(p.CreatedAt),
			dayOr(p.MergedAt), p.mergedBy, joined(approved, "nobody"), joined(blocked, "-")})
	}
	r.table("No pull request matches.", []string{"Number", "Title", "Author", "State", "Into", "Opened", "Merged", "Merged by", "Approved by", "Changes asked by"}, rows)

	if withSecurity {
		r.heading("Security-related pull requests")
		r.line("A pull request is listed for a label that names security or a vulnerability, or for a security term in its title.")
		r.line("")
		rows = rows[:0]
		for _, p := range list {
			if p.security != "" {
				approved, _ := p.standing()
				rows = append(rows, []string{"#" + fmt.Sprint(p.Number), p.Title, p.status(), p.security, joined(approved, "nobody")})
			}
		}
		r.facts["security_prs"] = len(rows)
		r.table("None.", []string{"Number", "Title", "State", "Because of", "Approved by"}, rows)
	}
	if withCompliance {
		r.compliance(list, shownBranches, branchesOK)
	}
	if withMetrics {
		r.reviewers(list)
	}
	return r, nil
}

func dayOr(at *time.Time) string {
	if at == nil {
		return "-"
	}
	return day(*at)
}

// readChecks reads the results on the last commit of a merged pull request.
func (r *report) readChecks(s *session, p *pullRequest) error {
	what := fmt.Sprintf("Checks of pull request #%d", p.Number)
	runs, err := all[struct {
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	}](s, s.repoPath("commits", p.Head.SHA, "check-runs"), "check_runs")
	ok, err := r.readable(what, err)
	if err != nil {
		return err
	}
	statuses, err := all[struct {
		Context string `json:"context"`
		State   string `json:"state"`
	}](s, s.repoPath("commits", p.Head.SHA, "status"), "statuses")
	statusOK, err := r.readable("Commit statuses of pull request #"+fmt.Sprint(p.Number), err)
	if err != nil {
		return err
	}
	var failed []string
	counts := map[string]int{}
	for _, run := range runs {
		switch {
		case run.Status != "completed":
			failed = append(failed, run.Name+" ("+run.Status+")")
		case run.Conclusion != "success" && run.Conclusion != "neutral" && run.Conclusion != "skipped":
			failed = append(failed, run.Name+" ("+run.Conclusion+")")
		default:
			counts[run.Conclusion]++
		}
	}
	for _, status := range statuses {
		if status.State != "success" {
			failed = append(failed, status.Context+" ("+status.State+")")
		} else {
			counts["success"]++
		}
	}
	p.checks = checkText(failed, counts, ok && statusOK)
	return nil
}

// checkText keeps what passed apart from what was skipped or neutral.
func checkText(failed []string, counts map[string]int, complete bool) string {
	var parts []string
	if len(failed) > 0 {
		parts = append(parts, "not passed: "+strings.Join(failed, ", "))
	}
	if passed := counts["success"]; passed > 0 {
		parts = append(parts, fmt.Sprintf("%d passed", passed))
	}
	for _, kind := range []string{"skipped", "neutral"} {
		if counts[kind] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[kind], kind))
		}
	}
	switch {
	case !complete && len(parts) == 0:
		return "not readable"
	case !complete:
		parts = append(parts, "the rest is not readable")
	case len(parts) == 0:
		return "none ran"
	}
	return strings.Join(parts, "; ")
}

// compliance compares each merged pull request with the rules of its branch.
// Without all the rules it can only tell that a pull request does not comply.
func (r *report) compliance(list []*pullRequest, branches []branch, branchesOK bool) {
	r.heading("Review compliance of merged pull requests")
	r.line("A pull request meets the rule when enough people other than its author had approved it when it was merged, and nobody still asked for changes.")
	r.line("The number comes from the rules that the branch has today. Where they ask for none, one approval is expected.")
	r.line("When the rules cannot all be read, the number may be higher. A pull request with fewer approvals does not meet the rule; for any other the answer is unknown.")
	r.line("Not checked: review by code owners, whether an approver had write access, and whether the checks passed.")
	r.line("")
	var rows [][]string
	met, unknown, total := 0, 0, 0
	for _, p := range list {
		if p.MergedAt == nil {
			continue
		}
		total++
		expected, source, known, found := 1, "default", false, false
		for i := range branches {
			if branches[i].Name != p.Base.Ref {
				continue
			}
			known, found = branches[i].known(), true
			if branches[i].approvals() > 0 {
				expected, source = branches[i].approvals(), "branch rule"
			}
		}
		least := ""
		if !known {
			least = "at least "
		}
		approved, blocked := p.standing()
		verdict := "yes"
		switch {
		case len(blocked) > 0:
			verdict = "no, changes were still asked for by " + strings.Join(blocked, ", ")
		case len(approved) < expected:
			verdict = fmt.Sprintf("no, %d of %s%d approvals", len(approved), least, expected)
		case !known:
			verdict = "unknown, the rules of the branch are not readable in full"
			if branchesOK && !found {
				verdict = fmt.Sprintf("unknown, the branch %s is no longer there, nor are its rules", p.Base.Ref)
			}
			unknown++
		default:
			met++
		}
		rows = append(rows, []string{"#" + fmt.Sprint(p.Number), p.Title, joined(approved, "nobody"), fmt.Sprintf("%s%d (%s)", least, expected, source), verdict, p.checks})
	}
	if total > 0 {
		r.line("Meet the rule: %d of %d merged pull requests. Unknown: %d.", met, total, unknown)
		r.line("")
	}
	r.facts["merged_prs_meeting_rule"] = count(met, unknown == 0)
	r.facts["merged_prs_rule_unknown"] = unknown
	r.table("No pull request was merged.", []string{"Number", "Title", "Approved by", "Approvals expected", "Meets the rule", "Checks on the last commit"}, rows)
}

// reviewers writes the figures for each reviewer.
func (r *report) reviewers(list []*pullRequest) {
	type figures struct{ requests, approvals, changes, comments int }
	people := map[string]*figures{}
	var waits []time.Duration
	for _, p := range list {
		if first, ok := p.firstReview(); ok {
			waits = append(waits, first.Sub(p.CreatedAt))
		}
		seen := map[string]bool{}
		for _, one := range p.reviews {
			if one.User.Login == p.User.Login || one.State == "PENDING" {
				continue
			}
			name := nameOr(one.User.Login)
			f := people[name]
			if f == nil {
				f = &figures{}
				people[name] = f
			}
			if !seen[name] {
				seen[name] = true
				f.requests++
			}
			switch one.State {
			case "APPROVED":
				f.approvals++
			case "CHANGES_REQUESTED":
				f.changes++
			case "COMMENTED":
				f.comments++
			}
		}
	}
	r.heading("Reviewers")
	if len(waits) > 0 {
		slices.Sort(waits)
		r.line("Median time from opening to the first review: %.1f hours, over %d pull requests.", waits[len(waits)/2].Hours(), len(waits))
		r.line("")
	}
	names := make([]string, 0, len(people))
	for name := range people {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		if d := people[b].requests - people[a].requests; d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	rows := make([][]string, 0, len(names))
	for _, name := range names {
		f := people[name]
		rows = append(rows, []string{name, fmt.Sprint(f.requests), fmt.Sprint(f.approvals), fmt.Sprint(f.changes), fmt.Sprint(f.comments)})
	}
	r.table("Nobody reviewed a pull request.", []string{"Reviewer", "Pull requests", "Approvals", "Changes asked", "Comments"}, rows)
}
