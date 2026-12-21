// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/grctool/grctool/internal/naming"
)

// CurrentWindow is the window of a task when none is named. That is the label
// of its interval at now, unless that window is empty and the current evidence
// is under a label an earlier version used: the year for a half-year task, the
// calendar quarter, or the label of local time. Such a window is used only when
// the recorded collection time of every file in it falls in the current window.
// Anything less certain is named in a warning and left alone.
func CurrentWindow(dataDir, taskRef, interval string, now time.Time) (string, error) {
	label, err := WindowFor(interval, now)
	if err != nil {
		return "", err
	}
	cols, err := LoadCollections(dataDir)
	if err != nil {
		return "", err
	}
	folders, err := naming.ReadFolders(filepath.Join(dataDir, "evidence"))
	if err != nil {
		return "", err
	}
	current, currentErr := folders.WindowFiles(taskRef, label)
	// A window that cannot be read is kept, so that the caller reports it.
	occupied := currentErr != nil || len(current) > 0

	best, bestAt := "", time.Time{}
	others, ambiguous := earlierWindows(interval, label, now)
	for _, old := range others {
		files, err := folders.WindowFiles(taskRef, old)
		if err != nil || len(files) == 0 {
			continue
		}
		proven, latest := 0, time.Time{}
		if sums, err := naming.SumFiles(files); err == nil {
			times := collectedTimes(cols, folders, taskRef, old)
			for _, sum := range sums {
				at, ok := times.File(sum.Name, sum.SHA256)
				if own, err := WindowFor(interval, at); ok && err == nil && own == label {
					proven, latest = proven+1, later(latest, at)
				}
			}
			if proven == len(sums) && !occupied && latest.After(bestAt) {
				best, bestAt = old, latest
				continue
			}
		}
		if proven > 0 || slices.Contains(ambiguous, old) {
			naming.Warn(fmt.Sprintf("%s also has evidence under %s, which is not used for %s; name it with --window %s", taskRef, old, label, old))
		}
	}
	if best != "" {
		naming.Warn(fmt.Sprintf("%s: using evidence under the earlier window label %s for %s", taskRef, best, label))
		return best, nil
	}
	return label, nil
}

// earlierWindows lists the other labels that can hold evidence of the window
// label. The ambiguous ones are never the label of this interval, or cover the
// current window, so evidence under them is worth a warning.
func earlierWindows(interval, label string, now time.Time) (all, ambiguous []string) {
	first, last, ok := WindowDates(label)
	if !ok {
		return nil, nil
	}
	add := func(window string) {
		if window != label && !slices.Contains(all, window) {
			all = append(all, window)
		}
	}
	if windowHalf.MatchString(label) {
		year := now.UTC().Year()
		for _, y := range []int{year, year - 1, year + 1} {
			add(fmt.Sprintf("%04d", y))
		}
		ambiguous = append(ambiguous, fmt.Sprintf("%04d", year))
	}
	if !windowQuarter.MatchString(label) {
		for month := first; !month.After(last); month = month.AddDate(0, 1, 0) {
			quarter, _ := WindowFor("quarterly", month)
			add(quarter)
			ambiguous = append(ambiguous, quarter)
		}
	}
	for _, neighbor := range []time.Time{first.AddDate(0, 0, -1), last.AddDate(0, 0, 1)} {
		if window, err := WindowFor(interval, neighbor); err == nil {
			add(window)
		}
	}
	return all, ambiguous
}
