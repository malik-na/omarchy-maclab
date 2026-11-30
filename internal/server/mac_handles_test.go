package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/reports"
)

// handleIs fails the test unless the Mac's handle, as everyone sees it, is
// that handle in that state.
func (l *signInLab) handleIs(v *dev, handle, state string) {
	l.t.Helper()
	got := l.s.viewFor(caller{}, v).MacHandle
	if got == nil || got.Handle != handle || got.State != state {
		l.t.Errorf("%s's handle is %v, want @%s %s", v.snapshot().Name, got, handle, state)
	}
}

// A Maintainer assigns a Lab-owned Mac a handle on its page: not validated
// until that account signs in from the Mac, and only a replace overwrites a
// sign-in from the Mac. Each assignment is a People record line and one
// line for "Agents"; the handle is public.
func TestAMaintainerAssignsAMacHandle(t *testing.T) {
	l := publishLab(t, nil)
	ravi := l.lrMaintainer()
	l.lrMember(edithID)
	l.signedIn(graceID)
	v := l.lrMac("m2-max", "j416c", nil)
	agents := l.toldAgents()

	if w := ravi.form("/macs/m2-max/handle", "handle", "@grace", "back", "mac"); w.Code != http.StatusSeeOther {
		t.Fatalf("assign @grace: %d %s", w.Code, refusalIn(w.Body.String()))
	}
	l.handleIs(v, "grace", reports.HandleNotValidated)
	if got := strings.Join(agents.lines(), "\n"); got != "ravi made grace the handle of m2-max." {
		t.Errorf(`"Agents" was told %q`, got)
	}
	if got := l.recordLines(1); len(got) != 1 || got[0] != "@ravi set the Mac handle of m2-max to @grace" {
		t.Errorf("the People record: %q", got)
	}

	// The first report ties the Mac's key; a sign-in from the Mac as grace
	// is grace, off the M team.
	if _, err := l.s.omtPublish(l.ran("j-base", "m2-max", 0, nil, func(j *api.Job) { j.Spec.Baseline, j.DeviceID = true, "d-m2-max" }), Person{}); err != nil {
		t.Fatal(err)
	}
	l.mustMacSignIn("m2-max", graceID)
	l.handleIs(v, "grace", reports.HandleNotOnTeam)
	if page := l.browser().page("/reports"); !strings.Contains(page, `<span class="mac-handle-name">@grace</span> <span class="mac-handle-state">not on M team</span>`) {
		t.Error("the public reports list does not show the Mac's handle")
	}
	if w := ravi.form("/macs/m2-max/handle", "handle", "edith", "back", "mac"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "signed in as @grace from the Mac") {
		t.Errorf("assigning over a sign-in: %d %s", w.Code, refusalIn(w.Body.String()))
	}
	l.handleIs(v, "grace", reports.HandleNotOnTeam)
	if w := ravi.form("/macs/m2-max/handle", "handle", "edith", "replace", "on", "back", "mac"); w.Code != http.StatusSeeOther {
		t.Fatalf("replace with @edith: %d %s", w.Code, refusalIn(w.Body.String()))
	}
	l.handleIs(v, "edith", reports.HandleNotValidated)
	if signIns := l.macSignIns(graceID); len(signIns) != 0 {
		t.Errorf("the replaced sign-in stayed: %+v", signIns)
	}
	l.mustMacSignIn("m2-max", edithID)
	l.handleIs(v, "edith", reports.HandleValidated)
	if got := l.s.viewFor(caller{maintainer: "ravi"}, v).SignIn; got != "" {
		t.Errorf("a validated Mac is said to make Community runs: %q", got)
	}

	// The M team's mark changes the state at once.
	ravi.did(personPath(edithID, "m-team/remove"), "sure", "yes")
	l.handleIs(v, "edith", reports.HandleNotOnTeam)
	ravi.did("/people/mark", "handle", "edith", "as", "m-team")
	l.handleIs(v, "edith", reports.HandleValidated)

	// Nobody else assigns a handle.
	edith := l.signedIn(edithID)
	if w := edith.form("/macs/m2-max/handle", "handle", "grace", "back", "mac"); w.Code == http.StatusSeeOther {
		t.Error("an M team member assigned a handle")
	}
	l.handleIs(v, "edith", reports.HandleValidated)
}

// recordLines are the newest People record lines as one reads them.
func (l *signInLab) recordLines(n int) []string {
	l.t.Helper()
	lines, err := l.s.store.recordLines(n)
	if err != nil {
		l.t.Fatal(err)
	}
	var out []string
	for _, line := range lines {
		text := "@" + line.Actor + " " + line.What
		if line.About != "" {
			text += " @" + line.About
		}
		out = append(out, text)
	}
	return out
}

// A Blocked account is no Mac's handle: assigning one is refused, and a
// Block takes the handle off every Mac. A Retired Mac keeps its handle,
// greyed.
func TestBlockedAndRetiredHandles(t *testing.T) {
	l := publishLab(t, nil)
	ravi := l.lrMaintainer()
	l.signedIn(graceID)
	l.signedIn(edithID)
	blocked, retired := l.lrMac("m2-max", "j416c", nil), l.lrMac("m1-pro", "j316s", nil)
	for mac, handle := range map[string]string{"m2-max": "grace", "m1-pro": "edith"} {
		if w := ravi.form("/macs/"+mac+"/handle", "handle", handle, "back", "mac"); w.Code != http.StatusSeeOther {
			t.Fatalf("assign @%s to %s: %d %s", handle, mac, w.Code, refusalIn(w.Body.String()))
		}
	}
	ravi.did(personPath(graceID, "block"), "reason", "", "sure", "yes")
	l.handleIs(blocked, "", reports.HandleNone)
	if w := ravi.form("/macs/m2-max/handle", "handle", "grace", "back", "mac"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Blocked") {
		t.Errorf("assigning a Blocked account: %d %s", w.Code, refusalIn(w.Body.String()))
	}
	if err := l.s.endEnrollment(retired, leaving{how: leftByMaintainer, by: Person{Handle: "ravi"}}); err != nil {
		t.Fatal(err)
	}
	h, err := l.s.reports.MacHandleOf(retired.snapshot().DeviceKey)
	if err != nil || h.Handle != "edith" || h.State() != reports.HandleRetired {
		t.Errorf("a Retired Mac's handle: %+v %v", h, err)
	}
}

// labd starting gives each Mac a handle: a Lab-owned Mac the lab's first
// Admin's, a Volunteer's Mac its Volunteer's, and a Mac the lab knows only
// by a sign-in that sign-in's.
func TestStartingGivesEveryMacAHandle(t *testing.T) {
	l := publishLab(t, nil)
	l.signedIn(ownerID)
	l.signedIn(graceID)
	owned := l.lrMac("m2-max", "j416c", nil)
	lent := l.lrMac("m1-pro", "j316s", func(d *api.Device) { d.Kind, d.VolunteerID = api.KindVolunteer, graceID })
	l.mustMacSignIn("never-enrolled", edithID)
	l.s.seedMacHandles()
	l.handleIs(owned, "owner", reports.HandleNotValidated)
	l.handleIs(lent, "grace", reports.HandleNotValidated)
	if h, err := l.s.reports.MacHandleOfMachine(machineIDOf(t, "never-enrolled")); err != nil || h == nil || h.Handle != "edith" || !h.Standalone {
		t.Errorf("a Mac known by its sign-in: %+v %v", h, err)
	}
	before := l.countIn("reports.db", `SELECT count(*) FROM mac_handles`)
	l.s.seedMacHandles()
	if after := l.countIn("reports.db", `SELECT count(*) FROM mac_handles`); after != before {
		t.Errorf("a second start made %d Macs more", after-before)
	}
}

// A sign-in from the Mac as another account than its handle takes the
// handle's place, and the People record says so.
func TestASignInFromTheMacReplacesItsHandle(t *testing.T) {
	l := publishLab(t, nil)
	ravi := l.lrMaintainer()
	l.signedIn(graceID)
	v := l.lrMac("m2-max", "j416c", nil)
	if w := ravi.form("/macs/m2-max/handle", "handle", "grace", "back", "mac"); w.Code != http.StatusSeeOther {
		t.Fatalf("assign @grace: %d", w.Code)
	}
	if _, err := l.s.omtPublish(l.ran("j-base", "m2-max", 0, nil, func(j *api.Job) { j.Spec.Baseline, j.DeviceID = true, "d-m2-max" }), Person{}); err != nil {
		t.Fatal(err)
	}
	l.mustMacSignIn("m2-max", edithID)
	l.handleIs(v, "edith", reports.HandleNotOnTeam)
	if got := l.recordLines(1); len(got) != 1 || got[0] != "@edith signed in from m2-max, replacing its Mac handle @grace" {
		t.Errorf("the People record: %q", got)
	}
}

// A handle change is never made without its People record line: when the
// line cannot be written, the handle stays and "Agents" is told nothing.
func TestAHandleChangeIsNotMadeWithoutItsRecord(t *testing.T) {
	l := publishLab(t, nil)
	ravi := l.lrMaintainer()
	l.signedIn(graceID)
	v := l.lrMac("m2-max", "j416c", nil)
	agents := l.toldAgents()
	if _, err := l.s.store.db.Exec(`ALTER TABLE people_record RENAME TO people_record_away`); err != nil {
		t.Fatal(err)
	}
	if w := ravi.form("/macs/m2-max/handle", "handle", "grace", "back", "mac"); w.Code == http.StatusSeeOther {
		t.Fatal("the handle was assigned with no record")
	}
	l.handleIs(v, "", reports.HandleNone)
	if got := agents.lines(); len(got) != 0 {
		t.Errorf(`"Agents" was told %q`, got)
	}
	if _, err := l.s.store.db.Exec(`ALTER TABLE people_record_away RENAME TO people_record`); err != nil {
		t.Fatal(err)
	}
	if w := ravi.form("/macs/m2-max/handle", "handle", "grace", "back", "mac"); w.Code != http.StatusSeeOther {
		t.Fatalf("the retry: %d %s", w.Code, refusalIn(w.Body.String()))
	}
	l.handleIs(v, "grace", reports.HandleNotValidated)
	if got := l.recordLines(1); len(got) != 1 || got[0] != "@ravi set the Mac handle of m2-max to @grace" {
		t.Errorf("the People record: %q", got)
	}
}
