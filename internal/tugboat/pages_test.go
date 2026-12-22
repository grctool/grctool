// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tugboat

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/tugboat/models"
)

func TestAllPages(t *testing.T) {
	t.Parallel()
	const a, b, c = `{"id":1}`, `{"id":2}`, `{"id":3}`
	missing := ""
	for name, tc := range map[string]struct {
		pages      []string
		want       int
		incomplete bool
	}{
		"no information, not full":          {[]string{`{"results":[` + a + `]}`}, 1, false},
		"no information, full":              {[]string{`{"results":[` + a + `,` + b + `]}`, `{"results":[` + c + `]}`}, 3, false},
		"no information, full, then a 404":  {[]string{`{"results":[` + a + `,` + b + `]}`, missing}, 2, false},
		"no information, the same again":    {[]string{`{"results":[` + a + `,` + b + `]}`, `{"results":[` + a + `,` + b + `]}`}, 2, true},
		"zeros are no information":          {[]string{`{"results":[` + a + `,` + b + `],"count":0,"num_pages":0,"next":null}`, `{"results":[` + c + `],"count":0,"num_pages":0,"next":null}`}, 3, false},
		"a full last page":                  {[]string{`{"results":[` + a + `,` + b + `],"next":null}`}, 2, false},
		"one page in all":                   {[]string{`{"results":[` + a + `,` + b + `],"num_pages":1}`}, 2, false},
		"the address of the next page":      {[]string{`{"results":[` + a + `],"next":"https://x/api/policy/?page=2"}`, `{"results":[` + b + `],"next":null}`}, 2, false},
		"the address of the same page":      {[]string{`{"results":[` + a + `],"next":"https://x/api/policy/?page=1"}`}, 1, true},
		"a record on two pages":             {[]string{`{"results":[` + a + `,` + b + `],"num_pages":2}`, `{"results":[` + b + `,` + c + `],"num_pages":2}`}, 3, false},
		"a record on two pages, one missed": {[]string{`{"results":[` + a + `],"count":3}`, `{"results":[` + a + `,` + b + `],"count":3}`, missing}, 2, true},
		"more than counted":                 {[]string{`{"results":[` + a + `,` + b + `],"count":1}`}, 2, true},
		"pages announced only once":         {[]string{`{"results":[` + a + `],"num_pages":3}`, `{"results":[` + b + `]}`, `{"results":[` + c + `]}`}, 3, false},
		"a count sent only once":            {[]string{`{"results":[` + a + `],"count":3}`, `{"results":[` + b + `],"next":null}`, `{"results":[` + c + `]}`}, 3, false},
		"a count that is not reached":       {[]string{`{"results":[` + a + `],"count":2}`, `{"results":[]}`}, 1, true},
		"the first page again as the last":  {[]string{`{"results":[` + a + `],"num_pages":2}`, `{"results":[` + a + `],"num_pages":2}`}, 1, true},
		"a next page that skips one":        {[]string{`{"results":[` + a + `],"next":3}`, `{"results":[` + b + `],"next":null}`, `{"results":[` + c + `],"next":null}`}, 1, true},
		"full pages, then an empty one":     {[]string{`{"results":[` + a + `,` + b + `]}`, `{"results":[]}`}, 2, false},
		"nothing at all":                    {[]string{`{"results":[],"count":0,"num_pages":0,"next":null}`}, 0, false},
		"null for no records":               {[]string{`{"results":null}`}, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var page int
				_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
				if page > len(tc.pages) || tc.pages[page-1] == missing {
					http.NotFound(w, r)
					return
				}
				_, _ = fmt.Fprint(w, tc.pages[page-1])
			}))
			defer server.Close()
			all, err := newTestClient(t, server.URL).ListAllPolicies(t.Context(), PolicyListOptions{PageSize: 2})
			assert.Len(t, all, tc.want)
			if tc.incomplete {
				assert.ErrorIs(t, err, interfaces.ErrListIncomplete)
			} else {
				assert.NoError(t, err)
			}
		})
	}
	t.Run("an answer that is no list", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, `{"detail":"try later"}`) }))
		defer server.Close()
		_, err := newTestClient(t, server.URL).GetAllEvidenceAttachments(t.Context(), 1, "")
		require.Error(t, err)
		assert.NotErrorIs(t, err, interfaces.ErrListIncomplete)
	})
	assert.Equal(t, `{"name":"x"}`, recordKey(models.IntOrString("").String(), []byte(`{"name":"x"}`)))
}

// A server that mints a fresh ID on every page cannot be followed forever:
// allPages stops at maxPages and reports the list as incomplete.
func TestAllPagesStopsAtTheCeiling(t *testing.T) {
	t.Parallel()
	type thing struct{ ID string }
	calls := 0
	fetch := func(_ context.Context, page int) (*listPage, []thing, error) {
		calls++
		if calls > 2*(maxPages+1) {
			return nil, nil, fmt.Errorf("runaway stub")
		}
		return &listPage{}, []thing{{ID: strconv.Itoa(page)}}, nil
	}
	all, err := allPages(t.Context(), "things", 1, func(th thing) string { return th.ID }, fetch)
	require.ErrorIs(t, err, interfaces.ErrListIncomplete)
	assert.ErrorContains(t, err, strconv.Itoa(maxPages))
	assert.Len(t, all, maxPages)
	assert.Equal(t, maxPages, calls)
}
