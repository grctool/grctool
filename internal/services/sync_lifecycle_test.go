// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package services

import (
	"context"
	"testing"

	"github.com/grctool/grctool/internal/providers"
	"github.com/grctool/grctool/internal/testhelpers"
)

// Syncing twice must keep a lifecycle state that was set locally in between.
func TestSyncAll_PreservesPolicyLifecycleState(t *testing.T) {
	stub := testhelpers.NewStubDataProvider("test")
	pol := testhelpers.SamplePolicy()
	stub.Policies[pol.ID] = pol
	reg := providers.NewProviderRegistry()
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	svc, st := testSyncService(t, reg)
	run := func() {
		if _, err := svc.SyncAll(context.Background(), SyncOptions{Policies: true}); err != nil {
			t.Fatal(err)
		}
	}
	run()
	ps, err := st.GetAllPolicies()
	if err != nil || len(ps) == 0 {
		t.Fatalf("policies: %v %d", err, len(ps))
	}
	ps[0].LifecycleState = "published"
	if err := st.SavePolicy(&ps[0]); err != nil {
		t.Fatal(err)
	}
	run()
	ps, _ = st.GetAllPolicies()
	if ps[0].LifecycleState != "published" {
		t.Fatalf("lifecycle state lost on sync: %q", ps[0].LifecycleState)
	}
}

// Controls and evidence tasks keep a locally set lifecycle state across a sync.
func TestSyncAll_PreservesControlAndTaskLifecycleState(t *testing.T) {
	stub := testhelpers.NewStubDataProvider("test")
	ctl := testhelpers.SampleControl()
	stub.Controls[ctl.ID] = ctl
	task := testhelpers.SampleEvidenceTask()
	stub.Tasks[task.ID] = task
	reg := providers.NewProviderRegistry()
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	svc, st := testSyncService(t, reg)
	opts := SyncOptions{Controls: true, Evidence: true}
	run := func() {
		if _, err := svc.SyncAll(context.Background(), opts); err != nil {
			t.Fatal(err)
		}
	}
	run()
	cs, _ := st.GetAllControls()
	ts, _ := st.GetAllEvidenceTasks()
	if len(cs) == 0 || len(ts) == 0 {
		t.Fatalf("expected synced control and task, got %d and %d", len(cs), len(ts))
	}
	cs[0].LifecycleState = "effective"
	ts[0].LifecycleState = "accepted"
	if err := st.SaveControl(&cs[0]); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveEvidenceTask(&ts[0]); err != nil {
		t.Fatal(err)
	}
	run()
	cs, _ = st.GetAllControls()
	ts, _ = st.GetAllEvidenceTasks()
	if cs[0].LifecycleState != "effective" || ts[0].LifecycleState != "accepted" {
		t.Fatalf("lifecycle lost: control=%q task=%q", cs[0].LifecycleState, ts[0].LifecycleState)
	}
}
