// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
)

func permissionsTool() *Tool {
	return &Tool{
		name:        "github-permissions",
		description: "Read who has access to a repository: collaborators, teams, branch protection, environments and security settings",
		cached:      true,
		properties: map[string]any{
			"output_format":       formatProperty(),
			"include_org_members": withDefault(property("boolean", "Include the members of the organization that owns the repository"), true),
		},
		run: runPermissions,
	}
}

type collaborator struct {
	account
	RoleName    string          `json:"role_name"`
	Permissions map[string]bool `json:"permissions"`
}

func (c collaborator) role() string {
	if c.RoleName != "" {
		return roleName(c.RoleName)
	}
	for _, name := range []string{"admin", "maintain", "push", "triage", "pull"} {
		if c.Permissions[name] {
			return roleName(name)
		}
	}
	return "not stated by GitHub"
}

func runPermissions(s *session, given params) (*report, error) {
	format, err := given.choice("output_format", "detailed", "detailed", "matrix", "summary")
	if err != nil {
		return nil, err
	}
	withMembers, err := given.boolean("include_org_members", true)
	if err != nil {
		return nil, err
	}
	r := newReport("GitHub repository access")
	info, err := s.readRepository()
	if err != nil {
		return nil, err
	}
	r.sections++

	// The collaborators are what this tool is for: without them there is no
	// evidence to give.
	people, err := all[collaborator](s, s.repoPath("collaborators"), "")
	if err != nil {
		return nil, fmt.Errorf("the collaborators cannot be read (this needs push access to the repository): %w", err)
	}
	r.sections++
	direct, err := all[collaborator](s, s.repoPath("collaborators")+"?affiliation=direct", "")
	directOK, err := r.readable("Direct collaborators", err)
	if err != nil {
		return nil, err
	}
	isDirect := map[string]bool{}
	for _, c := range direct {
		isDirect[c.Login] = true
	}
	slices.SortFunc(people, func(a, b collaborator) int {
		return strings.Compare(strings.ToLower(a.Login), strings.ToLower(b.Login))
	})

	var teams []team
	members := map[string][]string{}
	teamsOK := true
	if info.organization() {
		teams, err = all[team](s, s.repoPath("teams"), "")
		if teamsOK, err = r.readable("Teams", err); err != nil {
			return nil, err
		}
		for _, t := range teams {
			names, err := s.teamMembers(t.Slug)
			ok, err := r.readable("Members of team "+t.Slug, err)
			if err != nil {
				return nil, err
			}
			if ok {
				members[t.Slug] = append([]string{}, names...)
			}
		}
	}

	shown, total, branchesOK, err := r.branches(s, info)
	if err != nil {
		return nil, err
	}
	environments, environmentsOK, err := r.environments(s, "")
	if err != nil {
		return nil, err
	}
	features, err := r.securityFeatures(s, info)
	if err != nil {
		return nil, err
	}

	var orgAdmins, orgMembers []string
	membersOK := false
	if withMembers && info.organization() {
		path := "/orgs/" + url.PathEscape(s.owner) + "/members?role="
		var admins, others []account
		admins, err = all[account](s, path+"admin", "")
		if err == nil {
			others, err = all[account](s, path+"member", "")
		}
		if membersOK, err = r.readable("Organization members", err); err != nil {
			return nil, err
		}
		orgAdmins, orgMembers = logins(admins), logins(others)
	}

	r.facts["output_format"] = format
	r.facts["collaborators"] = len(people)
	r.facts["teams"] = count(len(teams), teamsOK)
	r.facts["environments"] = count(len(environments), environmentsOK)

	roles := map[string]int{}
	for _, c := range people {
		roles[c.role()]++
	}
	if format != "matrix" {
		r.heading("Summary")
		r.repository(info)
		r.line("People with access: %d%s", len(people), roleCounts(roles))
		r.line("Teams with access: %s", countOr(len(teams), teamsOK))
		r.line("Branches: %s", countOr(total, branchesOK))
		r.line("Protected branches: %s", protectedText(shown, branchesOK))
		r.line("Deployment environments: %s", countOr(len(environments), environmentsOK))
		r.line("Security features: %s", featureCounts(features))
		if withMembers && info.organization() {
			seen := ""
			if membersOK {
				seen = " that this token can see"
			}
			r.line("Organization members: %s%s", countOr(len(orgAdmins)+len(orgMembers), membersOK), seen)
		}
	}
	if format == "summary" {
		return r, nil
	}

	r.heading("People with access")
	rows := make([][]string, 0, len(people))
	for _, c := range people {
		how := "not readable"
		if directOK {
			how = "through a team or the organization"
			if isDirect[c.Login] {
				how = "direct"
			}
		}
		var through []string
		for _, t := range teams {
			if slices.Contains(members[t.Slug], c.Login) {
				through = append(through, t.Slug)
			}
		}
		if !teamsOK || len(members) < len(teams) {
			through = append(through, "not readable in full")
		}
		rows = append(rows, []string{c.Login, c.Type, c.role(), how, joined(through, "-")})
	}
	r.table("Nobody has access.", []string{"Login", "Type", "Role", "Access", "Teams"}, rows)

	r.heading("Teams")
	switch {
	case !info.organization():
		r.line("%s is a user account, which has no teams.", info.Owner.Login)
	case !teamsOK:
		r.line("%s", notReadable)
	default:
		rows = rows[:0]
		for _, t := range teams {
			names, ok := members[t.Slug]
			list := "not readable"
			if ok {
				list = joined(names, "none")
			}
			rows = append(rows, []string{t.Name, t.Slug, t.role(), list})
		}
		r.table("No team has access.", []string{"Team", "Slug", "Role", "Members"}, rows)
	}

	r.branchSection(shown, total, branchesOK, format == "detailed")
	r.environmentSection(environments, environmentsOK)
	r.featureSection(features)

	if withMembers {
		r.heading("Organization members")
		switch {
		case !info.organization():
			r.line("%s is a user account, not an organization.", info.Owner.Login)
		case !membersOK:
			r.line("%s", notReadable)
		default:
			r.line("The members of %s that this token can see. GitHub shows private members only to other members.", info.Owner.Login)
			r.line("")
			r.line("- Owners: %s", joined(orgAdmins, "none"))
			r.line("- Members: %s", joined(orgMembers, "none"))
		}
	}
	return r, nil
}

func countOr(count int, ok bool) string {
	if !ok {
		return "not readable"
	}
	return fmt.Sprint(count)
}

func roleCounts(roles map[string]int) string {
	if len(roles) == 0 {
		return ""
	}
	names := make([]string, 0, len(roles))
	for name := range roles {
		names = append(names, name)
	}
	slices.Sort(names)
	for i, name := range names {
		names[i] = fmt.Sprintf("%s: %d", name, roles[name])
	}
	return " (" + strings.Join(names, ", ") + ")"
}

func protectedText(shown []branch, ok bool) string {
	if !ok {
		return "not readable"
	}
	return protectedCount(shown)
}

func protectedCount(shown []branch) string {
	protected, unknown := 0, 0
	for _, b := range shown {
		switch {
		case b.Protected || b.classic != nil || len(b.rules) > 0:
			protected++
		case !b.known():
			unknown++
		}
	}
	if unknown > 0 {
		return fmt.Sprintf("%d, and %d whose protection is not readable", protected, unknown)
	}
	return fmt.Sprint(protected)
}
