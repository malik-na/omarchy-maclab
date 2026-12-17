package server

import (
	"errors"
	"slices"
	"strings"
	"testing"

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

func TestPreJobCleanupFailureLogsEventAndContinuesWhenUntagged(t *testing.T) {
	l := newLab(t, true)
	l.baseline()

	// Fail the pre-job CmdCleanup{All: true} while the Mac is on its known-good kernel,
	// then clear the error during staging so restore succeeds.
	l.sim.SetCleanupErr(errors.New("injected pre-job cleanup error"))
	l.sim.FailStage(func(int) error {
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
}
