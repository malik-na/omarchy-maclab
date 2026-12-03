// Package labtest is `lab test` on Linux: the test suite's Python engine,
// cli/omarchy_m_test, which lab carries as the tarball release/build.sh
// makes (omarchy-m-test.tar.gz), unpacks for itself and runs.
//
// The engine is lab's own: it is unpacked under the person's data folder,
// $XDG_DATA_HOME/lab/engine (~/.local/share/lab/engine), never on PATH, and
// unpacked again whenever the lab that runs it carries other bytes. It runs
// with LAB_TEST=1, so that it calls itself lab test and its reports say
// tool.name "lab", and with LAB_MACHINE_KEY, the Machine key it signs with:
// the one omarchy-m-test made, where the Mac has one, else
// $XDG_STATE_HOME/lab/machine-key. A key is never moved or renamed.
package labtest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Engine is the engine's tarball. A release's lab for Linux on arm64 carries
// it (engine_embed.go, built with the labengine tag); every other lab, and a
// build from a checkout, carries none.
var Engine []byte

// root is the folder the tarball unpacks to, and launcher the engine's
// program inside it.
const (
	root     = "omarchy-m-test"
	launcher = root + "/bin/omarchy-m-test"
	// stampName holds the sha256 of the tarball a folder was unpacked from.
	stampName = "ENGINE"
	// maxUnpacked bounds what the tarball may unpack to.
	maxUnpacked = 512 << 20
)

// The two places a Machine key lives under the state folder: the one
// omarchy-m-test has always used, which a Mac that has it keeps, and the
// one a fresh install of lab makes.
const (
	OldMachineKey = "omarchy-m-test/machine-key"
	NewMachineKey = "lab/machine-key"
)

// Dir is where lab keeps its engine: $XDG_DATA_HOME/lab/engine, or
// ~/.local/share/lab/engine. A relative XDG_DATA_HOME is ignored, as the
// XDG rules say.
func Dir(getenv func(string) string) (string, error) {
	if d := getenv("XDG_DATA_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "lab", "engine"), nil
	}
	if h := getenv("HOME"); filepath.IsAbs(h) {
		return filepath.Join(h, ".local", "share", "lab", "engine"), nil
	}
	return "", errors.New("lab test needs a home folder to keep its test suite in, and HOME names none")
}

// MachineKey is the Machine key lab test signs with: omarchy-m-test's,
// where there is anything at its path, else lab's own. "" when there is no
// state folder; the engine then says why its report is unsigned.
func MachineKey(getenv func(string) string) string {
	state := getenv("XDG_STATE_HOME")
	if state == "" {
		if h := getenv("HOME"); h != "" {
			state = filepath.Join(h, ".local", "state")
		}
	}
	if !filepath.IsAbs(state) {
		return ""
	}
	old := filepath.Join(state, OldMachineKey)
	if _, err := os.Lstat(old); err == nil {
		return old
	}
	return filepath.Join(state, NewMachineKey)
}

// Env is the environment the engine runs in: the caller's, with LAB_TEST=1
// and LAB_MACHINE_KEY set by lab alone.
func Env(environ []string, key string) []string {
	var env []string
	for _, kv := range environ {
		if !strings.HasPrefix(kv, "LAB_TEST=") && !strings.HasPrefix(kv, "LAB_MACHINE_KEY=") {
			env = append(env, kv)
		}
	}
	env = append(env, "LAB_TEST=1")
	if key != "" {
		env = append(env, "LAB_MACHINE_KEY="+key)
	}
	return env
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Unpack ensures an immutable hash-addressed subdirectory under dir holds the
// engine tarball and returns the path of the engine's program. Each release
// keeps its own directory so upgrading lab or running `lab test --version`
// from a newer release never replaces files out from under a running test.
func Unpack(tarball []byte, dir string) (string, error) {
	want := sum(tarball)
	slot := filepath.Join(dir, want[:16])
	prog := filepath.Join(slot, filepath.FromSlash(launcher))
	if unpacked(slot, want) {
		return prog, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("lab test couldn't make %s for its test suite: %w", dir, err)
	}
	tmp, err := os.MkdirTemp(dir, ".engine-new-")
	if err != nil {
		return "", fmt.Errorf("lab test couldn't unpack its test suite in %s: %w", dir, err)
	}
	defer os.RemoveAll(tmp)
	if err := extract(tarball, tmp); err != nil {
		return "", fmt.Errorf("lab test couldn't unpack its test suite: %w", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, stampName), []byte(want+"\n"), 0o644); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, slot); err != nil {
		// Another lab test unpacked the same engine first.
		if unpacked(slot, want) {
			return prog, nil
		}
		return "", fmt.Errorf("lab test couldn't put its test suite in %s: %w", slot, err)
	}
	return prog, nil
}

func unpacked(dir, want string) bool {
	b, err := os.ReadFile(filepath.Join(dir, stampName))
	if err != nil || strings.TrimSpace(string(b)) != want {
		return false
	}
	st, err := os.Stat(filepath.Join(dir, filepath.FromSlash(launcher)))
	return err == nil && st.Mode().IsRegular()
}

// extract unpacks the tarball into dir: folders and regular files under
// omarchy-m-test/ only, at their modes less anything others could write.
func extract(tarball []byte, dir string) error {
	gz, err := gzip.NewReader(bytes.NewReader(tarball))
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	var total int64
	seen := false
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(h.Name, "/")
		if name != path.Clean(name) || path.IsAbs(name) || (name != root && !strings.HasPrefix(name, root+"/")) {
			return fmt.Errorf("the test suite holds %q, outside %s/", h.Name, root)
		}
		to := filepath.Join(dir, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(to, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if total += h.Size; total > maxUnpacked {
				return errors.New("the test suite unpacks to more than it may")
			}
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				return err
			}
			mode := fs.FileMode(0o644)
			if h.Mode&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, io.LimitReader(tr, h.Size))
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
			if name == launcher {
				seen = true
			}
		default:
			return fmt.Errorf("the test suite holds %q, which is not a file or a folder", h.Name)
		}
	}
	if !seen {
		return fmt.Errorf("the test suite has no %s", launcher)
	}
	return nil
}
