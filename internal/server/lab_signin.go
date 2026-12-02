package server

// `lab sign-in <mac>`: a Mac signed in from the lab, without its desktop
// user typing anything and without a token on the Mac. The person runs it
// on their own computer with their Lab token; labd gives them an address
// that their browser opens, and there they sign in with GitHub, as on the
// site. Once GitHub names the account, labd sends the Mac's lab-agent a
// challenge (CmdSignIn, a command of no job, as a screenshot is), lab-agent
// signs it with the Machine key of the Mac's desktop user, and labd signs
// that key in as the account: what `omarchy-m-test --sign-in` does from the
// Mac.
//
// Who may: a Lab-owned Mac any Maintainer, any time; a Volunteer's Mac its
// Volunteer alone. The GitHub account must be the person's own, the one
// their Lab token is of: an address sent to someone else signs nothing in.
// The Mac's handle stays the account it is, unless --replace makes the
// account that signed in its handle. A Mac that does not answer in
// labSignInWait changes nothing.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/reports"
)

// labSignInWait is how long labd waits for the Mac's lab-agent to answer its
// challenge. Tests shorten it.
var labSignInWait = 20 * time.Second

// maxLabSignIns bounds the `lab sign-in`s labd holds at once.
const maxLabSignIns = 256

// labSignIn is one `lab sign-in` under way.
type labSignIn struct {
	id        string
	mac       string // the Mac's name
	device    string // its enrollment
	accountID int64  // who ran it
	handle    string
	replace   bool
	expires   time.Time
	// token is the Lab token it was started with, by its hash and id, and
	// person whom it was of then: a revoked token, or a changed role, ends
	// the sign-in as it ends a request on its way.
	tokenHash string
	tokenID   int64
	person    Person

	// busy is a browser's GitHub sign-in being finished; view is how the
	// sign-in ended, once done is closed.
	busy bool
	view api.MacSignIn
	done chan struct{}
}

// labSignIns are the `lab sign-in`s under way, by their id's hash. An id is
// a secret: the browser's address and the caller's wait carry it.
type labSignIns struct {
	mu sync.Mutex
	m  map[string]*labSignIn
}

// add keeps t, and reports false when labd holds maxLabSignIns already:
// none is put out of the way for it.
func (p *labSignIns) add(t *labSignIn, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = map[string]*labSignIn{}
	}
	// One past its time goes once nothing can end it any more, and its
	// answer has been there to read for as long again.
	for h, old := range p.m {
		if !old.busy && now.After(old.expires.Add(stateTTL)) {
			delete(p.m, h)
		}
	}
	if len(p.m) >= maxLabSignIns {
		return false
	}
	p.m[hashSecret(t.id)] = t
	return true
}

// get is the sign-in with that id, nil for none or one past its time.
func (p *labSignIns) get(id string, now time.Time) *labSignIn {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.m[hashSecret(id)]
	if t == nil || (now.After(t.expires) && !t.busy && !t.ended()) {
		return nil
	}
	return t
}

// waiting reports whether the sign-in with that id waits for a browser's
// GitHub sign-in: not taken by one, not ended and not past its time.
func (p *labSignIns) waiting(id string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.m[hashSecret(id)]
	return t != nil && !t.busy && !t.ended() && !now.After(t.expires)
}

// status is how t stands now.
func (p *labSignIns) status(t *labSignIn, now time.Time) api.MacSignIn {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case t.ended():
		return t.view
	case now.After(t.expires) && !t.busy:
		return api.MacSignIn{ID: t.id, Expires: t.expires, State: api.MacSignInRefused,
			Message: "Nobody signed in with GitHub at the address in time. Nothing was changed: run lab sign-in again."}
	}
	return api.MacSignIn{ID: t.id, Expires: t.expires, State: api.MacSignInWaiting}
}

// fail ends the sign-in with that id, still waiting, as refused: its
// browser's GitHub sign-in failed.
func (p *labSignIns) fail(id, why string, now time.Time) {
	if t := p.begin(id, now); t != nil {
		p.end(t, api.MacSignIn{ID: t.id, Expires: t.expires, State: api.MacSignInRefused, Message: why})
	}
}

// begin takes the sign-in with that id for a browser's GitHub sign-in to
// finish, once: nil when there is none waiting.
func (p *labSignIns) begin(id string, now time.Time) *labSignIn {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.m[hashSecret(id)]
	if t == nil || t.busy || t.ended() || now.After(t.expires) {
		return nil
	}
	t.busy = true
	return t
}

// end says how the sign-in ended, to whoever waits on it.
func (p *labSignIns) end(t *labSignIn, view api.MacSignIn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t.busy, t.view = false, view
	close(t.done)
}

func (t *labSignIn) ended() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}

// secretFreePath is path with the id of a `lab sign-in` in it made "-",
// for a log: the id is a secret.
func secretFreePath(path string) string {
	if rest, ok := strings.CutPrefix(path, "/sign-in/mac/"); ok && rest != "" {
		return "/sign-in/mac/-"
	}
	if rest, ok := strings.CutPrefix(path, "/api/lend/sessions/"); ok && rest != "" {
		return "/api/lend/sessions/-"
	}
	parts := strings.Split(path, "/")
	if len(parts) == 6 && parts[1] == "api" && parts[2] == "devices" && parts[4] == "sign-in" {
		parts[5] = "-"
		return strings.Join(parts, "/")
	}
	return path
}

// maySignIn is nil when the person may sign the Mac in from the lab.
func (s *Server) maySignIn(v *dev, p *Person) error {
	if p == nil || p.AccountID == 0 {
		return refuse(http.StatusForbidden, "lab sign-in is a person's: run it with your own Lab token (lab login).")
	}
	if p.Blocked {
		return refuse(http.StatusForbidden, "%s", blockedSentence)
	}
	if s.asksToBeForgotten(p.AccountID) {
		return refuse(http.StatusConflict, "You asked to be forgotten: you sign no Mac in.")
	}
	v.mu.Lock()
	d, gone := v.d, v.forgotten
	v.mu.Unlock()
	switch {
	case gone || d.State == api.StateLeft:
		return refuse(http.StatusConflict, "%s has left the lab: it signs in no more.", d.Name)
	case d.IsVolunteer() && d.VolunteerID != p.AccountID:
		return refuse(http.StatusForbidden, "%s is a Volunteer's Mac: only its Volunteer signs it in.", d.Name)
	case !d.IsVolunteer() && !p.isMaintainer():
		return refuse(http.StatusForbidden, "%s is a Lab-owned Mac: only a Maintainer signs it in.", d.Name)
	}
	return nil
}

// labSignsIn is nil when this lab signs Macs in at all.
func (s *Server) labSignsIn() error {
	switch {
	case s.Preview():
		return refuse(http.StatusForbidden, "Omarchy Mac Lab is not open yet and signs no Mac in.")
	case s.macSignIns == nil || s.reports == nil:
		return refuse(http.StatusServiceUnavailable, "This lab signs no Mac in yet: it was given no machine-id key.")
	case s.cfg.GitHub == nil:
		return refuse(http.StatusServiceUnavailable, "This lab has no GitHub app to sign you in with.")
	}
	return nil
}

// hLabSignIn is POST /api/devices/{name}/sign-in: it starts a `lab sign-in`
// and answers with the address for the person's browser.
func (s *Server) hLabSignIn(w http.ResponseWriter, r *http.Request) {
	v := s.dev(r.PathValue("name"))
	if v == nil {
		httpErr(w, http.StatusNotFound, "no device %q", r.PathValue("name"))
		return
	}
	u := tokenUseOf(r)
	var req api.MacSignInRequest
	if r.ContentLength != 0 && !decodeBody(w, r, 1<<10, &req) {
		return
	}
	var p *Person
	if u != nil {
		p = &u.Person
	}
	err := s.labSignsIn()
	if err == nil {
		err = s.maySignIn(v, p)
	}
	if err == nil {
		v.mu.Lock()
		alive := v.aliveLocked()
		v.mu.Unlock()
		if !alive {
			err = refuse(http.StatusConflict, "%s is offline, so it can't be signed in. Nothing was changed.", v.snapshot().Name)
		}
	}
	if err != nil {
		httpErr(w, statusOf(err), "%v", err)
		return
	}
	d := v.snapshot()
	t := &labSignIn{id: randHex(24), mac: d.Name, device: d.ID, accountID: p.AccountID, handle: p.Handle, replace: req.Replace,
		expires: s.now().Add(stateTTL), done: make(chan struct{}),
		tokenHash: hashSecret(bearer(r)), tokenID: u.token.ID, person: u.Person}
	if !s.labSignIns.add(t, s.now()) {
		httpErr(w, http.StatusServiceUnavailable, "labd has %d lab sign-ins under way already. Try again in a few minutes.", maxLabSignIns)
		return
	}
	writeJSON(w, api.MacSignIn{ID: t.id, URL: s.publicBase(r) + "/sign-in/mac/" + t.id, Expires: t.expires, State: api.MacSignInWaiting})
}

// hLabSignInWait is GET /api/devices/{name}/sign-in/{id}?wait=SECONDS: how
// the sign-in stands, once it ends or the wait is over. Only the person who
// started it reads it.
func (s *Server) hLabSignInWait(w http.ResponseWriter, r *http.Request) {
	p := credentialOf(r)
	t := s.labSignIns.get(r.PathValue("id"), s.now())
	if t == nil || p == nil || t.accountID != p.AccountID || t.mac != r.PathValue("name") {
		httpErr(w, http.StatusNotFound, "No lab sign-in of yours is under way with that id: it ended more than %s ago, or labd restarted. Run lab sign-in again.", stateTTL)
		return
	}
	wait := waitFor(r, "wait", 25*time.Second)
	s.held(w, r, func() (any, error) {
		select {
		case <-t.done:
			return t.view, nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-s.ctx.Done():
			return nil, s.ctx.Err()
		case <-s.clock().After(wait):
		}
		return s.labSignIns.status(t, s.now()), nil
	})
}

// hLabSignInBrowser is GET /sign-in/mac/{id}, the address `lab sign-in`
// opens: it sends the browser to GitHub as the site's Sign in does, and
// GitHub sends it back to the same callback.
func (s *Server) hLabSignInBrowser(w http.ResponseWriter, r *http.Request) {
	app := s.cfg.GitHub
	if app == nil {
		httpErr(w, 404, "sign-in is not set up on this lab")
		return
	}
	id := r.PathValue("id")
	if !s.labSignIns.waiting(id, s.now()) {
		if !s.tooManyRefused(w, r) {
			httpErr(w, 400, "That lab sign-in address is stale or used. Run lab sign-in again.")
		}
		return
	}
	origin, _ := s.externalOrigin(r)
	secure := strings.HasPrefix(origin, "https://")
	state := randHex(24)
	s.signIns.put(hashSecret(state), pendingSignIn{labSignIn: id, expires: s.now().Add(stateTTL)}, s.now())
	setCookie(w, stateCookie(secure), state, secure, int(stateTTL.Seconds()))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", app.authorizeURL(s.publicBase(r)+"/auth/github/callback", state))
	w.WriteHeader(http.StatusFound)
}

// finishLabSignIn is the GitHub callback of a `lab sign-in`: who is the
// account GitHub named. The browser and the waiting `lab` are each told how
// it ended; no browser session is made.
func (s *Server) finishLabSignIn(w http.ResponseWriter, r *http.Request, id string, who githubIdentity) {
	t := s.labSignIns.begin(id, s.now())
	if t == nil {
		httpErr(w, 400, "That lab sign-in is stale or used. Run lab sign-in again.")
		return
	}
	// The browser going away does not cut a sign-in half done.
	view := s.labSignIn(context.WithoutCancel(r.Context()), t, who)
	s.labSignIns.end(t, view)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if view.State != api.MacSignInDone {
		w.WriteHeader(http.StatusConflict)
	}
	fmt.Fprintf(w, "%s\n\nYou can close this tab: lab sign-in has the answer too.\n", view.Message)
}

// labSignIn signs the Mac of t in as who, or says why not; nothing is
// changed by a sign-in refused.
func (s *Server) labSignIn(ctx context.Context, t *labSignIn, who githubIdentity) api.MacSignIn {
	refused := func(format string, args ...any) api.MacSignIn {
		return api.MacSignIn{ID: t.id, Expires: t.expires, State: api.MacSignInRefused, Message: fmt.Sprintf(format, args...)}
	}
	unchanged := " Nothing was changed."
	if who.ID != t.accountID {
		return refused("You signed in to GitHub as @%s, but lab sign-in was run as @%s. Sign in to GitHub as @%s and run lab sign-in again.%s", who.Login, t.handle, t.handle, unchanged)
	}
	if err := s.labSignsIn(); err != nil {
		return refused("%v", err)
	}
	if cut := s.tokenCut(t.tokenHash, t.tokenID, t.person); cut != nil {
		return refused("%s%s", strings.TrimPrefix(cut.why, "refused: "), unchanged)
	}
	v := s.dev(t.mac)
	if v == nil || v.snapshot().ID != t.device {
		return refused("%s has left the lab.%s", t.mac, unchanged)
	}
	p, err := s.person(who.ID)
	if err != nil {
		s.log.Printf("lab sign-in of %s as @%s: %v", t.mac, who.Login, err)
		return refused("The lab could not read who you are. Try again.%s", unchanged)
	}
	if err := s.maySignIn(v, &p); err != nil {
		return refused("%v", err)
	}
	// The handle is read before the Mac is asked, so that a refusal costs
	// the Mac nothing, and again once it has answered.
	handle := func() (*reports.MacHandle, bool, *api.MacSignIn) {
		key := s.macHandleKey(v)
		if key == "" {
			r := refused("The lab could not read %s's handle. Try again.%s", t.mac, unchanged)
			return nil, false, &r
		}
		before, err := s.reports.MacHandleOf(key)
		if err != nil {
			s.log.Printf("lab sign-in of %s: %v", t.mac, err)
			r := refused("The lab could not read %s's handle. Try again.%s", t.mac, unchanged)
			return nil, false, &r
		}
		replacing := before.Handle != "" && before.AccountID != who.ID
		if replacing && !t.replace {
			r := refused("%s's handle is @%s, and you signed in as @%s. To make @%s its handle, run lab sign-in %s --replace.%s", t.mac, before.Handle, who.Login, who.Login, t.mac, unchanged)
			return nil, false, &r
		}
		return before, replacing, nil
	}
	if _, _, no := handle(); no != nil {
		return *no
	}

	// The challenge goes as the person's command: a Volunteer's Mac signs
	// only for its Volunteer.
	d := v.snapshot()
	cctx := context.WithValue(ctx, maintainerKey{}, who.Login)
	if d.IsVolunteer() {
		cctx = context.WithValue(context.WithValue(ctx, personKey{}, who.Login), accountKey{}, who.ID)
	}
	cctx, cancel := context.WithTimeout(cctx, labSignInWait)
	defer cancel()
	challenge := randHex(32)
	var proof api.SignInProof
	if err := v.call(cctx, api.CmdSignIn, "", api.SignInChallenge{Challenge: challenge, Handle: who.Login}, labSignInWait, &proof); err != nil {
		var refusal agentError
		switch {
		case errors.As(err, &refusal) && strings.HasPrefix(refusal.msg, "unknown command"):
			return refused("%s's lab-agent is too old to sign the Mac in: lab agent-update %s, then run lab sign-in again.%s", t.mac, t.mac, unchanged)
		case errors.As(err, &refusal):
			return refused("%s did not sign: %s.%s", t.mac, strings.TrimSuffix(refusal.msg, "."), unchanged)
		}
		return refused("%s did not answer within %s: it may be off, asleep or out of reach.%s", t.mac, labSignInWait, unchanged)
	}
	machineID, err := s.macSignIns.SignedChallenge(proof.PublicKey, challenge, proof.Signature)
	if err != nil {
		s.log.Printf("lab sign-in of %s: the Mac's answer: %v", t.mac, err)
		return refused("%s's answer is no signature of the lab's challenge (%v).%s", t.mac, err, unchanged)
	}

	// A forgetting waits for a sign-in under way, and the other way round;
	// the Mac's answer is not waited for under it. What may have changed
	// meanwhile is asked again.
	s.forgetting.RLock()
	defer s.forgetting.RUnlock()
	// An assignment and a sign-in from the lab change a Mac's handle one at
	// a time: what --replace was asked about is what it replaces.
	s.handleChangeMu.Lock()
	defer s.handleChangeMu.Unlock()
	if cut := s.tokenCut(t.tokenHash, t.tokenID, t.person); cut != nil {
		return refused("%s%s", strings.TrimPrefix(cut.why, "refused: "), unchanged)
	}
	if p, err = s.person(who.ID); err != nil {
		s.log.Printf("lab sign-in of %s as @%s: %v", t.mac, who.Login, err)
		return refused("The lab could not read who you are. Try again.%s", unchanged)
	}
	if err := s.maySignIn(v, &p); err != nil {
		return refused("%v", err)
	}
	if v.snapshot().ID != t.device {
		return refused("%s has left the lab.%s", t.mac, unchanged)
	}
	before, replacing, no := handle()
	if no != nil {
		return *no
	}

	// The record comes first, as for an assignment: a change of a Mac's
	// handle is never made without its line.
	what := "signed " + t.mac + " in from the lab"
	if replacing {
		what += fmt.Sprintf(", replacing its Mac handle @%s", before.Handle)
	}
	line := recordLine{At: s.now(), ActorID: who.ID, Actor: who.Login, What: what}
	if err := s.store.addRecord(line); err != nil {
		s.log.Printf("lab sign-in of %s: the People record: %v", t.mac, err)
		return refused("The lab could not write the People record, so it signed nothing in. Try again.%s", unchanged)
	}
	failed := func(why string) api.MacSignIn {
		line.At, line.What = s.now(), "could not sign "+t.mac+" in from the lab"
		if err := s.store.addRecord(line); err != nil {
			s.log.Printf("the People record: %v", err)
		}
		return refused("%s", why)
	}
	// The key is tied to the Mac and signed in in one go, and only while
	// the handle is the one read above: a sign-in from the Mac, or a report,
	// that changed it meanwhile makes this one refused. A key of another
	// install of the Mac, signed in as someone else, is no change of its
	// own: the one change is this sign-in's, in the line above.
	verified, err := s.macSignIns.SignInFromLab(before.DeviceKey, machineID, who.ID, who.Login, before)
	switch {
	case errors.Is(err, reports.ErrHandleChanged):
		return failed(fmt.Sprintf("%s's handle changed while it was being signed in. Nothing was changed: run lab sign-in again.", t.mac))
	case errors.Is(err, reports.ErrAnotherMacsKey):
		return failed(fmt.Sprintf("The Machine key %s signed with is another Mac's, so it was not signed in.", t.mac))
	case errors.Is(err, reports.ErrBlocked):
		return failed(blockedSentence)
	case err != nil:
		s.log.Printf("lab sign-in of %s as @%s: %v", t.mac, who.Login, err)
		return failed("The lab could not sign " + t.mac + " in. Try again.")
	}
	// The key signed with now is the Mac's machine id, as a collected
	// report's is.
	v.mu.Lock()
	if v.d.ID == d.ID && !v.forgotten && v.d.MachineID != machineID {
		v.d.MachineID = machineID
		v.saveLocked()
	}
	v.mu.Unlock()
	was := ""
	if replacing {
		was = before.Handle
	}
	s.agents.MacSignedIn(who.Login, t.mac, was)
	s.macChanged(v)
	runs := "Its runs are published as Community runs; Verified runs come from Macs of the Omarchy M team."
	if verified {
		runs = "Its runs are published as Verified runs."
	}
	return api.MacSignIn{ID: t.id, Expires: t.expires, State: api.MacSignInDone, Handle: who.Login, Verified: verified,
		Message: fmt.Sprintf("%s is signed in as @%s. %s", t.mac, who.Login, runs)}
}
