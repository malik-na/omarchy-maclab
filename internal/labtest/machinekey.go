package labtest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"

	"github.com/omacom/omarchy-maclab/internal/sshsig"
)

const maxMachineKeyBytes = 16 << 10

// EnsureHomeMachineKey reads or creates the Machine key under home/.local/state
// (ignoring XDG_STATE_HOME), matching the exact location lab-agent uses when
// running `lab test` and `lab sign-in` for the desktop user.
func EnsureHomeMachineKey(home string) (path string, key ed25519.PrivateKey, pub string, err error) {
	return EnsureMachineKey(func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	})
}

func machineKeySpec(getenv func(string) string) (root, oldRel, newRel string) {
	if state := getenv("XDG_STATE_HOME"); filepath.IsAbs(state) {
		return state, OldMachineKey, NewMachineKey
	}
	if home := getenv("HOME"); filepath.IsAbs(home) {
		return home, filepath.Join(".local", "state", OldMachineKey), filepath.Join(".local", "state", NewMachineKey)
	}
	return "", "", ""
}

// EnsureMachineKey reads the desktop user's Machine key (omarchy-m-test's if
// present, else lab's own), generating an OpenSSH ed25519 key at lab's path
// if neither exists yet. It walks directories relative to the state/home root
// with O_NOFOLLOW (rejecting ancestor and leaf symlinks), enforces ownership
// and private 0600 permissions, bounds reads, and publishes new keys via
// linkat without overwriting a concurrent creator.
func EnsureMachineKey(getenv func(string) string) (path string, key ed25519.PrivateKey, pub string, err error) {
	root, oldRel, newRel := machineKeySpec(getenv)
	if root == "" {
		return "", nil, "", errors.New("no home or state folder to keep this Mac's Machine key in (HOME is unset)")
	}
	oldPath := filepath.Join(root, oldRel)
	if key, pub, ok, err := readExistingMachineKeyUnder(root, oldRel); err != nil {
		return "", nil, "", err
	} else if ok {
		ensurePublicKeyFileUnder(root, oldRel, pub)
		return oldPath, key, pub, nil
	}
	newPath := filepath.Join(root, newRel)
	if key, pub, ok, err := readExistingMachineKeyUnder(root, newRel); err != nil {
		return "", nil, "", err
	} else if ok {
		ensurePublicKeyFileUnder(root, newRel, pub)
		return newPath, key, pub, nil
	}

	pubRaw, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, "", fmt.Errorf("generating Machine key: %w", err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		return "", nil, "", fmt.Errorf("encoding Machine key: %w", err)
	}
	dirfd, err := ensureDirNoFollow(root, filepath.Dir(newRel))
	if err != nil {
		return "", nil, "", fmt.Errorf("preparing %s: %w", filepath.Dir(newPath), err)
	}
	defer unix.Close(dirfd)

	tmpName := ".machine-key-" + randomHex(8)
	tmpfd, err := unix.Openat(dirfd, tmpName, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return "", nil, "", fmt.Errorf("writing Machine key: %w", err)
	}
	tmpFile := os.NewFile(uintptr(tmpfd), tmpName)
	if err := unix.Fchmod(tmpfd, 0o600); err != nil {
		tmpFile.Close()
		_ = unix.Unlinkat(dirfd, tmpName, 0)
		return "", nil, "", err
	}
	if _, err := tmpFile.Write(pem.EncodeToMemory(block)); err != nil {
		tmpFile.Close()
		_ = unix.Unlinkat(dirfd, tmpName, 0)
		return "", nil, "", err
	}
	if err := tmpFile.Close(); err != nil {
		_ = unix.Unlinkat(dirfd, tmpName, 0)
		return "", nil, "", err
	}
	leaf := filepath.Base(newRel)
	// Atomic no-overwrite publish via linkat: if a concurrent creator won,
	// drop our temp key and read the winner so both share one key.
	linkErr := unix.Linkat(dirfd, tmpName, dirfd, leaf, 0)
	_ = unix.Unlinkat(dirfd, tmpName, 0)
	if linkErr != nil {
		if errors.Is(linkErr, unix.EEXIST) {
			winner, wPub, ok, rerr := readExistingMachineKeyUnder(root, newRel)
			if rerr != nil {
				return "", nil, "", rerr
			}
			if ok {
				ensurePublicKeyFileUnder(root, newRel, wPub)
				return newPath, winner, wPub, nil
			}
		}
		return "", nil, "", fmt.Errorf("publishing Machine key %s: %w", newPath, linkErr)
	}
	pub = sshsig.PublicKey(pubRaw)
	ensurePublicKeyFileUnder(root, newRel, pub)
	return newPath, priv, pub, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func openParentDirNoFollow(root, relDir string) (int, error) {
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, noFollowKeyErr(err)
	}
	clean := filepath.ToSlash(filepath.Clean(relDir))
	if clean == "." || clean == "" {
		return fd, nil
	}
	for _, part := range strings.Split(clean, "/") {
		if part == "" || part == "." {
			continue
		}
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if err != nil {
			return -1, noFollowKeyErr(err)
		}
		fd = next
	}
	return fd, nil
}

func ensureDirNoFollow(root, relDir string) (int, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return -1, err
	}
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, noFollowKeyErr(err)
	}
	clean := filepath.ToSlash(filepath.Clean(relDir))
	if clean == "." || clean == "" {
		return fd, nil
	}
	parts := strings.Split(clean, "/")
	uid := os.Geteuid()
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		mode := uint32(0o755)
		if i == len(parts)-1 {
			mode = 0o700
		}
		if err := unix.Mkdirat(fd, part, mode); err != nil && !errors.Is(err, unix.EEXIST) {
			unix.Close(fd)
			return -1, err
		}
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if err != nil {
			return -1, noFollowKeyErr(err)
		}
		var st unix.Stat_t
		if err := unix.Fstat(next, &st); err != nil {
			unix.Close(next)
			return -1, err
		}
		if int(st.Uid) != uid {
			unix.Close(next)
			return -1, fmt.Errorf("%s is not owned by the current user", part)
		}
		fd = next
	}
	if err := unix.Fchmod(fd, 0o700); err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func noFollowKeyErr(err error) error {
	switch {
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR):
		return errors.New("a symbolic link or not a folder on the way")
	case errors.Is(err, unix.ENOENT):
		return os.ErrNotExist
	}
	return err
}

func readExistingMachineKeyUnder(root, rel string) (ed25519.PrivateKey, string, bool, error) {
	fullPath := filepath.Join(root, rel)
	dirfd, err := openParentDirNoFollow(root, filepath.Dir(rel))
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, fmt.Errorf("reading Machine key %s: %w", fullPath, err)
	}
	file, err := unix.Openat(dirfd, filepath.Base(rel), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	unix.Close(dirfd)
	if err != nil {
		err = noFollowKeyErr(err)
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", false, nil
		}
		return nil, "", false, fmt.Errorf("reading Machine key %s: %w", fullPath, err)
	}
	f := os.NewFile(uintptr(file), fullPath)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(file, &st); err != nil {
		return nil, "", false, fmt.Errorf("stat Machine key %s: %w", fullPath, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, "", false, fmt.Errorf("Machine key %s is not a regular file", fullPath)
	}
	if int(st.Uid) != os.Geteuid() {
		return nil, "", false, fmt.Errorf("Machine key %s is not owned by the current user", fullPath)
	}
	if perm := st.Mode & 0o777; perm&0o077 != 0 {
		return nil, "", false, fmt.Errorf("Machine key %s has permissions %04o; private keys must not be accessible to group or others (run chmod 600 %s)", fullPath, perm, fullPath)
	}
	if st.Size > maxMachineKeyBytes {
		return nil, "", false, fmt.Errorf("Machine key %s is larger than %d bytes", fullPath, maxMachineKeyBytes)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxMachineKeyBytes+1))
	if err != nil {
		return nil, "", false, fmt.Errorf("reading Machine key %s: %w", fullPath, err)
	}
	if len(b) > maxMachineKeyBytes {
		return nil, "", false, fmt.Errorf("Machine key %s is larger than %d bytes", fullPath, maxMachineKeyBytes)
	}
	key, err := parseEd25519PrivateKey(b)
	if err != nil {
		return nil, "", false, fmt.Errorf("Machine key %s: %w", fullPath, err)
	}
	pub := sshsig.PublicKey(key.Public().(ed25519.PublicKey))
	return key, pub, true, nil
}

func ensurePublicKeyFileUnder(root, rel, pub string) {
	dirfd, err := openParentDirNoFollow(root, filepath.Dir(rel))
	if err != nil {
		return
	}
	defer unix.Close(dirfd)
	pubLeaf := filepath.Base(rel) + ".pub"
	want := pub + "\n"
	if fd, err := unix.Openat(dirfd, pubLeaf, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0); err == nil {
		f := os.NewFile(uintptr(fd), pubLeaf)
		cur, rerr := io.ReadAll(io.LimitReader(f, 4096))
		f.Close()
		if rerr == nil && string(cur) == want {
			return
		}
	}
	tmpName := ".machine-key-pub-" + randomHex(8)
	tmpfd, err := unix.Openat(dirfd, tmpName, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o644)
	if err != nil {
		return
	}
	tmpFile := os.NewFile(uintptr(tmpfd), tmpName)
	if _, err := tmpFile.WriteString(want); err != nil {
		tmpFile.Close()
		_ = unix.Unlinkat(dirfd, tmpName, 0)
		return
	}
	if err := tmpFile.Close(); err != nil {
		_ = unix.Unlinkat(dirfd, tmpName, 0)
		return
	}
	if err := unix.Renameat(dirfd, tmpName, dirfd, pubLeaf); err != nil {
		_ = unix.Unlinkat(dirfd, tmpName, 0)
	}
}

func parseEd25519PrivateKey(b []byte) (ed25519.PrivateKey, error) {
	raw, err := ssh.ParseRawPrivateKey(b)
	var missing *ssh.PassphraseMissingError
	switch {
	case errors.As(err, &missing):
		return nil, errors.New("it has a passphrase, so lab cannot sign with it")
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
