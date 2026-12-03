package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/sshsig"
)

const challenge = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// machineKeyAt writes an OpenSSH ed25519 private key without a passphrase
// at rel under home, as omarchy-m-test makes one, and gives its public half.
func machineKeyAt(t *testing.T, home, rel string) string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return sshsig.PublicKey(pub)
}

func publicOf(t *testing.T, k ed25519.PrivateKey) string {
	t.Helper()
	return sshsig.PublicKey(k.Public().(ed25519.PublicKey))
}

// The desktop user's Machine key is omarchy-m-test's when there is one,
// lab's otherwise; lab-agent reads it through no symbolic link and only as
// a regular file the user owns.
func TestTheMachineKeyIsReadAsItsUserCouldReadIt(t *testing.T) {
	uid := os.Getuid()
	home := t.TempDir()
	if _, err := readMachineKey(home, uid, ".local/state"); err == nil || !strings.Contains(err.Error(), "no Machine key yet") {
		t.Errorf("with no key: %v", err)
	}
	lab := machineKeyAt(t, home, ".local/state/lab/machine-key")
	if k, err := readMachineKey(home, uid, ".local/state"); err != nil || publicOf(t, k) != lab {
		t.Errorf("lab's key alone: %v", err)
	}
	omt := machineKeyAt(t, home, ".local/state/omarchy-m-test/machine-key")
	if k, err := readMachineKey(home, uid, ".local/state"); err != nil || publicOf(t, k) != omt {
		t.Errorf("with both, omarchy-m-test's is not the one read: %v", err)
	}
	if _, err := readMachineKey(home, uid+1, ".local/state"); err == nil || !strings.Contains(err.Error(), "not owned by the desktop user") {
		t.Errorf("a key another account owns: %v", err)
	}

	// A symbolic link, for the file or a folder on the way, is not followed.
	elsewhere := t.TempDir()
	machineKeyAt(t, elsewhere, "omarchy-m-test/machine-key")
	linked := t.TempDir()
	os.MkdirAll(filepath.Join(linked, ".local"), 0o700)
	if err := os.Symlink(elsewhere, filepath.Join(linked, ".local", "state")); err != nil {
		t.Fatal(err)
	}
	if _, err := readMachineKey(linked, uid, ".local/state"); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("through a linked folder: %v", err)
	}
	file := t.TempDir()
	os.MkdirAll(filepath.Join(file, ".local/state/omarchy-m-test"), 0o700)
	if err := os.Symlink(filepath.Join(elsewhere, "omarchy-m-test/machine-key"), filepath.Join(file, ".local/state/omarchy-m-test/machine-key")); err != nil {
		t.Fatal(err)
	}
	if _, err := readMachineKey(file, uid, ".local/state"); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("a linked key file: %v", err)
	}

	// A key with a passphrase, or no key at all, is refused without quoting it.
	locked := t.TempDir()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(locked, ".local/state/omarchy-m-test"), 0o700)
	os.WriteFile(filepath.Join(locked, ".local/state/omarchy-m-test/machine-key"), pem.EncodeToMemory(block), 0o600)
	if _, err := readMachineKey(locked, uid, ".local/state"); err == nil || !strings.Contains(err.Error(), "passphrase") {
		t.Errorf("a key with a passphrase: %v", err)
	}
	junk := t.TempDir()
	os.MkdirAll(filepath.Join(junk, ".local/state/omarchy-m-test"), 0o700)
	os.WriteFile(filepath.Join(junk, ".local/state/omarchy-m-test/machine-key"), []byte("root:x:0:0:not a key"), 0o600)
	if _, err := readMachineKey(junk, uid, ".local/state"); err == nil || strings.Contains(err.Error(), "root:x") {
		t.Errorf("a file that is no key: %v", err)
	}
}

// A key ssh-keygen made is read as well, and what lab-agent signs with it
// ssh-keygen verifies.
func TestASignatureWithAnSSHKeygenKeyVerifies(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("no ssh-keygen here")
	}
	home := t.TempDir()
	path := filepath.Join(home, ".local/state/omarchy-m-test/machine-key")
	os.MkdirAll(filepath.Dir(path), 0o700)
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", path).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	k, err := readMachineKey(home, os.Getuid(), ".local/state")
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := os.ReadFile(path + ".pub")
	if f := strings.Fields(string(pub)); publicOf(t, k) != f[0]+" "+f[1] {
		t.Fatalf("the key read is not ssh-keygen's: %s", pub)
	}
	sig := sshsig.Sign(k, api.SignInNamespace, []byte(challenge))
	signers := filepath.Join(home, "signers")
	os.WriteFile(signers, []byte("mac "+string(pub)), 0o600)
	sigFile := filepath.Join(home, "sig")
	os.WriteFile(sigFile, sig, 0o600)
	cmd := exec.Command("ssh-keygen", "-Y", "verify", "-f", signers, "-I", "mac", "-n", api.SignInNamespace, "-s", sigFile)
	cmd.Stdin = strings.NewReader(challenge)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen -Y verify: %v %s", err, out)
	}
}

// lab-agent signs labd's challenge for `lab sign-in`, on a Volunteer's Mac
// only when its Volunteer asked and whatever its window, and records it in
// the Audit log.
func TestLabAgentSignsTheChallengeOfALabSignIn(t *testing.T) {
	work := t.TempDir()
	sim := NewSim(work)
	_, sim.MachineKey, _ = ed25519.GenerateKey(rand.Reader)
	cfg := &Config{Name: "vol-air", WorkDir: work, Enrollment: api.AgentEnrollment{Kind: api.KindVolunteer}}
	a := New(cfg, sim, log.New(io.Discard, "", 0))
	args, _ := json.Marshal(api.SignInChallenge{Challenge: challenge, Handle: "grace"})

	// The window is closed: no window is set.
	out, _, err := a.exec(context.Background(), api.Command{ID: "c1", Kind: api.CmdSignIn, VolunteerLogin: "grace", Args: args})
	if err != nil {
		t.Fatalf("the Volunteer's sign-in: %v", err)
	}
	proof := out.(api.SignInProof)
	if proof.PublicKey != publicOf(t, sim.MachineKey) {
		t.Errorf("signed with %s", proof.PublicKey)
	}
	if err := sshsig.Verify(proof.PublicKey, api.SignInNamespace, strings.NewReader(challenge), []byte(proof.Signature)); err != nil {
		t.Errorf("the signature: %v", err)
	}
	entries, err := readAudit(work, 0, 10)
	if err != nil || len(entries) != 1 || !strings.Contains(entries[0].Action, "sign this Mac in as @grace") || entries[0].VolunteerLogin != "grace" {
		t.Errorf("the Audit log: %+v %v", entries, err)
	}

	if _, _, err := a.exec(context.Background(), api.Command{ID: "c2", Kind: api.CmdSignIn, Maintainer: "ravi", Args: args}); err == nil || !strings.Contains(err.Error(), "only its Volunteer signs vol-air in") {
		t.Errorf("a Maintainer's sign-in of a Volunteer's Mac: %v", err)
	}
	bad, _ := json.Marshal(api.SignInChallenge{Challenge: "a report to sign", Handle: "grace"})
	if _, _, err := a.exec(context.Background(), api.Command{ID: "c3", Kind: api.CmdSignIn, VolunteerLogin: "grace", Args: bad}); err == nil || !strings.Contains(err.Error(), "64 hex digits") {
		t.Errorf("a challenge that is no challenge: %v", err)
	}
	sim.NoMachineKey = true
	if _, _, err := a.exec(context.Background(), api.Command{ID: "c4", Kind: api.CmdSignIn, VolunteerLogin: "grace", Args: args}); err == nil || !strings.Contains(err.Error(), "no Machine key yet") {
		t.Errorf("a Mac with no Machine key: %v", err)
	}
}
