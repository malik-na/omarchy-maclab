package server

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
)

func TestStageRetryCleansUpAllLeftovers(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	l.sim.FailStage(func(n int) error {
		if n == 1 {
			return errors.New("ESP reserve: need 70 MiB, have 12 MiB")
		}
		return nil
	})
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-retry-all behavior=ok")})
	l.expect(j, api.OutcomePass)

	wantCall := j.ID + ":true"
	if calls := l.sim.CleanupCalls(); !slices.Contains(calls, wantCall) {
		t.Fatalf("cleanup calls = %q, want stage retry cleanup %q", calls, wantCall)
	}
}

func TestPreJobCleanupFailureLogsEventAndKeepsDirtyUntilIdleCleanup(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	v := l.s.dev("sim-mac")

	// Fail the pre-job CmdCleanup{All: true} while the Mac is on its known-good kernel,
	// then clear the error during staging so restore succeeds while holding off idle
	// cleanup with v.updating (unlike v.termsWait, check-ins do not reset it on a
	// Lab-owned Mac) long enough to verify restore() does not clear v.dirty.
	l.sim.SetCleanupErr(errors.New("injected pre-job cleanup error"))
	l.sim.FailStage(func(int) error {
		v.mu.Lock()
		v.updating = &agentUpdating{}
		v.mu.Unlock()
		l.sim.SetCleanupErr(nil)
		return nil
	})
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-preclean behavior=ok")})
	l.expect(j, api.OutcomePass)

	found := false
	for _, ev := range j.Events {
		if strings.Contains(ev.Msg, "cleanup before the job failed: ") && strings.Contains(ev.Msg, "injected pre-job cleanup error") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected pre-job cleanup failure event, got events: %+v", j.Events)
	}

	v.mu.Lock()
	dirtyAfterRestore := v.dirty
	v.mu.Unlock()
	if !dirtyAfterRestore {
		t.Fatal("v.dirty was cleared by job restore despite failed pre-job cleanup")
	}

	// Release the idle-cleanup hold and confirm idle cleanup retries CmdCleanup{All: true}
	// and clears v.dirty.
	callsBeforeIdle := len(l.sim.CleanupCalls())
	v.mu.Lock()
	v.updating = nil
	v.mu.Unlock()
	deadline := time.Now().Add(10 * time.Second)
	for {
		v.mu.Lock()
		dirty := v.dirty
		v.mu.Unlock()
		if !dirty {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("idle cleanup did not clear v.dirty after failed pre-job cleanup")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if calls := l.sim.CleanupCalls()[callsBeforeIdle:]; !slices.Contains(calls, ":true") {
		t.Fatalf("post-job idle cleanup calls = %q, want \":true\"", calls)
	}
}

func TestStageRetryCleanupFailureKeepsDirtyUntilIdleCleanup(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	v := l.s.dev("sim-mac")

	// Let pre-job CmdCleanup{All: true} succeed, fail stage attempt 1, then fail
	// the between-attempt CmdCleanup{All: true} (job != "" && all) while letting
	// restore()'s targeted CmdCleanup{All: false} pass. Hold off idle cleanup
	// with v.updating long enough to verify restore() does not clear v.dirty.
	l.sim.FailStage(func(n int) error {
		if n == 1 {
			return errors.New("ESP reserve: need 70 MiB, have 12 MiB")
		}
		return nil
	})
	l.sim.FailCleanup(func(job string, all bool) error {
		if job != "" && all {
			v.mu.Lock()
			v.updating = &agentUpdating{}
			v.mu.Unlock()
			return errors.New("injected stage-retry cleanup error")
		}
		return nil
	})
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-retry-dirty behavior=ok")})
	l.expect(j, api.OutcomeStageFailed)

	found := false
	for _, ev := range j.Events {
		if strings.Contains(ev.Msg, "cleanup after the failed attempt: ") && strings.Contains(ev.Msg, "injected stage-retry cleanup error") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected stage-retry cleanup failure event, got events: %+v", j.Events)
	}

	v.mu.Lock()
	dirtyAfterRestore := v.dirty
	v.mu.Unlock()
	if !dirtyAfterRestore {
		t.Fatal("v.dirty was cleared by passing restore despite failed stage-retry cleanup")
	}

	callsBeforeIdle := len(l.sim.CleanupCalls())
	v.mu.Lock()
	v.updating = nil
	v.mu.Unlock()
	deadline := time.Now().Add(10 * time.Second)
	for {
		v.mu.Lock()
		dirty := v.dirty
		v.mu.Unlock()
		if !dirty {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("idle cleanup did not clear v.dirty after failed stage-retry cleanup")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if calls := l.sim.CleanupCalls()[callsBeforeIdle:]; !slices.Contains(calls, ":true") {
		t.Fatalf("post-job idle cleanup calls = %q, want \":true\"", calls)
	}
}

func TestCandidateCleanupSkippedRestoreNotesRecordedAsJobEvents(t *testing.T) {
	l, _ := compareLab(t, nil)
	d := l.waitDevice(func(d api.Device) bool { return len(d.Facts.Stack) > 0 })
	if code, _, body := l.set(harnessToken, api.SetRequest{
		Name:  "new-aura-note",
		Items: []api.SetItem{{Package: "aura", Source: api.SetRepo, Ref: "1.0.0b20-1"}, {Package: "linux-aurora", Source: api.SetRepo, Ref: candidateKernel}},
	}, "/api/sets"); code != 200 {
		t.Fatalf("set: %d %s", code, body)
	}
	const wantNote = "skipping boot.bin restore for candidate job j1: live image does not match candidate or recorded known-good hash"
	l.sim.SetCandidateCleanupNotes([]string{wantNote})

	j := l.mustCompare(api.CompareRequest{Before: api.CompareCurrent, After: "new-aura-note"})
	l.expect(j, api.OutcomePass)

	found := false
	for _, ev := range j.Events {
		if strings.Contains(ev.Msg, "removing the candidate: "+wantNote) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected skipped restore note in job events, got: %+v", j.Events)
	}

	v := l.s.dev(d.Name)
	v.mu.Lock()
	dirty := v.dirty
	pending := v.d.PendingCandidateJob
	v.mu.Unlock()
	if dirty || pending != "" {
		t.Fatalf("dirty=%v pendingCandidateJob=%q, want false and empty after non-fatal cleanup note", dirty, pending)
	}
}
