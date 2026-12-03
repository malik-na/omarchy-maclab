package labtest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/omacom/omarchy-maclab/internal/testhome"
)

// The tests run Python: never in the home of whoever runs them.
func TestMain(m *testing.M) {
	testhome.Main(m)
}

type entry struct {
	name, body string
	mode       int64
	kind       byte
}

func tarball(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		kind := e.kind
		if kind == 0 {
			kind = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.body)), Typeflag: kind}
		if kind != tar.TypeReg {
			h.Size = 0
		}
		if kind == tar.TypeSymlink {
			h.Linkname = e.body
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if kind == tar.TypeReg {
			tw.Write([]byte(e.body))
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func engine(t *testing.T, version string) []byte {
	return tarball(t,
		entry{name: "omarchy-m-test/", mode: 0o755, kind: tar.TypeDir},
		entry{name: "omarchy-m-test/bin/omarchy-m-test", body: "#!/usr/bin/env python3\nprint('" + version + "')\n", mode: 0o755},
		entry{name: "omarchy-m-test/omarchy_m_test/__init__.py", body: "TOOL_VERSION = \"" + version + "\"\n", mode: 0o666},
		entry{name: "omarchy-m-test/VERSION", body: version + "\n", mode: 0o644})
}

// The engine is unpacked once into a hash-addressed folder under lab's own
// engine root, executable where it was and writable by its person alone; a
// newer engine unpacks beside it so an in-flight test run keeps its own files.
func TestTheEngineIsUnpackedOnceAndReplacedWhole(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "share", "lab", "engine")
	v1 := engine(t, "1.0.0")
	prog1, err := Unpack(v1, dir)
	if err != nil {
		t.Fatal(err)
	}
	slot1 := filepath.Join(dir, sum(v1)[:16])
	if prog1 != filepath.Join(slot1, "omarchy-m-test", "bin", "omarchy-m-test") {
		t.Fatalf("the engine's program is at %s", prog1)
	}
	if st, err := os.Stat(prog1); err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("the engine's program: %v %v", st, err)
	}
	if st, _ := os.Stat(filepath.Join(slot1, "omarchy-m-test", "omarchy_m_test", "__init__.py")); st == nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("a module others could write: %v", st)
	}

	// The same engine again: nothing is unpacked, what the run left stays.
	left := filepath.Join(slot1, "omarchy-m-test", "omarchy_m_test", "__pycache__")
	os.MkdirAll(left, 0o755)
	if prog1b, err := Unpack(v1, dir); err != nil || prog1b != prog1 {
		t.Fatalf("second unpack: %s %v", prog1b, err)
	}
	if _, err := os.Stat(left); err != nil {
		t.Fatal("the same engine was unpacked again")
	}

	// Another engine unpacks into its own hash-addressed slot without disturbing v1.
	v2 := engine(t, "1.0.1")
	prog2, err := Unpack(v2, dir)
	if err != nil {
		t.Fatal(err)
	}
	slot2 := filepath.Join(dir, sum(v2)[:16])
	if prog2 != filepath.Join(slot2, "omarchy-m-test", "bin", "omarchy-m-test") || slot2 == slot1 {
		t.Fatalf("new engine slot = %s (%s)", slot2, prog2)
	}
	if b, _ := os.ReadFile(filepath.Join(slot2, "omarchy-m-test", "VERSION")); string(b) != "1.0.1\n" {
		t.Fatalf("the new engine says %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(slot1, "omarchy-m-test", "VERSION")); string(b) != "1.0.0\n" {
		t.Fatalf("unpacking a newer engine disturbed the running engine: %q", b)
	}
	if _, err := os.Stat(left); err != nil {
		t.Fatal("unpacking a newer engine removed files of the earlier engine")
	}
}

// A tarball with anything but files and folders under omarchy-m-test/, or
// without the engine's program, is refused, and the engine there stays.
func TestATarballThatIsNotTheEngineIsRefusedAndTheEngineStays(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "engine")
	v1 := engine(t, "1.0.0")
	if _, err := Unpack(v1, dir); err != nil {
		t.Fatal(err)
	}
	slot := filepath.Join(dir, sum(v1)[:16])
	prog := "omarchy-m-test/bin/omarchy-m-test"
	for name, bad := range map[string][]byte{
		"outside":     tarball(t, entry{name: prog, body: "x", mode: 0o755}, entry{name: "elsewhere/x", body: "x"}),
		"climbs":      tarball(t, entry{name: prog, body: "x", mode: 0o755}, entry{name: "omarchy-m-test/../../x", body: "x"}),
		"absolute":    tarball(t, entry{name: prog, body: "x", mode: 0o755}, entry{name: "/omarchy-m-test/x", body: "x"}),
		"a link":      tarball(t, entry{name: prog, body: "x", mode: 0o755}, entry{name: "omarchy-m-test/l", body: "/etc/passwd", kind: tar.TypeSymlink}),
		"no program":  tarball(t, entry{name: "omarchy-m-test/VERSION", body: "1\n"}),
		"not gzipped": []byte("not a tarball"),
	} {
		if _, err := Unpack(bad, dir); err == nil {
			t.Errorf("%s: unpacked", name)
		}
		if b, _ := os.ReadFile(filepath.Join(slot, "omarchy-m-test", "VERSION")); string(b) != "1.0.0\n" {
			t.Errorf("%s: the engine there is gone (%q)", name, b)
		}
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 || ents[0].Name() != sum(v1)[:16] {
		t.Errorf("refusals left files behind: %v", ents)
	}
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// The engine lives under the person's data folder, never on PATH.
func TestTheEngineLivesUnderTheDataFolder(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"HOME": "/home/p"}, "/home/p/.local/share/lab/engine"},
		{map[string]string{"HOME": "/home/p", "XDG_DATA_HOME": "/data"}, "/data/lab/engine"},
		{map[string]string{"HOME": "/home/p", "XDG_DATA_HOME": "rel"}, "/home/p/.local/share/lab/engine"},
	} {
		if got, err := Dir(env(c.env)); err != nil || got != c.want {
			t.Errorf("%v: %q %v", c.env, got, err)
		}
	}
	if _, err := Dir(env(nil)); err == nil {
		t.Error("no home, and still a folder")
	}
}

// A Mac that has omarchy-m-test's Machine key keeps signing with it, where
// it is; a fresh install signs with lab's own. Nothing is moved.
func TestTheMachineKeyStaysWhereItIs(t *testing.T) {
	home := t.TempDir()
	e := env(map[string]string{"HOME": home})
	if got := MachineKey(e); got != filepath.Join(home, ".local/state/lab/machine-key") {
		t.Fatalf("a fresh install signs with %s", got)
	}
	old := filepath.Join(home, ".local/state/omarchy-m-test/machine-key")
	os.MkdirAll(filepath.Dir(old), 0o700)
	os.WriteFile(old, []byte("key"), 0o600)
	os.MkdirAll(filepath.Join(home, ".local/state/lab"), 0o700)
	os.WriteFile(filepath.Join(home, ".local/state/lab/machine-key"), []byte("other"), 0o600)
	if got := MachineKey(e); got != old {
		t.Fatalf("a Mac with omarchy-m-test's key signs with %s", got)
	}
	if b, _ := os.ReadFile(old); string(b) != "key" {
		t.Fatal("the key was touched")
	}
	state := t.TempDir()
	if got := MachineKey(env(map[string]string{"HOME": home, "XDG_STATE_HOME": state})); got != filepath.Join(state, "lab/machine-key") {
		t.Fatalf("XDG_STATE_HOME: %s", got)
	}
	if got := MachineKey(env(nil)); got != "" {
		t.Fatalf("no home: %s", got)
	}
}

// The engine is told it runs as lab test, and which key it signs with, by
// lab alone.
func TestTheEngineRunsAsLabTest(t *testing.T) {
	got := Env([]string{"PATH=/bin", "LAB_TEST=0", "LAB_MACHINE_KEY=/elsewhere/machine-key", "HOME=/h"}, "/h/.local/state/lab/machine-key")
	want := []string{"PATH=/bin", "HOME=/h", "LAB_TEST=1", "LAB_MACHINE_KEY=/h/.local/state/lab/machine-key"}
	if !slices.Equal(got, want) {
		t.Fatalf("env %v", got)
	}
	if got := Env([]string{"LAB_MACHINE_KEY=/x/machine-key"}, ""); !slices.Equal(got, []string{"LAB_TEST=1"}) {
		t.Fatalf("with no key: %v", got)
	}
}

// The tree's engine, unpacked from a tarball as release/build.sh lays it
// out, runs as lab test.
func TestTheTreesEngineSaysItIsLabTest(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	cli := filepath.Join("..", "..", "cli")
	var entries []entry
	b, err := os.ReadFile(filepath.Join(cli, "bin", "omarchy-m-test"))
	if err != nil {
		t.Fatal(err)
	}
	entries = append(entries, entry{name: "omarchy-m-test/bin/omarchy-m-test", body: string(b), mode: 0o755})
	mods, _ := filepath.Glob(filepath.Join(cli, "omarchy_m_test", "*.py"))
	for _, m := range mods {
		b, _ := os.ReadFile(m)
		entries = append(entries, entry{name: "omarchy-m-test/omarchy_m_test/" + filepath.Base(m), body: string(b), mode: 0o644})
	}
	prog, err := Unpack(tarball(t, entries...), filepath.Join(t.TempDir(), "engine"))
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	cmd := exec.Command(python, "-B", prog, "--version")
	cmd.Env = Env([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}, MachineKey(env(map[string]string{"HOME": home})))
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), "lab test ") {
		t.Fatalf("the engine says %q (%v)", out, err)
	}
}
