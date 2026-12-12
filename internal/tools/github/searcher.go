// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
)

// searchMax is what GitHub returns at most for one search.
const searchMax = 1000

func searchTool(name string) *Tool {
	return &Tool{
		name:        name,
		description: "Search the commits, workflow files, issues and pull requests of a repository",
		cached:      true,
		required:    []string{"query"},
		properties: map[string]any{
			"query":       property("string", "Search text, such as security"),
			"search_type": choiceProperty("What to search", "all", "commit", "workflow", "issue", "pr", "all"),
			"since":       property("string", "Only results since this date (YYYY-MM-DD): the commit date, the last change of a workflow file, or the date an issue or pull request was opened"),
			"limit":       withDefault(property("integer", "Most results to return in total (1 to 500)"), 50),
			"labels":      listProperty("Only issues and pull requests with all of these labels. Commits and workflow files have none, so they are not searched"),
		},
		run: runSearch,
	}
}

type hit struct {
	row  []string
	note string // an excerpt below the table
}

type searched struct {
	kind, title string
	header      []string
	hits        []hit
	total       int  // what was found
	partial     bool // there may be more than total
	note        string
	refused     bool
	skipped     string
}

func runSearch(s *session, given params) (*report, error) {
	query, err := given.text("query", "")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("query is required")
	}
	for _, word := range strings.Fields(strings.ToLower(query)) {
		for _, scope := range []string{"repo:", "org:", "user:"} {
			if strings.HasPrefix(word, scope) {
				return nil, fmt.Errorf("the query may not hold %s, because it would add results from elsewhere; choose the repository with --repository", scope)
			}
		}
	}
	kind, err := given.choice("search_type", "all", "commit", "workflow", "issue", "pr", "all")
	if err != nil {
		return nil, err
	}
	since, err := given.text("since", "")
	if err != nil {
		return nil, err
	}
	var from time.Time
	if since != "" {
		if from, err = time.Parse(time.DateOnly, since); err != nil {
			return nil, fmt.Errorf("since %q is not a date in the form YYYY-MM-DD", since)
		}
	}
	fallback := 50
	if s.maxIssues > 0 {
		fallback = min(s.maxIssues, 500)
	}
	limit, err := given.number("limit", fallback, 1, 500)
	if err != nil {
		return nil, err
	}
	labels, err := given.list("labels")
	if err != nil {
		return nil, err
	}
	if len(labels) > 0 && (kind == "commit" || kind == "workflow") {
		return nil, fmt.Errorf("labels apply to issues and pull requests, not to search type %s", kind)
	}

	r := newReport("GitHub search results")
	if _, err := s.readRepository(); err != nil {
		return nil, err
	}
	r.sections++

	var results []*searched
	for _, one := range []string{"commit", "workflow", "issue", "pr"} {
		if kind != "all" && kind != one {
			continue
		}
		found, err := r.search(s, one, query, since, from, labels, limit)
		if err != nil {
			if kind != "all" {
				return nil, fmt.Errorf("the search failed: %w", err)
			}
			if _, err := r.readable("Search in "+found.title, err); err != nil {
				return nil, err
			}
			found.refused, found.hits = true, nil
		} else if found.skipped == "" {
			r.sections++
		}
		results = append(results, found)
	}
	if !slices.ContainsFunc(results, func(f *searched) bool { return !f.refused && f.skipped == "" }) {
		return nil, fmt.Errorf("GitHub refused every search that applies: %s", strings.Join(r.unread, "; "))
	}
	share(results, limit)

	r.heading("Summary")
	r.line("Query: %s", oneLine(query))
	r.line("Searched: %s", kind)
	if since != "" {
		r.line("Since: %s", since)
	}
	if len(labels) > 0 {
		r.line("Labels: %s", strings.Join(labels, ", "))
	}
	shown, refused := 0, false
	for _, f := range results {
		shown += len(f.hits)
		refused = refused || f.refused
		switch {
		case f.refused:
			r.line("%s: not readable", f.title)
		case f.skipped != "":
			r.line("%s: %s", f.title, f.skipped)
		default:
			text := fmt.Sprintf("%d found, %d shown", f.total, len(f.hits))
			if f.partial {
				text = "at least " + text + "; GitHub did not return everything, so there may be more"
			}
			if f.note != "" {
				text += "; " + f.note
			}
			r.line("%s: %s", f.title, text)
		}
		searched := !f.refused && f.skipped == ""
		r.facts[f.kind+"_count"] = count(len(f.hits), searched)
		r.facts[f.kind+"_found"] = count(f.total, searched && !f.partial)
	}
	r.facts["query"], r.facts["search_type"], r.facts["total_count"] = query, kind, count(shown, !refused)

	for _, f := range results {
		if f.skipped != "" {
			continue
		}
		r.heading(f.title)
		if f.refused {
			r.line("%s", notReadable)
			continue
		}
		rows := make([][]string, 0, len(f.hits))
		for _, h := range f.hits {
			rows = append(rows, h.row)
		}
		none := "Nothing matches."
		switch {
		case f.partial:
			none = "Nothing was found, but GitHub did not return everything."
		case f.total > 0:
			none = "None of the results is shown, because the limit is used up by the other kinds."
		case f.kind == "workflow":
			none = "Nothing matches in the files that GitHub has indexed."
		}
		r.table(none, f.header, rows)
		for _, h := range f.hits {
			if h.note != "" {
				r.line("")
				r.line("%s: %s", h.row[0], h.note)
			}
		}
	}
	return r, nil
}

// share keeps at most limit results in total, taking one of each kind in turn.
func share(results []*searched, limit int) {
	keep := make([]int, len(results))
	for left, moved := limit, true; left > 0 && moved; {
		moved = false
		for i, f := range results {
			if left > 0 && keep[i] < len(f.hits) {
				keep[i]++
				left--
				moved = true
			}
		}
	}
	for i, f := range results {
		f.hits = f.hits[:keep[i]]
	}
}

func excerpt(text string) string {
	runes := []rune(oneLine(text))
	if len(runes) > 300 {
		return string(runes[:300]) + "..."
	}
	return string(runes)
}

// searchPages reads a search until each returns false or GitHub has no more.
func searchPages[T any](s *session, f *searched, endpoint, query, order string, each func(T) (bool, error)) error {
	for page := 1; (page-1)*pageSize < searchMax; page++ {
		if err := s.waitForSearch(); err != nil {
			return err
		}
		var got struct {
			Total      int  `json:"total_count"`
			Incomplete bool `json:"incomplete_results"`
			Items      []T  `json:"items"`
		}
		if err := s.read(fmt.Sprintf("/search/%s?q=%s%s&per_page=%d&page=%d", endpoint, url.QueryEscape(query), order, pageSize, page), &got); err != nil {
			return err
		}
		f.total = got.Total
		f.partial = f.partial || got.Incomplete
		for _, item := range got.Items {
			if more, err := each(item); err != nil || !more {
				return err
			}
		}
		if len(got.Items) < pageSize {
			return nil
		}
	}
	return nil
}

// search runs one search. GitHub leaves out what the token may not see and
// answers "nothing found", so an empty result needs proof that the token may
// read that kind of thing.
func (r *report) search(s *session, kind, query, since string, from time.Time, labels []string, limit int) (*searched, error) {
	f, err := r.searchKind(s, kind, query, since, from, labels, limit)
	if err != nil || f.total > 0 || f.skipped != "" {
		return f, err
	}
	probe := map[string]string{"commit": "commits", "workflow": "contents", "issue": "issues", "pr": "pulls"}[kind]
	path := s.repoPath(probe)
	if kind != "workflow" {
		path += "?per_page=1"
	}
	err = s.exists(path)
	var said *apiError
	if errors.As(err, &said) && (said.status == http.StatusConflict || said.status == http.StatusGone ||
		strings.Contains(strings.ToLower(said.message), "repository is empty")) {
		return f, nil // the repository is empty, or has no issues
	}
	return f, err
}

func (r *report) searchKind(s *session, kind, query, since string, from time.Time, labels []string, limit int) (*searched, error) {
	scope := "repo:" + s.repository() + " " + query
	room := func(f *searched) bool { return len(f.hits) < limit }
	switch kind {
	case "commit":
		f := &searched{kind: kind, title: "Commits", header: []string{"Commit", "Date", "Author", "Message", "Link"}}
		if len(labels) > 0 {
			f.skipped = "not searched, because commits have no labels"
			return f, nil
		}
		if since != "" {
			scope += " committer-date:>=" + since
		}
		return f, searchPages(s, f, "commits", scope, "&sort=committer-date&order=desc", func(c struct {
			commit
			URL string `json:"html_url"`
		}) (bool, error) {
			title, _, _ := strings.Cut(c.Commit.Message, "\n")
			f.hits = append(f.hits, hit{row: []string{c.SHA[:min(10, len(c.SHA))], day(c.Commit.Committer.Date), nameOr(c.who()), title, c.URL}})
			return room(f), nil
		})
	case "workflow":
		f := &searched{kind: kind, title: "Workflow files", header: []string{"File", "Last changed", "Link"}}
		if len(labels) > 0 {
			f.skipped = "not searched, because files have no labels"
			return f, nil
		}
		type file struct {
			Path string `json:"path"`
			URL  string `json:"html_url"`
		}
		var files []file
		read := 0
		if err := searchPages(s, f, "code", scope+" path:.github/workflows", "", func(c file) (bool, error) {
			read++
			if extension := strings.ToLower(path.Ext(c.Path)); extension == ".yml" || extension == ".yaml" {
				files = append(files, c)
			}
			return true, nil
		}); err != nil {
			return f, err
		}
		// GitHub counts every file in the folder, so its total is not the answer.
		if found := f.total; read < found {
			f.partial = true
			f.note = fmt.Sprintf("GitHub counts %d files of any kind and returned %d", found, read)
		}
		f.total = 0
		undated := 0
		for _, one := range files {
			var changed time.Time
			if since != "" || len(f.hits) < limit {
				var err error
				if changed, _, err = r.lastChange(s, one.Path); err != nil {
					return f, err
				}
			}
			if since != "" {
				if changed.IsZero() {
					undated++
				} else if changed.Before(from) {
					continue
				}
			}
			f.total++
			if len(f.hits) < limit {
				f.hits = append(f.hits, hit{row: []string{one.Path, day(changed), one.URL}})
			}
		}
		if undated > 0 {
			f.note = strings.TrimPrefix(fmt.Sprintf("%s; %d of them with an unknown date, which may be older", f.note, undated), "; ")
		}
		return f, nil
	default:
		f := &searched{kind: kind, title: "Issues", header: []string{"Issue", "State", "Opened", "Author", "Labels", "Title", "Link"}}
		scope += " is:issue"
		if kind == "pr" {
			f.title, f.header[0] = "Pull requests", "Pull request"
			scope = strings.TrimSuffix(scope, "is:issue") + "is:pr"
		}
		if since != "" {
			scope += " created:>=" + since
		}
		for _, label := range labels {
			scope += fmt.Sprintf(" label:%q", label)
		}
		return f, searchPages(s, f, "issues", scope, "&sort=updated&order=desc", func(i struct {
			Number    int       `json:"number"`
			Title     string    `json:"title"`
			State     string    `json:"state"`
			Body      string    `json:"body"`
			URL       string    `json:"html_url"`
			User      account   `json:"user"`
			CreatedAt time.Time `json:"created_at"`
			Labels    []struct {
				Name string `json:"name"`
			} `json:"labels"`
		}) (bool, error) {
			names := make([]string, 0, len(i.Labels))
			for _, label := range i.Labels {
				names = append(names, label.Name)
			}
			f.hits = append(f.hits, hit{
				row:  []string{"#" + fmt.Sprint(i.Number), i.State, day(i.CreatedAt), nameOr(i.User.Login), joined(names, "-"), i.Title, i.URL},
				note: excerpt(i.Body),
			})
			return room(f), nil
		})
	}
}
