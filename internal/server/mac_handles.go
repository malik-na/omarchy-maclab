package server

// Mac handles, labd's side: every lab Mac has a GitHub handle that everyone
// sees beside its reports (internal/reports keeps them in reports.db). A
// Mac starts with its Volunteer's handle, or the lab's first Admin's for a
// Lab-owned Mac; a Maintainer assigns another with `lab device <mac>
// --handle` or on the Mac's page; a sign-in from the Mac validates it, or
// replaces it with the account that signed in. Here labd tells reports.db
// what labd.db decides: who is on the M team, who is Blocked, and which
// Mac was Retired.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/reports"
	"github.com/omacom/omarchy-maclab/internal/web"
)

func init() {
	addPage("POST /macs/{name}/handle", web.Maintainers, (*Server).pMacHandle)
}

// defaultHandle is the handle a Mac starts with: its Volunteer's, or for a
// Lab-owned Mac the lab's first Admin's; none when the lab does not know
// that person, or they are Blocked.
func (s *Server) defaultHandle(d api.Device) (int64, string) {
	id := d.VolunteerID
	if !d.IsVolunteer() && len(s.cfg.Admins) > 0 {
		id = s.cfg.Admins[0]
	}
	if id == 0 {
		return 0, ""
	}
	k, err := s.store.knownPerson(id)
	if err != nil || k.Blocked || k.Handle == "" {
		return 0, ""
	}
	return id, k.Handle
}

// macHandleKey is the Mac's device key in reports.db, its row made the
// first time with the handle it starts with. A Mac whose Machine key a
// sign-in alone made a Mac of takes that Mac over. "" when the lab keeps no
// reports.db.
func (s *Server) macHandleKey(v *dev) string {
	if s.reports == nil {
		return ""
	}
	s.handlesMu.Lock()
	defer s.handlesMu.Unlock()
	d := v.snapshot()
	key := d.DeviceKey
	if key == "" && d.MachineID != "" {
		if h, err := s.reports.MacHandleOfMachine(d.MachineID); err == nil && h != nil && h.Standalone {
			key = h.DeviceKey
		}
	}
	if key == "" {
		key = reports.NewDeviceKey()
	}
	account, handle := s.defaultHandle(d)
	if err := s.reports.EnsureMac(key, account, handle, false, s.now()); err != nil {
		s.log.Printf("the handle of %s: %v", d.Name, err)
		return ""
	}
	if d.MachineID != "" {
		if ok, err := s.reports.TieMachineKey(key, d.MachineID, s.now()); err != nil || !ok {
			s.log.Printf("the Machine key of %s is another Mac's (%v)", d.Name, err)
		}
	}
	if d.DeviceKey != key {
		v.mu.Lock()
		if v.d.ID == d.ID && !v.forgotten {
			v.d.DeviceKey = key
			v.saveLocked()
		}
		v.mu.Unlock()
	}
	return key
}

// seedMacHandles gives every Mac its row when labd starts: the enrolled
// Macs, then the Retired ones with a Machine key, greyed, then each Mac the
// lab knows only by a sign-in, and sets every state again.
func (s *Server) seedMacHandles() {
	if s.reports == nil {
		return
	}
	s.reports.SetOnMTeam(s.onMTeam)
	for _, v := range s.allDevs() {
		s.macHandleKey(v)
	}
	retired, err := s.store.retiredMacs(1 << 20)
	if err != nil {
		s.log.Printf("the handles of the Retired Macs: %v", err)
	}
	for _, m := range retired {
		// A retirement labd stopped in the middle of is greyed now.
		if m.Device.DeviceKey != "" {
			s.handleRetired(&m.Device)
		}
		if m.Device.MachineID == "" {
			continue
		}
		if held, err := s.reports.DeviceKeyOf(m.Device.MachineID); err != nil || held != "" {
			continue
		}
		key := reports.NewDeviceKey()
		account, handle := s.defaultHandle(m.Device)
		if err := s.reports.EnsureMac(key, account, handle, true, s.now()); err != nil {
			s.log.Printf("the handle of Retired %s: %v", m.Name, err)
			continue
		}
		s.reports.TieMachineKey(key, m.Device.MachineID, s.now())
	}
	if err := s.reports.SettleAll(s.now()); err != nil {
		s.log.Printf("the Mac handles: %v", err)
	}
	// A Block whose Mac handles were not cleared is cleared now.
	people, err := s.store.knownPeople()
	if err != nil {
		s.log.Printf("the Mac handles of the Blocked: %v", err)
	}
	for _, k := range people {
		if k.Blocked {
			s.handlesBlocked(k.AccountID)
		}
	}
}

// macHandleOf is a Mac's handle as everyone sees it.
func (s *Server) macHandleOf(deviceKey string) *api.MacHandle {
	var h *reports.MacHandle
	if s.reports != nil && deviceKey != "" {
		var err error
		if h, err = s.reports.MacHandleOf(deviceKey); err != nil {
			if !errors.Is(err, reports.ErrNoMac) {
				s.log.Printf("a Mac's handle: %v", err)
			}
			h = nil
		}
	}
	return handleView(h)
}

func handleView(h *reports.MacHandle) *api.MacHandle {
	state := h.State()
	return &api.MacHandle{Handle: h.Name(), State: state, Words: reports.HandleStateWords(state)}
}

// macHandleGap is why a Lab-owned Mac's runs are Community runs, by its
// handle: "" when they are Verified runs, or before its first report gave
// the lab its Machine key.
func macHandleGap(d api.Device, h *api.MacHandle) string {
	if d.MachineID == "" || h == nil {
		return ""
	}
	switch h.State {
	case reports.HandleNone:
		return "not signed in, and has no handle"
	case reports.HandleNotValidated:
		return "not signed in as its handle @" + h.Handle + ", which is not validated"
	case reports.HandleNotOnTeam:
		return "signed in as @" + h.Handle + ", who is not on the M team"
	}
	return ""
}

// assignHandle gives the Mac the handle a Maintainer typed: not validated
// until that account signs in from the Mac. replace overwrites a handle the
// Mac signed in as from the Mac, which signs the Mac out. A Blocked account,
// or one that asked to be forgotten, is not assigned. It writes a line of
// the People record and one for "Agents".
func (s *Server) assignHandle(r *http.Request, v *dev, raw string, replace bool) error {
	if s.reports == nil {
		return refuse(http.StatusServiceUnavailable, "This lab keeps no reports, so no Mac handles.")
	}
	// A forgetting waits for an assignment under way, and the other way round.
	s.forgetting.RLock()
	defer s.forgetting.RUnlock()
	k, err := s.pin(r.Context(), raw)
	if err != nil {
		return err
	}
	if k.Blocked {
		return refuse(http.StatusConflict, "@%s is Blocked: a Blocked account is no Mac's handle.", k.Handle)
	}
	if s.asksToBeForgotten(k.AccountID) {
		return refuse(http.StatusConflict, "@%s asked to be forgotten: they are no Mac's handle.", k.Handle)
	}
	key := s.macHandleKey(v)
	if key == "" {
		return refuse(http.StatusInternalServerError, "The lab could not read this Mac's handle. Try again.")
	}
	s.handleChangeMu.Lock()
	defer s.handleChangeMu.Unlock()
	name := v.snapshot().Name
	by := credentialOf(r)
	if by == nil {
		return refuse(http.StatusForbidden, "Only a Maintainer assigns a Mac handle.")
	}
	before, err := s.reports.MacHandleOf(key)
	switch {
	case err != nil:
		return err
	case before.SignedIn && before.AccountID != k.AccountID && !replace:
		return signedInAs(name, before.Handle, k.Handle)
	case before.AccountID == k.AccountID && before.Handle == k.Handle && !replace:
		return nil
	}
	// The record comes first: a change of a Mac's handle is never made
	// without its line, and a record of one that then fails says so.
	what := "set the Mac handle of " + name + " to"
	if before.Handle != "" {
		what = fmt.Sprintf("set the Mac handle of %s (was @%s) to", name, before.Handle)
	}
	line := recordLine{At: s.now(), ActorID: by.AccountID, Actor: by.Handle, What: what, AboutID: k.AccountID, About: k.Handle}
	if err := s.store.addRecord(line); err != nil {
		return err
	}
	was, err := s.reports.AssignHandle(key, k.AccountID, k.Handle, replace, s.now())
	if err != nil {
		line.At, line.What = s.now(), "could not set the Mac handle of "+name+" to"
		if err := s.store.addRecord(line); err != nil {
			s.log.Printf("the People record: %v", err)
		}
		var raced reports.ErrSignedInAs
		if errors.As(err, &raced) {
			return signedInAs(name, raced.Handle, k.Handle)
		}
		return err
	}
	// A Block that landed while this was on its way takes the handle off.
	if now, err := s.store.knownPerson(k.AccountID); err == nil && now.Blocked {
		s.handlesBlocked(k.AccountID)
		return refuse(http.StatusConflict, "@%s is Blocked: a Blocked account is no Mac's handle.", k.Handle)
	}
	s.agents.MacHandleAssigned(by.Handle, name, k.Handle, was.Handle)
	s.macChanged(v)
	return nil
}

// signedInAs is the refusal of a handle over a Mac signed in from the Mac
// as another account.
func signedInAs(mac, was, handle string) error {
	return refuse(http.StatusConflict, "%s is signed in as @%s from the Mac. Replace overwrites that: the Mac is signed out, and @%s is its handle, not validated.", mac, was, handle)
}

// asksToBeForgotten reports whether the person has asked to be forgotten.
func (s *Server) asksToBeForgotten(accountID int64) bool {
	var asked bool
	err := s.store.db.QueryRow(`SELECT forget_asked IS NOT NULL FROM people WHERE account_id = ?`, accountID).Scan(&asked)
	return err == nil && asked
}

// refreshHandle reads the handle's account's handle from GitHub again and
// shows it on every Mac it is the handle of.
func (s *Server) refreshHandle(ctx context.Context, v *dev) error {
	key := s.macHandleKey(v)
	if key == "" {
		return refuse(http.StatusServiceUnavailable, "This lab keeps no reports, so no Mac handles.")
	}
	h, err := s.reports.MacHandleOf(key)
	switch {
	case err != nil:
		return err
	case h.Handle == "":
		return refuse(http.StatusConflict, "%s has no handle to refresh.", v.snapshot().Name)
	case s.cfg.GitHub == nil:
		return refuse(http.StatusServiceUnavailable, "This lab has no GitHub app to ask about @%s.", h.Handle)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	handle, err := s.cfg.GitHub.handleOf(ctx, h.AccountID)
	if err != nil {
		return refuse(http.StatusServiceUnavailable, "GitHub didn't say what @%s is called now (%v). Nothing was changed: try again.", h.Handle, err)
	}
	if err := s.reports.RenameHandle(h.AccountID, handle, s.now()); err != nil {
		return err
	}
	if err := s.store.renamed(h.AccountID, handle); err != nil {
		s.log.Printf("the handle of account %d: %v", h.AccountID, err)
	}
	s.macChanged(v)
	return nil
}

// macChanged tells the Mac's watchers it changed.
func (s *Server) macChanged(v *dev) {
	v.mu.Lock()
	v.bump()
	v.mu.Unlock()
}

// teamChanged shows on the person's Macs whether they are on the M team now.
func (s *Server) teamChanged(accountID int64) {
	if s.reports == nil {
		return
	}
	// Read and written under one lock: of two changes at once, the last
	// written is the one read last.
	s.handlesMu.Lock()
	defer s.handlesMu.Unlock()
	if err := s.reports.SetOnTeam(accountID, s.onMTeam(accountID), s.now()); err != nil {
		s.log.Printf("the Mac handles of account %d: %v", accountID, err)
	}
}

// handlesBlocked signs a Blocked person's Macs out and takes their handle
// off every Mac. labd does it again for every Blocked person when it
// starts, so one that failed is done then.
func (s *Server) handlesBlocked(accountID int64) error {
	if s.reports == nil {
		return nil
	}
	_, err := s.reports.ClearHandlesOf(accountID, s.now())
	if err != nil {
		s.log.Printf("the Mac handles of account %d: %v", accountID, err)
	}
	return err
}

// handleRetired greys a Retired Mac's handle.
func (s *Server) handleRetired(d *api.Device) {
	if s.reports == nil || d.DeviceKey == "" {
		return
	}
	if err := s.reports.RetireMac(d.DeviceKey, s.now()); err != nil {
		s.log.Printf("the handle of Retired %s: %v", d.Name, err)
	}
}

// handleReplaced writes in the People record that a sign-in from a Mac
// replaced its handle with the account that signed in.
func (s *Server) handleReplaced(deviceKey, was string, accountID int64, handle string) {
	// A person who asked to be forgotten, or who is, is written in no new
	// line.
	if _, err := s.store.knownPerson(accountID); err != nil || s.asksToBeForgotten(accountID) {
		return
	}
	name := "a Mac"
	for _, v := range s.allDevs() {
		if d := v.snapshot(); d.DeviceKey == deviceKey {
			name = d.Name
		}
	}
	l := recordLine{At: s.now(), ActorID: accountID, Actor: handle, What: fmt.Sprintf("signed in from %s, replacing its Mac handle @%s", name, was)}
	if err := s.store.addRecord(l); err != nil {
		s.log.Printf("the People record: %v", err)
	}
}

// renamed keeps the handle an account has now.
func (st *store) renamed(accountID int64, handle string) error {
	_, err := st.db.Exec(`UPDATE people SET handle = ? WHERE account_id = ? AND handle != ''`, handle, accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// pMacHandle is the Mac page's handle field, for Maintainers: assign,
// replace or refresh.
func (s *Server) pMacHandle(w http.ResponseWriter, r *http.Request) {
	v := s.macOr404(w, r)
	if v == nil {
		return
	}
	var err error
	switch r.PostFormValue("do") {
	case "refresh":
		err = s.refreshHandle(r.Context(), v)
	default:
		err = s.assignHandle(r, v, r.PostFormValue("handle"), r.PostFormValue("replace") == "on")
	}
	s.backToMacs(w, r, err)
}
