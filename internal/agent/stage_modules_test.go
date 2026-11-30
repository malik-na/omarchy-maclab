package agent

import (
	"archive/tar"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// modulesHost points the lab's module and known-good paths at a temp dir and
// puts a fake depmod first on PATH (exit status depmodExit).
func modulesHost(t *testing.T, depmodExit int) string {
	t.Helper()
	root := t.TempDir()
	oldRoot, oldKG := modulesRoot, knownGoodFile
	modulesRoot = filepath.Join(root, "modules")
	knownGoodFile = filepath.Join(root, "known-good.json")
	t.Cleanup(func() { modulesRoot, knownGoodFile = oldRoot, oldKG })
	if err := os.MkdirAll(modulesRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nexit " + string(rune('0'+depmodExit)) + "\n"
	if err := os.WriteFile(filepath.Join(bin, "depmod"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return root
}

// kernelArtifact is a Fetcher for a kernel artifact holding one module and a
// vmlinuz under usr/lib/modules/<krel>/.
func kernelArtifact(t *testing.T, krel string) Fetcher {
	t.Helper()
	art := filepath.Join(t.TempDir(), "artifact.tar")
	f, err := os.Create(art)
	if err != nil {
		t.Fatal(err)
	}
	w := tar.NewWriter(f)
	dir := "usr/lib/modules/" + krel + "/"
	for _, h := range []*tar.Header{
		{Name: "usr/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "usr/lib/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "usr/lib/modules/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: dir, Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: dir + "vmlinuz", Typeflag: tar.TypeReg, Mode: 0o644, Size: 4},
	} {
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			w.Write([]byte("img\n"))
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return func(_ context.Context, _, dst string) error {
		b, err := os.ReadFile(art)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	}
}

// A kernel whose boot files fail to build is not left installed: the next
// job that stages it is not refused as "belongs to lab job <earlier job>".
func TestFailedBootFilesLeaveNoModulesBehind(t *testing.T) {
	modulesHost(t, 0)
	l := &Linux{WorkDir: t.TempDir()}
	const krel = "7.2.11-labtest"
	fetch := kernelArtifact(t, krel)
	sha := strings.Repeat("a", 64)

	_, err := l.install(context.Background(), "j1", sha, fetch, func(string, string) error {
		return errors.New("initramfs: no such module mt7932_fullmac")
	})
	if err == nil {
		t.Fatal("install succeeded though its boot files failed")
	}
	if _, err := os.Stat(filepath.Join(modulesRoot, krel)); !os.IsNotExist(err) {
		t.Errorf("modules of the failed job remain in %s: %v", modulesRoot, err)
	}

	got, err := l.install(context.Background(), "j2", sha, fetch, func(string, string) error { return nil })
	if err != nil || got != krel {
		t.Fatalf("retry for another job = %q, %v", got, err)
	}
	if owner := readTrim(filepath.Join(modulesRoot, krel, markerFile)); owner != "j2" {
		t.Errorf("modules owned by %q, want j2", owner)
	}
}

func TestFailedDepmodLeavesNoModulesBehind(t *testing.T) {
	modulesHost(t, 1)
	l := &Linux{WorkDir: t.TempDir()}
	const krel = "7.2.11-labtest"
	_, err := l.install(context.Background(), "j1", strings.Repeat("a", 64), kernelArtifact(t, krel), func(string, string) error {
		t.Error("boot files built after depmod failed")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "depmod") {
		t.Fatalf("install = %v, want a depmod error", err)
	}
	if _, err := os.Stat(filepath.Join(modulesRoot, krel)); !os.IsNotExist(err) {
		t.Errorf("modules of the failed job remain: %v", err)
	}
}

// A successful install keeps its modules, owned by the job.
func TestInstalledModulesStayWhenBootFilesBuild(t *testing.T) {
	modulesHost(t, 0)
	l := &Linux{WorkDir: t.TempDir()}
	const krel = "7.2.11-labtest"
	if _, err := l.install(context.Background(), "j1", strings.Repeat("a", 64), kernelArtifact(t, krel), func(string, string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if owner := readTrim(filepath.Join(modulesRoot, krel, markerFile)); owner != "j1" {
		t.Errorf("modules owned by %q, want j1", owner)
	}
}

func TestSweepRemovesModulesOfJobsNoLongerStaged(t *testing.T) {
	root := modulesHost(t, 0)
	stage := filepath.Join(root, "stage")
	kg := `{"kernel":"kg-kernel","stage_dir":"` + stage + `"}`
	if err := os.WriteFile(knownGoodFile, []byte(kg), 0o644); err != nil {
		t.Fatal(err)
	}
	mod := func(krel, owner string) {
		d := filepath.Join(modulesRoot, krel)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if owner != "" {
			os.WriteFile(filepath.Join(d, markerFile), []byte(owner), 0o644)
		}
	}
	mod("gone", "j-gone")
	mod("staged", "j-staged")
	mod("running", "j-old1")
	mod("kg-kernel", "j-old2")
	mod("stock", "")
	os.MkdirAll(filepath.Join(stage, "j-staged"), 0o755)

	sweepOrphanModules("running", "kg-kernel")

	for krel, want := range map[string]bool{"gone": false, "staged": true, "running": true, "kg-kernel": true, "stock": true} {
		_, err := os.Stat(filepath.Join(modulesRoot, krel))
		if (err == nil) != want {
			t.Errorf("%s present = %v, want %v", krel, err == nil, want)
		}
	}
}

func TestSweepDoesNothingWithoutAKnownGoodKernel(t *testing.T) {
	modulesHost(t, 0)
	d := filepath.Join(modulesRoot, "orphan")
	os.MkdirAll(d, 0o755)
	os.WriteFile(filepath.Join(d, markerFile), []byte("j-gone"), 0o644)
	sweepOrphanModules("running", "")
	if _, err := os.Stat(d); err != nil {
		t.Errorf("swept with no known-good kernel: %v", err)
	}
}
