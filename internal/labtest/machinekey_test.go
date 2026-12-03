package labtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/omacom/omarchy-maclab/internal/sshsig"
)

func TestEnsureMachineKeyCreatesAndReuses(t *testing.T) {
	home := t.TempDir()
	getenv := func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	}

	path1, priv1, pub1, err := EnsureMachineKey(getenv)
	if err != nil {
		t.Fatalf("EnsureMachineKey: %v", err)
	}
	wantPath := filepath.Join(home, ".local", "state", NewMachineKey)
	if path1 != wantPath {
		t.Errorf("path = %q, want %q", path1, wantPath)
	}
	if !strings.HasPrefix(pub1, "ssh-ed25519 ") {
		t.Errorf("pub = %q", pub1)
	}
	st, err := os.Stat(path1)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("key mode = %v (%v), want 0600", st.Mode().Perm(), err)
	}
	if _, err := os.Stat(path1 + ".pub"); err != nil {
		t.Errorf("missing .pub: %v", err)
	}
	// Signature verifies against the public key.
	sig := sshsig.Sign(priv1, "omarchy-mac-lab-sign-in", []byte("challenge-1234"))
	if err := sshsig.Verify(pub1, "omarchy-mac-lab-sign-in", strings.NewReader("challenge-1234"), sig); err != nil {
		t.Errorf("sshsig.Verify: %v", err)
	}

	// Second call reuses the exact same key.
	path2, priv2, pub2, err := EnsureMachineKey(getenv)
	if err != nil {
		t.Fatalf("second EnsureMachineKey: %v", err)
	}
	if path2 != path1 || pub2 != pub1 || !priv2.Equal(priv1) {
		t.Errorf("second call did not reuse key")
	}

	// If omarchy-m-test's key exists, EnsureMachineKey prefers it.
	oldPath := filepath.Join(home, ".local", "state", OldMachineKey)
	if err := os.MkdirAll(filepath.Dir(oldPath), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path1)
	if err := os.WriteFile(oldPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	path3, _, pub3, err := EnsureMachineKey(getenv)
	if err != nil {
		t.Fatalf("EnsureMachineKey with old key: %v", err)
	}
	if path3 != oldPath || pub3 != pub1 {
		t.Errorf("got (%q, %q), want (%q, %q)", path3, pub3, oldPath, pub1)
	}
}

func TestEnsureMachineKeyRejectsBroadPermissionsAndAncestorSymlinks(t *testing.T) {
	home := t.TempDir()
	getenv := func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	}
	path, _, _, err := EnsureMachineKey(getenv)
	if err != nil {
		t.Fatalf("EnsureMachineKey: %v", err)
	}
	// Group/other readable key must be rejected.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := EnsureMachineKey(getenv); err == nil || !strings.Contains(err.Error(), "permissions") {
		t.Fatalf("expected broad permission rejection, got %v", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}

	// Ancestor symlink under HOME must be rejected for both reading and creating.
	homeSym := t.TempDir()
	target := t.TempDir()
	if err := os.MkdirAll(filepath.Join(homeSym, ".local"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(homeSym, ".local", "state")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := EnsureHomeMachineKey(homeSym); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("expected ancestor symlink rejection, got %v", err)
	}
}
