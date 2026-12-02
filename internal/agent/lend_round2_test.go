package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/window"
)

func TestArrivePreservesEmptySavedWindowAndFailsClosedOnCorrupt(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	vol := &Config{Enrollment: api.AgentEnrollment{Enrollment: api.Enrollment{Kind: api.KindVolunteer}}}

	// 1. Fresh Mac (no availability.json): arrives with "always".
	fresh := t.TempDir()
	if err := arrive(fresh, vol, now); err != nil {
		t.Fatalf("arrive fresh: %v", err)
	}
	got, set, err := readWindow(fresh)
	if err != nil || !set || len(got.Rules) != 1 || got.Rules[0] != window.Always {
		t.Fatalf("fresh window = (%+v, set=%v, err=%v), want always", got, set, err)
	}

	// 2. Saved empty schedule (rules: []): MUST stay closed, never widened to always.
	closed := t.TempDir()
	b, _ := json.Marshal(window.Settings{Rules: []window.Rule{}, RulesAt: now.Add(-time.Hour)})
	if err := os.WriteFile(filepath.Join(closed, windowFile), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := arrive(closed, vol, now); err != nil {
		t.Fatalf("arrive closed: %v", err)
	}
	got, set, err = readWindow(closed)
	if err != nil || !set || len(got.Rules) != 0 {
		t.Fatalf("closed window = (%+v, set=%v, err=%v), want preserved empty schedule", got, set, err)
	}

	// 3. Corrupt availability.json: MUST fail closed instead of widening to always.
	corrupt := t.TempDir()
	if err := os.WriteFile(filepath.Join(corrupt, windowFile), []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := arrive(corrupt, vol, now); err == nil || !strings.Contains(err.Error(), "Availability window") {
		t.Fatalf("corrupt window should fail closed, got %v", err)
	}
}

func TestRemoveWaitPIDIfMatchDoesNotClobberNewerGate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wait-for-test.json")

	older := waitPIDRecord{PID: 1001, StartTime: "111", Expires: time.Now().Add(time.Hour)}
	newer := waitPIDRecord{PID: 2002, StartTime: "222", Expires: time.Now().Add(time.Hour)}

	b, _ := json.Marshal(newer)
	if err := writeAtomicSecret(path, append(b, '\n')); err != nil {
		t.Fatal(err)
	}

	// Old waiter exiting must NOT delete newer gate.
	removeWaitPIDIfMatch(path, &older)
	cur, valid, err := readWaitPIDFile(path)
	if err != nil || !valid || cur.PID != newer.PID || cur.StartTime != newer.StartTime {
		t.Fatalf("newer gate clobbered: cur=%+v valid=%v err=%v", cur, valid, err)
	}

	// Matching waiter removes it cleanly.
	removeWaitPIDIfMatch(path, &newer)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("matching gate was not removed: %v", err)
	}
}

type fakeMaintMac struct {
	work     string
	enrolled *Config
	gotOpt   SetupOptions
}

func (f *fakeMaintMac) Home() (string, string)                    { return "", f.work }
func (f *fakeMaintMac) JoinFacts(string) JoinFacts                { return JoinFacts{EUID: 0, Enrolled: f.enrolled} }
func (f *fakeMaintMac) Facts() api.Facts                          { return api.Facts{} }
func (f *fakeMaintMac) LeaveOther(context.Context, *Config) error { return nil }
func (f *fakeMaintMac) SetUp(_ context.Context, o SetupOptions, _ *Config) error {
	f.gotOpt = o
	return nil
}

func TestTokenlessSetupPreservesRecordedGUIUser(t *testing.T) {
	mac := &fakeMaintMac{
		work: t.TempDir(),
		enrolled: &Config{
			Server:  "https://lab.example",
			Name:    "test-mac",
			GUIUser: "desktop-owner",
		},
	}
	if err := Setup(context.Background(), SetupOptions{Mac: mac}); err != nil {
		t.Fatalf("tokenless Setup: %v", err)
	}
	if mac.gotOpt.GUIUser != "desktop-owner" {
		t.Fatalf("tokenless Setup GUIUser = %q, want preserved desktop-owner", mac.gotOpt.GUIUser)
	}
}
