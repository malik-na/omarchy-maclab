package reports

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// handles is reports.db with a clock and an M team, for Mac handles.
type handles struct {
	t     *testing.T
	store *Store
	now   time.Time
	team  map[int64]bool
}

func newHandles(t *testing.T) *handles {
	store, _ := openStore(t)
	h := &handles{t: t, store: store, now: time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC), team: map[int64]bool{}}
	store.SetOnMTeam(func(id int64) bool { return h.team[id] })
	return h
}

func (h *handles) tick() time.Time {
	h.now = h.now.Add(time.Minute)
	return h.now
}

// mac is a Mac labd enrolled, with that handle (0 for none) and keys.
func (h *handles) mac(account int64, handle string, machines ...string) string {
	h.t.Helper()
	key := NewDeviceKey()
	if err := h.store.EnsureMac(key, account, handle, false, h.tick()); err != nil {
		h.t.Fatal(err)
	}
	for _, machine := range machines {
		h.key(key, machine)
	}
	return key
}

func (h *handles) key(device, machine string) {
	h.t.Helper()
	if ok, err := h.store.AddMachineKey(device, machine, h.tick()); err != nil || !ok {
		h.t.Fatalf("key %s for %s: %v %v", machine, device, ok, err)
	}
}

func (h *handles) signIn(machine string, account int64, handle string) *MacHandle {
	h.t.Helper()
	_, was, err := h.store.signIn(machine, account, handle, h.tick())
	if err != nil {
		h.t.Fatal(err)
	}
	return was
}

func (h *handles) of(device string) *MacHandle {
	h.t.Helper()
	got, err := h.store.MacHandleOf(device)
	if err != nil {
		h.t.Fatal(err)
	}
	return got
}

func (h *handles) is(device, handle, state string) {
	h.t.Helper()
	if got := h.of(device); got.Handle != handle || got.State() != state {
		h.t.Errorf("the Mac's handle is @%s %s, want @%s %s", got.Handle, got.State(), handle, state)
	}
}

// A Maintainer's handle is not validated; a sign-in from the Mac as the
// same account validates it while that account is on the M team, and one
// as another account takes its place.
func TestAMacHandleIsValidatedBySigningInFromTheMac(t *testing.T) {
	h := newHandles(t)
	h.team[1] = true
	mac := h.mac(1, "ada", "key-a")
	h.is(mac, "ada", HandleNotValidated)
	h.signIn("key-a", 1, "ada")
	h.is(mac, "ada", HandleValidated)
	if err := h.store.SetOnTeam(1, false, h.tick()); err != nil {
		t.Fatal(err)
	}
	h.is(mac, "ada", HandleNotOnTeam)
	was := h.signIn("key-a", 2, "bea")
	if was == nil || was.Handle != "ada" {
		t.Errorf("the handle a sign-in replaced: %+v", was)
	}
	h.is(mac, "bea", HandleNotOnTeam)
	if ended, err := h.store.EndSignInsOf(2); err != nil || ended != 1 {
		t.Fatalf("signed out %d: %v", ended, err)
	}
	h.is(mac, "bea", HandleNotValidated)
}

// A Mac signed in from the Mac keeps its handle against a Maintainer's,
// unless replaced: its keys are then signed out and the new handle is not
// validated.
func TestAssigningOverASignedInMacNeedsReplace(t *testing.T) {
	h := newHandles(t)
	h.team[1], h.team[2] = true, true
	mac := h.mac(0, "", "key-a")
	h.is(mac, "", HandleNone)
	h.signIn("key-a", 1, "ada")
	var signedIn ErrSignedInAs
	if _, err := h.store.AssignHandle(mac, 2, "bea", false, h.tick()); !errors.As(err, &signedIn) || signedIn.Handle != "ada" {
		t.Fatalf("assigned over a sign-in: %v", err)
	}
	h.is(mac, "ada", HandleValidated)
	if _, err := h.store.AssignHandle(mac, 1, "ada", false, h.tick()); err != nil {
		t.Errorf("the same account again: %v", err)
	}
	h.is(mac, "ada", HandleValidated)
	if _, err := h.store.AssignHandle(mac, 2, "bea", true, h.tick()); err != nil {
		t.Fatal(err)
	}
	h.is(mac, "bea", HandleNotValidated)
	if s, _ := h.store.SignInOf("key-a"); s != nil {
		t.Errorf("the replaced sign-in stayed: %+v", s)
	}
}

// A Mac keeps every Machine key it had: its state is its latest key's, and
// a key another enrolled Mac holds is never taken. A Retired Mac's key, or
// that of a Mac known only by its sign-in, moves to the Mac it joins with.
func TestAMacHoldsEveryMachineKeyItHad(t *testing.T) {
	h := newHandles(t)
	h.team[1] = true
	mac := h.mac(1, "ada", "key-old")
	h.signIn("key-old", 1, "ada")
	h.is(mac, "ada", HandleValidated)
	h.key(mac, "key-new") // reinstalled: the new key is not signed in yet
	h.is(mac, "ada", HandleNotValidated)
	h.signIn("key-new", 1, "ada")
	h.is(mac, "ada", HandleValidated)

	other := h.mac(0, "", "key-other", "key-other-old")
	if ok, err := h.store.AddMachineKey(mac, "key-other", h.tick()); err != nil || ok {
		t.Errorf("took another Mac's key: %v %v", ok, err)
	}
	if err := h.store.RetireMac(other, h.tick()); err != nil {
		t.Fatal(err)
	}
	// The Retired Mac joins again: one of its keys proves it, and all come.
	h.key(mac, "key-other")
	for _, machine := range []string{"key-other", "key-other-old"} {
		if held, _ := h.store.DeviceKeyOf(machine); held != mac {
			t.Errorf("%s is %q's, want the Mac's", machine, held)
		}
	}
	if _, err := h.store.MacHandleOf(other); !errors.Is(err, ErrNoMac) {
		t.Errorf("the Retired Mac stayed once its keys moved: %v", err)
	}

	h.signIn("key-alone", 1, "ada")
	alone, _ := h.store.DeviceKeyOf("key-alone")
	if got := h.of(alone); !got.Standalone || got.State() != HandleValidated {
		t.Errorf("a Mac known by its sign-in: %+v", got)
	}
	h.key(mac, "key-alone")
	if _, err := h.store.MacHandleOf(alone); !errors.Is(err, ErrNoMac) {
		t.Errorf("the sign-in's Mac stayed once its key moved: %v", err)
	}
}

// Blocked or Forgotten, a person's handle comes off every Mac; a Retired
// Mac keeps its handle, greyed.
func TestBlockedForgottenAndRetiredHandles(t *testing.T) {
	h := newHandles(t)
	h.team[1] = true
	blocked, forgotten, retired := h.mac(1, "ada", "key-a"), h.mac(2, "bea", "key-b"), h.mac(3, "cy", "key-c")
	h.signIn("key-a", 1, "ada")
	if _, err := h.store.ClearHandlesOf(1, h.tick()); err != nil {
		t.Fatal(err)
	}
	h.is(blocked, "", HandleNone)
	if err := h.store.Forget(2, "bea"); err != nil {
		t.Fatal(err)
	}
	h.is(forgotten, "", HandleNone)
	if err := h.store.RetireMac(retired, h.tick()); err != nil {
		t.Fatal(err)
	}
	h.is(retired, "cy", HandleRetired)
	if err := h.store.RenameHandle(3, "cyrus", h.tick()); err != nil {
		t.Fatal(err)
	}
	h.is(retired, "cyrus", HandleRetired)
}

// labd starting makes a Mac of each sign-in no Mac holds, and sets every
// state again.
func TestSettleAllMakesTheSignedInMacs(t *testing.T) {
	h := newHandles(t)
	if _, err := h.store.db.Exec(`INSERT INTO mac_sign_ins (machine_id, account_id, handle, created_at, updated_at) VALUES ('key-old-site', 7, 'gus', ?, ?)`, h.now.UnixMicro(), h.now.UnixMicro()); err != nil {
		t.Fatal(err)
	}
	h.team[7] = true
	if err := h.store.SettleAll(h.tick()); err != nil {
		t.Fatal(err)
	}
	got, err := h.store.MacHandleOfMachine("key-old-site")
	if err != nil || got == nil || got.Handle != "gus" || got.State() != HandleValidated || !got.Standalone {
		t.Fatalf("the old site's sign-in: %+v %v", got, err)
	}
	if err := h.store.SettleAll(h.tick()); err != nil {
		t.Fatal(err)
	}
	if n := h.store.list(t, `SELECT device_key FROM mac_handles`); len(n) != 1 {
		t.Errorf("%d Macs after a second start", len(n))
	}
}

// The matrix counts a Mac once whichever of its keys signed its runs, and
// two Macs of one board signed in as one person as two.
func TestTheMatrixCountsByMac(t *testing.T) {
	s := newShelf(t)
	one := &MacHandle{DeviceKey: NewDeviceKey()}
	two := &MacHandle{DeviceKey: NewDeviceKey()}
	for _, r := range []struct {
		machine string
		mac     *MacHandle
	}{{"a-old", one}, {"a-new", one}, {"b", two}} {
		report := s.add(golden(t, "m2-max-image2"), r.machine)
		report.Handle, report.AccountID, report.Mac = "ada", 1, r.mac
	}
	if got := MachineCount(s.published().Runs()); got != 2 {
		t.Errorf("%d machines, want 2", got)
	}
	s = newShelf(t)
	for _, machine := range []string{"a", "b"} {
		report := s.add(golden(t, "m2-max-image2"), machine)
		report.Handle, report.AccountID = "ada", 1
	}
	if got := MachineCount(s.published().Runs()); got != 1 {
		t.Errorf("runs no Mac holds the keys of count as the old site counted them: %d, want 1", got)
	}
}

// A report carries the handle of the Mac its key is of, as it is now.
func TestAReportCarriesItsMacsHandle(t *testing.T) {
	h := newHandles(t)
	h.team[1] = true
	mac := h.mac(1, "ada", "key-a")
	h.store.addReport(t, "with-mac", `{}`, h.now)
	if _, err := h.store.db.Exec(`UPDATE reports SET machine_id = 'key-a' WHERE public_id = 'with-mac'`); err != nil {
		t.Fatal(err)
	}
	h.store.addReport(t, "no-mac", `{}`, h.now)
	report, err := h.store.Report("with-mac")
	if err != nil || report.Mac == nil || report.Mac.DeviceKey != mac || report.Mac.State() != HandleNotValidated {
		t.Fatalf("the report's Mac: %+v %v", report, err)
	}
	if report, err := h.store.Report("no-mac"); err != nil || report.Mac != nil || report.Mac.State() != HandleNone {
		t.Errorf("a report no Mac holds the key of: %+v %v", report, err)
	}
}

// The exports name each report's Mac handle bare, with its state, for
// anyone: CC0 like the rest.
func TestTheExportsNameTheMacHandle(t *testing.T) {
	s := newShelf(t)
	s.add(golden(t, "m2-max-image2"), "a").Mac = &MacHandle{DeviceKey: NewDeviceKey(), AccountID: 1, Handle: "ada", SignedIn: true, OnTeam: true}
	s.add(golden(t, "m2-max-image2"), "b")
	p := s.published()
	urlFor := func(run *Run) string { return "https://lab.example/reports/" + run.PublicID }
	csv := string(p.ReportsCSV(p.Filter(nil, ListKeys), urlFor))
	if !strings.Contains(csv, `,"mac_handle","mac_handle_state"`+"\r\n") || !strings.Contains(csv, `,"ada","validated"`+"\r\n") || !strings.Contains(csv, `,"","none"`+"\r\n") {
		t.Errorf("reports.csv:\n%s", csv)
	}
	json := string(p.ReportsJSON(p.Filter(nil, ListKeys), urlFor, s.at))
	if !strings.Contains(json, `"mac_handle":"ada","mac_handle_state":"validated"`) || !strings.Contains(json, `"mac_handle":null,"mac_handle_state":"none"`) {
		t.Errorf("reports.json: %s", json)
	}
}

// A refreshed handle stays when labd starts again, and a replace signs out
// every key of the Mac signed in as another account.
func TestARenameStaysAndAReplaceSignsEveryKeyOut(t *testing.T) {
	h := newHandles(t)
	mac := h.mac(1, "ada", "key-a", "key-b")
	h.signIn("key-a", 1, "ada")
	h.signIn("key-b", 2, "bea")
	if err := h.store.RenameHandle(2, "bea-renamed", h.tick()); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SettleAll(h.tick()); err != nil {
		t.Fatal(err)
	}
	h.is(mac, "bea-renamed", HandleNotOnTeam)
	// An assignment's spelling, fresh from GitHub, reaches the sign-ins too.
	other := h.mac(0, "", "key-c")
	if _, err := h.store.AssignHandle(other, 2, "bea-again", false, h.tick()); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SettleAll(h.tick()); err != nil {
		t.Fatal(err)
	}
	h.is(mac, "bea-again", HandleNotOnTeam)
	h.is(other, "bea-again", HandleNotValidated)
	if _, err := h.store.AssignHandle(mac, 3, "cy", true, h.tick()); err != nil {
		t.Fatal(err)
	}
	h.is(mac, "cy", HandleNotValidated)
	for _, machine := range []string{"key-a", "key-b"} {
		if s, _ := h.store.SignInOf(machine); s != nil && s.AccountID != 3 {
			t.Errorf("%s is still signed in as @%s", machine, s.Handle)
		}
	}
}

// A Mac's state is its current key's, the key used last: one that signed in
// under key A, ran under an unsigned key B, then ran under A again is
// validated again.
func TestAnEarlierKeyUsedAgainIsTheCurrentKey(t *testing.T) {
	h := newHandles(t)
	h.team[1] = true
	mac := h.mac(1, "ada", "key-a")
	h.signIn("key-a", 1, "ada")
	h.is(mac, "ada", HandleValidated)
	h.key(mac, "key-b")
	h.is(mac, "ada", HandleNotValidated)
	h.key(mac, "key-a")
	h.is(mac, "ada", HandleValidated)
	h.key(mac, "key-b")
	h.is(mac, "ada", HandleNotValidated)
}

// Signing out the current key leaves it current: the Mac is not validated,
// whatever an older key is signed in as.
func TestSigningOutTheCurrentKeyLeavesItCurrent(t *testing.T) {
	h := newHandles(t)
	h.team[1], h.team[2] = true, true
	mac := h.mac(0, "", "key-a", "key-b")
	h.signIn("key-b", 2, "bea")
	h.signIn("key-a", 1, "ada")
	h.is(mac, "ada", HandleValidated)
	signIn, _ := h.store.SignInOf("key-a")
	if ended, err := h.store.endSignIn(*signIn, h.tick()); err != nil || !ended {
		t.Fatal(ended, err)
	}
	h.is(mac, "ada", HandleNotValidated)
	// A key the Mac is known by, tied again, does not become current.
	if ok, err := h.store.TieMachineKey(mac, "key-b", h.tick()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	h.is(mac, "ada", HandleNotValidated)
}

// A sign-in from the lab ties its key and signs it in only while the Mac's
// handle is the one the person was asked about; a handle changed meanwhile
// changes nothing, and a key another Mac holds is refused.
func TestASignInFromTheLabReplacesOnlyTheHandleItWasAskedAbout(t *testing.T) {
	h := newHandles(t)
	mac := h.mac(10, "owner", "key:a")
	asked := h.of(mac)
	h.signIn("key:a", 20, "grace") // from the Mac, after the person was asked
	if _, err := h.store.signInFromLab(mac, "key:b", 30, "ravi", asked.AccountID, asked.Handle, h.tick()); !errors.Is(err, ErrHandleChanged) {
		t.Fatalf("over a handle changed meanwhile: %v", err)
	}
	if got := h.of(mac); got.Handle != "grace" || !got.SignedIn {
		t.Errorf("the handle after a refused sign-in: %+v", got)
	}
	if key, _ := h.store.DeviceKeyOf("key:b"); key != "" {
		t.Errorf("a refused sign-in tied its key to %q", key)
	}

	now := h.of(mac)
	if _, err := h.store.signInFromLab(mac, "key:b", 30, "ravi", now.AccountID, now.Handle, h.tick()); err != nil {
		t.Fatal(err)
	}
	if got := h.of(mac); got.Handle != "ravi" || got.AccountID != 30 || !got.SignedIn {
		t.Errorf("the handle after the sign-in: %+v", got)
	}
	// Another key of the Mac signed in later, in the same tick of the
	// clock, does not keep the handle from the lab's sign-in.
	h.signIn("key:a", 20, "grace")
	h.now = h.now.Add(-time.Minute)
	now = h.of(mac)
	if _, err := h.store.signInFromLab(mac, "key:b", 30, "ravi", now.AccountID, now.Handle, h.now); err != nil {
		t.Fatal(err)
	}
	if got := h.of(mac); got.Handle != "ravi" || !got.SignedIn {
		t.Errorf("the handle after a sign-in older than another key's: %+v", got)
	}
	other := h.mac(40, "linus", "key:c")
	if _, err := h.store.signInFromLab(mac, "key:c", 30, "ravi", 30, "ravi", h.tick()); !errors.Is(err, ErrAnotherMacsKey) {
		t.Errorf("another Mac's key: %v", err)
	}
	if got := h.of(other); got.Handle != "linus" {
		t.Errorf("the other Mac: %+v", got)
	}
}
