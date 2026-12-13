// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
)

// A pull from a provider must not erase lifecycle state set locally.
func TestMergePulled_PreservesLocalLifecycleState(t *testing.T) {
	now := time.Now()
	p := mergePulledPolicy(&domain.Policy{ID: "P", LifecycleState: "published"}, &domain.Policy{ID: "r"}, "x", "r", "h", now)
	c := mergePulledControl(&domain.Control{ID: "C", LifecycleState: "effective"}, &domain.Control{ID: "r"}, "x", "r", "h", now)
	e := mergePulledTask(&domain.EvidenceTask{ID: "E", LifecycleState: "accepted"}, &domain.EvidenceTask{ID: "r"}, "x", "r", "h", now)
	if p.LifecycleState != "published" || c.LifecycleState != "effective" || e.LifecycleState != "accepted" {
		t.Fatalf("lifecycle state lost: policy=%q control=%q task=%q", p.LifecycleState, c.LifecycleState, e.LifecycleState)
	}
}
