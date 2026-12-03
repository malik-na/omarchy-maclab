package server

// `lab lend`: the single-command Volunteer lending flow.
//
// A person runs `curl -fsSL https://lab.omarchy-mac.org/install/lab | bash`
// (or `lab lend`) on an Omarchy Apple Silicon Mac. After local unprivileged
// pre-checks, `lab lend` calls POST /api/lend/start with the Mac's board
// compatible strings and its desktop user's Machine public key. labd opens a
// short-lived lend session (10 minutes, max 256 active, rate-limited per IP)
// and returns a secret session bearer for waiting, an 8-character code to
// type on /lend/confirm, and a challenge the Mac immediately signs and submits
// to POST /api/lend/session/proof before showing the code.
//
// In a browser, the person opens /lend/confirm, signs in with GitHub (leaving
// the browser signed in for My Macs; no GitHub token ever touches the Mac),
// and types the 8-character code:
//   - Without leave to lend: /lend/confirm becomes the Request to lend form
//     with the Mac's detected model pre-filled (or shows waiting/declined),
//     and tells the waiting terminal to exit cleanly.
//   - Blocked, Forgotten, or at cap: refused cleanly in browser and terminal.
//   - With leave and under cap: /lend/confirm shows the detected model, the
//     permissions table, an editable suggested Mac name, the Test-machine
//     warning and terms, and (if the proved Machine key is currently signed in
//     as another account) a replacement checkbox bound to that exact sign-in.
//     Approving persists a one-time 10-minute enrollment token and its
//     lend_grant together in SQLite.
//
// Neither enrollment nor Mac sign-in takes effect until `lab-agent setup`
// calls POST /api/agent/enroll (hEnroll) with the token and the Machine key's
// signature over the challenge.

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/reports"
	"github.com/omacom/omarchy-maclab/internal/web"
)

const (
	lendSessionTTL       = 10 * time.Minute
	unprovedSessionTTL   = 30 * time.Second
	lendResultKeep       = lendTokenTTL
	lendTokenTTL         = 10 * time.Minute
	maxLendSessions      = 256
	maxUnprovedSessions  = 128
	maxEndedLendSessions = 256
	maxTrackedStartAddrs = 4096
	lendStartsPerHour    = 30
	lendGuessesPerWindow = 10
	lendGuessWindow      = 15 * time.Minute
	lendCodeAlphabet     = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	lendMinAgent         = "0.13.0"
)

var errLendExpired = errors.New("lend session expired")

func init() {
	addPage("GET /lend/confirm", web.SignedIn, (*Server).pLendConfirm)
	addPage("POST /lend/confirm", web.SignedIn, (*Server).pLendConfirmLookup)
	addPage("POST /lend/confirm/approve", web.SignedIn, (*Server).pLendConfirmApprove)
	addPage("POST /lend/confirm/cancel", web.SignedIn, (*Server).pLendConfirmCancel)
}

type lendSession struct {
	id            string
	code          string // normalized 8 chars
	challenge     string // 64 hex chars
	pubKey        string // canonical "ssh-ed25519 <base64>"
	machineID     string
	model         lendModel
	proofDeadline time.Time
	expires       time.Time

	mu        sync.Mutex
	proved    bool
	busy      bool
	ended     bool
	endedAt   time.Time
	tokenHash string
	status    api.LendStatus
	done      chan struct{}
}

func (ls *lendSession) markProved(now time.Time) bool {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.ended || now.After(ls.expires) || (!ls.proved && now.After(ls.proofDeadline)) {
		return false
	}
	ls.proved = true
	return true
}

func (ls *lendSession) isProved() bool {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return ls.proved
}

func (ls *lendSession) isBusy() bool {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return ls.busy
}

func (ls *lendSession) tryClaim(now time.Time) bool {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if !ls.proved || ls.busy || ls.ended || now.After(ls.expires) {
		return false
	}
	ls.busy = true
	return true
}

func (ls *lendSession) releaseClaim() {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.busy = false
}

// resolveClaimed finishes a session whose caller currently holds busy==true.
func (ls *lendSession) resolveClaimed(st api.LendStatus, now time.Time) bool {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if !ls.busy || ls.ended {
		return false
	}
	ls.busy = false
	ls.ended = true
	ls.endedAt = now
	ls.status = st
	close(ls.done)
	return true
}

// resolveUnclaimed finishes a session only if no approval is currently
// claiming it and it has not ended yet.
func (ls *lendSession) resolveUnclaimed(st api.LendStatus, now time.Time) bool {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.busy || ls.ended {
		return false
	}
	ls.ended = true
	ls.endedAt = now
	ls.status = st
	close(ls.done)
	return true
}

func (ls *lendSession) current(now time.Time) api.LendStatus {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.ended {
		return ls.status
	}
	// While a browser approval is in flight, keep the terminal waiting so
	// poll expiry and approval publication cannot split-brain.
	if ls.busy {
		return api.LendStatus{ID: ls.id, Expires: ls.expires, State: api.LendStateWaiting}
	}
	if !ls.proved && now.After(ls.proofDeadline) {
		return api.LendStatus{
			ID:      ls.id,
			Expires: ls.proofDeadline,
			State:   api.LendStateRefused,
			Message: "The Mac did not finish proving its Machine key in time. Run lab lend again.",
		}
	}
	if now.After(ls.expires) {
		return api.LendStatus{
			ID:      ls.id,
			Expires: ls.expires,
			State:   api.LendStateRefused,
			Message: "Nobody confirmed lending in time. Nothing was changed: run lab lend again.",
		}
	}
	return api.LendStatus{ID: ls.id, Expires: ls.expires, State: api.LendStateWaiting}
}

type lendSessions struct {
	mu             sync.Mutex
	byID           map[string]*lendSession
	byCode         map[string]*lendSession
	starts         map[string][]time.Time // per-IP start timestamps
	lastStartSweep time.Time
	guesses        map[int64][]time.Time // per-account bad code attempts
}

func (p *lendSessions) allowStart(addr string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.starts == nil {
		p.starts = map[string][]time.Time{}
	}
	cut := now.Add(-time.Hour)
	prune := func(ts []time.Time) []time.Time {
		var live []time.Time
		for _, t := range ts {
			if t.After(cut) {
				live = append(live, t)
			}
		}
		return live
	}
	// Throttle full-map sweeps to at most once per minute even when at
	// capacity so start handling stays O(1) under burst traffic.
	if p.lastStartSweep.IsZero() || now.Sub(p.lastStartSweep) >= time.Minute {
		for k, ts := range p.starts {
			if live := prune(ts); len(live) == 0 {
				delete(p.starts, k)
			} else {
				p.starts[k] = live
			}
		}
		p.lastStartSweep = now
	} else if ts, ok := p.starts[addr]; ok {
		if live := prune(ts); len(live) == 0 {
			delete(p.starts, addr)
		} else {
			p.starts[addr] = live
		}
	}
	if len(p.starts[addr]) >= lendStartsPerHour {
		return false
	}
	if _, ok := p.starts[addr]; !ok && len(p.starts) >= maxTrackedStartAddrs {
		return false
	}
	p.starts[addr] = append(p.starts[addr], now)
	return true
}

// tryReserveGuess atomically reserves one code-guess slot for accountID so
// concurrent requests cannot bypass lendGuessesPerWindow. Call refundGuess
// when the submitted code matches a live session.
func (p *lendSessions) tryReserveGuess(accountID int64, now time.Time) (time.Time, bool) {
	if accountID == 0 {
		return time.Time{}, true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.guesses == nil {
		p.guesses = map[int64][]time.Time{}
	}
	cut := now.Add(-lendGuessWindow)
	for id, ts := range p.guesses {
		var live []time.Time
		for _, t := range ts {
			if t.After(cut) {
				live = append(live, t)
			}
		}
		if len(live) == 0 {
			delete(p.guesses, id)
		} else {
			p.guesses[id] = live
		}
	}
	cur := p.guesses[accountID]
	if len(cur) >= lendGuessesPerWindow {
		return time.Time{}, false
	}
	stamp := now
	if n := len(cur); n > 0 && !stamp.After(cur[n-1]) {
		stamp = cur[n-1].Add(time.Nanosecond)
	}
	p.guesses[accountID] = append(cur, stamp)
	return stamp, true
}

func (p *lendSessions) refundGuess(accountID int64, stamp time.Time) {
	if accountID == 0 || stamp.IsZero() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	cur := p.guesses[accountID]
	for i := len(cur) - 1; i >= 0; i-- {
		if cur[i].Equal(stamp) {
			cur = append(cur[:i], cur[i+1:]...)
			if len(cur) == 0 {
				delete(p.guesses, accountID)
			} else {
				p.guesses[accountID] = cur
			}
			return
		}
	}
}

func (p *lendSessions) gcLocked(now time.Time) (provedActive, unprovedActive, approvedActive int) {
	type endedEntry struct {
		h  string
		at time.Time
	}
	var endedRefused []endedEntry
	for h, ls := range p.byID {
		ls.mu.Lock()
		proved, ended, endedAt, state, stExp := ls.proved, ls.ended, ls.endedAt, ls.status.State, ls.status.Expires
		ls.mu.Unlock()
		switch {
		case ended && now.After(endedAt.Add(lendResultKeep)):
			delete(p.byID, h)
			delete(p.byCode, hashSecret(ls.code))
		case !ended && !proved && now.After(ls.proofDeadline):
			delete(p.byID, h)
			delete(p.byCode, hashSecret(ls.code))
		case !ended && now.After(ls.expires.Add(lendResultKeep)):
			delete(p.byID, h)
			delete(p.byCode, hashSecret(ls.code))
		case ended:
			// Never capacity-evict an unexpired Approved result before its
			// enrollment token expires, and count live Approved results toward
			// the session admission cap so retention stays strictly bounded.
			if state == api.LendStateApproved && (stExp.IsZero() || !now.After(stExp)) {
				approvedActive++
			} else {
				endedRefused = append(endedRefused, endedEntry{h: h, at: endedAt})
			}
		case !proved:
			unprovedActive++
		case !now.After(ls.expires):
			provedActive++
		default:
			delete(p.byCode, hashSecret(ls.code))
		}
	}
	for len(endedRefused) > maxEndedLendSessions {
		oldest := 0
		for i := 1; i < len(endedRefused); i++ {
			if endedRefused[i].at.Before(endedRefused[oldest].at) {
				oldest = i
			}
		}
		delete(p.byID, endedRefused[oldest].h)
		endedRefused = append(endedRefused[:oldest], endedRefused[oldest+1:]...)
	}
	return provedActive, unprovedActive, approvedActive
}

func (p *lendSessions) add(ls *lendSession, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byID == nil {
		p.byID = map[string]*lendSession{}
		p.byCode = map[string]*lendSession{}
	}
	provedActive, unprovedActive, approvedActive := p.gcLocked(now)
	if unprovedActive >= maxUnprovedSessions || provedActive+approvedActive >= maxLendSessions {
		return false
	}
	for i := 0; i < 8; i++ {
		code := newLendCode()
		ch := hashSecret(code)
		if _, dup := p.byCode[ch]; !dup {
			ls.code = code
			p.byID[hashSecret(ls.id)] = ls
			p.byCode[ch] = ls
			return true
		}
	}
	return false
}

func (p *lendSessions) promoteProved(ls *lendSession, now time.Time) (ok, full bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	provedActive, _, approvedActive := p.gcLocked(now)
	if p.byID[hashSecret(ls.id)] != ls {
		return false, false
	}
	if !ls.isProved() && provedActive+approvedActive >= maxLendSessions {
		return false, true
	}
	return ls.markProved(now), false
}

// dropByTokenHash releases an Approved lend session once its enrollment token
// has been superseded, revoked, or activated/spent.
func (p *lendSessions) dropByTokenHash(tokenHash string) {
	if tokenHash == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for h, ls := range p.byID {
		ls.mu.Lock()
		match := ls.ended && ls.tokenHash == tokenHash
		ls.mu.Unlock()
		if match {
			delete(p.byID, h)
			delete(p.byCode, hashSecret(ls.code))
		}
	}
}

func (p *lendSessions) bySessionID(id string, now time.Time) *lendSession {
	if id == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	ls := p.byID[hashSecret(id)]
	if ls == nil {
		return nil
	}
	ls.mu.Lock()
	proved, ended, endedAt := ls.proved, ls.ended, ls.endedAt
	ls.mu.Unlock()
	if ended && now.After(endedAt.Add(lendResultKeep)) {
		return nil
	}
	if !ended && !proved && now.After(ls.proofDeadline) {
		return nil
	}
	if !ended && now.After(ls.expires.Add(lendResultKeep)) {
		return nil
	}
	return ls
}

func (p *lendSessions) lookupCode(raw string, now time.Time) *lendSession {
	code := normalizeLendCode(raw)
	if code == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	ls := p.byCode[hashSecret(code)]
	if ls == nil || now.After(ls.expires) {
		return nil
	}
	ls.mu.Lock()
	proved, ended := ls.proved, ls.ended
	ls.mu.Unlock()
	if !proved || ended {
		return nil
	}
	return ls
}

func (p *lendSessions) dropCode(ls *lendSession) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.byCode, hashSecret(ls.code))
}

func newLendCode() string {
	b := make([]byte, 8)
	rand.Read(b)
	out := make([]byte, 8)
	for i, v := range b {
		out[i] = lendCodeAlphabet[int(v)%len(lendCodeAlphabet)]
	}
	return string(out)
}

func normalizeLendCode(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		if r == '-' || r == ' ' {
			continue
		}
		if !strings.ContainsRune(lendCodeAlphabet, r) {
			return ""
		}
		b.WriteRune(r)
	}
	if b.Len() != 8 {
		return ""
	}
	return b.String()
}

func formatLendCode(code string) string {
	if len(code) != 8 {
		return code
	}
	return code[:4] + "-" + code[4:]
}

// lendGrant is persisted in SQLite (`lend_grants`) alongside a Volunteer's
// enrollment token so Machine-key proof and exact replacement consent survive
// labd restarts.
type lendGrant struct {
	Challenge    string
	PubKey       string
	MachineID    string
	AccountID    int64
	Handle       string
	Replace      bool
	WasAccountID int64
	WasHandle    string
	WasSignedAt  int64 // UnixMicro of the existing sign-in shown to the browser
	Expires      time.Time
}

// ---- API handlers ----

// hLendStart is POST /api/lend/start: opens a short-lived `lab lend` session.
func (s *Server) hLendStart(w http.ResponseWriter, r *http.Request) {
	readBodyBy(w, r.Context(), time.Now().Add(enrollBodyTimeout))
	switch {
	case s.Preview():
		httpErr(w, http.StatusForbidden, "Omarchy Mac Lab is not open yet and lends no Mac.")
		return
	case s.cfg.GitHub == nil:
		httpErr(w, http.StatusServiceUnavailable, "This lab has no GitHub app to sign you in with.")
		return
	case s.macSignIns == nil || s.reports == nil:
		httpErr(w, http.StatusServiceUnavailable, "This lab signs no Mac in yet: it was given no machine-id key.")
		return
	case s.joinScript(r) == nil:
		httpErr(w, http.StatusServiceUnavailable, "This lab has no lab-agent to hand out yet.")
		return
	case !versionAtLeast(s.labAgent(), lendMinAgent) || !s.agentSupportsLend():
		httpErr(w, http.StatusServiceUnavailable, "This lab's lab-agent (%s) is older than %s or lacks lab lend support.", s.labAgent(), lendMinAgent)
		return
	}
	now := s.now()
	if !s.lendSessions.allowStart(callerAddr(r), now) {
		httpErr(w, http.StatusTooManyRequests, "Too many lend attempts from this network: wait an hour and try again.")
		return
	}
	var req api.LendStartRequest
	if !decodeBody(w, r, 4<<10, &req) {
		return
	}
	model, ok := lendModelForCompatible(req.Compatible, req.Portable)
	if !ok {
		httpErr(w, http.StatusBadRequest, "this is not an Apple Silicon Mac (no apple, board in compatible)")
		return
	}
	fields := strings.Fields(req.MachinePublicKey)
	if len(fields) != 2 {
		httpErr(w, http.StatusBadRequest, "machine_public_key must be an ed25519 SSH public key")
		return
	}
	pubKey := fields[0] + " " + fields[1]
	machineID, err := s.macSignIns.MachineIDOf(pubKey)
	if err != nil {
		httpErr(w, http.StatusBadRequest, "machine_public_key: %v", err)
		return
	}
	ls := &lendSession{
		id:            randHex(24),
		challenge:     randHex(32),
		pubKey:        pubKey,
		machineID:     machineID,
		model:         model,
		proofDeadline: now.Add(unprovedSessionTTL),
		expires:       now.Add(lendSessionTTL),
		done:          make(chan struct{}),
	}
	if !s.lendSessions.add(ls, now) {
		httpErr(w, http.StatusServiceUnavailable, "labd has too many lend sessions under way already. Try again in a few minutes.")
		return
	}
	writeJSON(w, api.LendStart{
		ID:         ls.id,
		Code:       formatLendCode(ls.code),
		ConfirmURL: s.publicBase(r) + "/lend/confirm",
		Challenge:  ls.challenge,
		Expires:    ls.expires,
	})
}

// hLendSessionProof is POST /api/lend/session/proof (Authorization: Bearer <id>):
// proves possession of the session's Machine key by verifying its SSHSIG
// signature over the session challenge BEFORE the browser code becomes active.
func (s *Server) hLendSessionProof(w http.ResponseWriter, r *http.Request) {
	readBodyBy(w, r.Context(), time.Now().Add(enrollBodyTimeout))
	id := bearer(r)
	ls := s.lendSessions.bySessionID(id, s.now())
	if ls == nil || s.now().After(ls.expires) {
		if s.networkRefused(w, r) {
			return
		}
		if !s.tooManyRefused(w, r) {
			httpErr(w, http.StatusNotFound, "No lend session is under way with that id: it expired, or labd restarted. Run lab lend again.")
		}
		return
	}
	var proof api.SignInProof
	if !decodeBody(w, r, 8<<10, &proof) {
		return
	}
	fields := strings.Fields(proof.PublicKey)
	if len(fields) != 2 || fields[0]+" "+fields[1] != ls.pubKey {
		httpErr(w, http.StatusForbidden, "The Machine key proof does not match the lend session.")
		return
	}
	machineID, err := s.macSignIns.SignedChallenge(proof.PublicKey, ls.challenge, proof.Signature)
	if err != nil || machineID != ls.machineID {
		httpErr(w, http.StatusForbidden, "The Mac's Machine key signature is not valid.")
		return
	}
	ok, full := s.lendSessions.promoteProved(ls, s.now())
	if full {
		httpErr(w, http.StatusServiceUnavailable, "labd has %d lend sessions under way already. Try again in a few minutes.", maxLendSessions)
		return
	}
	if !ok {
		httpErr(w, http.StatusConflict, "That lend session has already ended.")
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// hLendSessionWait is GET /api/lend/session?wait=SECONDS (Authorization: Bearer <id>):
// long-polls for the browser confirmation outcome. No secret appears in the URL.
func (s *Server) hLendSessionWait(w http.ResponseWriter, r *http.Request) {
	id := bearer(r)
	ls := s.lendSessions.bySessionID(id, s.now())
	if ls == nil {
		if s.networkRefused(w, r) {
			return
		}
		if !s.tooManyRefused(w, r) {
			httpErr(w, http.StatusNotFound, "No lend session is under way with that id: it expired, or labd restarted. Run lab lend again.")
		}
		return
	}
	wait := waitFor(r, "wait", 25*time.Second)
	if r.URL.Query().Get("wait") == "0" {
		wait = 0
	}
	s.held(w, r, func() (any, error) {
		if st := ls.current(s.now()); st.State != api.LendStateWaiting || wait == 0 {
			return st, nil
		}
		rem := ls.expires.Sub(s.now())
		if rem <= 0 {
			if !ls.isBusy() {
				return ls.current(s.now()), nil
			}
			// Wait briefly for an in-flight approval that started right before expiry.
			rem = 2 * time.Second
		}
		if wait > rem {
			wait = rem
		}
		select {
		case <-ls.done:
			return ls.current(s.now()), nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-s.ctx.Done():
			return nil, s.ctx.Err()
		case <-s.clock().After(wait):
		}
		return ls.current(s.now()), nil
	})
}

// ---- Browser confirmation pages (/lend/confirm) ----

type lendConfirmPage struct {
	Code               string
	ModelID            string
	ModelName          string
	Name               string
	Terms              web.Text
	ReplacingHandle    string
	ReplacingAccountID int64
	ReplacingSignedAt  int64
	Refused            string
	Done               string
	MyMacsHref         string
	// NeedRequest is set when the signed-in person has no leave to lend yet.
	NeedRequest bool
	Waiting     *lendAsked
	Declined    *lendAsked
	// ShowConfirm is true when code matched and the person may confirm lending.
	ShowConfirm bool
	// Preview is true when the lab is in Preview and accepts no lends.
	Preview bool
}

func (s *Server) pLendConfirm(w http.ResponseWriter, r *http.Request) {
	page := lendConfirmPage{Terms: s.termsText(), Preview: s.Preview()}
	s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Data: page})
}

func (s *Server) reserveLendGuess(w http.ResponseWriter, r *http.Request) (accountID int64, stamp time.Time, ok bool) {
	if s.networkRefused(w, r) {
		return 0, time.Time{}, false
	}
	if p := PersonOf(r); p != nil {
		stamp, ok = s.lendSessions.tryReserveGuess(p.AccountID, s.now())
		if !ok {
			s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: http.StatusTooManyRequests,
				Data: lendConfirmPage{Terms: s.termsText(), Refused: "Too many wrong codes: wait 15 minutes and try again."}})
			return 0, time.Time{}, false
		}
		return p.AccountID, stamp, true
	}
	return 0, time.Time{}, true
}

func (s *Server) lendBadCode(w http.ResponseWriter, r *http.Request, rawCode string) {
	if s.tooManyRefused(w, r) {
		return
	}
	s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: http.StatusUnprocessableEntity,
		Data: lendConfirmPage{Terms: s.termsText(), Code: rawCode, Refused: "That code is unknown, expired or already used. Run lab lend again."}})
}

func (s *Server) pLendConfirmLookup(w http.ResponseWriter, r *http.Request) {
	if s.Preview() {
		s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: http.StatusForbidden,
			Data: lendConfirmPage{Terms: s.termsText(), Preview: true, Refused: "Omarchy Mac Lab is not open yet and lends no Mac."}})
		return
	}
	acctID, stamp, ok := s.reserveLendGuess(w, r)
	if !ok {
		return
	}
	rawCode := r.PostFormValue("code")
	ls := s.lendSessions.lookupCode(rawCode, s.now())
	if ls == nil {
		s.lendBadCode(w, r, rawCode)
		return
	}
	s.lendSessions.refundGuess(acctID, stamp)
	s.renderConfirmForSession(w, r, ls, "", http.StatusOK, "", false)
}

func (s *Server) resolveSession(ls *lendSession, st api.LendStatus, claimed bool) bool {
	now := s.now()
	var ok bool
	if claimed {
		ok = ls.resolveClaimed(st, now)
	} else {
		ok = ls.resolveUnclaimed(st, now)
	}
	if ok {
		s.lendSessions.dropCode(ls)
	}
	return ok
}

func (s *Server) renderConfirmForSession(w http.ResponseWriter, r *http.Request, ls *lendSession, typedName string, status int, refused string, claimed bool) (resolved bool) {
	p := PersonOf(r)
	code := formatLendCode(ls.code)
	page := lendConfirmPage{
		Code:       code,
		ModelID:    ls.model.ID,
		ModelName:  ls.model.Name,
		Terms:      s.termsText(),
		Refused:    refused,
		MyMacsHref: myMacsPath(*p),
	}
	if s.asksToBeForgotten(p.AccountID) {
		msg := "You asked to be forgotten: you cannot lend a Mac."
		resolved = s.resolveSession(ls, api.LendStatus{ID: ls.id, Expires: ls.expires, State: api.LendStateRefused, Message: msg}, claimed)
		page.Refused = msg
		s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: http.StatusConflict, Data: page})
		return resolved
	}
	if !p.MayLend() {
		page.NeedRequest = true
		switch q, err := s.store.lastRequest(p.AccountID); {
		case errors.Is(err, sql.ErrNoRows):
			resolved = s.resolveSession(ls, api.LendStatus{ID: ls.id, Expires: ls.expires, State: api.LendStateRequestNeeded,
				Message: "Lending needs leave from a Maintainer first. Finish your Request to lend in your browser; once approved, run lab lend again."}, claimed)
		case err != nil:
			s.pageFailed(w, err)
			return false
		case q.State == requestWaiting:
			page.Waiting = &lendAsked{When: utcMinute(q.Asked), Model: q.ModelName()}
			resolved = s.resolveSession(ls, api.LendStatus{ID: ls.id, Expires: ls.expires, State: api.LendStateRequestNeeded,
				Message: "Your Request to lend is waiting for a Maintainer's approval. Once approved, run lab lend again. Nothing was changed on this Mac."}, claimed)
		case q.State == requestDeclined:
			page.Declined = &lendAsked{When: utcMinute(q.Answered), Model: q.ModelName(), Reason: q.Reason}
			resolved = s.resolveSession(ls, api.LendStatus{ID: ls.id, Expires: ls.expires, State: api.LendStateRequestNeeded,
				Message: "Your previous Request to lend was declined. You can ask again in your browser; once approved, run lab lend again."}, claimed)
		default:
			resolved = s.resolveSession(ls, api.LendStatus{ID: ls.id, Expires: ls.expires, State: api.LendStateRequestNeeded,
				Message: "Lending needs leave from a Maintainer first. Finish your Request to lend in your browser; once approved, run lab lend again."}, claimed)
		}
		s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: http.StatusOK, Data: page})
		return resolved
	}
	s.expireJoinCommands()
	l, err := s.lendsOf(*p)
	if err != nil {
		s.pageFailed(w, err)
		return false
	}
	if l.Cap != 0 && len(l.Macs) >= l.Cap {
		msg := fmt.Sprintf("You lend %d Macs, which is your cap. One has to Leave first, or a Maintainer raises your cap.", len(l.Macs))
		resolved = s.resolveSession(ls, api.LendStatus{ID: ls.id, Expires: ls.expires, State: api.LendStateRefused, Message: msg}, claimed)
		page.Refused = msg
		s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: http.StatusConflict, Data: page})
		return resolved
	}
	if free, err := s.reports.MachineKeyFree("", ls.machineID); err != nil {
		s.pageFailed(w, err)
		return false
	} else if !free {
		msg := "This Mac's Machine key already belongs to another enrolled Mac in this lab."
		resolved = s.resolveSession(ls, api.LendStatus{ID: ls.id, Expires: ls.expires, State: api.LendStateRefused, Message: msg}, claimed)
		page.Refused = msg
		s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: http.StatusConflict, Data: page})
		return resolved
	}
	if si, err := s.reports.SignInOf(ls.machineID); err != nil {
		s.pageFailed(w, err)
		return false
	} else if si != nil && si.AccountID != p.AccountID {
		page.ReplacingHandle = si.Handle
		page.ReplacingAccountID = si.AccountID
		page.ReplacingSignedAt = si.At.UnixMicro()
	}
	page.Name = strings.TrimSpace(typedName)
	if page.Name == "" {
		page.Name = s.suggestedNameFor(ls.model)
	}
	page.ShowConfirm = true
	s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: status, Data: page})
	return false
}

func (s *Server) pLendConfirmApprove(w http.ResponseWriter, r *http.Request) {
	if s.Preview() {
		s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: http.StatusForbidden,
			Data: lendConfirmPage{Terms: s.termsText(), Preview: true, Refused: "Omarchy Mac Lab is not open yet and lends no Mac."}})
		return
	}
	acctID, stamp, ok := s.reserveLendGuess(w, r)
	if !ok {
		return
	}
	rawCode := r.PostFormValue("code")
	ls := s.lendSessions.lookupCode(rawCode, s.now())
	if ls == nil || !ls.tryClaim(s.now()) {
		s.lendBadCode(w, r, rawCode)
		return
	}
	s.lendSessions.refundGuess(acctID, stamp)
	claimed := true
	defer func() {
		if claimed {
			ls.releaseClaim()
		}
	}()
	rawName := r.PostFormValue("name")
	terms := s.termsText()
	if r.PostFormValue("accept_terms") != terms.SHA256 {
		if s.renderConfirmForSession(w, r, ls, rawName, http.StatusUnprocessableEntity, "Confirm that this is a Test machine and accept the terms first.", true) {
			claimed = false
		}
		return
	}
	p := PersonOf(r)
	// Serialize reading an existing Mac sign-in and persisting lend_grants
	// against Forget (which holds s.forgetting.Lock across reports.Forget and
	// store.forget), so a concurrent Forget never races a replacement handle
	// into lend_grants after the sweep.
	s.forgetting.RLock()
	if s.asksToBeForgotten(p.AccountID) {
		s.forgetting.RUnlock()
		msg := "You asked to be forgotten: you cannot lend a Mac."
		if s.resolveSession(ls, api.LendStatus{ID: ls.id, Expires: ls.expires, State: api.LendStateRefused, Message: msg}, true) {
			claimed = false
		}
		s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: http.StatusConflict, Data: lendConfirmPage{Terms: terms, Refused: msg}})
		return
	}
	if !p.MayLend() {
		s.forgetting.RUnlock()
		if s.renderConfirmForSession(w, r, ls, rawName, http.StatusForbidden, "", true) {
			claimed = false
		}
		return
	}
	var wasAccountID, wasSignedAt int64
	var wasHandle string
	replace := false
	if si, err := s.reports.SignInOf(ls.machineID); err != nil {
		s.forgetting.RUnlock()
		s.pageFailed(w, err)
		return
	} else if si != nil && si.AccountID != p.AccountID {
		gotAcct, _ := strconv.ParseInt(r.PostFormValue("replace_account_id"), 10, 64)
		gotSignedAt, _ := strconv.ParseInt(r.PostFormValue("replace_signed_at"), 10, 64)
		if r.PostFormValue("replace_signin") != "yes" || gotAcct != si.AccountID || gotSignedAt != si.At.UnixMicro() {
			s.forgetting.RUnlock()
			if s.renderConfirmForSession(w, r, ls, rawName, http.StatusUnprocessableEntity, fmt.Sprintf("Confirm replacing this Mac's current sign-in (@%s) with @%s.", si.Handle, p.Handle), true) {
				claimed = false
			}
			return
		}
		replace, wasAccountID, wasHandle, wasSignedAt = true, si.AccountID, si.Handle, si.At.UnixMicro()
	}
	if free, err := s.reports.MachineKeyFree("", ls.machineID); err != nil {
		s.forgetting.RUnlock()
		s.pageFailed(w, err)
		return
	} else if !free {
		s.forgetting.RUnlock()
		msg := "This Mac's Machine key already belongs to another enrolled Mac in this lab."
		if s.resolveSession(ls, api.LendStatus{ID: ls.id, Expires: ls.expires, State: api.LendStateRefused, Message: msg}, true) {
			claimed = false
		}
		s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: http.StatusConflict, Data: lendConfirmPage{Terms: terms, Refused: msg}})
		return
	}
	if s.now().After(ls.expires) {
		s.forgetting.RUnlock()
		msg := "Nobody confirmed lending in time. Nothing was changed: run lab lend again."
		if s.resolveSession(ls, api.LendStatus{ID: ls.id, Expires: ls.expires, State: api.LendStateRefused, Message: msg}, true) {
			claimed = false
		}
		s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: http.StatusUnprocessableEntity,
			Data: lendConfirmPage{Terms: terms, Refused: "That code expired before lending was confirmed. Run lab lend again."}})
		return
	}
	grant := &lendGrant{
		Challenge:    ls.challenge,
		PubKey:       ls.pubKey,
		MachineID:    ls.machineID,
		AccountID:    p.AccountID,
		Handle:       p.Handle,
		Replace:      replace,
		WasAccountID: wasAccountID,
		WasHandle:    wasHandle,
		WasSignedAt:  wasSignedAt,
	}
	// Serialize token replacement, exact superseded-session removal, and
	// Approved result publication so concurrent approvals for the same account
	// cannot leave a superseded result visible or drop the newer valid result.
	s.lendApproveMu.Lock()
	token, name, cancelledHash, exp, err := s.makeLendToken(r, ls.model, rawName, grant, ls.expires)
	if err != nil {
		s.lendApproveMu.Unlock()
		s.forgetting.RUnlock()
		if errors.Is(err, errLendExpired) {
			msg := "Nobody confirmed lending in time. Nothing was changed: run lab lend again."
			if s.resolveSession(ls, api.LendStatus{ID: ls.id, Expires: ls.expires, State: api.LendStateRefused, Message: msg}, true) {
				claimed = false
			}
			s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: http.StatusUnprocessableEntity,
				Data: lendConfirmPage{Terms: terms, Refused: "That code expired before lending was confirmed. Run lab lend again."}})
			return
		}
		if errors.Is(err, errAskerCut) {
			w.Header().Set("Location", "/sign-in")
			w.WriteHeader(http.StatusSeeOther)
			return
		}
		var no *refusal
		if errors.As(err, &no) {
			if s.renderConfirmForSession(w, r, ls, rawName, no.code, no.msg, true) {
				claimed = false
			}
			return
		}
		s.pageFailed(w, err)
		return
	}
	if cancelledHash != "" {
		s.lendSessions.dropByTokenHash(cancelledHash)
	}
	ls.mu.Lock()
	ls.tokenHash = hashSecret(token)
	ls.mu.Unlock()
	st := api.LendStatus{
		ID:          ls.id,
		Expires:     exp,
		State:       api.LendStateApproved,
		Name:        name,
		Token:       token,
		TermsSHA256: terms.SHA256,
		Handle:      p.Handle,
		Verified:    s.onMTeam(p.AccountID),
		Message:     fmt.Sprintf("Confirmed for %s as @%s.", name, p.Handle),
	}
	okResolved := s.resolveSession(ls, st, true)
	s.lendApproveMu.Unlock()
	s.forgetting.RUnlock()
	if !okResolved {
		_, _ = s.store.revokeTokens(name)
		s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Status: http.StatusConflict,
			Data: lendConfirmPage{Terms: terms, Refused: "That lend session has already ended. Run lab lend again."}})
		return
	}
	claimed = false
	s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Data: lendConfirmPage{
		Terms:      terms,
		Name:       name,
		Done:       fmt.Sprintf("Confirmed for %s. Return to your terminal to enter your sudo password and finish setup.", name),
		MyMacsHref: myMacsPath(*p),
	}})
}

func (s *Server) pLendConfirmCancel(w http.ResponseWriter, r *http.Request) {
	acctID, stamp, ok := s.reserveLendGuess(w, r)
	if !ok {
		return
	}
	rawCode := r.PostFormValue("code")
	ls := s.lendSessions.lookupCode(rawCode, s.now())
	if ls == nil || !s.resolveSession(ls, api.LendStatus{
		ID:      ls.id,
		Expires: ls.expires,
		State:   api.LendStateRefused,
		Message: "Cancelled in the browser. Nothing was changed.",
	}, false) {
		s.lendBadCode(w, r, rawCode)
		return
	}
	s.lendSessions.refundGuess(acctID, stamp)
	s.render(w, r, "lend_confirm", web.Page{Title: "Confirm lending a Mac", Nav: "lend", Data: lendConfirmPage{
		Terms: s.termsText(),
		Done:  "Cancelled. Nothing was changed on the Mac.",
	}})
}

var reFallbackBoard = regexp.MustCompile(`^apple-[a-z0-9][a-z0-9-]{0,30}$`)

// isFallbackBoardModel reports whether id is a raw Apple Silicon board id
// fallback for a Mac whose board is not yet in catalogue.json.
func isFallbackBoardModel(id string) bool { return reFallbackBoard.MatchString(id) }

// lendModelForCompatible maps /proc/device-tree/compatible strings to a
// catalogue lendModel, or falls back to the raw Apple board id when the board
// is not in catalogue.json yet.
func lendModelForCompatible(compatible []string, portable bool) (lendModel, bool) {
	boards := lendBoardMap()
	var fallback string
	for _, c := range compatible {
		c = strings.TrimSpace(strings.ToLower(c))
		raw, ok := strings.CutPrefix(c, "apple,")
		if !ok || raw == "" {
			continue
		}
		if m, found := boards[raw]; found {
			return m, true
		}
		if fallback == "" && raw != "arm-platform" {
			clean := strings.Trim(reNameRun.ReplaceAllString(raw, "-"), "-")
			if clean != "" {
				if len(clean) > 25 {
					clean = strings.TrimRight(clean[:25], "-")
				}
				if clean != "" {
					fallback = clean
				}
			}
		}
	}
	if fallback != "" {
		return lendModel{ID: "apple-" + fallback, Name: "Apple Silicon Mac (apple," + fallback + ")", Portable: portable}, true
	}
	return lendModel{}, false
}

// verifyLendEnrollment checks an incoming token check or enrollment request
// against its persisted `lend_grants` row. Every Volunteer token MUST carry a
// persisted lend grant and a valid Machine key proof (never falling back to
// legacy enrollment across restarts). Lab-owned tokens have no lend grant.
func (s *Server) verifyLendEnrollment(t *tokenState, tokHash string, proof *api.SignInProof) (*lendGrant, string, error) {
	if !t.Volunteer {
		if proof != nil {
			return nil, "", refuse(http.StatusForbidden, "This Lab-owned Join command does not take a Machine key sign-in proof.")
		}
		return nil, "", nil
	}
	if s.macSignIns == nil || s.reports == nil {
		return nil, "", refuse(http.StatusServiceUnavailable, "This lab signs no Mac in yet: it was given no machine-id key.")
	}
	grant, err := s.store.lendGrant(tokHash, s.now())
	if err != nil {
		return nil, "", err
	}
	if grant == nil {
		return nil, "", refuse(http.StatusForbidden, "This Volunteer lend token has no valid Machine-key grant (it expired or predates lab lend). Run lab lend again.")
	}
	if proof == nil {
		return nil, "", refuse(http.StatusForbidden, "This lend grant requires the Mac's Machine key signature.")
	}
	fields := strings.Fields(proof.PublicKey)
	if len(fields) != 2 || fields[0]+" "+fields[1] != grant.PubKey {
		return nil, "", refuse(http.StatusForbidden, "The Machine key that signed enrollment does not match the lend session.")
	}
	machineID, err := s.macSignIns.SignedChallenge(proof.PublicKey, grant.Challenge, proof.Signature)
	if err != nil {
		return nil, "", refuse(http.StatusForbidden, "The Mac's Machine key signature is not valid (%v).", err)
	}
	if machineID != grant.MachineID {
		return nil, "", refuse(http.StatusForbidden, "The Machine key that signed enrollment does not match the lend session.")
	}
	return grant, machineID, nil
}

// precheckLendSignIn verifies that reports.db can accept machineID for grant
// BEFORE hEnroll saves the new device or hJoinCheck binds the token.
// Caller holds s.forgetting.RLock() and s.handleChangeMu.Lock().
func (s *Server) precheckLendSignIn(grant *lendGrant, machineID string) error {
	if s.reports == nil || s.macSignIns == nil {
		return refuse(http.StatusServiceUnavailable, "This lab signs no Mac in yet: it was given no machine-id key.")
	}
	if s.asksToBeForgotten(grant.AccountID) {
		return refuse(http.StatusConflict, "You asked to be forgotten: you cannot lend a Mac.")
	}
	p, err := s.person(grant.AccountID)
	if err != nil || p.Blocked || !p.MayLend() {
		if err == nil && p.Blocked {
			return refuse(http.StatusForbidden, "%s", blockedSentence)
		}
		return refuse(http.StatusForbidden, "You no longer have leave to lend.")
	}
	if free, err := s.reports.MachineKeyFree("", machineID); err != nil {
		return err
	} else if !free {
		return refuse(http.StatusConflict, "This Mac's Machine key already belongs to another enrolled Mac in this lab.")
	}
	if si, err := s.reports.SignInOf(machineID); err != nil {
		return err
	} else if si != nil && si.AccountID != grant.AccountID {
		if !grant.Replace || si.AccountID != grant.WasAccountID || si.Handle != grant.WasHandle || si.At.UnixMicro() != grant.WasSignedAt {
			return refuse(http.StatusConflict, "This Mac is signed in as @%s. Confirm replacing it on /lend/confirm.", si.Handle)
		}
	}
	return nil
}

// resolveLendDeviceKey chooses d.DeviceKey before enrollment commits: adopting
// a standalone Mac's existing device_key if one holds machineID, else a new key.
func (s *Server) resolveLendDeviceKey(machineID string) string {
	if s.reports == nil {
		return ""
	}
	if h, err := s.reports.MacHandleOfMachine(machineID); err == nil && h != nil && h.Standalone {
		return h.DeviceKey
	}
	return reports.NewDeviceKey()
}

// commitLendSignIn atomically creates/adopts the Mac handle row and signs in
// machineID in reports.db BEFORE the enrolled device is exposed or returned.
// Returns the MacHandle directly from the reports.db transaction so no
// post-commit read can fail. Caller holds s.forgetting.RLock() and
// s.handleChangeMu.Lock().
func (s *Server) commitLendSignIn(deviceID, deviceKey string, grant *lendGrant, machineID string) (handle *reports.MacHandle, replacedHandle string, err error) {
	if s.reports == nil || s.macSignIns == nil {
		return nil, "", refuse(http.StatusServiceUnavailable, "This lab signs no Mac in yet: it was given no machine-id key.")
	}
	handle, replacedHandle, err = s.macSignIns.SignInLend(deviceID, deviceKey, machineID, grant.AccountID, grant.Handle, grant.WasAccountID, grant.WasHandle, grant.WasSignedAt)
	if err != nil {
		switch {
		case errors.Is(err, reports.ErrBlocked):
			return nil, "", refuse(http.StatusForbidden, "%s", blockedSentence)
		case errors.Is(err, reports.ErrAnotherMacsKey):
			return nil, "", refuse(http.StatusConflict, "This Mac's Machine key already belongs to another enrolled Mac in this lab.")
		case errors.Is(err, reports.ErrHandleChanged):
			return nil, "", refuse(http.StatusConflict, "This Mac's sign-in changed before lending finished. Run lab lend again.")
		default:
			return nil, "", err
		}
	}
	return handle, replacedHandle, nil
}

// reconcilePendingLends runs at startup BEFORE loading devices into memory.
// It reads the token-independent lend_pending journal and checks reports.db's
// immutable lend_receipts table: if reports.db committed device_id, it marks
// the grant committed and clears lend_pending; otherwise it rolls back the
// uncommitted labd.db device row.
func (s *Server) reconcilePendingLends() error {
	pending, err := s.store.pendingLendGrants()
	if err != nil {
		return err
	}
	for _, g := range pending {
		committed := false
		if s.reports != nil {
			var err error
			if committed, err = s.reports.HasLendReceipt(g.DeviceID); err != nil {
				return err
			}
		}
		if committed {
			if err := s.store.markLendGrantCommitted(g.TokenHash, g.DeviceID); err != nil {
				return err
			}
			s.log.Printf("reconciled committed lend enrollment %s", g.DeviceID)
		} else {
			if err := s.store.rollbackPendingLend(g.TokenHash, g.DeviceID); err != nil {
				return err
			}
			s.log.Printf("rolled back uncommitted lend enrollment %s (no lend_receipts entry in reports.db)", g.DeviceID)
		}
	}
	return nil
}
