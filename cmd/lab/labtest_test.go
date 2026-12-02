package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func fakeEngine(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := "#!/usr/bin/env python3\n"
	tw.WriteHeader(&tar.Header{Name: "omarchy-m-test/bin/omarchy-m-test", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
	tw.Write([]byte(body))
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// lab test runs the engine lab carries with the person's arguments as they
// are, as lab test, asking no lab; where it cannot, it says why in a line.
func TestLabTestRunsTheEngineItCarries(t *testing.T) {
	home := t.TempDir()
	getenv := func(k string) string { return map[string]string{"HOME": home}[k] }
	python := func(string) (string, error) { return "/usr/bin/python3", nil }
	none := func(string) (string, error) { return "", errors.New("not found") }
	engine := fakeEngine(t)
	args := []string{"--dry-run", "--skip", "video", "--output", "r.json"}

	argv, env, err := labTestCommand("linux", engine, getenv, []string{"PATH=/usr/bin", "HOME=" + home}, python, args)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(engine)
	prog := filepath.Join(home, ".local/share/lab/engine", hex.EncodeToString(h[:])[:16], "omarchy-m-test/bin/omarchy-m-test")
	if want := append([]string{"/usr/bin/python3", prog}, args...); !slices.Equal(argv, want) {
		t.Fatalf("argv %v", argv)
	}
	if !slices.Contains(env, "LAB_TEST=1") || !slices.Contains(env, "LAB_MACHINE_KEY="+filepath.Join(home, ".local/state/lab/machine-key")) || !slices.Contains(env, "PATH=/usr/bin") {
		t.Fatalf("env %v", env)
	}

	for _, c := range []struct {
		goos   string
		engine []byte
		look   func(string) (string, error)
		says   string
	}{
		{"darwin", engine, python, "runs the test suite on the Mac under test"},
		{"linux", nil, python, "carries no test suite"},
		{"linux", engine, none, "needs python3"},
	} {
		_, _, err := labTestCommand(c.goos, c.engine, getenv, nil, c.look, args)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", c.goos, err)
		}
	}
}
