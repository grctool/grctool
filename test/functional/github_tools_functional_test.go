// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fakeGitHubToken = "fixture-token-not-a-real-one"

// githubFixture is a GitHub API on 127.0.0.1. The program reaches it through
// GRCTOOL_GITHUB_API_URL, so these tests also run on macOS.
type githubFixture struct {
	t    *testing.T
	dir  string
	url  string
	mu   sync.Mutex
	gets map[string]any // path, with the query when it matters, to an answer
	seen []string
}

// refuse is an answer other than 200.
type refuse struct {
	status  int
	message string
}

// raw is the content of a file.
type raw string

func ago(days int) string {
	return time.Now().AddDate(0, 0, -days).UTC().Format(time.RFC3339)
}

type object = map[string]any
type list = []any

func newGitHubFixture(t *testing.T) *githubFixture {
	t.Helper()
	f := &githubFixture{t: t, dir: t.TempDir(), gets: map[string]any{}}
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	f.url = server.URL
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, ".grctool.yaml"), fmt.Appendf(nil, `
storage:
  data_dir: %q
evidence:
  tools:
    github:
      enabled: true
      repository: configured/elsewhere
      rate_limit: 60000
`, filepath.Join(f.dir, "data")), 0o600))

	repo := "/repos/acme/app"
	f.gets[repo] = object{
		"full_name": "acme/app", "visibility": "private", "private": true, "default_branch": "main",
		"owner": object{"login": "acme", "type": "Organization"}, "permissions": object{"admin": true},
		"security_and_analysis": object{"secret_scanning": object{"status": "enabled"}, "secret_scanning_push_protection": object{"status": "disabled"}},
	}
	f.gets[repo+"/collaborators"] = list{
		object{"login": "alice", "type": "User", "role_name": "admin"},
		object{"login": "bob", "type": "User", "role_name": "write"},
	}
	f.gets[repo+"/collaborators?affiliation=direct"] = list{object{"login": "alice", "type": "User", "role_name": "admin"}}
	f.gets[repo+"/teams"] = list{object{"name": "Platform Team", "slug": "platform", "permission": "push"}}
	f.gets["/orgs/acme/teams/platform/members"] = list{object{"login": "bob"}}
	f.gets["/orgs/acme/members?role=admin"] = list{object{"login": "olivia-owner"}}
	f.gets["/orgs/acme/members?role=member"] = list{object{"login": "bob"}}
	f.gets[repo+"/branches"] = list{
		object{"name": "main", "protected": true}, object{"name": "release/1", "protected": true}, object{"name": "wip", "protected": false},
	}
	f.gets[repo+"/branches/main/protection"] = object{
		"required_pull_request_reviews": object{"required_approving_review_count": 2, "require_code_owner_reviews": true},
		"required_status_checks":        object{"strict": true, "contexts": list{"unit-tests"}},
		"enforce_admins":                object{"enabled": true},
		"restrictions":                  object{"users": list{object{"login": "release-bot"}}, "teams": list{}, "apps": list{}},
	}
	f.gets[repo+"/branches/release%2F1/protection"] = refuse{404, "Branch not protected"}
	f.gets[repo+"/rules/branches/main"] = list{}
	f.gets[repo+"/rules/branches/release%2F1"] = list{
		object{"type": "pull_request", "ruleset_source": "acme", "parameters": object{"required_approving_review_count": 1}},
		object{"type": "non_fast_forward", "ruleset_source": "acme"},
	}
	f.gets[repo+"/environments"] = object{"total_count": 2, "environments": list{
		object{"name": "production", "can_admins_bypass": false,
			"deployment_branch_policy": object{"protected_branches": false, "custom_branch_policies": true},
			"protection_rules": list{
				object{"type": "wait_timer", "wait_timer": 15},
				object{"type": "required_reviewers", "prevent_self_review": true, "reviewers": list{
					object{"type": "User", "reviewer": object{"login": "carol"}},
					object{"type": "Team", "reviewer": object{"name": "Platform Team", "slug": "platform"}},
				}},
			}},
		object{"name": "staging", "protection_rules": list{}},
	}}
	f.gets[repo+"/environments/production/deployment-branch-policies"] = object{"branch_policies": list{object{"name": "release/*"}}}
	f.gets[repo+"/vulnerability-alerts"] = refuse{204, ""}
	f.gets[repo+"/automated-security-fixes"] = object{"enabled": false, "paused": false}
	f.gets[repo+"/code-scanning/alerts"] = list{object{"number": 1}}
	f.gets[repo+"/code-scanning/default-setup"] = object{"state": "configured", "languages": list{"go"}}
	f.gets[repo+"/dependency-graph/sbom"] = object{"sbom": object{}}
	f.gets[repo+"/private-vulnerability-reporting"] = object{"enabled": true}
	f.gets[repo+"/security-advisories"] = list{object{"ghsa_id": "GHSA-aaaa-bbbb-cccc", "state": "published", "severity": "high", "summary": "Path traversal in export"}}
	f.gets[repo+"/contents"] = list{object{"type": "dir", "path": ".github"}}
	f.gets[repo+"/contents/SECURITY.md"] = raw("# Security Policy\n\n## Reporting a vulnerability\n\nWrite to security@acme.example.\n")
	commit := list{object{"sha": "0123456789abcdef", "author": object{"login": "dave"}, "commit": object{"message": "Rotate the signing key\n\nmore", "committer": object{"date": "2026-01-02T03:04:05Z"}}, "html_url": "https://github.example/c/1"}}
	f.gets[repo+"/commits"] = commit
	f.gets[repo+"/contents/.github/workflows"] = list{
		object{"type": "file", "path": ".github/workflows/ci.yml"},
		object{"type": "file", "path": ".github/workflows/deploy.yaml"},
		object{"type": "file", "path": ".github/workflows/README.md"},
	}
	f.gets[repo+"/contents/.github/workflows/ci.yml"] = raw(`name: Build and scan
on:
  push:
    branches: [main]
permissions:
  contents: read
jobs:
  scan:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Vulnerability scan
        run: govulncheck ./...
      - name: Image scan
        run: trivy image app
        continue-on-error: true
`)
	f.gets[repo+"/contents/.github/workflows/deploy.yaml"] = raw(`name: Ship it
on: workflow_dispatch
jobs:
  to-prod:
    runs-on: ubuntu-latest
    environment: production
    steps:
      - run: ./deploy.sh
        env: {KEY: "${{ secrets.PROD_KEY }}"}
`)
	f.gets[repo+"/contents/.github/dependabot.yml"] = raw("version: 2\nupdates:\n  - package-ecosystem: gomod\n    schedule: {interval: weekly}\n")

	pull := func(number int, title, author, state string, merged bool, labels ...any) object {
		p := object{"number": number, "title": title, "state": state, "user": object{"login": author}, "created_at": ago(10), "updated_at": ago(number),
			"head": object{"sha": fmt.Sprintf("head%d", number)}, "base": object{"ref": "main"}, "labels": append(list{}, labels...)}
		if state == "closed" {
			p["closed_at"] = ago(5)
		}
		if merged {
			p["merged_at"] = ago(5)
			f.gets[fmt.Sprintf("%s/pulls/%d", repo, number)] = object{"merged_by": object{"login": "alice"}}
		}
		f.gets[fmt.Sprintf("%s/pulls/%d/reviews", repo, number)] = list{}
		f.gets[fmt.Sprintf("%s/commits/head%d/check-runs", repo, number)] = object{"check_runs": list{object{"name": "unit-tests", "status": "completed", "conclusion": "success"}}}
		f.gets[fmt.Sprintf("%s/commits/head%d/status", repo, number)] = object{"statuses": list{}}
		return p
	}
	review := func(login, state string, days int) object {
		return object{"user": object{"login": login}, "state": state, "submitted_at": ago(days)}
	}
	pulls := list{
		pull(1, "Add the export page", "bob", "closed", true),
		pull(2, "Bump the parser", "bob", "closed", true, object{"name": "security"}),
		pull(3, "Try a new theme", "erin", "open", false),
		pull(4, "Drop this idea", "erin", "closed", false),
	}
	f.gets[repo+"/pulls/1/reviews"] = list{review("alice", "APPROVED", 8), review("carol", "APPROVED", 7)}
	f.gets[repo+"/pulls/2/reviews"] = list{review("alice", "APPROVED", 8), review("carol", "CHANGES_REQUESTED", 7), review("late", "APPROVED", 1)}
	f.gets[repo+"/commits/head2/check-runs"] = object{"check_runs": list{object{"name": "lint", "status": "completed", "conclusion": "failure"}}}
	f.gets[repo+"/pulls?state=all"] = pulls
	f.gets[repo+"/pulls?state=open"] = pulls[2:3]
	f.gets[repo+"/pulls?state=closed"] = list{pulls[0], pulls[1], pulls[3]}

	f.gets["/search/commits"] = object{"total_count": 1, "items": commit}
	f.gets["/search/code"] = object{"total_count": 1, "items": list{object{"path": ".github/workflows/ci.yml", "html_url": "https://github.example/ci"}}}
	issue := func(number int, title string) object {
		return object{"total_count": 1, "items": list{object{"number": number, "title": title, "state": "open", "body": "The body of " + title, "user": object{"login": "frank"},
			"created_at": "2026-02-03T00:00:00Z", "labels": list{object{"name": "soc2"}}, "html_url": fmt.Sprintf("https://github.example/%d", number)}}}
	}
	f.gets["/search/issues is:issue"] = issue(71, "Review access quarterly")
	f.gets["/search/issues is:pr"] = issue(72, "Encrypt the backups")
	return f
}

func (f *githubFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, r.URL.EscapedPath()+"?"+r.URL.RawQuery)
	if r.Header.Get("Authorization") != "Bearer "+fakeGitHubToken {
		f.answer(w, r, refuse{401, "Bad credentials"})
		return
	}
	path := r.URL.EscapedPath()
	// The most specific entry wins: one with a query, then the path alone.
	for _, key := range []string{"affiliation", "role", "state"} {
		if value := r.URL.Query().Get(key); value != "" {
			if found, ok := f.gets[path+"?"+key+"="+value]; ok {
				f.answer(w, r, found)
				return
			}
		}
	}
	for _, scope := range []string{"is:issue", "is:pr"} {
		if found, ok := f.gets[path+" "+scope]; ok && strings.Contains(r.URL.Query().Get("q"), scope) {
			f.answer(w, r, found)
			return
		}
	}
	if found, ok := f.gets[path]; ok {
		f.answer(w, r, found)
		return
	}
	f.answer(w, r, refuse{404, "Not Found"})
}

func (f *githubFixture) answer(w http.ResponseWriter, r *http.Request, value any) {
	switch value := value.(type) {
	case refuse:
		w.WriteHeader(value.status)
		if value.status != http.StatusNoContent {
			_ = json.NewEncoder(w).Encode(object{"message": value.message})
		}
	case raw:
		assert.Contains(f.t, r.Header.Get("Accept"), "raw")
		_, _ = fmt.Fprint(w, string(value))
	case list: // in pages, as GitHub sends them
		size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if size == 0 {
			size = 30
		}
		start := min(max(page-1, 0)*size, len(value))
		end := min(start+size, len(value))
		if end < len(value) {
			w.Header().Set("Link", fmt.Sprintf(`<%s%s?page=%d>; rel="next"`, f.url, r.URL.Path, max(page, 1)+1))
		}
		_ = json.NewEncoder(w).Encode(append(list{}, value[start:end]...))
	default:
		_ = json.NewEncoder(w).Encode(value)
	}
}

func (f *githubFixture) requested() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.seen, "\n")
}

// run runs a tool command. It returns the evidence, or the output of a failure.
func (f *githubFixture) run(args ...string) (string, error) {
	f.t.Helper()
	cmd := evidenceDownloadCommand(f.t, f.dir)
	cmd.Args = append([]string{cmd.Args[0], "--config", filepath.Join(f.dir, ".grctool.yaml"), "tool"}, args...)
	cmd.Env = append(cmd.Env, "GRCTOOL_GITHUB_API_URL="+f.url, "GITHUB_TOKEN="+fakeGitHubToken, "PATH="+f.dir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	assert.NotContains(f.t, string(out)+stderr.String(), fakeGitHubToken)
	if err != nil {
		return string(out) + stderr.String(), err
	}
	var envelope struct {
		OK   bool `json:"ok"`
		Data struct {
			Source struct {
				Content string `json:"content"`
			} `json:"evidence_source"`
		} `json:"data"`
	}
	require.NoError(f.t, json.Unmarshal(out, &envelope), "%s", out)
	require.True(f.t, envelope.OK, "%s", out)
	return envelope.Data.Source.Content, nil
}

func (f *githubFixture) evidence(args ...string) string {
	f.t.Helper()
	content, err := f.run(args...)
	require.NoError(f.t, err, "%s", content)
	return content
}

func assertAll(t *testing.T, content string, want ...string) {
	t.Helper()
	for _, text := range want {
		assert.Contains(t, content, text)
	}
}

func assertNone(t *testing.T, content string, unwanted ...string) {
	t.Helper()
	for _, text := range unwanted {
		assert.NotContains(t, content, text)
	}
}

func TestGitHubPermissions_NamesWhoHasAccess(t *testing.T) {
	f := newGitHubFixture(t)
	content := f.evidence("github-permissions", "--repository", "acme/app")
	assertAll(t, content, "Repository: acme/app",
		"| alice | User | admin | direct | - |",
		"| bob | User | write | through a team or the organization | platform |",
		"| Platform Team | platform | write | bob |",
		"| main (default) | yes | 2 | unit-tests | yes | blocked | blocked | release-bot |",
		"Ruleset rule from acme: pull_request: 1 approvals",
		"| production | carol, team platform | 15 min | branch release/* | yes | no |",
		"| Secret scanning | enabled |", "| Secret scanning push protection | disabled |",
		"Owners: olivia-owner")
	assertNone(t, content, "wip", "Not readable\n", "configured/elsewhere")

	matrix := f.evidence("github-permissions", "--repository", "acme/app", "--output-format", "matrix", "--include-org-members=false")
	assertAll(t, matrix, "| alice |")
	assertNone(t, matrix, "## Summary", "olivia-owner", "Signed commits")
	summary := f.evidence("github-permissions", "--repository", "acme/app", "--output-format", "summary")
	assertAll(t, summary, "People with access: 2 (admin: 1, write: 1)")
	assertNone(t, summary, "alice")
}

func TestGitHubTools_ReadEveryPage(t *testing.T) {
	f := newGitHubFixture(t)
	people := list{}
	for i := range 250 {
		people = append(people, object{"login": fmt.Sprintf("person-%03d", i), "type": "User", "role_name": "read"})
	}
	f.gets["/repos/acme/app/collaborators"] = people
	content := f.evidence("github-permissions", "--repository", "acme/app", "--use-cache=false")
	assertAll(t, content, "People with access: 250", "person-000", "person-100", "person-249")
}

func TestGitHubTools_SayWhatIsNotReadable(t *testing.T) {
	f := newGitHubFixture(t)
	repo := "/repos/acme/app"
	f.gets[repo].(object)["permissions"] = object{"push": true}
	delete(f.gets[repo].(object), "security_and_analysis")
	for _, path := range []string{"/teams", "/branches/main/protection", "/rules/branches/main", "/environments", "/vulnerability-alerts", "/code-scanning/alerts", "/security-advisories"} {
		f.gets[repo+path] = refuse{403, "Resource not accessible"}
	}
	delete(f.gets, "/orgs/acme/members?role=admin")

	content := f.evidence("github-permissions", "--repository", "acme/app")
	assertAll(t, content, "## Not readable", "This report is incomplete",
		"- Teams: GitHub answered 403: Resource not accessible",
		"- Protection of branch main: GitHub answered 403", "- Deployment environments: GitHub answered 403",
		"- Organization members: GitHub answered 404", "Teams with access: not readable",
		"| main (default) | not readable | not readable | not readable | not readable |", "| not readable in full |",
		"| Dependabot alerts | not readable |", "| Secret scanning | not readable |")
	assertNone(t, content, "No team has access", "has no deployment environment")

	security := f.evidence("github-security-features", "--repository", "acme/app")
	assertAll(t, security, "Security advisories: not readable", "| Code scanning | not readable |")

	out, err := f.run("github-deployment-access", "--repository", "acme/app")
	require.Error(t, err)
	assertAll(t, out, "deployment environments cannot be read", "403")
}

func TestGitHubTools_FailedRequestIsNoEvidence(t *testing.T) {
	commands := [][]string{{"github-permissions"}, {"github-deployment-access"}, {"github-security-features"}, {"github-workflow-analyzer"},
		{"github-review-analyzer"}, {"github-searcher", "--query", "security"}}
	later := []string{"/collaborators", "/environments", "/vulnerability-alerts", "/contents/.github/workflows/ci.yml", "/pulls/1/reviews", "/search/code"}
	for i, command := range commands {
		t.Run(command[0], func(t *testing.T) {
			for _, bad := range []refuse{{404, "Not Found"}, {401, "Bad credentials"}} {
				f := newGitHubFixture(t)
				f.gets["/repos/acme/app"] = bad
				out, err := f.run(append(command, "--repository", "acme/app")...)
				require.Error(t, err, "%s", out)
				assertAll(t, out, strconv.Itoa(bad.status))
				assertNone(t, out, `"ok": true`)
			}
			f := newGitHubFixture(t)
			path := "/repos/acme/app" + later[i]
			if strings.HasPrefix(later[i], "/search") {
				path = later[i]
			}
			f.gets[path] = refuse{422, "Broken"}
			out, err := f.run(append(command, "--repository", "acme/app")...)
			require.Error(t, err, "%s", out)
			assertAll(t, out, "422: Broken")
		})
	}
}

func TestGitHubTools_NeedATokenAndARepository(t *testing.T) {
	f := newGitHubFixture(t)
	out, err := f.run("github-workflow-analyzer")
	require.Error(t, err)
	assertAll(t, out, "configured/elsewhere") // the configured repository, which the fixture does not know

	cmd := evidenceDownloadCommand(t, f.dir)
	cmd.Args = []string{cmd.Args[0], "--config", filepath.Join(f.dir, ".grctool.yaml"), "tool", "github-permissions", "--repository", "acme/app"}
	cmd.Env = append(cmd.Env, "GRCTOOL_GITHUB_API_URL="+f.url, "GITHUB_TOKEN=", "GH_TOKEN=", "PATH="+f.dir)
	text, err := cmd.CombinedOutput()
	require.Error(t, err)
	assertAll(t, string(text), "no GitHub token", "GITHUB_TOKEN")

	cmd = evidenceDownloadCommand(t, f.dir)
	cmd.Args = []string{cmd.Args[0], "--config", filepath.Join(f.dir, ".grctool.yaml"), "tool", "github-permissions", "--repository", "acme/app"}
	cmd.Env = append(cmd.Env, "GRCTOOL_GITHUB_API_URL=https://api.example.com", "GITHUB_TOKEN="+fakeGitHubToken, "PATH="+f.dir)
	text, err = cmd.CombinedOutput()
	require.Error(t, err)
	assertAll(t, string(text), "accepts only a loopback address")
}

func TestGitHubDeploymentAccess_NamesApprovers(t *testing.T) {
	f := newGitHubFixture(t)
	content := f.evidence("github-deployment-access", "--repository", "acme/app")
	assertAll(t, content, "| production | carol | user | - |", "| production | platform | team | bob |",
		"| staging | no approval is required |", "Wait timer: 15 minutes", "| main (default) | yes | 2 |")
	one := f.evidence("github-deployment-access", "--repository", "acme/app", "--environment", "staging", "--include-branch-rules=false")
	assertAll(t, one, "staging")
	assertNone(t, one, "carol", "Branch protection")
	out, err := f.run("github-deployment-access", "--repository", "acme/app", "--environment", "qa")
	require.Error(t, err)
	assertAll(t, out, "production, staging")
}

func TestGitHubSecurityFeatures_NamesStates(t *testing.T) {
	f := newGitHubFixture(t)
	content := f.evidence("github-security-features", "--repository", "acme/app", "--include-compliance-mapping")
	assertAll(t, content, "| Dependabot alerts | enabled |", "| Dependabot security updates | disabled |", "| Code scanning | enabled | default setup: go |",
		"| Private vulnerability reporting | enabled |", "GHSA-aaaa-bbbb-cccc", "File: SECURITY.md", "2026-01-02 by dave", "security@acme.example",
		"Reporting a vulnerability", "SOC 2 criteria", "| main (default) | yes | 2 |")
	bare := f.evidence("github-security-features", "--repository", "acme/app", "--include-policy-analysis=false", "--include-compliance-mapping=false")
	assertNone(t, bare, "SECURITY.md", "SOC 2 criteria")

	// An administrator who gets 404 knows that alerts are off.
	f.gets["/repos/acme/app/vulnerability-alerts"] = refuse{404, "Vulnerability alerts are disabled."}
	f.gets["/repos/acme/app/code-scanning/alerts"] = refuse{404, "no analysis found"}
	off := f.evidence("github-security-features", "--repository", "acme/app")
	assertAll(t, off, "| Dependabot alerts | disabled |", "| Code scanning | disabled |")
}

func TestGitHubWorkflowAnalyzer_NamesWorkflows(t *testing.T) {
	f := newGitHubFixture(t)
	content := f.evidence("github-workflow-analyzer", "--repository", "acme/app")
	assertAll(t, content, "| Build and scan | .github/workflows/ci.yml | push (branches: main) |",
		"| govulncheck | .github/workflows/ci.yml | scan | Vulnerability scan | yes |",
		"| Trivy | .github/workflows/ci.yml | scan | Image scan | no, errors are ignored |",
		"actions/checkout@v4", "PROD_KEY", "gomod weekly",
		"| .github/workflows/deploy.yaml | to-prod | production | workflow_dispatch | - | carol, team platform |",
		"| main (default) | yes | 2 |")
	assertNone(t, content, "README.md", "run: govulncheck")

	security := f.evidence("github-workflow-analyzer", "--repository", "acme/app", "--analysis-type", "security", "--check-branch-protection=false", "--include-content")
	assertAll(t, security, "run: govulncheck")
	assertNone(t, security, "Deployment jobs", "Branch protection")
	assertNone(t, f.evidence("github-workflow-analyzer", "--repository", "acme/app", "--analysis-type", "deployment"), "Security scans")

	filtered := f.evidence("github-workflow-analyzer", "--repository", "acme/app", "--filter-workflows", "*ship*")
	assertAll(t, filtered, "Ship it")
	assertNone(t, filtered, "Build and scan")
	assertAll(t, f.evidence("github-workflow-analyzer", "--repository", "acme/app", "--filter-workflows", "nothing"), "No workflow matches. The files are: .github/workflows/ci.yml")

	delete(f.gets, "/repos/acme/app/contents/.github/workflows")
	none := f.evidence("github-workflow-analyzer", "--repository", "acme/app", "--use-cache=false")
	assertAll(t, none, "has no folder .github/workflows (GitHub answered 404")
}

func TestGitHubReviewAnalyzer_NamesReviews(t *testing.T) {
	f := newGitHubFixture(t)
	content := f.evidence("github-review-analyzer", "--repository", "acme/app")
	assertAll(t, content, "4 (2 merged, 1 open, 1 closed without merging)",
		"| #1 | Add the export page | alice, carol | 2 (branch rule) | yes | 1 passed |",
		"| #2 | Bump the parser | alice | 2 (branch rule) | no, changes were still asked for by carol | not passed: lint (failure) |",
		"| #2 | Bump the parser | merged | label security | alice |", "Meet the rule: 1 of 2",
		"| alice | 2 | 2 | 0 | 0 |")
	merged := f.evidence("github-review-analyzer", "--repository", "acme/app", "--state", "merged", "--include-security-prs=false", "--detailed-metrics=false", "--check-compliance=false")
	assertAll(t, merged, "Add the export page")
	assertNone(t, merged, "Try a new theme", "Drop this idea", "Security-related", "## Reviewers", "compliance")
	assertNone(t, f.evidence("github-review-analyzer", "--repository", "acme/app", "--state", "open"), "Add the export page")
	assertAll(t, f.evidence("github-review-analyzer", "--repository", "acme/app", "--max-prs", "1"), "INCOMPLETE: the limit of 1 pull requests")
	out, err := f.run("github-review-analyzer", "--repository", "acme/app", "--max-prs", "1001")
	require.Error(t, err, "%s", out)
	old := f.gets["/repos/acme/app/pulls?state=all"].(list)[2].(object)
	old["created_at"], old["updated_at"] = ago(100), ago(60)
	assertNone(t, f.evidence("github-review-analyzer", "--repository", "acme/app", "--analysis-period", "30d", "--use-cache=false"), "Try a new theme")
}

func TestGitHubSearcher_NamesResults(t *testing.T) {
	f := newGitHubFixture(t)
	content := f.evidence("github-searcher", "--repository", "acme/app", "--query", "signing key")
	assertAll(t, content, "| 0123456789 | 2026-01-02 | dave | Rotate the signing key |", ".github/workflows/ci.yml", "Review access quarterly", "Encrypt the backups")
	assertAll(t, f.requested(), "repo%3Aacme%2Fapp+signing+key")

	issues := f.evidence("github-searcher", "--repository", "acme/app", "--query", "access", "--search-type", "issue", "--since", "2026-01-01", "--labels", "soc2", "--labels", "q 1")
	assertAll(t, issues, "#71")
	assertNone(t, issues, "#72", "Commits")
	assertAll(t, f.requested(), "created%3A%3E%3D2026-01-01", "label%3A%22soc2%22+label%3A%22q+1%22")
	limited := f.evidence("github-searcher", "--repository", "acme/app", "--query", "access", "--limit", "1")
	assertAll(t, limited, "Rotate the signing key")
	assertNone(t, limited, "#71", "#72")
	for _, limit := range []string{"0", "501"} {
		_, err := f.run("github-searcher", "--query", "x", "--limit", limit)
		assert.Error(t, err)
	}
	f.gets["/search/code"] = refuse{403, "No code search"}
	assertAll(t, f.evidence("github-searcher", "--repository", "acme/app", "--query", "another"), "Workflow files: not readable", "No code search")
	out, err := f.run("github-searcher", "--repository", "acme/app", "--query", "third", "--search-type", "workflow")
	require.Error(t, err)
	assertAll(t, out, "No code search")
}

// The cache answers a second run, and --use-cache=false reads again.
func TestGitHubTools_UseCache(t *testing.T) {
	f := newGitHubFixture(t)
	args := []string{"github-permissions", "--repository", "acme/app"}
	f.evidence(args...)
	first := f.requested()
	assertAll(t, f.evidence(args...), "came from the 30 minute cache")
	// Only the answer 404 for the branch without protection is asked for again.
	again := strings.TrimSpace(strings.TrimPrefix(f.requested(), first))
	assert.Equal(t, "/repos/acme/app/branches/release%2F1/protection?", again)
	assertNone(t, f.evidence(append(args, "--use-cache=false")...), "30 minute cache")
	assert.Greater(t, len(f.requested()), 2*len(first))
}

// Evidence that an earlier version stored without data does not pass.
func TestEvidence_RecognizesStoredPlaceholder(t *testing.T) {
	_, dir, window := uploadFixture(t, map[string]string{"github-permissions.md": "Detailed permissions report"})
	quarter := filepath.Base(window)
	out, err := evidenceDownloadCommand(t, dir, "review", "ET-0001", "--window", quarter).CombinedOutput()
	require.NoError(t, err, "%s", out)
	assertAll(t, string(out), "github-permissions.md: this file holds no evidence", "collect it again")
	out, _ = evidenceDownloadCommand(t, dir, "evaluate", "ET-0001", "--window", quarter).CombinedOutput()
	assertAll(t, string(out), "this file holds no evidence", "FAIL")
}
