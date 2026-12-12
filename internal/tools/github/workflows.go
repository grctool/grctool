// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

func workflowTool() *Tool {
	return &Tool{
		name:        "github-workflow-analyzer",
		description: "Read the GitHub Actions workflows of a repository: security scans, deployments, approvals, token permissions and action pinning",
		cached:      true,
		properties: map[string]any{
			"analysis_type": choiceProperty("security: scans, token permissions and action pinning; deployment: jobs that deploy and their environments; approval: required reviewers and branch rules; full: all of them",
				"full", "security", "deployment", "approval", "full"),
			"include_content":         withDefault(property("boolean", "Add the content of each workflow file"), false),
			"filter_workflows":        listProperty("Only workflows whose name, file name or path matches one of these patterns, such as *deploy*"),
			"check_branch_protection": withDefault(property("boolean", "Include the protection of the default and protected branches"), true),
		},
		run: runWorkflows,
	}
}

type workflowStep struct {
	name, uses, run string
	continueOnError bool
}

type workflowJob struct {
	id, name    string
	runsOn      string
	environment string
	uses        string // a reusable workflow
	needs       []string
	permissions string
	steps       []workflowStep
}

type workflow struct {
	path, name  string
	triggers    []string
	permissions string
	jobs        []workflowJob
	secrets     []string
	content     string
	problem     string // why the file could not be understood
	changed     time.Time
	author      string
}

// securityTools are the scanners that a step can run, by a part of the action
// name or of the command.
var securityTools = []struct{ name, pattern string }{
	{"CodeQL", `codeql`}, {"Dependency review", `dependency-review-action`}, {"Trivy", `\btrivy\b`},
	{"Snyk", `\bsnyk\b`}, {"Semgrep", `\bsemgrep\b`}, {"Gitleaks", `\bgitleaks\b`}, {"TruffleHog", `\btrufflehog\b`},
	{"gosec", `\bgosec\b`}, {"govulncheck", `\bgovulncheck\b`}, {"OpenSSF Scorecard", `ossf/scorecard`},
	{"Grype", `\bgrype\b|anchore/scan-action`}, {"Checkov", `\bcheckov\b`}, {"tfsec", `\btfsec\b`}, {"KICS", `\bkics\b`},
	{"Bandit", `\bbandit\b`}, {"pip-audit", `\bpip-audit\b`}, {"npm audit", `\b(npm|pnpm|yarn)( npm)? audit\b`},
	{"cargo audit", `\bcargo audit\b`}, {"OSV-Scanner", `\bosv-scanner\b`}, {"SonarQube", `sonarqube|sonarcloud|sonarsource/`},
	{"zizmor", `\bzizmor\b`}, {"OWASP Dependency-Check", `dependency-check`}, {"Brakeman", `\bbrakeman\b`},
}

var securityPatterns = func() []*regexp.Regexp {
	list := make([]*regexp.Regexp, len(securityTools))
	for i, tool := range securityTools {
		list[i] = regexp.MustCompile(`(?i)` + tool.pattern)
	}
	return list
}()

var (
	secretName = regexp.MustCompile(`\bsecrets\.([A-Za-z_][A-Za-z0-9_]*)`)
	fullCommit = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	deployWord = regexp.MustCompile(`(?i)(^|[^a-z])(deploy|deployment|release|publish|rollout)([^a-z]|$)`)
)

// parseWorkflow reads what the reports need from a workflow file.
func parseWorkflow(file, content string) workflow {
	w := workflow{path: file, name: path.Base(file), content: content}
	var root map[string]any
	if err := yaml.Unmarshal([]byte(content), &root); err != nil {
		w.problem = oneLine(err.Error())
		return w
	}
	jobs, ok := root["jobs"].(map[string]any)
	if !ok {
		w.problem = "the file has no jobs"
		return w
	}
	if name, ok := root["name"].(string); ok && name != "" {
		w.name = name
	}
	w.triggers = triggers(root["on"])
	w.permissions = permissionText(root["permissions"])
	for _, match := range secretName.FindAllStringSubmatch(content, -1) {
		w.secrets = append(w.secrets, match[1])
	}
	slices.Sort(w.secrets)
	w.secrets = slices.Compact(w.secrets)
	ids := make([]string, 0, len(jobs))
	for id := range jobs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		raw, ok := jobs[id].(map[string]any)
		if !ok {
			w.problem = "job " + id + " is not a mapping"
			continue
		}
		job := workflowJob{id: id, name: scalar(raw["name"]), uses: scalar(raw["uses"]), permissions: permissionText(raw["permissions"]), needs: texts(raw["needs"])}
		if job.name == "" {
			job.name = id
		}
		switch on := raw["runs-on"].(type) {
		case map[string]any:
			job.runsOn = strings.Join(append(texts(on["group"]), texts(on["labels"])...), ", ")
		default:
			job.runsOn = strings.Join(texts(on), ", ")
		}
		job.environment = scalar(raw["environment"])
		if env, ok := raw["environment"].(map[string]any); ok {
			job.environment = scalar(env["name"])
		}
		steps, _ := raw["steps"].([]any)
		for _, item := range steps {
			step, ok := item.(map[string]any)
			if !ok {
				continue
			}
			ignore := scalar(step["continue-on-error"])
			job.steps = append(job.steps, workflowStep{
				name: scalar(step["name"]), uses: scalar(step["uses"]), run: scalar(step["run"]),
				continueOnError: ignore != "" && ignore != "false" || scalar(raw["continue-on-error"]) == "true",
			})
		}
		w.jobs = append(w.jobs, job)
	}
	return w
}

func scalar(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case bool, int, float64:
		return fmt.Sprint(value)
	}
	return ""
}

func texts(value any) []string {
	if list, ok := value.([]any); ok {
		out := make([]string, 0, len(list))
		for _, item := range list {
			out = append(out, scalar(item))
		}
		return out
	}
	if text := scalar(value); text != "" {
		return []string{text}
	}
	return nil
}

// triggers names each event, with its branches or schedule.
func triggers(value any) []string {
	events, ok := value.(map[string]any)
	if !ok {
		return texts(value)
	}
	var list []string
	for event, settings := range events {
		text := event
		switch settings := settings.(type) {
		case map[string]any:
			for _, key := range []string{"branches", "branches-ignore", "tags"} {
				if names := texts(settings[key]); len(names) > 0 {
					text += " (" + key + ": " + strings.Join(names, " ") + ")"
				}
			}
		case []any: // schedule
			for _, item := range settings {
				if entry, ok := item.(map[string]any); ok {
					text += " (" + scalar(entry["cron"]) + ")"
				}
			}
		}
		list = append(list, text)
	}
	slices.Sort(list)
	return list
}

func permissionText(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case map[string]any:
		if len(value) == 0 {
			return "none"
		}
		list := make([]string, 0, len(value))
		for scope, level := range value {
			list = append(list, scope+": "+scalar(level))
		}
		slices.Sort(list)
		return strings.Join(list, ", ")
	}
	return ""
}

// scans names the security tools a step runs.
func (s workflowStep) scans() []string {
	var names []string
	for i, pattern := range securityPatterns {
		if pattern.MatchString(s.uses) || pattern.MatchString(s.run) {
			names = append(names, securityTools[i].name)
		}
	}
	return names
}

// unpinned reports an action that is not fixed to a full commit.
func unpinned(uses string) bool {
	if uses == "" || strings.HasPrefix(uses, "./") || strings.HasPrefix(uses, "docker://") && strings.Contains(uses, "@sha256:") {
		return false
	}
	_, ref, _ := strings.Cut(uses, "@")
	return !fullCommit.MatchString(ref)
}

func (j *workflowJob) deploys() bool {
	return j.environment != "" || deployWord.MatchString(j.id) || deployWord.MatchString(j.name)
}

// matcher turns name patterns into a test on a workflow. Case is ignored.
func matcher(patterns []string) (func(*workflow) bool, error) {
	if len(patterns) == 0 {
		return func(*workflow) bool { return true }, nil
	}
	var expressions []*regexp.Regexp
	for _, pattern := range patterns {
		if strings.TrimSpace(pattern) == "" {
			return nil, fmt.Errorf("filter_workflows holds an empty pattern")
		}
		quoted := strings.NewReplacer(`\*`, ".*", `\?`, ".").Replace(regexp.QuoteMeta(pattern))
		expression, err := regexp.Compile(`(?is)^` + quoted + `$`)
		if err != nil {
			return nil, fmt.Errorf("filter_workflows: %w", err)
		}
		expressions = append(expressions, expression)
	}
	return func(w *workflow) bool {
		return slices.ContainsFunc(expressions, func(e *regexp.Regexp) bool {
			return e.MatchString(w.name) || e.MatchString(path.Base(w.path)) || e.MatchString(w.path)
		})
	}, nil
}

type contentEntry struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

func runWorkflows(s *session, given params) (*report, error) {
	kind, err := given.choice("analysis_type", "full", "security", "deployment", "approval", "full")
	if err != nil {
		return nil, err
	}
	withContent, err := given.boolean("include_content", false)
	if err != nil {
		return nil, err
	}
	patterns, err := given.list("filter_workflows")
	if err != nil {
		return nil, err
	}
	matches, err := matcher(patterns)
	if err != nil {
		return nil, err
	}
	withBranches, err := given.boolean("check_branch_protection", true)
	if err != nil {
		return nil, err
	}
	wants := func(one string) bool { return kind == "full" || kind == one }

	r := newReport("GitHub Actions workflows")
	info, err := s.readRepository()
	if err != nil {
		return nil, err
	}
	r.sections += 2
	var entries []contentEntry
	missing := ""
	if err := s.read(s.filePath(".github/workflows"), &entries); err != nil {
		refused, ok := refusal(err)
		if !ok || refused.status != http.StatusNotFound {
			return nil, fmt.Errorf("the workflow files cannot be read: %w", err)
		}
		missing = fmt.Sprintf("The branch %s has no folder .github/workflows (%v).", info.DefaultBranch, refused)
	}
	var shown []workflow
	var others []string
	total := 0
	for _, entry := range entries {
		extension := strings.ToLower(path.Ext(entry.Path))
		if entry.Type != "file" || extension != ".yml" && extension != ".yaml" {
			continue
		}
		total++
		got, err := s.get(s.filePath(entry.Path), rawAccept)
		if ok, err := r.readable("Workflow file "+entry.Path, err); err != nil {
			return nil, err
		} else if !ok {
			continue
		}
		w := parseWorkflow(entry.Path, string(got.Body))
		if !matches(&w) {
			others = append(others, entry.Path)
			continue
		}
		if w.changed, w.author, err = r.lastChange(s, entry.Path); err != nil {
			return nil, err
		}
		shown = append(shown, w)
	}
	if total > 0 && len(shown)+len(others) == 0 {
		return nil, fmt.Errorf("none of the %d workflow files can be read: %s", total, strings.Join(r.unread, "; "))
	}

	r.facts["analysis_type"] = kind
	r.facts["workflow_count"] = len(shown)

	r.heading("Summary")
	r.repository(info)
	r.line("Analysis: %s", kind)
	r.line("Workflow files: %d", total)
	if missing != "" {
		r.line("%s", missing)
	}
	if len(patterns) > 0 {
		r.line("Filter: %s", strings.Join(patterns, ", "))
		r.line("Workflows that match the filter: %d", len(shown))
		if len(shown) == 0 && total > 0 {
			r.line("No workflow matches. The files are: %s", strings.Join(others, ", "))
		}
	}

	r.heading("Workflows")
	rows := make([][]string, 0, len(shown))
	for _, w := range shown {
		rows = append(rows, []string{w.name, w.path, joined(w.triggers, "not stated"), fmt.Sprint(len(w.jobs)), day(w.changed), nameOr(w.author)})
	}
	r.table("No workflow to show.", []string{"Workflow", "File", "Runs on", "Jobs", "Last changed", "By"}, rows)
	for _, w := range shown {
		if w.problem != "" {
			r.line("")
			r.line("%s could not be analyzed: %s. It is missing from the sections below.", w.path, w.problem)
		}
	}

	if wants("security") {
		if err := r.workflowSecurity(s, shown); err != nil {
			return nil, err
		}
	}
	if wants("deployment") || wants("approval") {
		if err := r.workflowDeployment(s, shown, wants("deployment"), wants("approval")); err != nil {
			return nil, err
		}
	}
	if withBranches {
		branches, count, ok, err := r.branches(s, info)
		if err != nil {
			return nil, err
		}
		r.branchSection(branches, count, ok, true)
	}
	if withContent {
		r.heading("Workflow files")
		for _, w := range shown {
			fence := "```"
			for strings.Contains(w.content, fence) {
				fence += "`"
			}
			r.line("### %s\n\n%syaml\n%s\n%s\n", w.path, fence, strings.TrimRight(w.content, "\n"), fence)
		}
	}
	return r, nil
}

func (r *report) workflowSecurity(s *session, shown []workflow) error {
	r.heading("Security scans")
	var rows [][]string
	for _, w := range shown {
		for _, job := range w.jobs {
			for _, step := range job.steps {
				for _, tool := range step.scans() {
					fails := "yes"
					if step.continueOnError {
						fails = "no, errors are ignored"
					}
					what := step.name
					if what == "" {
						what = step.uses
					}
					rows = append(rows, []string{tool, w.path, job.name, what, fails})
				}
			}
		}
	}
	r.facts["security_scans"] = len(rows)
	r.table("No step runs a security tool that GRCTool knows.", []string{"Tool", "File", "Job", "Step", "Can fail the job"}, rows)

	found := ""
	for _, file := range []string{".github/dependabot.yml", ".github/dependabot.yaml"} {
		got, err := s.get(s.filePath(file), rawAccept)
		if refused, is := refusal(err); is && refused.status == http.StatusNotFound {
			continue
		}
		ok, err := r.readable("Dependabot configuration", err)
		if err != nil {
			return err
		}
		if !ok {
			found = notReadable
			break
		}
		var settings struct {
			Updates []struct {
				Ecosystem string `yaml:"package-ecosystem"`
				Schedule  struct {
					Interval string `yaml:"interval"`
				} `yaml:"schedule"`
			} `yaml:"updates"`
		}
		if err := yaml.Unmarshal(got.Body, &settings); err != nil {
			found = file + " could not be understood: " + oneLine(err.Error())
			break
		}
		var updates []string
		for _, u := range settings.Updates {
			updates = append(updates, u.Ecosystem+" "+u.Schedule.Interval)
		}
		found = fmt.Sprintf("%s (%s)", file, joined(updates, "no update"))
		break
	}
	if found == "" {
		found = "no .github/dependabot.yml"
	}
	r.line("")
	r.line("Dependabot configuration: %s", found)

	r.heading("Token permissions")
	rows = nil
	for _, w := range shown {
		if w.problem != "" {
			continue
		}
		own := w.permissions
		if own == "" {
			own = "not set, so the repository default applies"
		}
		rows = append(rows, []string{w.path, "workflow", own})
		for _, job := range w.jobs {
			if job.permissions != "" {
				rows = append(rows, []string{w.path, job.name, job.permissions})
			}
		}
	}
	r.table("No workflow to show.", []string{"File", "Level", "Permissions"}, rows)

	r.heading("Points to check")
	count := 0
	point := func(format string, args ...any) { count++; r.line("- "+format, args...) }
	for _, w := range shown {
		var loose []string
		for _, job := range w.jobs {
			if unpinned(job.uses) {
				loose = append(loose, job.uses)
			}
			for _, step := range job.steps {
				if unpinned(step.uses) {
					loose = append(loose, step.uses)
				}
			}
		}
		slices.Sort(loose)
		if loose = slices.Compact(loose); len(loose) > 0 {
			point("%s uses actions that are not fixed to a commit: %s", w.path, strings.Join(loose, ", "))
		}
		if slices.ContainsFunc(w.triggers, func(t string) bool { return strings.HasPrefix(t, "pull_request_target") }) {
			point("%s runs on pull_request_target, which has access to secrets for pull requests from forks", w.path)
		}
		if w.permissions == "write-all" {
			point("%s gives its token write access to everything", w.path)
		}
		if len(w.secrets) > 0 {
			point("%s uses these secrets (names only): %s", w.path, strings.Join(w.secrets, ", "))
		}
	}
	if count == 0 {
		r.line("None of the checks found anything: unpinned actions, pull_request_target, write-all tokens, secrets in use.")
	}
	return nil
}

func (r *report) workflowDeployment(s *session, shown []workflow, jobs, approvals bool) error {
	list, ok, err := r.environments(s, "")
	if err != nil {
		return err
	}
	protecting := map[string]*environment{}
	for i := range list {
		protecting[strings.ToLower(list[i].Name)] = &list[i]
	}
	if jobs {
		r.heading("Deployment jobs")
		var rows [][]string
		for _, w := range shown {
			for _, job := range w.jobs {
				if !job.deploys() {
					continue
				}
				approval := "no environment, so none"
				switch e := protecting[strings.ToLower(job.environment)]; {
				case job.environment == "":
				case !ok:
					approval = "not readable"
				case strings.Contains(job.environment, "${{"):
					approval = "depends on the environment chosen at run time"
				case e == nil:
					approval = "the environment has no settings in the repository"
				default:
					approval = joined(e.reviewerNames(), "none")
				}
				rows = append(rows, []string{w.path, job.name, job.environment, joined(w.triggers, "not stated"), joined(job.needs, "-"), approval})
			}
		}
		r.facts["deployment_jobs"] = len(rows)
		r.line("A job is listed when it names an environment, or when its name has the word deploy, release, publish or rollout.")
		r.line("")
		r.table("No job deploys.", []string{"File", "Job", "Environment", "Runs on", "After", "Approval by"}, rows)
	}
	if approvals {
		count := 0
		for i := range list {
			if len(list[i].reviewerNames()) > 0 {
				count++
			}
		}
		r.facts["environments_with_reviewers"] = count
	}
	r.environmentSection(list, ok)
	return nil
}
