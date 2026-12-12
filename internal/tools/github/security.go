// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

func securityTool() *Tool {
	return &Tool{
		name:        "github-security-features",
		description: "Read which security features of a repository are on, its security policy, and its branch protection",
		properties: map[string]any{
			"output_format":              formatProperty(),
			"include_policy_analysis":    withDefault(property("boolean", "Include the security policy file (SECURITY.md)"), true),
			"include_compliance_mapping": withDefault(property("boolean", "List the SOC 2 criteria each feature relates to"), false),
		},
		run: runSecurity,
	}
}

type feature struct {
	name     string
	state    string // on, off or unreadable
	detail   string
	criteria []string
}

const (
	stateOn         = "enabled"
	stateOff        = "disabled"
	stateUnreadable = "not readable"
)

// disabledMessage tells whether GitHub says that a feature is off. It also
// answers 404 or 403 when the token lacks a permission, which says nothing
// about the feature.
func disabledMessage(refused *apiError) bool {
	message := strings.ToLower(refused.message)
	for _, part := range []string{"disabled", "must be enabled", "not enabled", "no analysis found"} {
		if strings.Contains(message, part) {
			return true
		}
	}
	return false
}

// feature reads one feature. A refusal means off only when GitHub says so, or
// when off reports that this status is how GitHub says it.
func (r *report) feature(name string, err error, off func(*apiError) bool, criteria ...string) (*feature, error) {
	if refused, ok := refusal(err); ok && (disabledMessage(refused) || off != nil && off(refused)) {
		r.sections++
		return &feature{name: name, state: stateOff, criteria: criteria, detail: refused.message}, nil
	}
	ok, err := r.readable(name, err)
	if err != nil {
		return nil, err
	}
	if !ok {
		return &feature{name: name, state: stateUnreadable, criteria: criteria}, nil
	}
	return &feature{name: name, state: stateOn, criteria: criteria}, nil
}

// securityFeatures reads every feature that GitHub reports on.
func (r *report) securityFeatures(s *session, info *repositoryInfo) ([]*feature, error) {
	var list []*feature
	// GitHub shows the analysis settings only to a token with admin access. The
	// permissions alone are those of the person, who may hold a weaker token.
	admin := info.Permissions["admin"] && len(info.Analysis) > 0
	notFoundMeansOff := func(refused *apiError) bool { return admin && refused.status == http.StatusNotFound }

	alerts, err := r.feature("Dependabot alerts", s.exists(s.repoPath("vulnerability-alerts")), notFoundMeansOff, "CC7.1")
	if err != nil {
		return nil, err
	}
	list = append(list, alerts)

	var fixes struct {
		Enabled *bool `json:"enabled"`
		Paused  bool  `json:"paused"`
	}
	err = s.read(s.repoPath("automated-security-fixes"), &fixes)
	updates, err := r.feature("Dependabot security updates", err, notFoundMeansOff, "CC7.1", "CC7.4")
	if err != nil {
		return nil, err
	}
	if updates.state == stateOn {
		switch {
		case fixes.Enabled == nil:
			return nil, fmt.Errorf("GitHub did not say whether Dependabot security updates are on")
		case !*fixes.Enabled:
			updates.state = stateOff
		case fixes.Paused:
			updates.detail = "paused by GitHub because the repository is inactive"
		}
	}
	list = append(list, updates)

	// These come with the repository, and only for a token with admin access.
	for _, one := range []struct {
		key, name string
		criteria  []string
	}{
		{"secret_scanning", "Secret scanning", []string{"CC6.1", "CC7.1"}},
		{"secret_scanning_push_protection", "Secret scanning push protection", []string{"CC6.1", "CC8.1"}},
	} {
		r.sections++
		f := &feature{name: one.name, criteria: one.criteria}
		switch info.Analysis[one.key].Status {
		case "enabled":
			f.state = stateOn
		case "disabled":
			f.state = stateOff
		default:
			f.state = stateUnreadable
			r.unread = append(r.unread, one.name+": GitHub leaves it out of the repository settings for this token (it needs admin access)")
		}
		list = append(list, f)
	}

	var setup struct {
		State     string   `json:"state"`
		Languages []string `json:"languages"`
	}
	var alertsList []struct {
		Number int `json:"number"`
	}
	scanning, err := r.feature("Code scanning", s.read(s.repoPath("code-scanning", "alerts")+"?per_page=1", &alertsList), nil, "CC7.1", "CC8.1")
	if err != nil {
		return nil, err
	}
	if scanning.state == stateOn {
		// How it was set up is an addition; not seeing it changes nothing.
		err := s.read(s.repoPath("code-scanning", "default-setup"), &setup)
		if _, refused := refusal(err); err != nil && !refused {
			return nil, fmt.Errorf("Code scanning setup: %w", err)
		}
		switch setup.State {
		case "configured":
			scanning.detail = "default setup: " + joined(setup.Languages, "no language")
		case "not-configured":
			scanning.detail = "results come from a workflow or another tool"
		}
	}
	list = append(list, scanning)

	graph, err := r.feature("Dependency graph", s.exists(s.repoPath("dependency-graph", "sbom")), nil, "CC7.1")
	if err != nil {
		return nil, err
	}
	list = append(list, graph)

	var reporting struct {
		Enabled *bool `json:"enabled"`
	}
	private, err := r.feature("Private vulnerability reporting", s.read(s.repoPath("private-vulnerability-reporting"), &reporting), nil, "CC7.3")
	if err != nil {
		return nil, err
	}
	if private.state == stateOn && (reporting.Enabled == nil || !*reporting.Enabled) {
		if reporting.Enabled == nil {
			return nil, fmt.Errorf("GitHub did not say whether private vulnerability reporting is on")
		}
		private.state = stateOff
	}
	return append(list, private), nil
}

func featureCounts(list []*feature) string {
	counts := map[string]int{}
	for _, f := range list {
		counts[f.state]++
	}
	return fmt.Sprintf("%d enabled, %d disabled, %d not readable", counts[stateOn], counts[stateOff], counts[stateUnreadable])
}

func (r *report) featureSection(list []*feature) {
	r.heading("Security features")
	rows := make([][]string, 0, len(list))
	for _, f := range list {
		rows = append(rows, []string{f.name, f.state, f.detail})
	}
	r.table("", []string{"Feature", "State", "Detail"}, rows)
}

type advisory struct {
	ID       string `json:"ghsa_id"`
	State    string `json:"state"`
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
}

// policy is the security policy of the repository.
type policy struct {
	path     string
	changed  time.Time
	author   string
	headings []string
	contacts []string
	size     int
}

var (
	policyHeading = regexp.MustCompile(`(?m)^#{1,6}[ \t]+(.+?)[ \t]*#*$`)
	policyContact = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}|https?://[^\s)>\]]+`)
)

// readPolicy looks where GitHub looks for a security policy.
func (r *report) readPolicy(s *session) (found *policy, ok bool, err error) {
	for _, path := range []string{".github/SECURITY.md", "SECURITY.md", "docs/SECURITY.md"} {
		got, err := s.get(s.filePath(path), rawAccept)
		if absent, err := s.absent(err); err != nil {
			return nil, false, err
		} else if absent {
			continue
		}
		if ok, err = r.readable("Security policy", err); !ok {
			return nil, false, err
		}
		text := string(got.Body)
		found = &policy{path: path, size: len(got.Body), contacts: policyContact.FindAllString(text, -1)}
		for _, match := range policyHeading.FindAllStringSubmatch(text, -1) {
			found.headings = append(found.headings, match[1])
		}
		slices.Sort(found.contacts)
		found.contacts = slices.Compact(found.contacts)
		found.changed, found.author, err = r.lastChange(s, path)
		return found, true, err
	}
	r.sections++
	return nil, true, nil
}

// filePath is the contents path of a file on the default branch.
func (s *session) filePath(path string) string {
	return s.repoPath(append([]string{"contents"}, strings.Split(path, "/")...)...)
}

type commit struct {
	SHA    string   `json:"sha"`
	Author *account `json:"author"`
	Commit struct {
		Message string `json:"message"`
		Author  struct {
			Name string `json:"name"`
		} `json:"author"`
		Committer struct {
			Date time.Time `json:"date"`
		} `json:"committer"`
	} `json:"commit"`
}

func (c *commit) who() string {
	if c.Author != nil && c.Author.Login != "" {
		return c.Author.Login
	}
	return c.Commit.Author.Name
}

// lastChange reads the last commit that changed a file.
func (r *report) lastChange(s *session, path string) (time.Time, string, error) {
	var list []commit
	err := s.read(s.repoPath("commits")+"?per_page=1&path="+url.QueryEscape(path), &list)
	ok, err := r.readable("Last change of "+path, err)
	if !ok || err != nil || len(list) == 0 {
		return time.Time{}, "", err
	}
	return list[0].Commit.Committer.Date, list[0].who(), nil
}

func runSecurity(s *session, given params) (*report, error) {
	format, err := given.choice("output_format", "detailed", "detailed", "matrix", "summary")
	if err != nil {
		return nil, err
	}
	withPolicy, err := given.boolean("include_policy_analysis", true)
	if err != nil {
		return nil, err
	}
	withMapping, err := given.boolean("include_compliance_mapping", false)
	if err != nil {
		return nil, err
	}
	r := newReport("GitHub security features")
	info, err := s.readRepository()
	if err != nil {
		return nil, err
	}
	r.sections++
	features, err := r.securityFeatures(s, info)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(features, func(f *feature) bool { return f.state != stateUnreadable }) {
		return nil, fmt.Errorf("no security feature can be read with this token: %s", strings.Join(r.unread, "; "))
	}
	advisories, err := all[advisory](s, s.repoPath("security-advisories"), "")
	advisoriesOK, err := r.readable("Security advisories", err)
	if err != nil {
		return nil, err
	}
	var found *policy
	policyOK := false
	if withPolicy {
		if found, policyOK, err = r.readPolicy(s); err != nil {
			return nil, err
		}
	}
	shown, total, branchesOK, err := r.branches(s, info)
	if err != nil {
		return nil, err
	}

	r.facts["output_format"] = format
	for key, state := range map[string]string{"enabled_features": stateOn, "disabled_features": stateOff, "not_readable_features": stateUnreadable} {
		names := []string{}
		for _, f := range features {
			if f.state == state {
				names = append(names, f.name)
			}
		}
		r.facts[key] = names
	}

	if format != "matrix" {
		r.heading("Summary")
		r.repository(info)
		r.line("Security features: %s", featureCounts(features))
		seen := ""
		if advisoriesOK {
			seen = " that this token can see"
		}
		r.line("Security advisories: %s%s", countOr(len(advisories), advisoriesOK), seen)
		if withPolicy {
			text := "none"
			if !policyOK {
				text = "not readable"
			} else if found != nil {
				text = found.path
			}
			r.line("Security policy: %s", text)
		}
		r.line("Protected branches: %s", protectedText(shown, branchesOK))
	}
	if format != "summary" {
		r.featureSection(features)
		r.heading("Security advisories")
		if !advisoriesOK {
			r.line("%s", notReadable)
		} else {
			rows := make([][]string, 0, len(advisories))
			for _, a := range advisories {
				rows = append(rows, []string{a.ID, a.State, a.Severity, a.Summary})
			}
			r.table("The repository has no security advisory that this token can see.", []string{"Advisory", "State", "Severity", "Summary"}, rows)
		}
		if withPolicy {
			r.heading("Security policy")
			switch {
			case !policyOK:
				r.line("%s", notReadable)
			case found == nil:
				r.line("The repository has no SECURITY.md in .github, its root or docs. A policy that the organization shares is not read.")
			default:
				r.line("- File: %s (%d bytes)", found.path, found.size)
				r.line("- Last changed: %s by %s", day(found.changed), nameOr(found.author))
				r.line("- Sections: %s", joined(found.headings, "none"))
				r.line("- Contacts named: %s", joined(found.contacts, "none"))
			}
		}
		r.branchSection(shown, total, branchesOK, format == "detailed")
	}
	if withMapping {
		r.heading("SOC 2 criteria")
		r.line("The criteria each feature can support. Whether a control is met is for you and the auditor to judge.")
		r.line("")
		rows := make([][]string, 0, len(features)+1)
		for _, f := range features {
			rows = append(rows, []string{f.name, f.state, strings.Join(f.criteria, ", ")})
		}
		state := stateUnreadable
		if branchesOK {
			state = protectedCount(shown) + " protected"
		}
		rows = append(rows, []string{"Branch protection", state, "CC6.1, CC8.1"})
		r.table("", []string{"Feature", "State", "Criteria"}, rows)
	}
	return r, nil
}

func nameOr(name string) string {
	if name == "" {
		return "unknown"
	}
	return name
}
