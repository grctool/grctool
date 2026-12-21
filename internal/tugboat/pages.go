// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tugboat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/grctool/grctool/internal/interfaces"
)

// statusError is an answer with an error status.
type statusError struct {
	code int
	text string
}

func (e *statusError) Error() string { return e.text }

// maxPages is how far a listing is followed before it is given up on, so that
// a server minting endless records cannot exhaust the process.
const maxPages = 1000

// pageInfo is what a list answer says about its pages. A field that was not
// sent is nil or empty.
type pageInfo struct {
	Count      *int            `json:"count"`
	PageSize   *int            `json:"page_size"`
	NumPages   *int            `json:"num_pages"`
	PageNumber *int            `json:"page_number"`
	Next       json.RawMessage `json:"next"` // a number, the address of the page, or null
}

// listPage is one answer to a list request.
type listPage struct {
	pageInfo
	Results json.RawMessage `json:"results"`
}

func given(n *int) bool { return n != nil && *n > 0 }

// silent reports whether the answer says nothing about its pages. Zeros are
// fields that the server did not fill in.
func (p *listPage) silent() bool {
	last := bytes.Equal(p.Next, []byte("null")) && p.Count == nil && p.NumPages == nil
	return !last && !given(p.NumPages) && !given(p.Count) && !p.hasNext()
}

func (p *listPage) hasNext() bool {
	return len(p.Next) > 0 && !bytes.Equal(p.Next, []byte("null")) && !bytes.Equal(p.Next, []byte(`""`))
}

// next is the number of the next page, if the answer names one.
func (p *listPage) next() (int, bool) {
	text := strings.Trim(string(p.Next), `"`)
	if number, err := strconv.Atoi(text); err == nil {
		return number, true
	}
	var address string
	if json.Unmarshal(p.Next, &address) != nil {
		return 0, false
	}
	parsed, err := url.Parse(address)
	if err != nil {
		return 0, false
	}
	number, err := strconv.Atoi(parsed.Query().Get("page"))
	return number, err == nil
}

// allPages reads a list to its end, as the answers describe it: it goes on
// while they announce another page or count more records than have arrived, and
// without such information while the pages are full. What one answer announced
// stays announced when later ones do not repeat it. A record that arrives twice
// is kept once. No list is followed past maxPages.
//
// When the answers contradict each other, the records that did arrive are
// returned with an error that is interfaces.ErrListIncomplete. A request that
// fails returns no records.
func allPages[T any](ctx context.Context, what string, size int, id func(T) string, fetch func(ctx context.Context, page int) (*listPage, []T, error)) ([]T, error) {
	var all []T
	seen := map[string]bool{}
	incomplete := func(format string, args ...any) ([]T, error) {
		return all, fmt.Errorf("%w: %s", interfaces.ErrListIncomplete, fmt.Sprintf(format, args...))
	}
	assumed := false      // nothing but a full page says that this one exists
	var pages, count *int // the latest numbers that were given
	for page := 1; ; page++ {
		if page > maxPages {
			return incomplete("%s has more than %d pages", what, maxPages)
		}
		answer, items, err := fetch(ctx, page)
		var status *statusError
		if page > 1 && errors.As(err, &status) && status.code == http.StatusNotFound {
			if assumed {
				return all, nil
			}
			return incomplete("page %d was announced and does not exist", page)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to get %s page %d: %w", what, page, err)
		}
		if given(answer.PageNumber) && *answer.PageNumber != page {
			return incomplete("asked for page %d and was sent page %d", page, *answer.PageNumber)
		}
		if given(answer.NumPages) {
			pages = answer.NumPages
		}
		if given(answer.Count) {
			count = answer.Count
		}
		before := len(all)
		for _, item := range items {
			key := id(item)
			if seen[key] {
				continue
			}
			seen[key] = true
			all = append(all, item)
		}

		silent, more := answer.silent() && pages == nil && count == nil, false
		switch {
		case silent:
			full := size
			if given(answer.PageSize) {
				full = min(full, *answer.PageSize)
			}
			more = len(items) >= full
		case answer.hasNext():
			if next, named := answer.next(); named && next != page+1 {
				return incomplete("page %d names page %d as the next one", page, next)
			}
			more = true
		default:
			more = pages != nil && *pages > page || count != nil && *count > len(all)
		}
		if more && len(all) == before {
			return incomplete("page %d brought no new records and more were announced", page)
		}
		if len(items) > 0 && len(all) == before {
			return incomplete("page %d repeats records that had arrived", page)
		}
		if more {
			assumed = silent
			continue
		}
		if count == nil && !silent {
			count = answer.Count // a zero beside other information is a count
		}
		if count != nil && len(all) > *count {
			return incomplete("%d records were counted and %d arrived", *count, len(all))
		}
		return all, nil
	}
}

// getPage requests one page of a list.
func getPage[L any](ctx context.Context, c *Client, endpoint string) (*listPage, L, error) {
	var answer listPage
	var items L
	if err := c.get(ctx, endpoint, &answer); err != nil {
		return nil, items, err
	}
	if len(answer.Results) == 0 {
		return nil, items, errors.New(`the answer has no "results"`)
	}
	if err := json.Unmarshal(answer.Results, &items); err != nil {
		return nil, items, fmt.Errorf("failed to parse response: %w", err)
	}
	return &answer, items, nil
}

// recordKey tells the records of a list apart.
func recordKey(id string, raw json.RawMessage) string {
	if id = strings.TrimSpace(id); id != "" && id != "0" {
		return id
	}
	return string(raw)
}
