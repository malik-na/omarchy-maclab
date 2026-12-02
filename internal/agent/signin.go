package agent

// `lab sign-in <mac>`, the Mac's part: labd sends a challenge (CmdSignIn),
// and lab-agent signs it with the Machine key of the Mac's desktop user, the
// key that signs the user's omarchy-m-test reports. labd checks the
// signature and signs that key in as the person who signed in with GitHub on
// their own computer. No token reaches the Mac, and nothing on the Mac
// changes.
//
// lab-agent runs as root and reads a file in the user's home, so it reads
// it only as the user could: through no symbolic link, and only a regular
// file the user owns. The user can make it sign with no key they could not
// sign with themselves.

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"

	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/sshsig"
)

// MachineKeySigner is a System that can sign with the Machine key of the
// Mac's desktop user.
type MachineKeySigner interface {
	// SignWithMachineKey is the Machine public key ("ssh-ed25519 <base64>")
	// and its armored SSH signature over message under namespace.
	SignWithMachineKey(ctx context.Context, namespace string, message []byte) (publicKey string, signature []byte, err error)
}

// reChallenge is labd's challenge: 64 hex digits, and nothing else is signed.
var reChallenge = regexp.MustCompile(`\A[0-9a-f]{64}\z`)

func (a *Agent) signIn(ctx context.Context, c api.Command) (any, error) {
	var args api.SignInChallenge
	if err := json.Unmarshal(c.Args, &args); err != nil {
		return nil, err
	}
	if !reChallenge.MatchString(args.Challenge) {
		return nil, errors.New("labd's sign-in challenge is not 64 hex digits, so lab-agent signs nothing")
	}
	// A Volunteer's Mac is signed in by its Volunteer alone; labd says when
	// they asked.
	if a.volunteer() && c.VolunteerLogin == "" {
		return nil, fmt.Errorf("refused: only its Volunteer signs %s in", a.cfg.Name)
	}
	signer, ok := a.sys.(MachineKeySigner)
	if !ok {
		return nil, errors.New("lab-agent can't sign with a Machine key on this Mac")
	}
	public, sig, err := signer.SignWithMachineKey(ctx, api.SignInNamespace, []byte(args.Challenge))
	if err != nil {
		return nil, err
	}
	return api.SignInProof{PublicKey: public, Signature: string(sig)}, nil
}

// SignWithMachineKey signs with the Machine key of the Mac's desktop user.
func (l *Linux) SignWithMachineKey(_ context.Context, namespace string, message []byte) (string, []byte, error) {
	if l.GUIUser == "" {
		return "", nil, errors.New("this Mac has no desktop user set up (lab-agent setup --gui-user), so no Machine key to sign with")
	}
	u, err := user.Lookup(l.GUIUser)
	if err != nil {
		return "", nil, fmt.Errorf("the desktop user %s: %v", l.GUIUser, err)
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return "", nil, fmt.Errorf("the desktop user %s: uid %q", l.GUIUser, u.Uid)
	}
	key, err := readMachineKey(u.HomeDir, uid, userStateDir)
	if err != nil {
		return "", nil, err
	}
	return sshsig.PublicKey(key.Public().(ed25519.PublicKey)), sshsig.Sign(key, namespace, message), nil
}

// userStateDir is the desktop user's state directory, as a path under
// their home: the one lab-agent runs lab test with, whose key signs
// the Mac's lab reports. lab-agent sets no XDG_STATE_HOME for it.
const userStateDir = ".local/state"

// machineKeyFiles are where a Machine key is, under the state directory:
// omarchy-m-test's first, which a Mac that has both still signs with, as
// lab test does (internal/labtest).
var machineKeyFiles = []string{"omarchy-m-test/machine-key", "lab/machine-key"}

// maxMachineKey is the largest Machine key file read: an OpenSSH ed25519
// key is under half a KiB.
const maxMachineKey = 16 << 10

// readMachineKey reads the Machine key of the user uid: under home, in the
// state directory state (a path under home), the first of machineKeyFiles
// there. Every folder below home and the file itself are opened without
// following a symbolic link, and the file must be a regular file the user
// owns.
func readMachineKey(home string, uid int, state string) (ed25519.PrivateKey, error) {
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		return nil, fmt.Errorf("the desktop user's home: %v", err)
	}
	var tried []string
	for _, name := range machineKeyFiles {
		rel := filepath.Join(state, name)
		tried = append(tried, "~/"+rel)
		b, err := readOwnedFile(real, rel, uid)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("the Machine key ~/%s: %v", rel, err)
		}
		key, err := parseMachineKey(b)
		if err != nil {
			return nil, fmt.Errorf("the Machine key ~/%s: %v", rel, err)
		}
		return key, nil
	}
	return nil, fmt.Errorf("the desktop user has no Machine key yet (none at %s): a run of lab test on the Mac makes one, such as lab baseline", strings.Join(tried, " or "))
}

// readOwnedFile reads rel under the folder root as described at
// readMachineKey. A part of rel that is not there is os.ErrNotExist.
func readOwnedFile(root, rel string, uid int) ([]byte, error) {
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(filepath.Clean(rel), "/")
	for _, dir := range parts[:len(parts)-1] {
		next, err := unix.Openat(fd, dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if err != nil {
			return nil, noFollowErr(err)
		}
		fd = next
	}
	file, err := unix.Openat(fd, parts[len(parts)-1], unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	unix.Close(fd)
	if err != nil {
		return nil, noFollowErr(err)
	}
	f := os.NewFile(uintptr(file), rel)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(file, &st); err != nil {
		return nil, err
	}
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return nil, errors.New("not a regular file")
	case int(st.Uid) != uid:
		return nil, errors.New("not owned by the desktop user")
	case st.Mode&0o077 != 0:
		return nil, errors.New("permissions are too broad (must not be accessible to group or others; run chmod 600)")
	case st.Size > maxMachineKey:
		return nil, errors.New("too large to be a Machine key")
	}
	return io.ReadAll(io.LimitReader(f, maxMachineKey+1))
}

// noFollowErr is an open's error as readOwnedFile says it: a symbolic link
// is refused, a part not there is os.ErrNotExist.
func noFollowErr(err error) error {
	switch {
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR):
		return errors.New("a symbolic link or not a folder on the way, so lab-agent does not read it")
	case errors.Is(err, unix.ENOENT):
		return os.ErrNotExist
	}
	return err
}

// parseMachineKey is the ed25519 key of an OpenSSH private key file
// without a passphrase, as omarchy-m-test makes it. Its words never quote
// the file.
func parseMachineKey(b []byte) (ed25519.PrivateKey, error) {
	raw, err := ssh.ParseRawPrivateKey(b)
	var missing *ssh.PassphraseMissingError
	switch {
	case errors.As(err, &missing):
		return nil, errors.New("it has a passphrase, so lab-agent can't sign with it")
	case err != nil:
		return nil, errors.New("not an OpenSSH private key")
	}
	switch k := raw.(type) {
	case *ed25519.PrivateKey:
		return *k, nil
	case ed25519.PrivateKey:
		return k, nil
	}
	return nil, errors.New("not an ed25519 key")
}
