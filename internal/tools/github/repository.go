// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

type account struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

type repositoryInfo struct {
	FullName      string          `json:"full_name"`
	Visibility    string          `json:"visibility"`
	Private       bool            `json:"private"`
	Archived      bool            `json:"archived"`
	DefaultBranch string          `json:"default_branch"`
	Owner         account         `json:"owner"`
	Permissions   map[string]bool `json:"permissions"`
	Analysis      map[string]struct {
		Status string `json:"status"`
	} `json:"security_and_analysis"`
}

func (i *repositoryInfo) organization() bool { return i.Owner.Type == "Organization" }

// readRepository reads the repository itself. Nothing else means anything
// without it, so a refusal ends the tool.
func (s *session) readRepository() (*repositoryInfo, error) {
	var info repositoryInfo
	if err := s.read(s.repoPath(), &info); err != nil {
		if refused, ok := refusal(err); ok {
			return nil, fmt.Errorf("the repository does not exist or the token may not read it: %w", refused)
		}
		return nil, err
	}
	if info.DefaultBranch == "" {
		return nil, fmt.Errorf("GitHub named no default branch for the repository")
	}
	return &info, nil
}

func (r *report) repository(info *repositoryInfo) {
	visibility := info.Visibility
	if visibility == "" {
		visibility = map[bool]string{true: "private", false: "public"}[info.Private]
	}
	r.line("Visibility: %s", visibility)
	r.line("Default branch: %s", info.DefaultBranch)
	r.line("Owner: %s (%s)", info.Owner.Login, info.Owner.Type)
	if info.Archived {
		r.line("The repository is archived.")
	}
}

type team struct {
	Name       string `json:"name"`
	Slug       string `json:"slug"`
	Permission string `json:"permission"`
	RoleName   string `json:"role_name"`
}

func (t team) role() string {
	if t.RoleName != "" {
		return roleName(t.RoleName)
	}
	return roleName(t.Permission)
}

// roleName gives the name GitHub shows for the API's names of two roles.
func roleName(name string) string {
	switch name {
	case "pull":
		return "read"
	case "push":
		return "write"
	}
	return name
}

func logins(accounts []account) []string {
	names := make([]string, 0, len(accounts))
	for _, a := range accounts {
		names = append(names, a.Login)
	}
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return names
}

// teamMembers reads the members of a team of the owning organization.
func (s *session) teamMembers(slug string) ([]string, error) {
	accounts, err := all[account](s, "/orgs/"+url.PathEscape(s.owner)+"/teams/"+url.PathEscape(slug)+"/members", "")
	return logins(accounts), err
}

type enabled struct {
	Enabled bool `json:"enabled"`
}

type actors struct {
	Users []account `json:"users"`
	Teams []team    `json:"teams"`
	Apps  []struct {
		Slug string `json:"slug"`
	} `json:"apps"`
}

func (a *actors) names() []string {
	names := logins(a.Users)
	for _, t := range a.Teams {
		names = append(names, "team "+t.Slug)
	}
	for _, app := range a.Apps {
		names = append(names, "app "+app.Slug)
	}
	return names
}

// protection is classic branch protection.
type protection struct {
	Reviews *struct {
		Approvals    int     `json:"required_approving_review_count"`
		DismissStale bool    `json:"dismiss_stale_reviews"`
		CodeOwners   bool    `json:"require_code_owner_reviews"`
		LastPush     bool    `json:"require_last_push_approval"`
		Bypass       *actors `json:"bypass_pull_request_allowances"`
	} `json:"required_pull_request_reviews"`
	Checks *struct {
		Strict   bool     `json:"strict"`
		Contexts []string `json:"contexts"`
		Checks   []struct {
			Context string `json:"context"`
		} `json:"checks"`
	} `json:"required_status_checks"`
	EnforceAdmins enabled `json:"enforce_admins"`
	Signatures    enabled `json:"required_signatures"`
	LinearHistory enabled `json:"required_linear_history"`
	ForcePushes   enabled `json:"allow_force_pushes"`
	Deletions     enabled `json:"allow_deletions"`
	Conversations enabled `json:"required_conversation_resolution"`
	Locked        enabled `json:"lock_branch"`
	Restrictions  *actors `json:"restrictions"`
}

func (p *protection) checkNames() []string {
	if p.Checks == nil {
		return nil
	}
	names := slices.Clone(p.Checks.Contexts)
	for _, check := range p.Checks.Checks {
		names = append(names, check.Context)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// rule is one active rule of a repository or organization ruleset.
type rule struct {
	Type       string          `json:"type"`
	Source     string          `json:"ruleset_source"`
	Parameters json.RawMessage `json:"parameters"`
}

type ruleParameters struct {
	Approvals    int  `json:"required_approving_review_count"`
	DismissStale bool `json:"dismiss_stale_reviews_on_push"`
	CodeOwners   bool `json:"require_code_owner_review"`
	LastPush     bool `json:"require_last_push_approval"`
	Checks       []struct {
		Context string `json:"context"`
	} `json:"required_status_checks"`
	Workflows []struct {
		Path string `json:"path"`
	} `json:"workflows"`
	Scanners []struct {
		Tool string `json:"tool"`
	} `json:"code_scanning_tools"`
	Deployments []string `json:"required_deployment_environments"`
}

// required names what a rule wants to have succeeded.
func (p *ruleParameters) required(kind string) []string {
	var names []string
	for _, check := range p.Checks {
		names = append(names, check.Context)
	}
	for _, w := range p.Workflows {
		names = append(names, "workflow "+w.Path)
	}
	for _, scanner := range p.Scanners {
		names = append(names, "code scanning by "+scanner.Tool)
	}
	for _, name := range p.Deployments {
		names = append(names, "deployment to "+name)
	}
	if kind == "code_quality" {
		names = append(names, "code quality")
	}
	return names
}

// branch is a branch with what protects it.
type branch struct {
	Name       string `json:"name"`
	Protected  bool   `json:"protected"`
	isDefault  bool
	classic    *protection
	classicOK  bool // classic protection could be read, also when there is none
	rules      []rule
	rulesOK    bool
	parameters []ruleParameters
}

// branches reads every branch, and the protection of the default branch and of
// each branch that GitHub marks as protected or that also names.
func (r *report) branches(s *session, info *repositoryInfo, also ...string) (shown []branch, total int, ok bool, err error) {
	list, err := all[branch](s, s.repoPath("branches"), "")
	if ok, err = r.readable("Branches", err); !ok {
		return nil, 0, false, err
	}
	for _, b := range list {
		b.isDefault = b.Name == info.DefaultBranch
		if !b.isDefault && !b.Protected && !slices.Contains(also, b.Name) {
			continue
		}
		if err := r.protect(s, &b); err != nil {
			return nil, 0, false, err
		}
		shown = append(shown, b)
	}
	slices.SortFunc(shown, func(a, b branch) int {
		if a.isDefault != b.isDefault {
			if a.isDefault {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return shown, len(list), true, nil
}

func (r *report) protect(s *session, b *branch) error {
	var classic protection
	err := s.read(s.repoPath("branches", b.Name, "protection"), &classic)
	if refused, ok := refusal(err); ok && refused.status == http.StatusNotFound && strings.Contains(strings.ToLower(refused.message), "not protected") {
		// GitHub says this only when the token may see the protection.
		r.sections++
		b.classicOK = true
	} else {
		if b.classicOK, err = r.readable("Protection of branch "+b.Name, err); err != nil {
			return err
		}
		if b.classicOK {
			b.classic = &classic
		}
	}
	rules, err := all[rule](s, s.repoPath("rules", "branches", b.Name), "")
	if b.rulesOK, err = r.readable("Rulesets of branch "+b.Name, err); err != nil {
		return err
	}
	b.rules = rules
	for _, one := range rules {
		var p ruleParameters
		if len(one.Parameters) > 0 {
			if err := json.Unmarshal(one.Parameters, &p); err != nil {
				return fmt.Errorf("the rule %s of branch %s has parameters of an unknown form: %w", one.Type, b.Name, err)
			}
		}
		b.parameters = append(b.parameters, p)
	}
	return nil
}

func (b *branch) known() bool { return b.classicOK && b.rulesOK }

func (b *branch) hasRule(kind string) bool {
	return slices.ContainsFunc(b.rules, func(r rule) bool { return r.Type == kind })
}

// approvals is the highest number of approvals that a rule asks for.
func (b *branch) approvals() int {
	count := 0
	if b.classic != nil && b.classic.Reviews != nil {
		count = b.classic.Reviews.Approvals
	}
	for _, p := range b.parameters {
		count = max(count, p.Approvals)
	}
	return count
}

func (b *branch) pullRequest() bool {
	return b.classic != nil && b.classic.Reviews != nil || b.hasRule("pull_request")
}

func (b *branch) checks() []string {
	var names []string
	if b.classic != nil {
		names = b.classic.checkNames()
	}
	for i := range b.parameters {
		names = append(names, b.parameters[i].required(b.rules[i].Type)...)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// unless answers with the value, or with "not readable" when a rule that could
// change it was refused.
func (b *branch) unless(certain bool, value string) string {
	if certain || b.known() {
		return value
	}
	return "not readable"
}

// pushLimit says who may push to the branch without a pull request.
func (b *branch) pushLimit() (text string, limited bool) {
	var limits []string
	if b.classic != nil && b.classic.Locked.Enabled {
		return "nobody, the branch is locked", true
	}
	if b.classic != nil && b.classic.Restrictions != nil {
		limits = append(limits, joined(b.classic.Restrictions.names(), "nobody"))
	}
	if b.hasRule("update") {
		limits = append(limits, "those on the bypass list of the ruleset (GitHub does not name them here)")
	}
	if len(limits) == 0 && b.pullRequest() {
		text := "nobody, a pull request is required"
		if except := b.pushExceptions(); len(except) > 0 {
			text = "a pull request is required, except for " + strings.Join(except, ", ")
		}
		limits = append(limits, text)
	}
	return joined(limits, "no limit"), len(limits) > 0
}

// pushExceptions names those who may push although a pull request is required.
func (b *branch) pushExceptions() []string {
	var except []string
	if b.classic != nil && b.classic.Reviews != nil {
		if b.hasRule("pull_request") {
			return []string{"those whom both the branch protection and the ruleset exempt"}
		}
		if b.classic.Reviews.Bypass != nil {
			except = append(except, b.classic.Reviews.Bypass.names()...)
		}
		if !b.classic.EnforceAdmins.Enabled {
			except = append(except, "administrators")
		}
		return except
	}
	return []string{"those on the bypass list of the ruleset (GitHub does not name them here)"}
}

func (b *branch) title() string {
	if b.isDefault {
		return b.Name + " (default)"
	}
	return b.Name
}

var branchHeader = []string{"Branch", "Pull request required", "Approvals", "Status checks", "Applies to admins", "Force push", "Deletion", "Direct push limited to"}

func (b *branch) row() []string {
	classic := b.classic
	if classic == nil {
		classic = &protection{}
	}
	protected := b.classic != nil || len(b.rules) > 0
	forcePush := b.classic != nil && !classic.ForcePushes.Enabled || b.hasRule("non_fast_forward") || b.hasRule("update") || classic.Locked.Enabled
	deletion := b.classic != nil && !classic.Deletions.Enabled || b.hasRule("deletion")
	admins := "no"
	switch {
	case classic.EnforceAdmins.Enabled:
		admins = "yes"
	case len(b.rules) > 0:
		admins = "rulesets: unless on their bypass list"
	case !protected:
		admins = "-"
	}
	push, limited := b.pushLimit()
	approvals, checks := fmt.Sprint(b.approvals()), joined(b.checks(), "none")
	if !b.known() {
		approvals, checks = "at least "+approvals, checks+", and maybe more"
	}
	blocked := map[bool]string{true: "blocked", false: "allowed"}
	return []string{
		b.title(), b.unless(b.pullRequest(), yesNo(b.pullRequest())), b.unless(b.approvals() > 0, approvals),
		b.unless(len(b.checks()) > 0, checks), b.unless(classic.EnforceAdmins.Enabled, admins),
		b.unless(forcePush, blocked[forcePush]), b.unless(deletion, blocked[deletion]),
		b.unless(limited, push),
	}
}

// branchDetails lists the settings that the table has no column for.
func (r *report) branchDetails(b *branch) {
	r.line("")
	r.line("### %s", b.title())
	r.line("")
	switch {
	case !b.classicOK:
		r.line("- Branch protection: %s", notReadable)
	case b.classic == nil:
		r.line("- Branch protection: none")
	default:
		p := b.classic
		r.line("- Branch protection: on")
		if p.Reviews != nil {
			r.line("- Approvals required: %d", p.Reviews.Approvals)
			r.line("- New commits dismiss approvals: %s", yesNo(p.Reviews.DismissStale))
			r.line("- Code owner review required: %s", yesNo(p.Reviews.CodeOwners))
			r.line("- Last push needs approval by another person: %s", yesNo(p.Reviews.LastPush))
			if p.Reviews.Bypass != nil {
				r.line("- May bypass the pull request: %s", joined(p.Reviews.Bypass.names(), "nobody"))
			}
		} else {
			r.line("- Pull request required: no")
		}
		if p.Checks != nil {
			r.line("- Required status checks: %s", joined(p.checkNames(), "none"))
			r.line("- Branch must be up to date: %s", yesNo(p.Checks.Strict))
		} else {
			r.line("- Required status checks: none")
		}
		r.line("- Applies to administrators: %s", yesNo(p.EnforceAdmins.Enabled))
		r.line("- Signed commits required: %s", yesNo(p.Signatures.Enabled))
		r.line("- Linear history required: %s", yesNo(p.LinearHistory.Enabled))
		r.line("- Resolved conversations required: %s", yesNo(p.Conversations.Enabled))
		r.line("- Force pushes allowed: %s", yesNo(p.ForcePushes.Enabled))
		r.line("- Deletion allowed: %s", yesNo(p.Deletions.Enabled))
		r.line("- Locked: %s", yesNo(p.Locked.Enabled))
		if p.Restrictions != nil {
			r.line("- Only these may push: %s", joined(p.Restrictions.names(), "nobody"))
		}
	}
	switch {
	case !b.rulesOK:
		r.line("- Rulesets: %s", notReadable)
	case len(b.rules) == 0:
		r.line("- Rulesets: no active rule")
	}
	for i, one := range b.rules {
		extra := ""
		switch one.Type {
		case "pull_request":
			p := b.parameters[i]
			extra = fmt.Sprintf(": %d approvals, new commits dismiss approvals: %s, code owner review: %s, last push needs approval: %s",
				p.Approvals, yesNo(p.DismissStale), yesNo(p.CodeOwners), yesNo(p.LastPush))
		case "required_status_checks", "workflows", "code_scanning", "required_deployments":
			extra = ": " + joined(b.parameters[i].required(one.Type), "none")
		case "update":
			extra = ": only those on the bypass list of the ruleset may push. GitHub does not name them here"
		}
		r.line("- Ruleset rule from %s: %s%s", one.Source, one.Type, extra)
	}
}

// branchSection writes the protection of the branches that were read.
func (r *report) branchSection(shown []branch, total int, ok, details bool) {
	r.heading("Branch protection")
	if !ok {
		r.line("%s", notReadable)
		return
	}
	r.line("%d branches in the repository. Shown: the default branch and every branch that GitHub marks as protected.", total)
	r.line("")
	rows := make([][]string, 0, len(shown))
	for i := range shown {
		rows = append(rows, shown[i].row())
	}
	r.table("The repository has no branch.", branchHeader, rows)
	if details {
		for i := range shown {
			r.branchDetails(&shown[i])
		}
	}
}

type reviewer struct {
	Type     string `json:"type"`
	Reviewer struct {
		Login string `json:"login"`
		Name  string `json:"name"`
		Slug  string `json:"slug"`
	} `json:"reviewer"`
}

type environmentRule struct {
	Type              string     `json:"type"`
	WaitTimer         int        `json:"wait_timer"`
	PreventSelfReview bool       `json:"prevent_self_review"`
	Reviewers         []reviewer `json:"reviewers"`
}

type environment struct {
	Name   string            `json:"name"`
	Rules  []environmentRule `json:"protection_rules"`
	Policy *struct {
		Protected bool `json:"protected_branches"`
		Custom    bool `json:"custom_branch_policies"`
	} `json:"deployment_branch_policy"`
	AdminBypass *bool `json:"can_admins_bypass"`

	branches   []string
	branchesOK bool
}

// environments reads the deployment environments with their branch policies.
func (r *report) environments(s *session, only string) (list []environment, ok bool, err error) {
	list, err = all[environment](s, s.repoPath("environments"), "environments")
	if ok, err = r.readable("Deployment environments", err); !ok {
		return nil, false, err
	}
	if only != "" {
		names := make([]string, 0, len(list))
		for _, e := range list {
			names = append(names, e.Name)
		}
		list = slices.DeleteFunc(list, func(e environment) bool { return !strings.EqualFold(e.Name, only) })
		if len(list) == 0 {
			return nil, false, fmt.Errorf("the repository has no environment %q; it has: %s", only, joined(names, "none"))
		}
	}
	for i := range list {
		e := &list[i]
		switch {
		case e.Policy == nil:
			e.branches, e.branchesOK = []string{"any branch or tag"}, true
		case e.Policy.Protected:
			e.branches, e.branchesOK = []string{"protected branches only"}, true
		default:
			policies, err := all[struct {
				Name string `json:"name"`
				Type string `json:"type"`
			}](s, s.repoPath("environments", e.Name, "deployment-branch-policies"), "branch_policies")
			if e.branchesOK, err = r.readable("Branch policy of environment "+e.Name, err); err != nil {
				return nil, false, err
			}
			for _, p := range policies {
				kind := p.Type
				if kind == "" {
					kind = "branch"
				}
				e.branches = append(e.branches, kind+" "+p.Name)
			}
		}
	}
	return list, true, nil
}

func (e *environment) reviewers() (users, teams []string) {
	for _, rule := range e.Rules {
		for _, one := range rule.Reviewers {
			switch {
			case one.Type == "Team" && one.Reviewer.Slug != "":
				teams = append(teams, one.Reviewer.Slug)
			case one.Type == "Team":
				teams = append(teams, one.Reviewer.Name)
			default:
				users = append(users, one.Reviewer.Login)
			}
		}
	}
	return users, teams
}

func (e *environment) reviewerNames() []string {
	users, teams := e.reviewers()
	names := slices.Clone(users)
	for _, t := range teams {
		names = append(names, "team "+t)
	}
	return names
}

func (e *environment) wait() int {
	minutes := 0
	for _, rule := range e.Rules {
		minutes = max(minutes, rule.WaitTimer)
	}
	return minutes
}

func (e *environment) selfReviewBlocked() bool {
	return slices.ContainsFunc(e.Rules, func(rule environmentRule) bool { return rule.PreventSelfReview })
}

func (e *environment) branchText() string {
	if !e.branchesOK {
		return "not readable"
	}
	return joined(e.branches, "no branch may deploy")
}

func (e *environment) adminBypass() string {
	if e.AdminBypass == nil {
		return "unknown"
	}
	return yesNo(*e.AdminBypass)
}

var environmentHeader = []string{"Environment", "Required reviewers", "Wait", "Deploys from", "Self-review blocked", "Admins may bypass"}

func (e *environment) row() []string {
	return []string{e.Name, joined(e.reviewerNames(), "none"), fmt.Sprintf("%d min", e.wait()), e.branchText(), yesNo(e.selfReviewBlocked()), e.adminBypass()}
}

func (r *report) environmentSection(list []environment, ok bool) {
	r.heading("Deployment environments")
	if !ok {
		r.line("%s", notReadable)
		return
	}
	rows := make([][]string, 0, len(list))
	for i := range list {
		rows = append(rows, list[i].row())
	}
	r.table("The repository has no deployment environment.", environmentHeader, rows)
}
