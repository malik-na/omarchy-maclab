package agent

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/omacom/omarchy-maclab/internal/api"
)

// modulesHost points the lab's module path at a temp dir and puts a fake
// depmod first on PATH (exit status depmodExit).
func modulesHost(t *testing.T, depmodExit int) string {
	t.Helper()
	root := t.TempDir()
	oldRoot := modulesRoot
	modulesRoot = filepath.Join(root, "modules")
	t.Cleanup(func() { modulesRoot = oldRoot })
	if err := os.MkdirAll(modulesRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nexit %d\n", depmodExit)
	if err := os.WriteFile(filepath.Join(bin, "depmod"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return root
}

// kernelArtifact is a Fetcher for a kernel artifact holding one module and a
// vmlinuz under usr/lib/modules/<krel>/. extraHeaders appends optional entries.
func kernelArtifact(t *testing.T, krel string, extraHeaders ...*tar.Header) Fetcher {
	t.Helper()
	art := filepath.Join(t.TempDir(), "artifact.tar")
	f, err := os.Create(art)
	if err != nil {
		t.Fatal(err)
	}
	w := tar.NewWriter(f)
	dir := "usr/lib/modules/" + krel + "/"
	headers := append([]*tar.Header{
		{Name: "usr/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "usr/lib/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "usr/lib/modules/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: dir, Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: dir + "vmlinuz", Typeflag: tar.TypeReg, Mode: 0o644, Size: 4},
	}, extraHeaders...)
	for _, h := range headers {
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

func TestFailedMarkerWriteLeavesNoModulesBehind(t *testing.T) {
	modulesHost(t, 0)
	l := &Linux{WorkDir: t.TempDir()}
	const krel = "7.2.11-labtest"
	fetch := kernelArtifact(t, krel, &tar.Header{
		Name:     "usr/lib/modules/" + krel + "/" + markerFile + "/",
		Typeflag: tar.TypeDir,
		Mode:     0o755,
	})
	_, err := l.install(context.Background(), "j1", strings.Repeat("a", 64), fetch, func(string, string) error {
		t.Error("boot files built after marker write failed")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "mark modules") {
		t.Fatalf("install = %v, want a mark modules error", err)
	}
	if _, err := os.Stat(filepath.Join(modulesRoot, krel)); !os.IsNotExist(err) {
		t.Errorf("modules remain after marker write failed: %v", err)
	}
}

func TestSweepRemovesModulesOfJobsNoLongerStaged(t *testing.T) {
	root := modulesHost(t, 0)
	stage := filepath.Join(root, "stage")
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
	mod("bad-marker", "../escape")
	os.MkdirAll(filepath.Join(stage, "j-staged"), 0o755)

	sweepOrphanModules("running", "kg-kernel", stage)

	for krel, want := range map[string]bool{"gone": false, "staged": true, "running": true, "kg-kernel": true, "stock": true, "bad-marker": true} {
		_, err := os.Stat(filepath.Join(modulesRoot, krel))
		if (err == nil) != want {
			t.Errorf("%s present = %v, want %v", krel, err == nil, want)
		}
	}
}

func TestSweepDoesNothingWithoutGuards(t *testing.T) {
	root := modulesHost(t, 0)
	stage := filepath.Join(root, "stage")
	d := filepath.Join(modulesRoot, "orphan")
	os.MkdirAll(d, 0o755)
	os.WriteFile(filepath.Join(d, markerFile), []byte("j-gone"), 0o644)
	for _, tc := range []struct {
		name, running, knownGood, stage string
	}{
		{"no known-good", "running", "", stage},
		{"no running", "", "kg-kernel", stage},
		{"no stage", "running", "kg-kernel", ""},
	} {
		sweepOrphanModules(tc.running, tc.knownGood, tc.stage)
		if _, err := os.Stat(d); err != nil {
			t.Errorf("%s: swept unexpectedly: %v", tc.name, err)
		}
	}
}

func TestWriteStagedKrelFailureRemovesJobModulesOnly(t *testing.T) {
	modulesHost(t, 0)
	// Point bootDir/krel at an existing directory so WriteFile fails with EISDIR.
	bootDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(bootDir, "krel"), 0o755); err != nil {
		t.Fatal(err)
	}
	makeMod := func(krel, owner string) string {
		d := filepath.Join(modulesRoot, krel)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if owner != "" {
			if err := os.WriteFile(filepath.Join(d, markerFile), []byte(owner), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	own := makeMod("7.2.11-labtest", "j1")
	if err := writeStagedKrel(bootDir, "j1", "7.2.11-labtest", "7.3.0-running"); err == nil {
		t.Fatal("writeStagedKrel succeeded onto a directory")
	}
	if _, err := os.Stat(own); !os.IsNotExist(err) {
		t.Errorf("modules for j1 remain after krel write failed: %v", err)
	}

	other := makeMod("7.2.11-other", "j2")
	_ = writeStagedKrel(bootDir, "j1", "7.2.11-other", "7.3.0-running")
	if _, err := os.Stat(other); err != nil {
		t.Errorf("removed modules owned by another job: %v", err)
	}

	running := makeMod("7.3.0-running", "j1")
	_ = writeStagedKrel(bootDir, "j1", "7.3.0-running", "7.3.0-running")
	if _, err := os.Stat(running); err != nil {
		t.Errorf("removed modules of the running kernel: %v", err)
	}
}

func TestRemoveJobInRollsBackAfterKrelRecorded(t *testing.T) {
	root := modulesHost(t, 0)
	stage := filepath.Join(root, "stage")
	l := &Linux{WorkDir: t.TempDir()}
	const krel = "7.2.11-labtest"
	bootDir := filepath.Join(stage, "j1")
	if err := os.MkdirAll(bootDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := l.install(context.Background(), "j1", strings.Repeat("a", 64), kernelArtifact(t, krel), func(string, string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := writeStagedKrel(bootDir, "j1", krel, "7.3.0-running"); err != nil {
		t.Fatal(err)
	}
	// Simulate a later failure (entry write / writeEntries) rolling back via removeJobIn.
	if err := l.removeJobIn(stage, "j1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(modulesRoot, krel)); !os.IsNotExist(err) {
		t.Errorf("modules remain after removeJobIn rollback: %v", err)
	}
	if _, err := os.Stat(bootDir); !os.IsNotExist(err) {
		t.Errorf("stage dir remains after removeJobIn rollback: %v", err)
	}
}

func TestStageHonorsCanceledContextWhileWaitingForLock(t *testing.T) {
	l := &Linux{WorkDir: t.TempDir()}
	l.stageMu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := l.Stage(ctx, "j1", api.StageArgs{}, nil)
		done <- err
	}()
	cancel()
	l.stageMu.Unlock()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Stage after cancel while waiting on stageMu = %v, want context.Canceled", err)
	}
}

func TestGrubWriteEntriesFromUsesResolvedStageDir(t *testing.T) {
	grubDir := t.TempDir()
	stage := t.TempDir()
	bootDir := filepath.Join(stage, "j1")
	if err := os.MkdirAll(bootDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bootDir, "entry.cfg"), []byte("menuentry 'maclab j1' {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := &grubLayout{Dir: grubDir}
	if err := g.writeEntriesFrom(stage); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(grubDir, maclabCfg))
	if err != nil || !strings.Contains(string(got), "maclab j1") {
		t.Fatalf("maclab.cfg = %q, err = %v; want entry from resolved stage dir", got, err)
	}
}
