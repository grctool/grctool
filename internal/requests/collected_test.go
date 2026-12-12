// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"testing"
	"time"

	"github.com/grctool/grctool/internal/naming"
	"github.com/stretchr/testify/assert"
)

func TestCollectedTimes_ARecordCountsForItsBytes(t *testing.T) {
	day := func(n int) time.Time { return time.Date(2026, 2, n, 12, 0, 0, 0, time.UTC) }
	file := func(sum string, at time.Time) collectedFile { return collectedFile{"a.csv", sum, at} }
	tests := []struct {
		name  string
		files []collectedFile
		want  time.Time
	}{
		{"the bytes match", []collectedFile{file("one", day(1))}, day(1)},
		{"the letter case of a checksum is nothing", []collectedFile{file("ONE", day(1))}, day(1)},
		{"other bytes", []collectedFile{file("two", day(1))}, time.Time{}},
		{"no checksum counts", []collectedFile{file("", day(1))}, day(1)},
		{"no checksum, same run as other bytes", []collectedFile{file("two", day(1)), file("", day(1).Add(time.Second))}, time.Time{}},
		{"no checksum, older than other bytes", []collectedFile{file("two", day(3)), file("", day(1))}, time.Time{}},
		{"no checksum, a later run", []collectedFile{file("two", day(1)), file("", day(3))}, day(3)},
		{"an older record of these bytes", []collectedFile{file("one", day(1)), file("two", day(3))}, day(1)},
		{"the latest of these bytes", []collectedFile{file("one", day(1)), file("one", day(2))}, day(2)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			times := CollectedTimes{records: []collectedRecord{{files: tt.files}}}
			got, ok := times.File("a.csv", "one")
			assert.Equal(t, tt.want, got)
			assert.Equal(t, !tt.want.IsZero(), ok)
			window, _ := times.Window([]naming.FileSum{{Name: "a.csv", SHA256: "one"}})
			assert.Equal(t, tt.want, window, "the window agrees with its only file")
		})
	}
	_, ok := CollectedTimes{records: []collectedRecord{{files: []collectedFile{{"east/a.csv", "", day(1)}}}}}.File("west/a.csv", "one")
	assert.False(t, ok, "a file of the same name in another folder is another file")
}

func TestWindowPath(t *testing.T) {
	for recorded, want := range map[string]string{
		"a.csv": "a.csv", "east/a.csv": "east/a.csv", "./a.csv": "a.csv",
		"/data/evidence/ET-0001/2026-Q1/east/a.csv": "east/a.csv", "2026-Q1/a.csv": "a.csv", "/elsewhere/a.csv": "a.csv",
	} {
		assert.Equal(t, want, windowPath(recorded, "2026-Q1"), recorded)
	}
}
