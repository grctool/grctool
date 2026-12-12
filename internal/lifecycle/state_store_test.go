// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package lifecycle

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestEntityStateStore_TransitionPersistsUTCHistory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	st := NewEntityStateStore(dir)
	sm := NewEvidenceTaskStateMachine()
	local := time.FixedZone("x", 5*3600)
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, local)

	from, err := st.Transition(sm, "t1", "", EvidenceCollecting, "start", at)
	if err != nil || from != EvidenceScheduled {
		t.Fatalf("from=%q err=%v", from, err)
	}
	for _, name := range []string{dir, st.Path()} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got&0077 != 0 {
			t.Errorf("state path %s has non-owner permissions: %o", name, got)
		}
	}
	// A second store instance (a new process) sees it.
	f, err := NewEntityStateStore(dir).Load()
	if err != nil {
		t.Fatal(err)
	}
	r := f.Record(EntityEvidenceTask, "t1")
	if r == nil || r.State != EvidenceCollecting || len(r.History) != 1 {
		t.Fatalf("record = %+v", r)
	}
	if r.History[0].At.Location() != time.UTC || !r.History[0].At.Equal(at) {
		t.Fatalf("timestamp not UTC: %v", r.History[0].At)
	}
	if entries, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(entries) != 0 {
		t.Fatalf("leftover temp files: %v", entries)
	}
}

func TestEntityStateStore_RejectsInvalidTransition(t *testing.T) {
	st := NewEntityStateStore(t.TempDir())
	sm := NewEvidenceTaskStateMachine()
	if _, err := st.Transition(sm, "t1", "", EvidenceAccepted, "", time.Now()); err == nil {
		t.Fatal("scheduled -> accepted must be rejected")
	}
	if _, err := os.Stat(st.Path()); !os.IsNotExist(err) {
		t.Fatal("a rejected transition must not write the file")
	}
}

func TestEntityStateStore_LegacyIsFallbackAndFileWins(t *testing.T) {
	st := NewEntityStateStore(t.TempDir())
	sm := NewPolicyStateMachine()
	f, _ := st.Load()
	if got := f.Effective(EntityPolicy, "p", "published", sm); got != PolicyPublished {
		t.Fatalf("legacy value ignored: %q", got)
	}
	if got := f.Effective(EntityPolicy, "p", "", sm); got != PolicyDraft {
		t.Fatalf("initial state expected, got %q", got)
	}
	from, err := st.Transition(sm, "p", "published", PolicyReview, "", time.Now())
	if err != nil || from != PolicyPublished {
		t.Fatalf("from=%q err=%v", from, err)
	}
	f, _ = st.Load()
	if got := f.Effective(EntityPolicy, "p", "published", sm); got != PolicyReview {
		t.Fatalf("state file must win over legacy, got %q", got)
	}
}

func TestEntityStateStore_CorruptFileIsErrorAndNeverOverwritten(t *testing.T) {
	dir := t.TempDir()
	st := NewEntityStateStore(dir)
	for name, content := range map[string]string{
		"not yaml":      "entities: [oops: {",
		"missing state": "entities:\n  policy:\n    p1:\n      updated_at: 2026-01-01T00:00:00Z\n",
	} {
		if err := os.WriteFile(st.Path(), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Load(); err == nil {
			t.Fatalf("%s: Load must fail", name)
		}
		if _, err := st.Transition(NewPolicyStateMachine(), "p1", "", PolicyReview, "", time.Now()); err == nil {
			t.Fatalf("%s: Transition must fail", name)
		}
		got, _ := os.ReadFile(st.Path())
		if string(got) != content {
			t.Fatalf("%s: file was modified: %q", name, got)
		}
	}
}

func TestEntityStateStore_ConcurrentTransitionsKeepFileValid(t *testing.T) {
	st := NewEntityStateStore(t.TempDir())
	sm := NewPolicyStateMachine()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := string(rune('a' + i))
			if _, err := st.Transition(sm, key, "", PolicyReview, "", time.Now()); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	f, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	if n := len(f.Entities[EntityPolicy]); n != 20 {
		t.Fatalf("lost updates: %d of 20", n)
	}
}

func TestEntityStateFile_EverReached(t *testing.T) {
	st := NewEntityStateStore(t.TempDir())
	sm := NewEvidenceTaskStateMachine()
	now := time.Now()
	// Accepted set outside the file, then moved on: leaving counts as reached.
	if _, err := st.Transition(sm, "t", "accepted", EvidenceScheduled, "next_period", now); err != nil {
		t.Fatal(err)
	}
	f, _ := st.Load()
	if !f.EverReached(EntityEvidenceTask, "t", EvidenceAccepted, EvidenceRejected) {
		t.Fatal("accepted should count as reached")
	}
	if f.EverReached(EntityEvidenceTask, "other", EvidenceAccepted, EvidenceRejected) {
		t.Fatal("unknown entity has no history")
	}
}

func TestEvidenceEntity_CompleteAfterAcceptance(t *testing.T) {
	e := Entity{Type: EntityEvidenceTask, State: EvidenceScheduled}
	if e.Complete() {
		t.Fatal("scheduled task is not complete")
	}
	e.AcceptedBefore = true
	if !e.Complete() {
		t.Fatal("previously accepted task stays complete")
	}
	if (Entity{Type: EntityControl, State: ControlTested, AcceptedBefore: true}).Complete() {
		t.Fatal("AcceptedBefore applies to evidence tasks only")
	}
}

// A zero-byte file or one without the entities key is corrupt, never "no
// state": the next write would replace whatever it held.
func TestEntityStateStore_EmptyOrKeylessFileIsCorrupt(t *testing.T) {
	for name, content := range map[string]string{
		"zero bytes":  "",
		"whitespace":  "\n  \n",
		"no key":      "updated_at: 2026-01-01T00:00:00Z\n",
		"null key":    "entities: null\n",
		"other shape": "- a\n- b\n",
	} {
		st := NewEntityStateStore(t.TempDir())
		if err := os.WriteFile(st.Path(), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Load(); err == nil {
			t.Errorf("%s: Load must fail", name)
		}
		if _, err := st.Transition(NewPolicyStateMachine(), "p", "", PolicyReview, "", time.Now()); err == nil {
			t.Errorf("%s: Transition must fail", name)
		}
		if got, _ := os.ReadFile(st.Path()); string(got) != content {
			t.Errorf("%s: file rewritten: %q", name, got)
		}
	}
	// A saved file with no entities is valid and loads.
	st := NewEntityStateStore(t.TempDir())
	if _, err := st.Transition(NewPolicyStateMachine(), "p", "", PolicyReview, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(); err != nil {
		t.Fatal(err)
	}
}

func TestPeriodStore_EmptyOrKeylessFileIsCorrupt(t *testing.T) {
	for name, content := range map[string]string{
		"zero bytes": "",
		"no key":     "updated_at: 2026-01-01T00:00:00Z\n",
		"null key":   "periods: null\n",
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, auditPeriodStateFile)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		ps := NewPeriodStore(dir)
		if _, err := ps.Load(); err == nil {
			t.Errorf("%s: Load must fail", name)
		}
		if err := ps.Update(func(*AuditPeriodState) error { return nil }); err == nil {
			t.Errorf("%s: Update must fail", name)
		}
		if got, _ := os.ReadFile(path); string(got) != content {
			t.Errorf("%s: file rewritten: %q", name, got)
		}
	}
}
