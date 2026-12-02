package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/reports"
	"github.com/omacom/omarchy-maclab/internal/sqlitedb"
	"github.com/omacom/omarchy-maclab/internal/sshsig"
	"github.com/omacom/omarchy-maclab/internal/window"
)

func TestLabLendAtomicEnrollmentAndMacSignIn(t *testing.T) {
	l, _ := lendLab(t)
	ravi := l.signedIn(maintainerID)
	ravi.did("/people/mark", "handle", "edith", "as", "m-team")
	ravi.did("/people/mark", "handle", "grace", "as", "invite")
	edith, grace := l.signedIn(edithID), l.signedIn(graceID)

	// 1. M team volunteer lends a Mac: enrolled + Mac handle arrives validated.
	start, proof := l.startLend([]string{"apple," + lendModelID, "apple,t6000"}, true)
	if start.ConfirmURL != labAddress+"/lend/confirm" || len(start.Code) != 9 || start.Code[4] != '-' {
		t.Fatalf("unexpected LendStart: %+v", start)
	}
	lookupW := edith.post("/lend/confirm", "code", strings.ToLower(strings.ReplaceAll(start.Code, "-", "")))
	lookupBody := lookupW.Body.String()
	if lookupW.Code != http.StatusOK || !strings.Contains(lookupBody, lendModelName) || !strings.Contains(lookupBody, "Qualification") || !strings.Contains(lookupBody, "restarts the Mac twice") {
		t.Fatalf("code lookup missing model/permissions/baseline note: %d %s", lookupW.Code, refusalIn(lookupBody))
	}
	// Missing terms checkbox is refused without ending the session.
	edith.refused("accept the terms", "/lend/confirm/approve", "code", start.Code, "name", "edith-m1")
	w := edith.post("/lend/confirm/approve", "code", start.Code, "name", "edith-m1", "accept_terms", termsSum())
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="lend-done"`) {
		t.Fatalf("approve failed: %d %s", w.Code, refusalIn(w.Body.String()))
	}
	st := l.pollLend(start.ID)
	if st.State != api.LendStateApproved || st.Token == "" || st.TermsSHA256 != termsSum() || !st.Verified || st.Handle != "edith" {
		t.Fatalf("unexpected LendStatus: %+v", st)
	}
	// Grant is persisted in SQLite lend_grants alongside the token.
	if n := l.count(`SELECT count(*) FROM lend_grants WHERE token_hash = ?`, hashSecret(st.Token)); n != 1 {
		t.Fatalf("expected 1 persisted lend_grant row, got %d", n)
	}
	// Missing or tampered signature must be refused BEFORE binding or creating any device.
	for name, badProof := range map[string]*api.SignInProof{
		"nil proof": nil,
		"bad sig":   {PublicKey: proof.PublicKey, Signature: "not a sig"},
	} {
		chkBody, _ := json.Marshal(api.JoinCheckRequest{ActivationKey: keyA, SignIn: badProof})
		if cw := l.asMac("POST", "/api/join/check", st.Token, string(chkBody)); cw.Code != http.StatusForbidden {
			t.Fatalf("join/check %s: %d %s", name, cw.Code, cw.Body)
		}
		badBody, _ := json.Marshal(api.EnrollRequest{
			Token: st.Token, ActivationKey: keyA, TermsSHA256: termsSum(), SignIn: badProof,
		})
		if ew := l.asMac("POST", "/api/agent/enroll", "", string(badBody)); ew.Code != http.StatusForbidden {
			t.Fatalf("enroll %s: %d %s", name, ew.Code, ew.Body)
		}
		if l.s.dev("edith-m1") != nil {
			t.Fatalf("device created despite %s", name)
		}
		if n := l.count(`SELECT count(*) FROM join_commands WHERE bound_to != ''`); n != 0 {
			t.Fatalf("token bound despite %s", name)
		}
	}
	// Valid signature enrolls and validates Mac handle atomically.
	okBody, _ := json.Marshal(api.EnrollRequest{
		Token: st.Token, ActivationKey: keyA, TermsSHA256: termsSum(), SignIn: proof,
	})
	ew := l.asMac("POST", "/api/agent/enroll", "", string(okBody))
	var er api.EnrollResponse
	if ew.Code != http.StatusOK || json.Unmarshal(ew.Body.Bytes(), &er) != nil {
		t.Fatalf("enroll: %d %s", ew.Code, ew.Body)
	}
	if er.Name != "edith-m1" || er.Handle != "edith" || er.HandleState != reports.HandleValidated {
		t.Fatalf("EnrollResponse = %+v, want handle=edith state=validated", er)
	}
	v := l.s.dev("edith-m1")
	h := l.s.macHandleOf(v.snapshot().DeviceKey)
	if h.Handle != "edith" || h.State != reports.HandleValidated {
		t.Fatalf("Mac handle = %+v, want validated @edith", h)
	}
	// Grant stays committed in lend_enrolled through the pre-check-in retry
	// window so enrollAgain verifies the full signature, and is cleaned up on
	// first check-in.
	if n := l.count(`SELECT count(*) FROM lend_enrolled WHERE device_id = ? AND token_hash = ?`, er.DeviceID, hashSecret(st.Token)); n != 1 {
		t.Errorf("expected committed lend_enrolled row during retry window, got %d", n)
	}
	// Retry with tampered signature must be refused, while valid signature succeeds.
	badRetry, _ := json.Marshal(api.EnrollRequest{
		Token: st.Token, ActivationKey: keyA, TermsSHA256: termsSum(),
		SignIn: &api.SignInProof{PublicKey: proof.PublicKey, Signature: "tampered"},
	})
	if rw := l.asMac("POST", "/api/agent/enroll", "", string(badRetry)); rw.Code != http.StatusForbidden {
		t.Fatalf("enrollAgain with tampered signature: %d %s", rw.Code, rw.Body)
	}
	if rw := l.asMac("POST", "/api/agent/enroll", "", string(okBody)); rw.Code != http.StatusOK {
		t.Fatalf("enrollAgain with valid signature: %d %s", rw.Code, rw.Body)
	}
	if err := l.s.store.spendTokens("edith-m1"); err != nil {
		t.Fatalf("spendTokens: %v", err)
	}
	if n := l.count(`SELECT count(*) FROM lend_grants WHERE token_hash = ?`, hashSecret(st.Token)); n != 0 {
		t.Errorf("lend_grant not deleted after first check-in spendTokens (%d)", n)
	}

	// 2. External volunteer lends a brand-new uncatalogued board: falls back to raw board id, arrives not_on_team.
	start2, proof2 := l.startLend([]string{"apple,j999s", "apple,arm-platform"}, false)
	lookup2 := grace.post("/lend/confirm", "code", start2.Code).Body.String()
	if !strings.Contains(lookup2, "apple,j999s") || !strings.Contains(lookup2, `value="apple-j999s"`) {
		t.Fatalf("uncatalogued board fallback missing:\n%s", lookup2)
	}
	if w := grace.post("/lend/confirm/approve", "code", start2.Code, "name", "", "accept_terms", termsSum()); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Confirmed for apple-j999s.") {
		t.Fatalf("approve uncatalogued board: %d %s", w.Code, refusalIn(w.Body.String()))
	}
	st2 := l.pollLend(start2.ID)
	body2, _ := json.Marshal(api.EnrollRequest{Token: st2.Token, ActivationKey: keyB, TermsSHA256: termsSum(), SignIn: proof2})
	ew2 := l.asMac("POST", "/api/agent/enroll", "", string(body2))
	var er2 api.EnrollResponse
	if ew2.Code != http.StatusOK || json.Unmarshal(ew2.Body.Bytes(), &er2) != nil {
		t.Fatalf("enroll uncatalogued: %d %s", ew2.Code, ew2.Body)
	}
	if er2.Name != "apple-j999s" || er2.Handle != "grace" || er2.HandleState != reports.HandleNotOnTeam {
		t.Fatalf("external volunteer EnrollResponse = %+v, want grace not_on_team", er2)
	}
	if d := l.s.dev("apple-j999s").snapshot(); d.Model != api.ModelDesktop {
		t.Errorf("portable=false Mac got model %q, want desktop", d.Model)
	}
}

func TestLabLendRequiresMachineKeyProofBeforeLookup(t *testing.T) {
	l, _ := lendLab(t)
	ravi := l.signedIn(maintainerID)
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	body, _ := json.Marshal(api.LendStartRequest{Compatible: []string{"apple," + lendModelID}, MachinePublicKey: sshsig.PublicKey(pub)})
	w := l.asMac("POST", "/api/lend/start", "", string(body))
	if w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	var start api.LendStart
	json.Unmarshal(w.Body.Bytes(), &start)
	// Before POST /api/lend/session/proof, code lookup must fail (no handle probing).
	ravi.refused("unknown, expired or already used", "/lend/confirm", "code", start.Code)
}

func TestLabLendRequestToLendInlineAndUncataloguedBoard(t *testing.T) {
	l, _ := lendLab(t)
	linus := l.signedIn(linusID)

	start, _ := l.startLend([]string{"apple,j888c", "apple,arm-platform"}, true)
	w := linus.post("/lend/confirm", "code", start.Code)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `action="/lend/request"`) || !strings.Contains(w.Body.String(), `value="apple-j888c"`) {
		t.Fatalf("inline request form missing: %d %s", w.Code, w.Body.String())
	}
	// Terminal immediately learns RequestNeeded and exits cleanly.
	st := l.pollLend(start.ID)
	if st.State != api.LendStateRequestNeeded || !strings.Contains(st.Message, "leave from a Maintainer") {
		t.Fatalf("expected request_needed, got %+v", st)
	}
	// Submitting the pre-filled uncatalogued board model succeeds.
	linus.did("/lend/request", "model", "apple-j888c", "note", "brand new M6 test box")
	page := linus.do("GET", "/lend", "").Body.String()
	if !strings.Contains(page, "apple,j888c") || !strings.Contains(page, "Waiting since") {
		t.Fatalf("waiting request page missing model:\n%s", page)
	}
}

func TestLabLendReplacesExistingMacSignInWithBoundConsentAndRollback(t *testing.T) {
	l, _ := lendLab(t)
	ravi := l.signedIn(maintainerID)
	ravi.did("/people/mark", "handle", "edith", "as", "m-team")
	ravi.did("/people/mark", "handle", "grace", "as", "invite")
	edith := l.signedIn(edithID)

	// Pre-sign this Machine key as @grace (standalone Mac sign-in).
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubStr := sshsig.PublicKey(pub)
	machineID, err := l.s.macSignIns.MachineIDOf(pubStr)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.s.macSignIns.SignInMachine(machineID, graceID, "grace"); err != nil {
		t.Fatal(err)
	}

	start, proof := l.startLendWithKey([]string{"apple," + lendModelID}, true, priv, pubStr)
	lookup := edith.post("/lend/confirm", "code", start.Code).Body.String()
	if !strings.Contains(lookup, "replace_signin") || !strings.Contains(lookup, "@grace") {
		t.Fatalf("expected replacement warning/checkbox for @grace:\n%s", lookup)
	}
	acctMatch := regexp.MustCompile(`name="replace_account_id" value="([0-9]+)"`).FindStringSubmatch(lookup)
	atMatch := regexp.MustCompile(`name="replace_signed_at" value="([0-9]+)"`).FindStringSubmatch(lookup)
	if acctMatch == nil || atMatch == nil || acctMatch[1] != strconv.Itoa(graceID) {
		t.Fatalf("missing bound replacement fields in confirm page:\n%s", lookup)
	}

	// Without checking replace_signin or with wrong replace_signed_at, approval is refused.
	edith.refused("replacing this Mac's current sign-in (@grace)", "/lend/confirm/approve", "code", start.Code, "name", "reassigned-mac", "accept_terms", termsSum())
	edith.refused("replacing this Mac's current sign-in (@grace)", "/lend/confirm/approve", "code", start.Code, "name", "reassigned-mac", "accept_terms", termsSum(),
		"replace_signin", "yes", "replace_account_id", acctMatch[1], "replace_signed_at", "1")

	// With exact bound consent, approval succeeds.
	if w := edith.post("/lend/confirm/approve", "code", start.Code, "name", "reassigned-mac", "accept_terms", termsSum(),
		"replace_signin", "yes", "replace_account_id", acctMatch[1], "replace_signed_at", atMatch[1]); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="lend-done"`) {
		t.Fatalf("approve replacement: %d %s", w.Code, refusalIn(w.Body.String()))
	}
	st := l.pollLend(start.ID)

	// If another sign-in replaces the Machine key between approval and hEnroll,
	// hEnroll must refuse AND roll back labd.db cleanly (no device created).
	l.clock.Advance(time.Second)
	if _, _, err := l.s.macSignIns.SignInMachine(machineID, linusID, "linus"); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(api.EnrollRequest{Token: st.Token, ActivationKey: keyA, TermsSHA256: termsSum(), SignIn: proof})
	if ew := l.asMac("POST", "/api/agent/enroll", "", string(body)); ew.Code != http.StatusConflict {
		t.Fatalf("expected 409 when sign-in changed before enroll, got %d %s", ew.Code, ew.Body)
	}
	if l.s.dev("reassigned-mac") != nil || l.count(`SELECT count(*) FROM devices WHERE name = 'reassigned-mac'`) != 0 {
		t.Fatal("device was persisted despite sign-in mismatch")
	}

	// Fresh session replacing @linus succeeds and audits the actual replacement.
	start2, proof2 := l.startLendWithKey([]string{"apple," + lendModelID}, true, priv, pubStr)
	lookup2 := edith.post("/lend/confirm", "code", start2.Code).Body.String()
	acct2 := regexp.MustCompile(`name="replace_account_id" value="([0-9]+)"`).FindStringSubmatch(lookup2)
	at2 := regexp.MustCompile(`name="replace_signed_at" value="([0-9]+)"`).FindStringSubmatch(lookup2)
	if acct2 == nil || at2 == nil || acct2[1] != strconv.Itoa(linusID) {
		t.Fatalf("expected bound @linus replacement fields:\n%s", lookup2)
	}
	if w := edith.post("/lend/confirm/approve", "code", start2.Code, "name", "reassigned-mac", "accept_terms", termsSum(),
		"replace_signin", "yes", "replace_account_id", acct2[1], "replace_signed_at", at2[1]); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="lend-done"`) {
		t.Fatalf("approve second replacement: %d %s", w.Code, refusalIn(w.Body.String()))
	}
	st2 := l.pollLend(start2.ID)
	body2, _ := json.Marshal(api.EnrollRequest{Token: st2.Token, ActivationKey: keyB, TermsSHA256: termsSum(), SignIn: proof2})
	ew := l.asMac("POST", "/api/agent/enroll", "", string(body2))
	var er api.EnrollResponse
	if ew.Code != http.StatusOK || json.Unmarshal(ew.Body.Bytes(), &er) != nil || er.Handle != "edith" || er.HandleState != reports.HandleValidated {
		t.Fatalf("enroll replacement: %d %s %+v", ew.Code, ew.Body, er)
	}
	if !strings.Contains(strings.Join(l.recorded(), "\n"), "signed reassigned-mac in while lending, replacing its Mac handle @linus") {
		t.Errorf("missing replacement audit line:\n%s", strings.Join(l.recorded(), "\n"))
	}
}

func TestLabLendCancelExpiryPreviewAndNoURLSecret(t *testing.T) {
	l, _ := lendLab(t)
	ravi := l.signedIn(maintainerID)

	// GET /lend/confirm never prefills ?code= from URL.
	if w := ravi.do("GET", "/lend/confirm?code=ABCD-2345", ""); strings.Contains(w.Body.String(), "ABCD-2345") && strings.Contains(w.Body.String(), `value="ABCD-2345"`) {
		t.Error("GET /lend/confirm must not prefill code from URL query")
	}

	// Cancel in browser resolves waiting terminal immediately; second cancel fails cleanly.
	start, _ := l.startLend([]string{"apple," + lendModelID}, true)
	if w := ravi.post("/lend/confirm/cancel", "code", start.Code); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Cancelled") {
		t.Fatalf("cancel: %d %s", w.Code, w.Body)
	}
	if st := l.pollLend(start.ID); st.State != api.LendStateRefused || !strings.Contains(st.Message, "Cancelled") {
		t.Fatalf("cancelled session state = %+v", st)
	}
	ravi.refused("unknown, expired or already used", "/lend/confirm/cancel", "code", start.Code)
	ravi.refused("unknown, expired or already used", "/lend/confirm", "code", start.Code)

	// Expiry after 10 minutes.
	start2, _ := l.startLend([]string{"apple," + lendModelID}, true)
	l.clock.Advance(11 * time.Minute)
	ravi.refused("unknown, expired or already used", "/lend/confirm", "code", start2.Code)
	if st := l.pollLend(start2.ID); st.State != api.LendStateRefused || !strings.Contains(st.Message, "in time") {
		t.Fatalf("expired session state = %+v", st)
	}

	// Preview refuses /api/lend/start.
	lp := rolesLab(t, func(c *Config) {
		c.Preview = true
		c.MachineIDKey = testMachineIDKey()
	})
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	body, _ := json.Marshal(api.LendStartRequest{Compatible: []string{"apple," + lendModelID}, MachinePublicKey: sshsig.PublicKey(pub)})
	if w := lp.asMac("POST", "/api/lend/start", "", string(body)); w.Code != http.StatusForbidden {
		t.Errorf("Preview POST /api/lend/start: %d %s", w.Code, w.Body)
	}
}

func TestLabLendCrashReconciliationAndWithdrawnRequest(t *testing.T) {
	l, _ := lendLab(t)
	ravi := l.signedIn(maintainerID)
	ravi.did("/people/mark", "handle", "edith", "as", "m-team")
	edith := l.signedIn(edithID)
	linus := l.signedIn(linusID)

	// 1. Withdrawn Request to lend still resolves terminal as request_needed.
	linus.did("/lend/request", "model", lendModelID, "note", "testing")
	linus.did("/lend/request/withdraw", "sure", "yes")
	startW, _ := l.startLend([]string{"apple," + lendModelID}, true)
	w := linus.post("/lend/confirm", "code", startW.Code)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `action="/lend/request"`) {
		t.Fatalf("withdrawn request confirm page: %d %s", w.Code, w.Body.String())
	}
	if st := l.pollLend(startW.ID); st.State != api.LendStateRequestNeeded {
		t.Fatalf("withdrawn request left terminal in %+v, want request_needed", st)
	}

	// 2. Crash Case A: labd.db committed device + lend_grant(committed=0), reports.db did NOT commit.
	startA, _ := l.startLend([]string{"apple," + lendModelID}, true)
	if w := edith.post("/lend/confirm/approve", "code", startA.Code, "name", "crash-rollback", "accept_terms", termsSum()); w.Code != http.StatusOK {
		t.Fatalf("approve crash-rollback: %d", w.Code)
	}
	stA := l.pollLend(startA.ID)
	tokHashA := hashSecret(stA.Token)
	tsA, err := l.s.store.tokenState(tokHashA, l.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	devA := api.Device{ID: "d-crasha", Name: "crash-rollback", Model: api.ModelLaptop, DeviceKey: reports.NewDeviceKey(),
		Enrollment: api.Enrollment{Kind: api.KindVolunteer, VolunteerID: edithID}, Volunteer: true}
	if ok, err := l.s.store.activateAndSave(tokHashA, hashSecret(keyA), l.clock.Now(), &devA, hashSecret("secA"), tsA, l.s.cfg.Admins); err != nil || !ok {
		t.Fatalf("activateAndSave A: ok=%v err=%v", ok, err)
	}
	// Even if tokens/lend_grants are revoked before restart, lend_pending survives
	// and reconciles cleanly!
	if _, err := l.s.store.revokeTokens("crash-rollback"); err != nil {
		t.Fatal(err)
	}
	if err := l.s.reconcilePendingLends(); err != nil {
		t.Fatalf("reconcilePendingLends A: %v", err)
	}
	if n := l.count(`SELECT count(*) FROM devices WHERE id = 'd-crasha'`); n != 0 {
		t.Errorf("uncommitted crash-rollback device was not removed (count=%d)", n)
	}
	if n := l.count(`SELECT count(*) FROM lend_pending WHERE device_id = 'd-crasha'`); n != 0 {
		t.Errorf("lend_pending row was not cleaned up on rollback")
	}

	// 3. Crash Case B: both labd.db and reports.db committed (with immutable
	// lend_receipts), even if handle state later changes before restart!
	startB, _ := l.startLend([]string{"apple," + lendModelID}, true)
	if w := edith.post("/lend/confirm/approve", "code", startB.Code, "name", "crash-commit", "accept_terms", termsSum()); w.Code != http.StatusOK {
		t.Fatalf("approve crash-commit: %d", w.Code)
	}
	stB := l.pollLend(startB.ID)
	tokHashB := hashSecret(stB.Token)
	grantB, err := l.s.store.lendGrant(tokHashB, l.clock.Now())
	if err != nil || grantB == nil {
		t.Fatalf("reload grant B: %v %+v", err, grantB)
	}
	tsB, _ := l.s.store.tokenState(tokHashB, l.clock.Now())
	devB := api.Device{ID: "d-crashb", Name: "crash-commit", Model: api.ModelLaptop, DeviceKey: reports.NewDeviceKey(),
		MachineID: grantB.MachineID, Enrollment: api.Enrollment{Kind: api.KindVolunteer, VolunteerID: edithID}, Volunteer: true}
	if ok, err := l.s.store.activateAndSave(tokHashB, hashSecret(keyA), l.clock.Now(), &devB, hashSecret("secB"), tsB, l.s.cfg.Admins); err != nil || !ok {
		t.Fatalf("activateAndSave B: ok=%v err=%v", ok, err)
	}
	if _, _, err := l.s.macSignIns.SignInLend(devB.ID, devB.DeviceKey, grantB.MachineID, grantB.AccountID, grantB.Handle, 0, "", 0); err != nil {
		t.Fatalf("SignInLend B: %v", err)
	}
	// Mutate handle state (e.g. ClearHandlesOf) before reconciliation: immutable
	// lend_receipts still proves reports.db committed devB!
	if _, err := l.s.reports.ClearHandlesOf(grantB.AccountID, l.clock.Now()); err != nil {
		t.Fatalf("ClearHandlesOf: %v", err)
	}
	if err := l.s.reconcilePendingLends(); err != nil {
		t.Fatalf("reconcilePendingLends B: %v", err)
	}
	if n := l.count(`SELECT count(*) FROM devices WHERE id = 'd-crashb'`); n != 1 {
		t.Errorf("committed device was wrongly rolled back (count=%d)", n)
	}
	if n := l.count(`SELECT count(*) FROM lend_enrolled WHERE device_id = 'd-crashb' AND token_hash = ?`, tokHashB); n != 1 {
		t.Errorf("committed grant was not recorded in lend_enrolled")
	}
	if n := l.count(`SELECT count(*) FROM lend_pending WHERE device_id = 'd-crashb'`); n != 0 {
		t.Errorf("lend_pending row was not deleted after commit reconciliation")
	}
	if got := l.s.store.enrolledTokenFor(devB.ID, devB.Name); got != tokHashB {
		t.Errorf("enrolledTokenFor = %q, want %q", got, tokHashB)
	}
}

func TestLabLendMigration19To20Upgrade(t *testing.T) {
	// Verify v19 (original 11-col), v19 (14-col), AND v20 (a2147ddc without
	// lend_enrolled) all upgrade cleanly to v21 without duplicate-column or
	// missing-table errors.
	schemas := map[string]string{
		"v19-orig-11col": `CREATE TABLE lend_grants (
			token_hash TEXT PRIMARY KEY, challenge TEXT NOT NULL, pub_key TEXT NOT NULL,
			machine_id TEXT NOT NULL, account_id INTEGER NOT NULL, handle TEXT NOT NULL,
			replace_signin INTEGER NOT NULL DEFAULT 0, was_account_id INTEGER NOT NULL DEFAULT 0,
			was_handle TEXT NOT NULL DEFAULT '', was_signed_at INTEGER NOT NULL DEFAULT 0,
			expires INTEGER NOT NULL
		); PRAGMA user_version = 19;`,
		"v19-extended-14col": `CREATE TABLE lend_grants (
			token_hash TEXT PRIMARY KEY, challenge TEXT NOT NULL, pub_key TEXT NOT NULL,
			machine_id TEXT NOT NULL, account_id INTEGER NOT NULL, handle TEXT NOT NULL,
			replace_signin INTEGER NOT NULL DEFAULT 0, was_account_id INTEGER NOT NULL DEFAULT 0,
			was_handle TEXT NOT NULL DEFAULT '', was_signed_at INTEGER NOT NULL DEFAULT 0,
			expires INTEGER NOT NULL, device_id TEXT NOT NULL DEFAULT '',
			device_key TEXT NOT NULL DEFAULT '', committed INTEGER NOT NULL DEFAULT 0
		); PRAGMA user_version = 19;`,
		"v20-without-lend-enrolled": `CREATE TABLE lend_grants (
			token_hash TEXT PRIMARY KEY, challenge TEXT NOT NULL, pub_key TEXT NOT NULL,
			machine_id TEXT NOT NULL, account_id INTEGER NOT NULL, handle TEXT NOT NULL,
			replace_signin INTEGER NOT NULL DEFAULT 0, was_account_id INTEGER NOT NULL DEFAULT 0,
			was_handle TEXT NOT NULL DEFAULT '', was_signed_at INTEGER NOT NULL DEFAULT 0,
			expires INTEGER NOT NULL, device_id TEXT NOT NULL DEFAULT '',
			device_key TEXT NOT NULL DEFAULT '', committed INTEGER NOT NULL DEFAULT 0
		); CREATE TABLE lend_pending (
			device_id TEXT PRIMARY KEY, token_hash TEXT NOT NULL, device_key TEXT NOT NULL,
			machine_id TEXT NOT NULL, account_id INTEGER NOT NULL
		); PRAGMA user_version = 20;`,
	}
	for name, ddl := range schemas {
		t.Run(name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "labd.db")
			db, err := sqlitedb.Open(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ddl); err != nil {
				db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			st, err := openStore(dbPath)
			if err != nil {
				t.Fatalf("openStore upgrading (%s) -> latest: %v", name, err)
			}
			defer st.db.Close()
			if pending, err := st.pendingLendGrants(); err != nil || len(pending) != 0 {
				t.Fatalf("pendingLendGrants after upgrade: %v %v", pending, err)
			}
			if err := st.markLendGrantCommitted("tok", "d-1"); err != nil {
				t.Fatalf("markLendGrantCommitted after upgrade: %v", err)
			}
			if got := st.enrolledTokenFor("d-1", ""); got != "tok" {
				t.Fatalf("enrolledTokenFor = %q, want tok", got)
			}
			if g, err := st.lendGrant("none", time.Now()); err != nil || g != nil {
				t.Fatalf("lendGrant after upgrade: %v %v", g, err)
			}
		})
	}
}

func TestLabLendOldAgentVersionUnprovedTTLAndValidPollUnderRefusals(t *testing.T) {
	// 1. Old agent version (< 0.13.0) fails cleanly at /api/lend/start.
	oldLab, _ := lendLab(t, func(c *Config) { c.LabAgent = "0.12.0" })
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	body, _ := json.Marshal(api.LendStartRequest{Compatible: []string{"apple," + lendModelID}, MachinePublicKey: sshsig.PublicKey(pub)})
	if w := oldLab.asMac("POST", "/api/lend/start", "", string(body)); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "0.13.0") {
		t.Fatalf("old agent version start: %d %s", w.Code, w.Body)
	}

	// 1b. Stale arm64 ELF, wrong-arch x86_64 ELF, and non-ELF text all fail closed.
	for name, content := range map[string][]byte{
		"arm64-no-cap":   fakeArm64AgentELF(false),
		"amd64-with-cap": fakeAgentELF(0x3e, true),
		"plain-text":     []byte("#!/bin/sh\necho omarchy-maclab-agent-capability:lend-v1\n"),
	} {
		f := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(f, content, 0o755); err != nil {
			t.Fatal(err)
		}
		badLab, _ := lendLab(t, func(c *Config) { c.LabAgent, c.AgentBinary = "0.13.0", f })
		if w := badLab.asMac("POST", "/api/lend/start", "", string(body)); w.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s binary start: %d %s, want 503", name, w.Code, w.Body)
		}
	}

	// 2. Unproved sessions expire after unprovedSessionTTL (30s) rather than 10m.
	l, _ := lendLab(t)
	w := l.asMac("POST", "/api/lend/start", "", string(body))
	if w.Code != http.StatusOK {
		t.Fatalf("start unproved: %d %s", w.Code, w.Body)
	}
	var unproved api.LendStart
	json.Unmarshal(w.Body.Bytes(), &unproved)
	l.clock.Advance(31 * time.Second)
	if pw := l.asMac("GET", "/api/lend/session?wait=0", unproved.ID, ""); pw.Code != http.StatusNotFound {
		t.Fatalf("unproved session after 31s: %d %s, want 404", pw.Code, pw.Body)
	}

	// 3. Valid proved session poll is NOT blocked by unrelated refusals from the same IP.
	start, _ := l.startLend([]string{"apple," + lendModelID}, true)
	for i := 0; i < 40; i++ {
		_ = l.asMac("GET", "/api/lend/session?wait=0", "wrong-session-id", "")
	}
	if pw := l.asMac("GET", "/api/lend/session?wait=0", start.ID, ""); pw.Code != http.StatusOK {
		t.Fatalf("valid poll blocked by unrelated NAT refusals: %d %s", pw.Code, pw.Body)
	}
}

func TestMyMacsReplaceAlwaysWindow(t *testing.T) {
	l, _ := lendLab(t)
	ravi := l.signedIn(maintainerID)
	ravi.did("/people/mark", "handle", "grace", "as", "invite")
	grace := l.signedIn(graceID)

	start, proof := l.startLend([]string{"apple," + lendModelID}, true)
	if w := grace.post("/lend/confirm/approve", "code", start.Code, "name", "grace-m1", "accept_terms", termsSum()); w.Code != http.StatusOK {
		t.Fatalf("approve: %d", w.Code)
	}
	st := l.pollLend(start.ID)
	okBody, _ := json.Marshal(api.EnrollRequest{Token: st.Token, ActivationKey: keyA, TermsSHA256: termsSum(), SignIn: proof})
	if ew := l.asMac("POST", "/api/agent/enroll", "", string(okBody)); ew.Code != http.StatusOK {
		t.Fatalf("enroll: %d %s", ew.Code, ew.Body)
	}
	// Simulate the Mac arriving with `always` open.
	v := l.s.dev("grace-m1")
	v.mu.Lock()
	v.d.Window = &window.Settings{Rules: []window.Rule{window.Always}}
	v.mu.Unlock()

	// My Macs offers the one-click replace-always button.
	page := grace.do("GET", "/my-macs", "").Body.String()
	if !strings.Contains(page, `name="replace_always"`) {
		t.Fatalf("My Macs missing replace_always control when Mac has always:\n%s", page)
	}
	// Narrowing with replace_always=yes replaces `always` with the requested hours in one click.
	w := grace.post("/my-macs/grace-m1/window", "days", "mon-fri", "from", "19:00", "to", "07:00", "replace_always", "yes")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("replace_always post: %d %s", w.Code, w.Body)
	}
	d := v.snapshot()
	if d.WindowWanted == nil || len(d.WindowWanted.Rules) != 1 || d.WindowWanted.Rules[0] == window.Always {
		t.Fatalf("WindowWanted = %+v, want only mon-fri 19:00-07:00 without always", d.WindowWanted)
	}

	// Even when the narrower rule is ALREADY present alongside `always`,
	// replace_always=yes still removes `always` cleanly (no 409).
	monFri, _ := window.ParseRule("mon-fri 19:00-07:00")
	v.mu.Lock()
	v.d.Window = &window.Settings{Rules: []window.Rule{window.Always, monFri}}
	v.d.WindowWanted = nil
	v.mu.Unlock()
	w2 := grace.post("/my-macs/grace-m1/window", "days", "mon-fri", "from", "19:00", "to", "07:00", "replace_always", "yes")
	if w2.Code != http.StatusSeeOther {
		t.Fatalf("replace_always with existing rule: %d %s", w2.Code, w2.Body)
	}
	d2 := v.snapshot()
	if d2.WindowWanted == nil || len(d2.WindowWanted.Rules) != 1 || d2.WindowWanted.Rules[0] != monFri {
		t.Fatalf("WindowWanted with existing rule = %+v, want only mon-fri", d2.WindowWanted)
	}
}

func TestLabLendCrashSafeBlockRetirementOnStartupAndNameReuseCleanup(t *testing.T) {
	l, _ := lendLab(t)
	l.signedIn(maintainerID).did("/people/mark", "handle", "edith", "as", "invite")
	v, secret := l.signedIn(edithID).lent("edith-block")
	if v == nil || secret == "" {
		t.Fatal("failed to lend edith-block")
	}
	sdir := l.s.screenDir("edith-block")
	if err := os.MkdirAll(sdir, 0o755); err != nil {
		t.Fatal(err)
	}
	shot := filepath.Join(sdir, "old.png")
	if err := os.WriteFile(shot, []byte("old-secret-screen"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate an interrupted Block: write Block policy to labd.db WITHOUT
	// calling endEnrollmentsOf, then run startup reconcileBlockedDevices().
	if err := l.s.store.block(edithID, maintainerID, "policy violation", l.clock.Now()); err != nil {
		t.Fatalf("store.block: %v", err)
	}
	if err := l.s.reconcileBlockedDevices(); err != nil {
		t.Fatalf("reconcileBlockedDevices: %v", err)
	}
	if n := l.count(`SELECT count(*) FROM devices WHERE name = 'edith-block'`); n != 0 {
		t.Fatalf("Blocked account's Mac still in devices after startup reconciliation (%d)", n)
	}
	if n := l.count(`SELECT count(*) FROM ended WHERE name = 'edith-block'`); n != 1 {
		t.Fatalf("Blocked account's Mac missing ended secret record (%d)", n)
	}
	if _, err := os.Stat(shot); !os.IsNotExist(err) {
		t.Fatalf("screenshot from retired Mac was not deleted on Block reconciliation")
	}
}

func TestLabLendApprovedSessionAdmissionBoundAndSupersede(t *testing.T) {
	l, _ := lendLab(t)
	l.signedIn(maintainerID).did("/people/mark", "handle", "edith", "as", "invite")
	edith := l.signedIn(edithID)

	// First approval occupies one approved slot; second approval by the same
	// Volunteer supersedes and immediately frees the first Approved session.
	s1, _ := l.startLend([]string{"apple," + lendModelID}, true)
	r1 := edith.post("/lend/confirm/approve", "code", s1.Code, "name", "edith-first", "accept_terms", termsSum())
	if r1.Code != http.StatusOK || !strings.Contains(r1.Body.String(), `id="lend-done"`) {
		t.Fatalf("approve 1: %d %s", r1.Code, refusalIn(r1.Body.String()))
	}
	s2, _ := l.startLend([]string{"apple," + lendModelID}, true)
	r2 := edith.post("/lend/confirm/approve", "code", s2.Code, "name", "edith-second", "accept_terms", termsSum())
	if r2.Code != http.StatusOK || !strings.Contains(r2.Body.String(), `id="lend-done"`) {
		t.Fatalf("approve 2: %d %s", r2.Code, refusalIn(r2.Body.String()))
	}
	if got := l.s.lendSessions.bySessionID(s1.ID, l.clock.Now()); got != nil {
		t.Fatalf("superseded Approved session s1 was not dropped")
	}
	l.s.lendSessions.mu.Lock()
	_, _, approved := l.s.lendSessions.gcLocked(l.clock.Now())
	l.s.lendSessions.mu.Unlock()
	if approved != 1 {
		t.Fatalf("approvedActive = %d, want 1", approved)
	}

	// Concurrent approvals for the same account must leave strictly one
	// surviving Approved session matching the sole remaining DB token.
	s3, _ := l.startLend([]string{"apple," + lendModelID}, true)
	s4, _ := l.startLend([]string{"apple," + lendModelID}, true)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		edith.post("/lend/confirm/approve", "code", s3.Code, "name", "edith-c3", "accept_terms", termsSum())
	}()
	go func() {
		defer wg.Done()
		edith.post("/lend/confirm/approve", "code", s4.Code, "name", "edith-c4", "accept_terms", termsSum())
	}()
	wg.Wait()
	l.s.lendSessions.mu.Lock()
	_, _, approvedAfter := l.s.lendSessions.gcLocked(l.clock.Now())
	l.s.lendSessions.mu.Unlock()
	if approvedAfter != 1 {
		t.Fatalf("approvedActive after concurrent approvals = %d, want 1", approvedAfter)
	}
	if n := l.count(`SELECT count(*) FROM join_commands WHERE volunteer_id = ?`, edithID); n != 1 {
		t.Fatalf("join_commands count after concurrent approvals = %d, want 1", n)
	}
}

func TestLabLendRetiredMacLateScreenUploadRejected(t *testing.T) {
	l, _ := lendLab(t)
	l.signedIn(maintainerID).did("/people/mark", "handle", "edith", "as", "invite")
	v, _ := l.signedIn(edithID).lent("edith-screen")
	if v == nil {
		t.Fatal("failed to lend edith-screen")
	}
	if err := l.s.endEnrollment(v, leaving{how: leftByVolunteer}); err != nil {
		t.Fatalf("endEnrollment: %v", err)
	}
	// Simulate an in-flight hAgentScreen whose auth middleware passed before
	// retirement completed: hAgentScreen must reject it and leave screenDir gone.
	req := httptest.NewRequest("POST", "/api/agent/screen", strings.NewReader("late-jpeg-bytes"))
	req = req.WithContext(context.WithValue(req.Context(), ctxKey{}, v))
	rec := httptest.NewRecorder()
	l.s.hAgentScreen(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("late hAgentScreen status = %d, want 401", rec.Code)
	}
	if _, err := os.Stat(l.s.screenDir("edith-screen")); !os.IsNotExist(err) {
		t.Fatalf("late hAgentScreen recreated retired screen directory")
	}
}

func TestLabLendStartupReconcileAuditRenameAndMacOSTimerNoDeadlock(t *testing.T) {
	l, _ := lendLab(t)
	l.signedIn(maintainerID).did("/people/mark", "handle", "edith", "as", "invite")
	v, _ := l.signedIn(edithID).lent("edith-audit")
	if v == nil {
		t.Fatal("failed to lend edith-audit")
	}
	d := v.snapshot()
	// Keep a second enrolled Mac with an OVERDUE persisted macOS run deadline
	// so startup arms an immediately-firing timer AFTER s.devs is populated
	// (testing both zero sync.Once deadlock and zero s.devs map race under -race).
	vEnrolled, _ := l.signedIn(edithID).lent("edith-overdue")
	if vEnrolled == nil {
		t.Fatal("failed to lend edith-overdue")
	}
	// Stop the old server's device loops before simulating a crash so the old
	// server cannot re-save retired rows back into labd.db concurrently with s2.
	for _, old := range []*dev{v, vEnrolled} {
		old.mu.Lock()
		old.forgotten = true
		close(old.stop)
		old.mu.Unlock()
	}
	// Plant an audit log under the bare name and simulate a crash immediately
	// after store.retire (before retireAudit renamed it).
	auditBare := l.s.auditPath(d.Name)
	if err := os.MkdirAll(filepath.Dir(auditBare), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auditBare, []byte("{\"what\":\"old-audit\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := l.s.store.retire(&d, leftByVolunteer, l.clock.Now(), nil); err != nil {
		t.Fatalf("store.retire: %v", err)
	}
	overdue := l.clock.Now().Add(-time.Minute)
	m := l.s.macOS()
	m.mu.Lock()
	m.st.Runs["edith-overdue"] = &api.MacOSRun{ID: "r-1", Mac: "edith-overdue", State: api.MacOSStarted, Deadline: &overdue}
	if err := m.saveLocked(); err != nil {
		m.mu.Unlock()
		t.Fatalf("save macos runs: %v", err)
	}
	m.mu.Unlock()

	// Fresh Server on the same DataDir must start cleanly without deadlocking
	// or racing s.devs, rename the orphaned bare audit log, and transition the
	// overdue macOS run's Mac cleanly.
	s2, err := New(t.Context(), Config{DataDir: l.s.cfg.DataDir, Clock: l.clock, MachineIDKey: testMachineIDKey()}, l.s.log)
	if err != nil {
		t.Fatalf("restart New(): %v", err)
	}
	t.Cleanup(func() { waitServer(t, s2) })
	v2 := s2.dev("edith-overdue")
	if v2 == nil {
		t.Fatalf("enrolled Mac edith-overdue missing after restart")
	}
	deadline := time.Now().Add(5 * time.Second)
	for v2.snapshot().State != api.StateNeedsHands && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := v2.snapshot().State; got != api.StateNeedsHands {
		t.Fatalf("edith-overdue state after overdue macOS timer = %q, want %q", got, api.StateNeedsHands)
	}
	if _, err := os.Stat(auditBare); !os.IsNotExist(err) {
		t.Fatalf("bare audit log %s was not renamed on startup recovery", auditBare)
	}
	renamed := strings.TrimSuffix(auditBare, ".jsonl") + "." + d.ID + ".jsonl"
	if _, err := os.Stat(renamed); err != nil {
		t.Fatalf("renamed audit log %s missing after startup recovery: %v", renamed, err)
	}
}
