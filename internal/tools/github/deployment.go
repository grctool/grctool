// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"fmt"
	"slices"
)

func deploymentTool() *Tool {
	return &Tool{
		name:        "github-deployment-access",
		description: "Read the deployment environments of a repository, who must approve a deployment, and the branch rules behind them",
		properties: map[string]any{
			"environment":          property("string", "Only this environment"),
			"output_format":        formatProperty(),
			"include_branch_rules": withDefault(property("boolean", "Include the protection of the default and protected branches"), true),
		},
		run: runDeployment,
	}
}

func runDeployment(s *session, given params) (*report, error) {
	format, err := given.choice("output_format", "detailed", "detailed", "matrix", "summary")
	if err != nil {
		return nil, err
	}
	only, err := given.text("environment", "")
	if err != nil {
		return nil, err
	}
	withBranches, err := given.boolean("include_branch_rules", true)
	if err != nil {
		return nil, err
	}
	r := newReport("GitHub deployment access")
	info, err := s.readRepository()
	if err != nil {
		return nil, err
	}
	r.sections++
	list, ok, err := r.environments(s, only)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("the deployment environments cannot be read: %s", r.unread[len(r.unread)-1])
	}

	members := map[string]string{}
	reviewed, waiting, limited := 0, 0, 0
	for i := range list {
		e := &list[i]
		users, teams := e.reviewers()
		if len(users)+len(teams) > 0 {
			reviewed++
		}
		if e.wait() > 0 {
			waiting++
		}
		if e.Policy != nil {
			limited++
		}
		for _, slug := range teams {
			if _, done := members[slug]; done {
				continue
			}
			names, err := s.teamMembers(slug)
			readable, err := r.readable("Members of team "+slug, err)
			if err != nil {
				return nil, err
			}
			members[slug] = "not readable"
			if readable {
				members[slug] = joined(names, "none")
			}
		}
	}
	var shown []branch
	total, branchesOK := 0, false
	if withBranches {
		if shown, total, branchesOK, err = r.branches(s, info); err != nil {
			return nil, err
		}
	}

	r.facts["output_format"] = format
	r.facts["environments"] = len(list)
	r.facts["environments_with_reviewers"] = reviewed

	if format != "matrix" {
		r.heading("Summary")
		r.repository(info)
		if only != "" {
			r.line("Only the environment %s was asked for.", list[0].Name)
		}
		r.line("Deployment environments: %d", len(list))
		r.line("With required reviewers: %d", reviewed)
		r.line("With a wait timer: %d", waiting)
		r.line("Limited to some branches: %d", limited)
		if withBranches && branchesOK {
			r.line("Protected branches: %s", protectedCount(shown))
		}
	}
	if format == "summary" {
		return r, nil
	}
	r.environmentSection(list, true)

	r.heading("Who may approve deployments")
	var rows [][]string
	for i := range list {
		e := &list[i]
		users, teams := e.reviewers()
		for _, user := range users {
			rows = append(rows, []string{e.Name, user, "user", "-"})
		}
		for _, slug := range teams {
			rows = append(rows, []string{e.Name, slug, "team", members[slug]})
		}
		if len(users)+len(teams) == 0 {
			rows = append(rows, []string{e.Name, "no approval is required", "-", "-"})
		}
	}
	r.table("The repository has no deployment environment.", []string{"Environment", "Reviewer", "Type", "Team members"}, rows)

	if format == "detailed" {
		for i := range list {
			e := &list[i]
			r.line("")
			r.line("### %s", e.Name)
			r.line("")
			if len(e.Rules) == 0 {
				r.line("- Protection rules: none")
			}
			kinds := make([]string, 0, len(e.Rules))
			for _, rule := range e.Rules {
				kinds = append(kinds, rule.Type)
			}
			if len(kinds) > 0 {
				slices.Sort(kinds)
				r.line("- Protection rules: %s", joined(kinds, "none"))
			}
			r.line("- Required reviewers: %s", joined(e.reviewerNames(), "none"))
			r.line("- Wait timer: %d minutes", e.wait())
			r.line("- Deploys from: %s", e.branchText())
			r.line("- The person who starts a deployment may not approve it: %s", yesNo(e.selfReviewBlocked()))
			r.line("- Administrators may bypass the rules: %s", e.adminBypass())
		}
	}
	if withBranches {
		r.branchSection(shown, total, branchesOK, format == "detailed")
	}
	return r, nil
}
