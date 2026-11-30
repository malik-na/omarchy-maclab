package server

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/reports"
	"github.com/omacom/omarchy-maclab/internal/sshsig"
)

// macAgent plays a Mac's lab-agent for `lab sign-in`: it takes the Mac's
// commands as a check-in does and signs each challenge with the Machine
// key made from key's name (macKey), as the Mac's desktop user's. Until
// quiet is set it answers; got is every sign-in command it took.
type macAgent struct {
	mu    sync.Mutex
	key   string
	quiet bool
	got   []api.Command
	// first, when set, runs once, as the Mac takes its first challenge.
	first func()
}

func (l *signInLab) answersSignIn(v *dev, key string) *macAgent {
	l.t.Helper()
	m := &macAgent{key: key}
	stop := make(chan struct{})
	done := make(chan struct{})
	l.t.Cleanup(func() { close(stop); <-done })
	go func() {
		defer close(done)
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			m.mu.Lock()
			quiet, key := m.quiet, m.key
			m.mu.Unlock()
			if quiet {
				continue
			}
			resp := v.deliver(v.snapshot().BootID)
			var results []api.CommandResult
			for _, c := range resp.Commands {
				r := api.CommandResult{ID: c.ID, OK: true}
				if c.Kind == api.CmdSignIn {
					m.mu.Lock()
					m.got = append(m.got, c)
					first := m.first
					m.first = nil
					m.mu.Unlock()
					if first != nil {
						first()
					}
					var args api.SignInChallenge
					json.Unmarshal(c.Args, &args)
					k := macKey(key)
					r.Output, _ = json.Marshal(api.SignInProof{PublicKey: sshsig.PublicKey(k.Public().(ed25519.PublicKey)), Signature: string(sshsig.Sign(k, api.SignInNamespace, []byte(args.Challenge)))})
				}
				results = append(results, r)
			}
			if len(results) > 0 {
				v.report(api.Report{Results: results})
			}
		}
	}()
	return m
}

// signInLines are the lines "Agents" was told of Mac sign-ins.
func signInLines(a *agentsTold) []string {
	var out []string
	for _, line := range a.lines() {
		if strings.Contains(line, " in from the lab") {
			out = append(out, line)
		}
	}
	return out
}

func (m *macAgent) commands() []api.Command {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]api.Command(nil), m.got...)
}

// labTokens are the Lab tokens the tests' `lab` runs with, by person.
var labTokens = map[*browser]string{}

// labToken is the browser's person's Lab token, made the first time.
func (b *browser) labToken() string {
	b.l.t.Helper()
	if labTokens[b] == "" {
		labTokens[b] = b.makeToken("laptop", "90")
		b.l.t.Cleanup(func() { delete(labTokens, b) })
	}
	return labTokens[b]
}

// asLab asks labd as `lab` does, with the browser's person's Lab token.
func (b *browser) asLab(method, target, body string) *httptest.ResponseRecorder {
	b.l.t.Helper()
	r := httptest.NewRequest(method, "http://"+labHost+target, strings.NewReader(body))
	r = r.WithContext(onTunnel(r.Context()))
	r.RemoteAddr = "@"
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("CF-Connecting-IP", "203.0.113.9")
	r.Header.Set("Authorization", "Bearer "+b.labToken())
	r.Header.Set("User-Agent", "lab/0.2.0")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	b.l.h.ServeHTTP(w, r)
	return w
}

// startSignIn runs `lab sign-in <mac>` as the browser's person, up to the
// address their browser opens.
func (b *browser) startSignIn(mac string, replace bool) (int, api.MacSignIn, string) {
	b.l.t.Helper()
	body, _ := json.Marshal(api.MacSignInRequest{Replace: replace})
	w := b.asLab("POST", "/api/devices/"+mac+"/sign-in", string(body))
	var t api.MacSignIn
	json.Unmarshal(w.Body.Bytes(), &t)
	return w.Code, t, w.Body.String()
}

func (b *browser) mustStartSignIn(mac string, replace bool) api.MacSignIn {
	b.l.t.Helper()
	code, t, body := b.startSignIn(mac, replace)
	if code != http.StatusOK || t.URL == "" {
		b.l.t.Fatalf("lab sign-in %s: %d %s", mac, code, body)
	}
	return t
}

// gitHubAt opens a `lab sign-in` address in this browser, signs in to the
// fake GitHub as account id, and returns labd's answer to the callback.
func (b *browser) gitHubAt(address string, id int64) *httptest.ResponseRecorder {
	b.l.t.Helper()
	u, err := url.Parse(address)
	if err != nil || u.Scheme+"://"+u.Host != labAddress {
		b.l.t.Fatalf("the sign-in address %q is not at the Lab address", address)
	}
	w := b.do("GET", u.RequestURI(), "")
	if w.Code != http.StatusFound {
		b.l.t.Fatalf("GET %s: %d %s", u.RequestURI(), w.Code, w.Body)
	}
	b.l.gh.SignInAs(id)
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := noFollow.Get(w.Header().Get("Location"))
	if err != nil {
		b.l.t.Fatal(err)
	}
	res.Body.Close()
	back, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		b.l.t.Fatal(err)
	}
	return b.do("GET", back.RequestURI(), "")
}

// waitSignIn is what the waiting `lab sign-in` hears.
func (b *browser) waitSignIn(mac string, t api.MacSignIn) api.MacSignIn {
	b.l.t.Helper()
	w := b.asLab("GET", "/api/devices/"+mac+"/sign-in/"+t.ID+"?wait=1", "")
	var got api.MacSignIn
	if line := heldLast(b.l.t, w.Body.String()); w.Code != http.StatusOK || line.Error != "" || json.Unmarshal(line.Result, &got) != nil {
		b.l.t.Fatalf("the wait for lab sign-in %s: %d %s", mac, w.Code, w.Body)
	}
	return got
}

// A Maintainer signs a Lab-owned Mac in from their own computer: GitHub in
// their browser, then the Mac's lab-agent signs labd's challenge. The Mac's
// handle stays its own unless --replace; the change is in the People record
// and told to "Agents", and the Mac's runs are Verified runs from then.
func TestAMaintainerSignsALabOwnedMacInFromTheLab(t *testing.T) {
	l := publishLab(t, nil)
	ravi := l.lrMaintainer()
	l.signedIn(ownerID)
	v := l.lrMac("m2-max", "j416c", nil)
	mac := l.answersSignIn(v, "m2-max")
	ravi.labToken()
	agents := l.toldAgents()
	l.s.seedMacHandles()
	l.handleIs(v, "owner", reports.HandleNotValidated)

	// The handle is the first Admin's: ravi is refused without --replace.
	ticket := ravi.mustStartSignIn("m2-max", false)
	w := l.browser().gitHubAt(ticket.URL, maintainerID)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "m2-max's handle is @owner, and you signed in as @ravi. To make @ravi its handle, run lab sign-in m2-max --replace. Nothing was changed.") {
		t.Errorf("a sign-in as another account than the handle: %d %s", w.Code, w.Body)
	}
	if got := ravi.waitSignIn("m2-max", ticket); got.State != api.MacSignInRefused || !strings.Contains(got.Message, "--replace") {
		t.Errorf("lab sign-in heard %+v", got)
	}
	if n := len(mac.commands()); n != 0 {
		t.Errorf("the Mac was sent %d challenges for a sign-in refused", n)
	}
	l.handleIs(v, "owner", reports.HandleNotValidated)
	if got := l.macSignIns(maintainerID); len(got) != 0 {
		t.Errorf("signed in: %+v", got)
	}

	// The address works once.
	if w := l.browser().do("GET", strings.TrimPrefix(ticket.URL, labAddress), ""); w.Code != http.StatusBadRequest {
		t.Errorf("a used address: %d %s", w.Code, w.Body)
	}

	ticket = ravi.mustStartSignIn("m2-max", true)
	w = l.browser().gitHubAt(ticket.URL, maintainerID)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "m2-max is signed in as @ravi. Its runs are published as Verified runs.") {
		t.Fatalf("lab sign-in --replace: %d %s", w.Code, w.Body)
	}
	if got := ravi.waitSignIn("m2-max", ticket); got.State != api.MacSignInDone || got.Handle != "ravi" || !got.Verified {
		t.Errorf("lab sign-in heard %+v", got)
	}
	l.handleIs(v, "ravi", reports.HandleValidated)
	signIns := l.macSignIns(maintainerID)
	if len(signIns) != 1 || signIns[0].MachineID != machineIDOf(t, "m2-max") {
		t.Errorf("the Mac sign-ins of ravi: %+v", signIns)
	}
	if got := v.snapshot().MachineID; got != machineIDOf(t, "m2-max") {
		t.Errorf("the Mac's machine id is %q", got)
	}
	cmds := mac.commands()
	if len(cmds) != 1 || cmds[0].Maintainer != "ravi" || cmds[0].VolunteerLogin != "" || cmds[0].JobID != "" {
		t.Errorf("the challenges the Mac got: %+v", cmds)
	}
	if got := l.recordLines(1); len(got) != 1 || got[0] != "@ravi signed m2-max in from the lab, replacing its Mac handle @owner" {
		t.Errorf("the People record: %q", got)
	}
	if got := strings.Join(signInLines(agents), "\n"); got != "ravi signed m2-max in from the lab (its handle was owner)." {
		t.Errorf(`"Agents" was told %q`, got)
	}
	// What the Mac reports from now on is a Verified run.
	if report := l.storedReport(l.macUpload("m2-max", "m2-max-image2")); !report.Verified || report.Handle != "ravi" {
		t.Errorf("a report after lab sign-in: verified %v as @%s", report.Verified, report.Handle)
	}

	// Signed in as the handle already, no --replace is needed.
	ticket = ravi.mustStartSignIn("m2-max", false)
	if w := l.browser().gitHubAt(ticket.URL, maintainerID); w.Code != http.StatusOK {
		t.Errorf("a second lab sign-in: %d %s", w.Code, w.Body)
	}
	if got := l.recordLines(1); len(got) != 1 || got[0] != "@ravi signed m2-max in from the lab" {
		t.Errorf("the People record: %q", got)
	}
}

// The GitHub account must be the person's own: the address opened by
// someone else signs nothing in.
func TestALabSignInAddressSignsInOnlyItsOwnPerson(t *testing.T) {
	l := publishLab(t, nil)
	ravi := l.lrMaintainer()
	l.signedIn(ownerID)
	v := l.lrMac("m2-max", "j416c", nil)
	mac := l.answersSignIn(v, "m2-max")
	l.s.seedMacHandles()
	ticket := ravi.mustStartSignIn("m2-max", true)
	w := l.browser().gitHubAt(ticket.URL, graceID)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "You signed in to GitHub as @grace, but lab sign-in was run as @ravi") {
		t.Errorf("another account at the address: %d %s", w.Code, w.Body)
	}
	if len(mac.commands()) != 0 || len(l.macSignIns(graceID)) != 0 || len(l.macSignIns(maintainerID)) != 0 {
		t.Error("someone else's GitHub sign-in reached the Mac")
	}
	l.handleIs(v, "owner", reports.HandleNotValidated)
	// Nobody else reads how it stands.
	grace := l.signedIn(graceID)
	if w := grace.asLab("GET", "/api/devices/m2-max/sign-in/"+ticket.ID+"?wait=1", ""); w.Code == http.StatusOK {
		t.Errorf("another person read the sign-in: %d %s", w.Code, w.Body)
	}
}

// A Lab-owned Mac is signed in by a Maintainer, a Volunteer's Mac by its
// Volunteer alone, whatever its Availability window; the Mac's command says
// the Volunteer asked.
func TestWhoSignsWhichMacIn(t *testing.T) {
	l := publishLab(t, nil)
	ravi := l.lrMaintainer()
	grace := l.signedIn(graceID)
	l.lrMac("m2-max", "j416c", nil)
	lent := l.lrMac("vol-air", "j313", func(d *api.Device) {
		lrVolunteers(api.AccessQualification, time.Time{})(d)
		d.VolunteerID = graceID
	})
	mac := l.answersSignIn(lent, "vol-air")

	// An M team member sees every Mac; someone else does not see this one.
	edith := l.lrMember(edithID)
	if code, _, body := edith.startSignIn("m2-max", false); code != http.StatusForbidden || !strings.Contains(body, "m2-max is a Lab-owned Mac: only a Maintainer signs it in.") {
		t.Errorf("an M team member on a Lab-owned Mac: %d %s", code, body)
	}
	if code, _, body := grace.startSignIn("m2-max", false); code == http.StatusOK {
		t.Errorf("a person who is no Maintainer on a Lab-owned Mac: %d %s", code, body)
	}
	if code, _, body := ravi.startSignIn("vol-air", false); code != http.StatusForbidden || !strings.Contains(body, "vol-air is a Volunteer's Mac: only its Volunteer signs it in.") {
		t.Errorf("a Maintainer on a Volunteer's Mac: %d %s", code, body)
	}
	ticket := grace.mustStartSignIn("vol-air", false)
	if w := l.browser().gitHubAt(ticket.URL, graceID); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "vol-air is signed in as @grace. Its runs are published as Community runs") {
		t.Fatalf("the Volunteer's sign-in: %d %s", w.Code, w.Body)
	}
	l.handleIs(lent, "grace", reports.HandleNotOnTeam)
	if cmds := mac.commands(); len(cmds) != 1 || cmds[0].VolunteerLogin != "grace" || cmds[0].Maintainer != "" {
		t.Errorf("the challenge the Volunteer's Mac got: %+v", cmds)
	}

	ravi.did(personPath(graceID, "block"), "reason", "", "sure", "yes")
	if code, _, _ := grace.startSignIn("vol-air", false); code == http.StatusOK {
		t.Error("a Blocked person started a sign-in")
	}
}

// A Mac that is offline, or that does not answer, is not signed in, and
// lab sign-in says so.
func TestAMacThatDoesNotAnswerIsNotSignedIn(t *testing.T) {
	old := labSignInWait
	labSignInWait = 300 * time.Millisecond
	t.Cleanup(func() { labSignInWait = old })
	l := publishLab(t, nil)
	ravi := l.lrMaintainer()
	l.signedIn(ownerID)
	l.lrMac("m1-pro", "j316s", func(d *api.Device) { d.LastSeen = l.s.now().Add(-time.Hour) })
	if code, _, body := ravi.startSignIn("m1-pro", true); code != http.StatusConflict || !strings.Contains(body, "m1-pro is offline, so it can't be signed in. Nothing was changed.") {
		t.Errorf("an offline Mac: %d %s", code, body)
	}

	v := l.lrMac("m2-max", "j416c", nil)
	mac := l.answersSignIn(v, "m2-max")
	mac.mu.Lock()
	mac.quiet = true
	mac.mu.Unlock()
	ravi.labToken()
	agents := l.toldAgents()
	ticket := ravi.mustStartSignIn("m2-max", true)
	w := l.browser().gitHubAt(ticket.URL, maintainerID)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "m2-max did not answer within 300ms: it may be off, asleep or out of reach. Nothing was changed.") {
		t.Errorf("a Mac that does not answer: %d %s", w.Code, w.Body)
	}
	l.handleIs(v, "owner", reports.HandleNotValidated)
	if len(l.macSignIns(maintainerID)) != 0 || len(signInLines(agents)) != 0 {
		t.Error("a sign-in the Mac never answered changed something")
	}
}

// A Mac whose installs are signed in as two accounts shows the handle of
// the key it used last; a report under the other key changes it, and the
// People record says so, as for a sign-in from the Mac.
func TestAnUploadUnderAnotherInstallsKeyRecordsTheHandleChange(t *testing.T) {
	l := publishLab(t, nil)
	l.lrMaintainer()
	v := l.lrMac("m2-max", "j416c", nil)
	if _, err := l.s.omtPublish(l.ran("j-base", "m2-max", 0, nil, func(j *api.Job) { j.Spec.Baseline, j.DeviceID = true, "d-m2-max" }), Person{}); err != nil {
		t.Fatal(err)
	}
	l.mustMacSignIn("m2-max", graceID)
	// The Mac's other install, with its own key, signed in as edith.
	if !l.s.bindKey(v, "d-m2-max", machineIDOf(t, "m2-max-other"), true) {
		t.Fatal("the other install's key was refused")
	}
	l.mustMacSignIn("m2-max-other", edithID)
	l.handleIs(v, "edith", reports.HandleNotOnTeam)

	l.clock.Advance(time.Minute)
	l.macUpload("m2-max", "m1-pro-converged")
	l.handleIs(v, "grace", reports.HandleNotOnTeam)
	if got := l.recordLines(1); len(got) != 1 || got[0] != "@grace signed in from m2-max, replacing its Mac handle @edith" {
		t.Errorf("the People record: %q", got)
	}
	// A report under the key in use already changes nothing.
	l.clock.Advance(time.Minute)
	l.macUpload("m2-max", "m1-pro-mx-mac")
	if got := l.recordLines(1); len(got) != 1 || got[0] != "@grace signed in from m2-max, replacing its Mac handle @edith" {
		t.Errorf("the People record after a report of the same key: %q", got)
	}
}

// A sign-in is started with a Lab token, never a browser session; revoking
// the token before GitHub answers ends it, and a GitHub sign-in that fails
// tells the waiting lab at once.
func TestALabSignInLivesOnlyWithItsLabToken(t *testing.T) {
	l := publishLab(t, nil)
	ravi := l.lrMaintainer()
	v := l.lrMac("m2-max", "j416c", nil)
	mac := l.answersSignIn(v, "m2-max")
	body, _ := json.Marshal(api.MacSignInRequest{Replace: true})
	if w := ravi.write("POST", "/api/devices/m2-max/sign-in", string(body), "Content-Type", "application/json"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Lab token") {
		t.Errorf("a browser session started a sign-in: %d %s", w.Code, w.Body)
	}

	ticket := ravi.mustStartSignIn("m2-max", true)
	if w := ravi.form(fmt.Sprintf("/me/tokens/%d/revoke", l.tokenID(maintainerID, "laptop")), "sure", "yes"); w.Code != http.StatusSeeOther {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	if w := l.browser().gitHubAt(ticket.URL, maintainerID); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "revoked") {
		t.Errorf("a sign-in after its token was revoked: %d %s", w.Code, w.Body)
	}
	if len(mac.commands()) != 0 || len(l.macSignIns(maintainerID)) != 0 {
		t.Error("a sign-in whose token was revoked reached the Mac")
	}

	// GitHub sends the browser back with no code: the person said no.
	delete(labTokens, ravi)
	ticket = ravi.mustStartSignIn("m2-max", true)
	b := l.browser()
	u, _ := url.Parse(ticket.URL)
	w := b.do("GET", u.RequestURI(), "")
	auth, _ := url.Parse(w.Header().Get("Location"))
	b.do("GET", "/auth/github/callback?state="+url.QueryEscape(auth.Query().Get("state"))+"&error=access_denied", "")
	if got := ravi.waitSignIn("m2-max", ticket); got.State != api.MacSignInRefused || !strings.Contains(got.Message, "GitHub didn't sign you in") {
		t.Errorf("lab sign-in heard %+v after GitHub said no", got)
	}
}

// A sign-in's id is a secret: no log line carries it, refused or not.
func TestALabSignInsIDStaysOutOfTheLogs(t *testing.T) {
	for path, want := range map[string]string{
		"/sign-in/mac/abc123":                "/sign-in/mac/-",
		"/api/devices/m2-max/sign-in/abc123": "/api/devices/m2-max/sign-in/-",
		"/api/devices/m2-max/sign-in":        "/api/devices/m2-max/sign-in",
		"/api/devices/m2-max/screens/1.jpg":  "/api/devices/m2-max/screens/1.jpg",
		"/sign-in":                           "/sign-in",
	} {
		if got := secretFreePath(path); got != want {
			t.Errorf("%s is logged as %s, want %s", path, got, want)
		}
	}
}

// A sign-in from the Mac that changes its handle while the Mac answers the
// lab's challenge is what --replace is asked about: without it the lab's
// sign-in is refused, and the record names the handle the Mac has.
func TestASignInFromTheMacMeanwhileIsNotOverwritten(t *testing.T) {
	l := publishLab(t, nil)
	ravi := l.lrMaintainer()
	l.signedIn(graceID)
	v := l.lrMac("m2-max", "j416c", nil)
	if _, err := l.s.omtPublish(l.ran("j-base", "m2-max", 0, nil, func(j *api.Job) { j.Spec.Baseline, j.DeviceID = true, "d-m2-max" }), Person{}); err != nil {
		t.Fatal(err)
	}
	mac := l.answersSignIn(v, "m2-max")
	mac.mu.Lock()
	mac.first = func() { l.macSignIn("m2-max", graceID) }
	mac.mu.Unlock()
	ticket := ravi.mustStartSignIn("m2-max", false)
	if w := l.browser().gitHubAt(ticket.URL, maintainerID); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "m2-max's handle is @grace") {
		t.Errorf("a lab sign-in over a sign-in from the Mac meanwhile: %d %s", w.Code, w.Body)
	}
	l.handleIs(v, "grace", reports.HandleNotOnTeam)
	if len(l.macSignIns(maintainerID)) != 0 {
		t.Error("the lab's sign-in overwrote the Mac's own")
	}
}

// When the key the Mac signs with is another install's, signed in from the
// Mac as someone else, the lab's sign-in is the one change: one People
// record line, the person's, naming the handle the Mac showed.
func TestALabSignInWithAnotherInstallsKeyIsOneChange(t *testing.T) {
	l := publishLab(t, nil)
	ravi := l.lrMaintainer()
	v := l.lrMac("m2-max", "j416c", nil)
	if _, err := l.s.omtPublish(l.ran("j-base", "m2-max", 0, nil, func(j *api.Job) { j.Spec.Baseline, j.DeviceID = true, "d-m2-max" }), Person{}); err != nil {
		t.Fatal(err)
	}
	l.mustMacSignIn("m2-max", graceID)
	// The other install signed in as edith before the lab knew its key.
	l.mustMacSignIn("m2-max-other", edithID)
	l.handleIs(v, "grace", reports.HandleNotOnTeam)
	l.answersSignIn(v, "m2-max-other")
	ravi.labToken()
	agents := l.toldAgents()
	ticket := ravi.mustStartSignIn("m2-max", true)
	if w := l.browser().gitHubAt(ticket.URL, maintainerID); w.Code != http.StatusOK {
		t.Fatalf("lab sign-in: %d %s", w.Code, w.Body)
	}
	l.handleIs(v, "ravi", reports.HandleValidated)
	if got := l.recordLines(2); len(got) != 2 || got[0] != "@ravi signed m2-max in from the lab, replacing its Mac handle @grace" || strings.Contains(got[1], "edith") {
		t.Errorf("the People record: %q", got)
	}
	if got := signInLines(agents); len(got) != 1 {
		t.Errorf(`"Agents" was told %q`, got)
	}
	if got := v.snapshot().MachineID; got != machineIDOf(t, "m2-max-other") {
		t.Errorf("the Mac's machine id is %q", got)
	}
}
