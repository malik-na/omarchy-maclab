package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"testing"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/sshsig"
	"github.com/omacom/omarchy-maclab/internal/web"
)

// termsSum is the sha256 of the lab's terms, which a test's Mac accepts
// when it enrolls.
func termsSum() string { return web.Terms().SHA256 }

// testActivationKey is the activation key of the tests' raw enrollments: one
// Mac enrolling again with it is the same activation.
const testActivationKey = "0123456789abcdef0123456789abcdef-test"

// enrollJSON is an enrollment with token, its owner having accepted the terms.
func enrollJSON(token string) string {
	return enrollJSONWithProof(token, nil)
}

func enrollJSONWithProof(token string, proof *api.SignInProof) string {
	b, _ := json.Marshal(api.EnrollRequest{Token: token, ActivationKey: testActivationKey, TermsSHA256: termsSum(), SignIn: proof})
	return string(b)
}

// seedVolunteerTokenAndProof stores a Volunteer token plus a valid persisted
// lend_grant and returns the matching Machine-key SignInProof for tests that
// exercise Volunteer behavior without running the full /lend/confirm HTTP flow.
func seedVolunteerTokenAndProof(t *testing.T, s *Server, tok string, req api.EnrollTokenRequest, acctID int64, handle string) *api.SignInProof {
	t.Helper()
	if s.macSignIns == nil {
		t.Fatal("seedVolunteerTokenAndProof requires MachineIDKey on test server")
	}
	if acctID == 0 {
		acctID, handle = 900001, "ada"
	}
	now := s.now()
	if err := s.store.know(acctID, handle, now); err != nil {
		t.Fatal(err)
	}
	if err := s.store.setMark(acctID, "leave_to_lend", true); err != nil {
		t.Fatal(err)
	}
	req.Volunteer = true
	exp := now.Add(time.Hour)
	hash := hashSecret(tok)
	if err := s.store.addToken(hash, req, exp); err != nil {
		t.Fatal(err)
	}
	pubRaw, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubKey := sshsig.PublicKey(pubRaw)
	machineID, err := s.macSignIns.MachineIDOf(pubKey)
	if err != nil {
		t.Fatal(err)
	}
	challenge := randHex(32)
	if _, err := s.store.db.Exec(`INSERT INTO lend_grants(token_hash,challenge,pub_key,machine_id,account_id,handle,replace_signin,was_account_id,was_handle,was_signed_at,expires)
		VALUES(?,?,?,?,?,?,0,0,'',0,?)`, hash, challenge, pubKey, machineID, acctID, handle, exp.Unix()); err != nil {
		t.Fatal(err)
	}
	sig := sshsig.Sign(privKey, api.SignInNamespace, []byte(challenge))
	return &api.SignInProof{PublicKey: pubKey, Signature: string(sig)}
}

// addToken stores an enrollment token as the lab kept one before Join
// commands: with no maker, and for a Volunteer's Mac with the name and
// contact a Maintainer typed. It is how a test puts a Volunteer's Mac with
// no person behind it in the lab.
func (s *store) addToken(hash string, req api.EnrollTokenRequest, exp time.Time) error {
	req.Volunteer = req.Volunteer || req.VolunteerName != ""
	_, err := s.db.Exec(`INSERT INTO tokens(token_hash,name,label,model,volunteer,requester,volunteer_name,contact,volunteer_login,expires) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		hash, req.Name, req.Label, req.Model, req.Volunteer, req.VolunteeredBy, req.VolunteerName, req.Contact, req.VolunteerLogin, exp.Unix())
	return err
}

// volunteeredTokenForTest is the token a tailnet login's ./volunteer got in
// a lab from before sign-in: the Mac it enrolls is that login's.
func (s *store) volunteeredTokenForTest(name, login string) (string, error) {
	tok := "enr_volunteered_" + name
	return tok, s.addToken(hashSecret(tok), api.EnrollTokenRequest{Name: name, Model: api.ModelLaptop, Volunteer: true, VolunteeredBy: login, VolunteerName: login, Contact: login}, time.Now().Add(time.Hour))
}
