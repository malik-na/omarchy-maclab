package agent

import (
	"context"
	"io"
	"log"
	"slices"
	"testing"

	"github.com/omacom/omarchy-maclab/internal/api"
)

// holdWatchSystem is a Mac whose tests see which suspend inhibitors the agent
// holds as they run: a held one refuses `systemctl suspend`.
type holdWatchSystem struct {
	*Sim
	a      *Agent
	during []string
}

func (s *holdWatchSystem) RunTest(ctx context.Context, job string, t api.TestSpec, fetch Fetcher, quiet Quieter, outDir string) api.TestResult {
	s.a.keepAwake() // checkins and the window tick run it throughout a test
	s.during = s.Inhibitors()
	return api.TestResult{Name: t.Name, Passed: true}
}

func jobHoldAgent(t *testing.T) (*Agent, *holdWatchSystem) {
	t.Helper()
	sys := &holdWatchSystem{Sim: NewSim(t.TempDir())}
	a := New(&Config{Server: "http://127.0.0.1:1", Secret: "test", WorkDir: t.TempDir()}, sys, log.New(io.Discard, "", 0))
	sys.a = a
	bootID, _, _ := sys.Identity()
	a.kind = api.KindVolunteer
	a.running["c1"] = runningCmd{c: api.Command{ID: "c1", JobID: "j1"}, bootID: bootID}
	a.keepAwake()
	if !slices.Contains(sys.Inhibitors(), "sleep") {
		t.Fatalf("a Volunteer's Mac holding a job isn't kept awake: %q", sys.Inhibitors())
	}
	return a, sys
}

// The suspend test's own `systemctl suspend` is refused while lab-agent holds
// the job's block inhibitor, so the hold is off for the test and back after.
func TestSuspendTestRunsWithoutTheJobsHold(t *testing.T) {
	a, sys := jobHoldAgent(t)
	a.runTest(context.Background(), "j1", api.TestSpec{Name: "suspend", Builtin: suspendDevicesTest}, nil, t.TempDir())
	if slices.Contains(sys.during, "sleep") {
		t.Fatalf("lab-agent held a sleep inhibitor during the suspend test: %q", sys.during)
	}
	if !slices.Contains(sys.Inhibitors(), "sleep") {
		t.Fatalf("the job's hold wasn't taken back after the suspend test: %q", sys.Inhibitors())
	}
}

// Every other test runs with the Mac held awake.
func TestOtherTestsRunWithTheJobsHold(t *testing.T) {
	a, sys := jobHoldAgent(t)
	a.runTest(context.Background(), "j1", api.TestSpec{Name: "other", Builtin: "x"}, nil, t.TempDir())
	if !slices.Contains(sys.during, "sleep") {
		t.Fatalf("the Mac wasn't held awake during another test: %q", sys.during)
	}
}

// A job that ends during the suspend test leaves no hold behind.
func TestSuspendTestEndingAfterItsJobTakesNoHold(t *testing.T) {
	a, sys := jobHoldAgent(t)
	resume := a.pauseAwake()
	a.mu.Lock()
	delete(a.running, "c1")
	a.mu.Unlock()
	resume()
	resume()
	if in := sys.Inhibitors(); len(in) != 0 {
		t.Fatalf("held %q with no job", in)
	}
}
