package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type fakeBootloader struct {
	armedEntry  string
	disarmCalls int
	disarmErr   error
	writeCalls  int
	writeErr    error
}

func (f *fakeBootloader) name() string       { return "fake" }
func (f *fakeBootloader) problems() []string { return nil }
func (f *fakeBootloader) arm(e string) error { f.armedEntry = e; return nil }
func (f *fakeBootloader) armed() string      { return f.armedEntry }
func (f *fakeBootloader) disarm() error {
	f.disarmCalls++
	if f.disarmErr != nil {
		return f.disarmErr
	}
	f.armedEntry = ""
	return nil
}
func (f *fakeBootloader) writeEntries() error { f.writeCalls++; return f.writeErr }

func writeKnownGoodForTest(t *testing.T, workDir, stage string) {
	t.Helper()
	b, err := json.Marshal(KnownGood{
		Kernel:   "7.2.11-kg",
		Cmdline:  "root=UUID=abcd rootflags=subvol=@",
		StageDir: stage,
		Loader:   "limine",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "known-good.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func isolateAgentHostGlobals(t *testing.T) {
	t.Helper()
	oldVars, oldMods := efivarsDir, modulesRoot
	efivarsDir = t.TempDir()
	modulesRoot = t.TempDir()
	t.Cleanup(func() {
		efivarsDir = oldVars
		modulesRoot = oldMods
	})
}

func newLimineForCleanupTest(t *testing.T, workDir, esp, cmdline string, syncFn func(string) error) (*Linux, *limineLayout) {
	t.Helper()
	isolateAgentHostGlobals(t)
	lim := testLimine(t)
	lim.ESP.Target = esp
	writeKnownGoodForTest(t, workDir, lim.Stage)
	l := &Linux{
		WorkDir:    workDir,
		detectBoot: func() (bootloader, error) { return lim, nil },
		identity:   func() (string, string, string) { return "b1", "7.2.11-kg", cmdline },
		syncFn:     syncFn,
	}
	return l, lim
}

func TestIsLabM1N1Leftover(t *testing.T) {
	wantTrue := []string{
		bootBinPrev,
		bootBinStaged,
		bootCtxrPrev,
		bootCtxrStaged,
		".boot-ctxr-candidate.bin.123456.new",
		".boot-candidate.bin.999.new",
		".boot-prev.bin.abc.new",
		".boot-ctxr-prev.bin.xyz.new",
		".boot.bin.123.new",
		".boot-ctxr.bin.456.new",
	}
	for _, name := range wantTrue {
		if !isLabM1N1Leftover(name) {
			t.Errorf("isLabM1N1Leftover(%q) = false, want true", name)
		}
	}

	wantFalse := []string{
		"boot.bin",
		bootCtxr,
		"boot.bin.old",
		"boot.bin.new",
		"boot-ctxr.bin.old",
		".boot.bin..new",
		".boot-ctxr-candidate.bin..new",
		".boot-ctxr-candidate.bin.123",
		"m1n1.bin",
		"custom-boot-prev.bin",
	}
	for _, name := range wantFalse {
		if isLabM1N1Leftover(name) {
			t.Errorf("isLabM1N1Leftover(%q) = true, want false", name)
		}
	}
}

func TestSweepUnownedM1N1Leftovers(t *testing.T) {
	t.Run("removes unowned byte-identical backups and temp leftovers while preserving live and non-lab files", func(t *testing.T) {
		workDir := t.TempDir()
		esp := t.TempDir()
		m1n1Dir := filepath.Join(esp, "m1n1")
		efiLinux := filepath.Join(esp, "EFI", "Linux")
		if err := os.MkdirAll(m1n1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(efiLinux, 0o755); err != nil {
			t.Fatal(err)
		}

		preserved := map[string]string{
			filepath.Join(m1n1Dir, "boot.bin"):                  "live boot.bin",
			filepath.Join(m1n1Dir, bootCtxr):                    "live boot-ctxr.bin",
			filepath.Join(m1n1Dir, "boot.bin.old"):              "distro backup",
			filepath.Join(efiLinux, "omarchy_linux-aurora.efi"): "non-lab uki",
		}
		for p, body := range preserved {
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		leftovers := map[string]string{
			bootBinPrev:                        "live boot.bin",
			bootCtxrPrev:                       "live boot-ctxr.bin",
			bootBinStaged:                      "staged candidate",
			bootCtxrStaged:                     "staged ctxr candidate",
			".boot-ctxr-candidate.bin.111.new": "tmp",
			".boot-prev.bin.222.new":           "tmp",
			".boot.bin.333.new":                "tmp",
		}
		for name, body := range leftovers {
			if err := os.WriteFile(filepath.Join(m1n1Dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		l, _ := newLimineForCleanupTest(t, workDir, esp, "", nil)
		if err := l.cleanupKernel("", true); err != nil {
			t.Fatalf("cleanupKernel: %v", err)
		}

		for name := range leftovers {
			if _, err := os.Stat(filepath.Join(m1n1Dir, name)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("leftover %s still present: %v", name, err)
			}
		}
		for p, want := range preserved {
			got, err := os.ReadFile(p)
			if err != nil || string(got) != want {
				t.Errorf("preserved %s = %q, %v; want %q", p, got, err, want)
			}
		}
	})

	t.Run("keeps unowned prev backups when live file differs or is missing and logs without error", func(t *testing.T) {
		workDir := t.TempDir()
		esp := t.TempDir()
		m1n1Dir := filepath.Join(esp, "m1n1")
		if err := os.MkdirAll(m1n1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		// Simulate @ restored to an earlier snapshot: no candidate.json, boot.bin
		// still holds the candidate image, and boot-prev.bin holds the only known-good copy.
		if err := os.WriteFile(filepath.Join(m1n1Dir, "boot.bin"), []byte("candidate boot.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m1n1Dir, bootBinPrev), []byte("known-good boot.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		// boot-ctxr-prev.bin with missing live boot-ctxr.bin must also be kept without error.
		if err := os.WriteFile(filepath.Join(m1n1Dir, bootCtxrPrev), []byte("known-good boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Staged/temp non-backup leftovers are still removed.
		if err := os.WriteFile(filepath.Join(m1n1Dir, bootBinStaged), []byte("staged"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m1n1Dir, ".boot-ctxr-candidate.bin.111.new"), []byte("tmp"), 0o644); err != nil {
			t.Fatal(err)
		}

		var logs bytes.Buffer
		prevOut := log.Writer()
		log.SetOutput(&logs)
		t.Cleanup(func() { log.SetOutput(prevOut) })

		l, _ := newLimineForCleanupTest(t, workDir, esp, "", nil)
		if err := l.cleanupKernel("", true); err != nil {
			t.Fatalf("cleanupKernel returned error on differing/missing live file: %v", err)
		}
		if got, err := os.ReadFile(filepath.Join(m1n1Dir, bootBinPrev)); err != nil || string(got) != "known-good boot.bin" {
			t.Errorf("%s = %q, %v; want preserved known-good copy", bootBinPrev, got, err)
		}
		if got, err := os.ReadFile(filepath.Join(m1n1Dir, bootCtxrPrev)); err != nil || string(got) != "known-good boot-ctxr.bin" {
			t.Errorf("%s = %q, %v; want preserved copy when live file missing", bootCtxrPrev, got, err)
		}
		for _, gone := range []string{bootBinStaged, ".boot-ctxr-candidate.bin.111.new"} {
			if _, err := os.Stat(filepath.Join(m1n1Dir, gone)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("non-backup leftover %s still present: %v", gone, err)
			}
		}
		logText := logs.String()
		if !strings.Contains(logText, bootBinPrev) || !strings.Contains(logText, bootCtxrPrev) {
			t.Errorf("expected log entries for kept backups, got %q", logText)
		}
	})

	t.Run("syncs workDir before deleting backups and keeps them when workDir sync fails", func(t *testing.T) {
		workDir := t.TempDir()
		esp := t.TempDir()
		m1n1Dir := filepath.Join(esp, "m1n1")
		if err := os.MkdirAll(m1n1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m1n1Dir, "boot.bin"), []byte("same boot.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m1n1Dir, bootBinPrev), []byte("same boot.bin"), 0o644); err != nil {
			t.Fatal(err)
		}

		failWorkDir := true
		var synced []string
		syncFn := func(p string) error {
			synced = append(synced, p)
			if failWorkDir && p == workDir {
				return errors.New("injected workdir sync failure")
			}
			return syncFile(p)
		}

		l, _ := newLimineForCleanupTest(t, workDir, esp, "", syncFn)
		if err := l.cleanupKernel("", true); err == nil || !strings.Contains(err.Error(), "injected workdir sync failure") {
			t.Fatalf("err = %v, want injected workdir sync failure", err)
		}
		if _, err := os.Stat(filepath.Join(m1n1Dir, bootBinPrev)); err != nil {
			t.Errorf("%s deleted despite failed workDir sync: %v", bootBinPrev, err)
		}

		failWorkDir = false
		synced = nil
		if err := l.cleanupKernel("", true); err != nil {
			t.Fatalf("retry cleanupKernel failed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(m1n1Dir, bootBinPrev)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s remained after successful workDir sync: %v", bootBinPrev, err)
		}
		wIdx := slices.Index(synced, workDir)
		mIdx := slices.Index(synced, m1n1Dir)
		if wIdx < 0 || mIdx < 0 || wIdx > mIdx {
			t.Errorf("expected workDir synced before m1n1Dir, got sync order %q", synced)
		}
	})

	t.Run("preserves files when candidate.json is active or corrupt, lock is held, or booted on candidate", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			cmdline string
			wantErr error
			wantMsg string
			setup   func(t *testing.T, workDir string) func()
		}{
			{
				name: "active candidate.json",
				setup: func(t *testing.T, workDir string) func() {
					b, _ := json.Marshal(candidateRecord{Job: "j-active", Set: "s1", BootLoader: true, BootCtxr: true})
					if err := os.WriteFile(filepath.Join(workDir, candidateState), b, 0o600); err != nil {
						t.Fatal(err)
					}
					return func() {}
				},
			},
			{
				name:    "corrupt candidate.json",
				wantMsg: candidateState,
				setup: func(t *testing.T, workDir string) func() {
					if err := os.WriteFile(filepath.Join(workDir, candidateState), []byte("{corrupt"), 0o600); err != nil {
						t.Fatal(err)
					}
					return func() {}
				},
			},
			{
				name:    "candidate lock held",
				wantErr: errCandidateLockBusy,
				setup: func(t *testing.T, workDir string) func() {
					unlock, err := tryLockCandidateDir(workDir, true)
					if err != nil {
						t.Fatal(err)
					}
					return unlock
				},
			},
			{
				name:    "candidate boot without candidate.json in snapshot",
				cmdline: "root=UUID=abcd rootflags=subvol=@lab-candidate,compress=zstd maclab.job=j-cand",
				setup:   func(t *testing.T, workDir string) func() { return func() {} },
			},
			{
				name:    "candidate boot without job tag",
				cmdline: "root=UUID=abcd rootflags=rw,subvol=/@lab-candidate",
				setup:   func(t *testing.T, workDir string) func() { return func() {} },
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				workDir := t.TempDir()
				esp := t.TempDir()
				m1n1Dir := filepath.Join(esp, "m1n1")
				if err := os.MkdirAll(m1n1Dir, 0o755); err != nil {
					t.Fatal(err)
				}
				// Write byte-identical live and backup files so protection comes
				// strictly from the active candidate / lock / candidate-boot guards.
				for _, name := range []string{"boot.bin", bootCtxr, bootBinPrev, bootCtxrPrev, ".boot-ctxr-candidate.bin.1.new"} {
					if err := os.WriteFile(filepath.Join(m1n1Dir, name), []byte("keep"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				l, _ := newLimineForCleanupTest(t, workDir, esp, tc.cmdline, nil)
				cleanup := tc.setup(t, workDir)
				defer cleanup()

				err := l.cleanupKernel("", true)
				switch {
				case tc.wantErr != nil:
					if !errors.Is(err, tc.wantErr) {
						t.Fatalf("cleanupKernel err = %v, want %v", err, tc.wantErr)
					}
				case tc.wantMsg != "":
					if err == nil || !strings.Contains(err.Error(), tc.wantMsg) {
						t.Fatalf("cleanupKernel err = %v, want error containing %q", err, tc.wantMsg)
					}
				default:
					if err != nil {
						t.Fatalf("cleanupKernel: %v", err)
					}
				}
				for _, name := range []string{bootBinPrev, bootCtxrPrev, ".boot-ctxr-candidate.bin.1.new"} {
					if _, err := os.Stat(filepath.Join(m1n1Dir, name)); err != nil {
						t.Errorf("%s was removed despite %s: %v", name, tc.name, err)
					}
				}
			})
		}
	})

	t.Run("ignores symlinks and directories matching leftover names", func(t *testing.T) {
		workDir := t.TempDir()
		esp := t.TempDir()
		m1n1Dir := filepath.Join(esp, "m1n1")
		if err := os.MkdirAll(m1n1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "target")
		if err := os.WriteFile(outside, []byte("untouched"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(m1n1Dir, bootBinPrev)); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(m1n1Dir, bootCtxrPrev), 0o755); err != nil {
			t.Fatal(err)
		}

		l, _ := newLimineForCleanupTest(t, workDir, esp, "", nil)
		if err := l.cleanupKernel("", true); err != nil {
			t.Fatalf("cleanupKernel: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(m1n1Dir, bootBinPrev)); err != nil {
			t.Errorf("symlink %s removed unexpectedly: %v", bootBinPrev, err)
		}
		if _, err := os.Lstat(filepath.Join(m1n1Dir, bootCtxrPrev)); err != nil {
			t.Errorf("directory %s removed unexpectedly: %v", bootCtxrPrev, err)
		}
		if got, _ := os.ReadFile(outside); string(got) != "untouched" {
			t.Errorf("symlink target modified: %q", got)
		}
	})
}

func TestSweepBeforeStage(t *testing.T) {
	t.Run("sweeps stale stage dirs, updates limine entries, and sweeps unowned m1n1 leftovers while preserving protected state", func(t *testing.T) {
		isolateAgentHostGlobals(t)
		lim := testLimine(t)
		esp := filepath.Dir(lim.Conf)
		lim.ESP.Target = esp
		m1n1Dir := filepath.Join(esp, "m1n1")
		efiLinux := filepath.Join(esp, "EFI", "Linux")
		workDir := t.TempDir()
		for _, d := range []string{m1n1Dir, efiLinux} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		nonLabUKI := filepath.Join(efiLinux, "omarchy_linux-aurora.efi")
		if err := os.WriteFile(nonLabUKI, []byte("distro-uki"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m1n1Dir, "boot.bin"), []byte("live boot.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m1n1Dir, bootBinPrev), []byte("live boot.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m1n1Dir, ".boot-ctxr-candidate.bin.777.new"), []byte("tmp"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, j := range []string{"j-stale-1", "j-stale-2", "j-current", "j-cand", "j-next"} {
			stageLimineEntry(t, lim, j)
			if err := os.WriteFile(filepath.Join(lim.Stage, j, "uki.efi"), []byte("uki"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := lim.writeEntries(); err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(candidateRecord{Job: "j-cand", Set: "s1", BootLoader: true})
		if err := os.WriteFile(filepath.Join(workDir, candidateState), b, 0o600); err != nil {
			t.Fatal(err)
		}

		l := &Linux{
			WorkDir:  workDir,
			identity: func() (string, string, string) { return "b1", "7.2.11-kg", "root=UUID=abcd maclab.job=j-current" },
		}
		l.sweepBeforeStage(lim, lim.Stage, "j-next", "j-current", "")

		for _, gone := range []string{"j-stale-1", "j-stale-2"} {
			if _, err := os.Stat(filepath.Join(lim.Stage, gone)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("stale stage dir %s still exists: %v", gone, err)
			}
		}
		for _, keep := range []string{"j-current", "j-cand", "j-next"} {
			if _, err := os.Stat(filepath.Join(lim.Stage, keep)); err != nil {
				t.Errorf("protected stage dir %s was removed: %v", keep, err)
			}
		}
		conf, err := os.ReadFile(lim.Conf)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(conf), "j-stale-1") || !strings.Contains(string(conf), "j-cand") {
			t.Errorf("limine.conf not updated cleanly after sweepBeforeStage: %s", conf)
		}
		// Active candidate.json kept m1n1 backups intact.
		if _, err := os.Stat(filepath.Join(m1n1Dir, bootBinPrev)); err != nil {
			t.Errorf("%s removed while candidate.json active: %v", bootBinPrev, err)
		}

		// Once candidate.json is absent, sweepBeforeStage also sweeps unowned m1n1 leftovers.
		if err := os.Remove(filepath.Join(workDir, candidateState)); err != nil {
			t.Fatal(err)
		}
		l.sweepBeforeStage(lim, lim.Stage, "j-next", "j-current", "")
		for _, gone := range []string{bootBinPrev, ".boot-ctxr-candidate.bin.777.new"} {
			if _, err := os.Stat(filepath.Join(m1n1Dir, gone)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("unowned m1n1 leftover %s remained after sweepBeforeStage: %v", gone, err)
			}
		}
		if got, err := os.ReadFile(nonLabUKI); err != nil || string(got) != "distro-uki" {
			t.Errorf("non-lab UKI altered: %q, %v", got, err)
		}
	})

	t.Run("preserves all stage dirs and m1n1 files when candidate.json is corrupt", func(t *testing.T) {
		isolateAgentHostGlobals(t)
		lim := testLimine(t)
		esp := filepath.Dir(lim.Conf)
		lim.ESP.Target = esp
		m1n1Dir := filepath.Join(esp, "m1n1")
		if err := os.MkdirAll(m1n1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"boot.bin", bootBinPrev} {
			if err := os.WriteFile(filepath.Join(m1n1Dir, name), []byte("same"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		workDir := t.TempDir()
		stale := filepath.Join(lim.Stage, "j-old")
		if err := os.MkdirAll(stale, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(workDir, candidateState), []byte("not-json"), 0o600); err != nil {
			t.Fatal(err)
		}

		l := &Linux{WorkDir: workDir}
		l.sweepBeforeStage(lim, lim.Stage, "j-new", "", "")
		if _, err := os.Stat(stale); err != nil {
			t.Errorf("stage dir removed despite corrupt candidate.json: %v", err)
		}
		if _, err := os.Stat(filepath.Join(m1n1Dir, bootBinPrev)); err != nil {
			t.Errorf("%s removed despite corrupt candidate.json: %v", bootBinPrev, err)
		}
	})

	t.Run("skips quietly when candidate lock is held and sweeps once released", func(t *testing.T) {
		isolateAgentHostGlobals(t)
		lim := testLimine(t)
		esp := filepath.Dir(lim.Conf)
		lim.ESP.Target = esp
		m1n1Dir := filepath.Join(esp, "m1n1")
		if err := os.MkdirAll(m1n1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"boot.bin", bootBinPrev} {
			if err := os.WriteFile(filepath.Join(m1n1Dir, name), []byte("same"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		workDir := t.TempDir()
		inProgress := filepath.Join(lim.Stage, "j-cand-in-progress")
		if err := os.MkdirAll(inProgress, 0o755); err != nil {
			t.Fatal(err)
		}
		unlock, err := tryLockCandidateDir(workDir, true)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()

		l := &Linux{WorkDir: workDir}
		l.sweepBeforeStage(lim, lim.Stage, "j-new", "", "")
		if _, err := os.Stat(inProgress); err != nil {
			t.Errorf("in-progress candidate stage dir removed while candidate lock held: %v", err)
		}
		if _, err := os.Stat(filepath.Join(m1n1Dir, bootBinPrev)); err != nil {
			t.Errorf("%s removed while candidate lock held: %v", bootBinPrev, err)
		}

		unlock()
		l.sweepBeforeStage(lim, lim.Stage, "j-new", "", "")
		if _, err := os.Stat(inProgress); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stale stage dir still exists after lock release: %v", err)
		}
		if _, err := os.Stat(filepath.Join(m1n1Dir, bootBinPrev)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists after lock release: %v", bootBinPrev, err)
		}
	})

	t.Run("preserves tagged candidate job and shared m1n1 backups when booted on candidate", func(t *testing.T) {
		isolateAgentHostGlobals(t)
		lim := testLimine(t)
		esp := filepath.Dir(lim.Conf)
		lim.ESP.Target = esp
		m1n1Dir := filepath.Join(esp, "m1n1")
		if err := os.MkdirAll(m1n1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"boot.bin", bootBinPrev} {
			if err := os.WriteFile(filepath.Join(m1n1Dir, name), []byte("same"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		workDir := t.TempDir()
		for _, j := range []string{"j-stale", "j-cand"} {
			if err := os.MkdirAll(filepath.Join(lim.Stage, j), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		l := &Linux{WorkDir: workDir}
		cmdline := "root=UUID=abcd rootflags=subvol=@lab-candidate maclab.job=j-cand"
		l.sweepBeforeStage(lim, lim.Stage, "", "", cmdline)
		if _, err := os.Stat(filepath.Join(lim.Stage, "j-stale")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stale stage dir remained: %v", err)
		}
		if _, err := os.Stat(filepath.Join(lim.Stage, "j-cand")); err != nil {
			t.Errorf("candidate stage dir removed despite candidate boot cmdline: %v", err)
		}
		if _, err := os.Stat(filepath.Join(m1n1Dir, bootBinPrev)); err != nil {
			t.Errorf("%s removed during candidate boot: %v", bootBinPrev, err)
		}
	})

	t.Run("preserves all stage dirs when booted on untagged candidate", func(t *testing.T) {
		isolateAgentHostGlobals(t)
		stage := t.TempDir()
		workDir := t.TempDir()
		stale := filepath.Join(stage, "j-old")
		if err := os.MkdirAll(stale, 0o755); err != nil {
			t.Fatal(err)
		}
		l := &Linux{WorkDir: workDir}
		cmdline := "root=UUID=abcd rootflags=subvol=/@lab-candidate"
		l.sweepBeforeStage(&fakeBootloader{}, stage, "j-new", "", cmdline)
		if _, err := os.Stat(stale); err != nil {
			t.Errorf("stage dir removed despite untagged candidate boot: %v", err)
		}
	})
}

func TestCandidateRestoreDeletesBackupsOnlyAfterRestoreAndStateRemoval(t *testing.T) {
	t.Run("normal cleanup restores live boot files and deletes prev backups", func(t *testing.T) {
		f := newCandidateMac(t)
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("old boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		a := candidateArgs(t, candidatePkg(t, "linux-asahi", "k"), candidatePkg(t, "aura", "b"))
		a.Sighting = true
		if _, err := f.h.stage(context.Background(), "j1", a); err != nil {
			t.Fatal(err)
		}
		if err := f.h.cleanup(context.Background(), "j1", false); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); string(got) != "old boot.bin" {
			t.Errorf("boot.bin = %q, want old boot.bin", got)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, bootCtxr)); string(got) != "old boot-ctxr.bin" {
			t.Errorf("boot-ctxr.bin = %q, want old boot-ctxr.bin", got)
		}
		for _, gone := range []string{bootBinPrev, bootCtxrPrev, bootBinStaged, bootCtxrStaged} {
			if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, gone)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s left behind after restore cleanup: %v", gone, err)
			}
		}
	})

	t.Run("failed restore preserves prev backups for retry", func(t *testing.T) {
		f := newCandidateMac(t)
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("old boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		a := candidateArgs(t, candidatePkg(t, "linux-asahi", "k"), candidatePkg(t, "aura", "b"))
		a.Sighting = true
		if _, err := f.h.stage(context.Background(), "j1", a); err != nil {
			t.Fatal(err)
		}
		ctxrPath := filepath.Join(f.h.M1N1Dir, bootCtxr)
		failCtxrSync := true
		f.h.Sync = func(p string) error {
			if failCtxrSync && p == ctxrPath {
				return errors.New("injected restore sync failure")
			}
			return syncFile(p)
		}
		if err := f.h.cleanup(context.Background(), "j1", false); err == nil || !strings.Contains(err.Error(), "injected restore sync failure") {
			t.Fatalf("cleanup err = %v, want injected restore sync failure", err)
		}
		for _, keep := range []string{bootBinPrev, bootCtxrPrev} {
			if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, keep)); err != nil {
				t.Errorf("%s deleted despite failed restore: %v", keep, err)
			}
		}
		if _, err := os.Stat(filepath.Join(f.h.WorkDir, candidateState)); err != nil {
			t.Errorf("candidate.json removed despite failed restore: %v", err)
		}

		// Retry succeeds once sync recovers and deletes both prev backups.
		failCtxrSync = false
		if err := f.h.cleanup(context.Background(), "j1", false); err != nil {
			t.Fatalf("retry cleanup: %v", err)
		}
		for _, gone := range []string{bootBinPrev, bootCtxrPrev} {
			if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, gone)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s left behind after retry cleanup: %v", gone, err)
			}
		}
	})

	t.Run("partial swap rollback deletes prev backups after durable rollback", func(t *testing.T) {
		f := newCandidateMac(t)
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("old boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		ctxrPath := filepath.Join(f.h.M1N1Dir, bootCtxr)
		failedOnce := false
		f.h.Sync = func(p string) error {
			if p == ctxrPath && !failedOnce {
				failedOnce = true
				return errors.New("injected ctxr sync failure")
			}
			return syncFile(p)
		}
		a := candidateArgs(t, candidatePkg(t, "linux-asahi", "k"), candidatePkg(t, "aura", "b"))
		a.Sighting = true
		if _, err := f.h.stage(context.Background(), "j1", a); err == nil || !strings.Contains(err.Error(), "restored") {
			t.Fatalf("stage err = %v, want rollback error", err)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); string(got) != "old boot.bin" {
			t.Errorf("boot.bin not rolled back: %q", got)
		}
		if got, _ := os.ReadFile(ctxrPath); string(got) != "old boot-ctxr.bin" {
			t.Errorf("boot-ctxr.bin not rolled back: %q", got)
		}
		for _, gone := range []string{bootBinPrev, bootCtxrPrev, bootBinStaged, bootCtxrStaged} {
			if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, gone)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s left behind after rollback: %v", gone, err)
			}
		}
	})

	t.Run("candidate.json file sync failure cleans state and backups so future stages succeed", func(t *testing.T) {
		f := newCandidateMac(t)
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("old boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		statePath := filepath.Join(f.h.WorkDir, candidateState)
		failStateSync := true
		f.h.Sync = func(p string) error {
			if failStateSync && p == statePath {
				return errors.New("injected candidate.json sync failure")
			}
			return syncFile(p)
		}
		a := candidateArgs(t, candidatePkg(t, "linux-asahi", "k"), candidatePkg(t, "aura", "b"))
		a.Sighting = true
		if _, err := f.h.stage(context.Background(), "j1", a); err == nil || !strings.Contains(err.Error(), "injected candidate.json sync failure") {
			t.Fatalf("stage err = %v, want injected candidate.json sync failure", err)
		}
		if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("candidate.json left behind after post-rename sync failure: %v", err)
		}
		for _, gone := range []string{bootBinPrev, bootCtxrPrev, bootBinStaged, bootCtxrStaged} {
			if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, gone)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s left behind after durable state removal: %v", gone, err)
			}
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); string(got) != "old boot.bin" {
			t.Errorf("boot.bin altered: %q", got)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, bootCtxr)); string(got) != "old boot-ctxr.bin" {
			t.Errorf("boot-ctxr.bin altered: %q", got)
		}

		// Recovery cleanup and subsequent candidate stage both succeed.
		failStateSync = false
		if err := f.h.cleanup(context.Background(), "j1", false); err != nil {
			t.Fatalf("cleanup after failed state publish: %v", err)
		}
		if _, err := f.h.stage(context.Background(), "j2", a); err != nil {
			t.Fatalf("subsequent candidate stage blocked: %v", err)
		}
	})

	t.Run("candidate.json WorkDir sync failure keeps backups across unowned sweep until cleanup clears state", func(t *testing.T) {
		f := newCandidateMac(t)
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("old boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		failWorkDirSync := true
		f.h.Sync = func(p string) error {
			if failWorkDirSync && p == f.h.WorkDir {
				return errors.New("injected workdir sync failure")
			}
			return syncFile(p)
		}
		a := candidateArgs(t, candidatePkg(t, "linux-asahi", "k"), candidatePkg(t, "aura", "b"))
		a.Sighting = true
		if _, err := f.h.stage(context.Background(), "j1", a); err == nil || !strings.Contains(err.Error(), "injected workdir sync failure") {
			t.Fatalf("stage err = %v, want injected workdir sync failure", err)
		}
		// Because WorkDir dir sync failed after removing candidate.json, backups must remain on disk
		// in case candidate.json reappears after power loss.
		for _, keep := range []string{bootBinPrev, bootCtxrPrev} {
			if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, keep)); err != nil {
				t.Errorf("%s removed despite failed WorkDir sync: %v", keep, err)
			}
		}

		// Even if an idle full cleanup runs cleanupKernel("", true) before the record
		// comes back, it must sync WorkDir first and keep the backups when that sync fails.
		l, _ := newLimineForCleanupTest(t, f.h.WorkDir, filepath.Dir(f.h.M1N1Dir), "", f.h.Sync)
		if err := l.cleanupKernel("", true); err == nil || !strings.Contains(err.Error(), "injected workdir sync failure") {
			t.Fatalf("cleanupKernel err = %v, want injected workdir sync failure", err)
		}
		for _, keep := range []string{bootBinPrev, bootCtxrPrev} {
			if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, keep)); err != nil {
				t.Errorf("%s removed by cleanupKernel despite failed WorkDir sync: %v", keep, err)
			}
		}

		// Simulate power loss resurrecting candidate.json, then verify candidate_cleanup succeeds
		// using the preserved backups and unblocks subsequent stages.
		b, _ := json.Marshal(candidateRecord{Job: "j1", Set: a.Set.Name, BootLoader: true, BootCtxr: true})
		if err := os.WriteFile(filepath.Join(f.h.WorkDir, candidateState), b, 0o600); err != nil {
			t.Fatal(err)
		}
		failWorkDirSync = false
		if err := f.h.cleanup(context.Background(), "j1", false); err != nil {
			t.Fatalf("cleanup with resurrected candidate.json: %v", err)
		}
		for _, gone := range []string{bootBinPrev, bootCtxrPrev} {
			if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, gone)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s left behind after cleanup: %v", gone, err)
			}
		}
		if _, err := f.h.stage(context.Background(), "j2", a); err != nil {
			t.Fatalf("subsequent candidate stage blocked: %v", err)
		}
	})

	t.Run("rollback refuses damaged boot-prev.bin and keeps candidate.json and backups", func(t *testing.T) {
		f := newCandidateMac(t)
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("old boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		a := candidateArgs(t, candidatePkg(t, "linux-asahi", "k"), candidatePkg(t, "aura", "b"))
		a.Sighting = true

		ctxrPath := filepath.Join(f.h.M1N1Dir, bootCtxr)
		damagedPrev := []byte("damaged boot-prev.bin")
		triggered := false
		f.h.Sync = func(p string) error {
			if p == ctxrPath && !triggered {
				triggered = true
				if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootBinPrev), damagedPrev, 0o644); err != nil {
					return err
				}
				return errors.New("injected boot-ctxr sync failure")
			}
			return syncFile(p)
		}

		_, err := f.h.stage(context.Background(), "j1", a)
		if err == nil || !strings.Contains(err.Error(), "injected boot-ctxr sync failure") || !strings.Contains(err.Error(), "sha256 mismatch") {
			t.Fatalf("stage err = %v, want boot-ctxr sync failure + sha256 mismatch on rollback", err)
		}
		if got, err := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); err != nil || bytes.Equal(got, damagedPrev) || string(got) == "old boot.bin" {
			t.Errorf("boot.bin unexpectedly replaced by damaged backup (len=%d, err=%v)", len(got), err)
		}
		if _, err := os.Stat(filepath.Join(f.h.WorkDir, candidateState)); err != nil {
			t.Errorf("candidate.json removed despite failed rollback: %v", err)
		}
		for _, bak := range []string{bootBinPrev, bootCtxrPrev} {
			if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, bak)); err != nil {
				t.Errorf("backup %s removed despite failed rollback: %v", bak, err)
			}
		}
		entries, err := os.ReadDir(f.h.M1N1Dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".new") {
				t.Errorf("temp file left behind after failed rollback: %s", e.Name())
			}
		}
	})
}

func TestCleanupKernelAllSweepsM1N1AndPreservesActiveCandidate(t *testing.T) {
	t.Run("fake bootloader covers skip, disarm, and error paths for active, corrupt, and locked candidate state", func(t *testing.T) {
		isolateAgentHostGlobals(t)
		workDir := t.TempDir()
		stage := filepath.Join(t.TempDir(), limineStageDir)
		writeKnownGoodForTest(t, workDir, stage)

		mkJobs := func(names ...string) {
			for _, j := range names {
				d := filepath.Join(stage, j)
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(d, "uki.efi"), []byte("uki"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}

		// 1. Active candidate.json: preserves j-cand and j-current, removes j-stale,
		// keeps armed candidate entry, and disarms stale non-candidate armed entry.
		mkJobs("j-stale", "j-cand", "j-current")
		b, _ := json.Marshal(candidateRecord{Job: "j-cand", Set: "s1", BootLoader: true})
		if err := os.WriteFile(filepath.Join(workDir, candidateState), b, 0o600); err != nil {
			t.Fatal(err)
		}
		fb := &fakeBootloader{armedEntry: entryPrefix + "j-cand"}
		l := &Linux{
			WorkDir:    workDir,
			detectBoot: func() (bootloader, error) { return fb, nil },
			identity:   func() (string, string, string) { return "b1", "7.2.11-kg", "root=UUID=abcd maclab.job=j-current" },
		}
		if err := l.cleanupKernel("", true); err != nil {
			t.Fatalf("cleanupKernel with active candidate.json: %v", err)
		}
		if _, err := os.Stat(filepath.Join(stage, "j-stale")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("j-stale remained: %v", err)
		}
		for _, keep := range []string{"j-cand", "j-current"} {
			if _, err := os.Stat(filepath.Join(stage, keep)); err != nil {
				t.Errorf("%s removed: %v", keep, err)
			}
		}
		if fb.armedEntry != entryPrefix+"j-cand" || fb.disarmCalls != 0 {
			t.Errorf("active candidate armed entry disarmed: armed=%q disarms=%d", fb.armedEntry, fb.disarmCalls)
		}

		// Stale armed entry is disarmed even when candidate.json is active for another job,
		// and a disarm error is propagated to keep labd dirty.
		fb.armedEntry = entryPrefix + "j-old-armed"
		fb.disarmErr = errors.New("injected disarm failure")
		if err := l.cleanupKernel("", true); err == nil || !strings.Contains(err.Error(), "injected disarm failure") {
			t.Fatalf("cleanupKernel disarm err = %v, want injected disarm failure", err)
		}
		fb.disarmErr = nil
		if err := l.cleanupKernel("", true); err != nil {
			t.Fatalf("cleanupKernel disarming stale entry: %v", err)
		}
		if fb.armedEntry != "" || fb.disarmCalls == 0 {
			t.Errorf("stale armed entry not disarmed: armed=%q disarms=%d", fb.armedEntry, fb.disarmCalls)
		}

		// 2. Corrupt candidate.json: preserves all stage dirs, disarms one-shot, and
		// returns an error naming candidate.json so labd does not clear dirty.
		mkJobs("j-keep-corrupt")
		if err := os.WriteFile(filepath.Join(workDir, candidateState), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		fb.armedEntry = entryPrefix + "j-keep-corrupt"
		fb.disarmCalls = 0
		fb.writeCalls = 0
		err := l.cleanupKernel("", true)
		if err == nil || !strings.Contains(err.Error(), candidateState) {
			t.Fatalf("cleanupKernel with corrupt candidate.json err = %v, want error naming %s", err, candidateState)
		}
		if _, err := os.Stat(filepath.Join(stage, "j-keep-corrupt")); err != nil {
			t.Errorf("stage dir removed despite corrupt candidate.json: %v", err)
		}
		if fb.armedEntry != "" || fb.disarmCalls != 1 {
			t.Errorf("corrupt candidate.json did not disarm one-shot: armed=%q disarms=%d", fb.armedEntry, fb.disarmCalls)
		}
		if fb.writeCalls != 0 {
			t.Errorf("corrupt candidate.json rewrote entries unexpectedly: writeCalls=%d", fb.writeCalls)
		}

		// 3. Held candidate lock: skips stage sweep, leaves armed entry alone,
		// and returns errCandidateLockBusy so labd keeps dirty set.
		if err := os.Remove(filepath.Join(workDir, candidateState)); err != nil {
			t.Fatal(err)
		}
		unlock, err := tryLockCandidateDir(workDir, true)
		if err != nil {
			t.Fatal(err)
		}
		fb.armedEntry = entryPrefix + "j-keep-corrupt"
		fb.disarmCalls = 0
		fb.writeCalls = 0
		err = l.cleanupKernel("", true)
		unlock()
		if !errors.Is(err, errCandidateLockBusy) {
			t.Fatalf("cleanupKernel while lock held err = %v, want %v", err, errCandidateLockBusy)
		}
		if _, err := os.Stat(filepath.Join(stage, "j-keep-corrupt")); err != nil {
			t.Errorf("stage dir removed while candidate lock held: %v", err)
		}
		if fb.armedEntry != entryPrefix+"j-keep-corrupt" || fb.disarmCalls != 0 || fb.writeCalls != 0 {
			t.Errorf("held lock modified bootloader state: armed=%q disarms=%d writes=%d", fb.armedEntry, fb.disarmCalls, fb.writeCalls)
		}
	})

	t.Run("limineLayout full cleanupKernel sweeps byte-identical m1n1 backups and preserves differing ones, active candidate, and candidate boot", func(t *testing.T) {
		isolateAgentHostGlobals(t)
		lim := testLimine(t)
		esp := filepath.Dir(lim.Conf)
		lim.ESP.Target = esp
		m1n1Dir := filepath.Join(esp, "m1n1")
		efiLinux := filepath.Join(esp, "EFI", "Linux")
		workDir := t.TempDir()
		writeKnownGoodForTest(t, workDir, lim.Stage)
		for _, d := range []string{m1n1Dir, efiLinux} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		nonLabUKI := filepath.Join(efiLinux, "omarchy_linux-aurora.efi")
		if err := os.WriteFile(nonLabUKI, []byte("distro-uki"), 0o644); err != nil {
			t.Fatal(err)
		}
		// boot-prev.bin matches boot.bin (eligible for unowned sweep);
		// boot-ctxr-prev.bin differs from boot-ctxr.bin (must be preserved).
		if err := os.WriteFile(filepath.Join(m1n1Dir, "boot.bin"), []byte("live boot.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m1n1Dir, bootBinPrev), []byte("live boot.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m1n1Dir, bootCtxr), []byte("candidate boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m1n1Dir, bootCtxrPrev), []byte("known-good boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m1n1Dir, ".boot-ctxr-candidate.bin.999.new"), []byte("tmp"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, j := range []string{"j-stale", "j-cand", "j-current"} {
			stageLimineEntry(t, lim, j)
			if err := os.WriteFile(filepath.Join(lim.Stage, j, "uki.efi"), []byte("uki"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		// With active candidate.json, cleanupKernel preserves j-cand, j-current, and m1n1 backups.
		b, _ := json.Marshal(candidateRecord{Job: "j-cand", Set: "s1", BootLoader: true, BootCtxr: true})
		if err := os.WriteFile(filepath.Join(workDir, candidateState), b, 0o600); err != nil {
			t.Fatal(err)
		}
		cmdline := "root=UUID=abcd rootflags=subvol=@ maclab.job=j-current"
		l := &Linux{
			WorkDir:    workDir,
			detectBoot: func() (bootloader, error) { return lim, nil },
			identity:   func() (string, string, string) { return "b1", "7.2.11-kg", cmdline },
		}
		if err := l.cleanupKernel("", true); err != nil {
			t.Fatalf("cleanupKernel with active candidate.json: %v", err)
		}
		if _, err := os.Stat(filepath.Join(lim.Stage, "j-stale")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stale stage dir remained: %v", err)
		}
		for _, keep := range []string{"j-cand", "j-current"} {
			if _, err := os.Stat(filepath.Join(lim.Stage, keep)); err != nil {
				t.Errorf("protected stage dir %s removed: %v", keep, err)
			}
		}
		if _, err := os.Stat(filepath.Join(m1n1Dir, bootBinPrev)); err != nil {
			t.Errorf("active candidate's %s removed: %v", bootBinPrev, err)
		}

		// Without candidate.json while booted on @lab-candidate, shared m1n1 backups still stay.
		if err := os.Remove(filepath.Join(workDir, candidateState)); err != nil {
			t.Fatal(err)
		}
		cmdline = "root=UUID=abcd rootflags=subvol=@lab-candidate maclab.job=j-cand"
		if err := l.cleanupKernel("", true); err != nil {
			t.Fatalf("cleanupKernel on candidate boot: %v", err)
		}
		if _, err := os.Stat(filepath.Join(m1n1Dir, bootBinPrev)); err != nil {
			t.Errorf("%s removed during candidate boot: %v", bootBinPrev, err)
		}
		if _, err := os.Stat(filepath.Join(lim.Stage, "j-cand")); err != nil {
			t.Errorf("j-cand removed during candidate boot: %v", err)
		}

		// Back on known-good boot without candidate.json: byte-identical boot-prev.bin and
		// temp leftovers are swept, differing boot-ctxr-prev.bin is preserved without error,
		// and live boot files plus non-lab UKIs stay intact.
		cmdline = "root=UUID=abcd rootflags=subvol=@ maclab.job=j-current"
		if err := l.cleanupKernel("", true); err != nil {
			t.Fatalf("cleanupKernel on known-good boot: %v", err)
		}
		for _, gone := range []string{bootBinPrev, ".boot-ctxr-candidate.bin.999.new"} {
			if _, err := os.Stat(filepath.Join(m1n1Dir, gone)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("unowned m1n1 leftover %s remained: %v", gone, err)
			}
		}
		if got, err := os.ReadFile(filepath.Join(m1n1Dir, bootCtxrPrev)); err != nil || string(got) != "known-good boot-ctxr.bin" {
			t.Errorf("differing backup %s = %q, %v; want preserved", bootCtxrPrev, got, err)
		}
		if got, _ := os.ReadFile(filepath.Join(m1n1Dir, "boot.bin")); string(got) != "live boot.bin" {
			t.Errorf("live boot.bin altered: %q", got)
		}
		if got, _ := os.ReadFile(filepath.Join(m1n1Dir, bootCtxr)); string(got) != "candidate boot-ctxr.bin" {
			t.Errorf("live boot-ctxr.bin altered: %q", got)
		}
		if got, _ := os.ReadFile(nonLabUKI); string(got) != "distro-uki" {
			t.Errorf("non-lab UKI altered: %q", got)
		}
	})
}

func TestCandidateRestoreResurrectedRecordAfterSnapshotRestore(t *testing.T) {
	stageAndCleanup := func(t *testing.T) (*fakeCandidateMac, []byte) {
		t.Helper()
		f := newCandidateMac(t)
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("old boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		a := candidateArgs(t, candidatePkg(t, "linux-asahi", "k"), candidatePkg(t, "aura", "b"))
		a.Sighting = true
		if _, err := f.h.stage(context.Background(), "j1", a); err != nil {
			t.Fatal(err)
		}
		savedRec, err := os.ReadFile(filepath.Join(f.h.WorkDir, candidateState))
		if err != nil {
			t.Fatal(err)
		}
		var rec candidateRecord
		if err := json.Unmarshal(savedRec, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.BootBinSHA256 == "" || rec.BootCtxrSHA256 == "" || rec.CandidateSHA256 == "" {
			t.Fatalf("expected recorded boot/candidate SHA-256 hashes, got %+v", rec)
		}
		if err := f.h.cleanup(context.Background(), "j1", false); err != nil {
			t.Fatal(err)
		}
		return f, savedRec
	}

	t.Run("cleanup succeeds when record comes back with both backups gone and live matches known-good", func(t *testing.T) {
		f, savedRec := stageAndCleanup(t)
		statePath := filepath.Join(f.h.WorkDir, candidateState)
		if err := os.WriteFile(statePath, savedRec, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := f.h.cleanup(context.Background(), "j1", false); err != nil {
			t.Fatalf("cleanup with resurrected record and no backups: %v", err)
		}
		if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("candidate.json still present: %v", err)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); string(got) != "old boot.bin" {
			t.Errorf("boot.bin = %q, want old boot.bin", got)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, bootCtxr)); string(got) != "old boot-ctxr.bin" {
			t.Errorf("boot-ctxr.bin = %q, want old boot-ctxr.bin", got)
		}
	})

	t.Run("cleanup succeeds when record comes back with one backup left and live matches known-good", func(t *testing.T) {
		f, savedRec := stageAndCleanup(t)
		statePath := filepath.Join(f.h.WorkDir, candidateState)
		if err := os.WriteFile(statePath, savedRec, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxrPrev), []byte("old boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := f.h.cleanup(context.Background(), "j1", false); err != nil {
			t.Fatalf("cleanup with resurrected record and one backup: %v", err)
		}
		if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("candidate.json still present: %v", err)
		}
		if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, bootCtxrPrev)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("leftover %s not removed: %v", bootCtxrPrev, err)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, bootCtxr)); string(got) != "old boot-ctxr.bin" {
			t.Errorf("boot-ctxr.bin = %q, want old boot-ctxr.bin", got)
		}
	})

	t.Run("cleanup does not overwrite newer live image when record comes back with one stale backup left", func(t *testing.T) {
		f, savedRec := stageAndCleanup(t)
		statePath := filepath.Join(f.h.WorkDir, candidateState)
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, "boot.bin"), []byte("newer boot.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("newer boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxrPrev), []byte("old boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(statePath, savedRec, 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := f.h.cleanupResult(context.Background(), "j1", false)
		if err != nil {
			t.Fatalf("cleanup with resurrected record over newer live image: %v", err)
		}
		if len(res.Notes) != 2 || !strings.Contains(res.Notes[0], "skipping boot.bin restore") || !strings.Contains(res.Notes[1], "skipping boot-ctxr.bin restore") {
			t.Errorf("cleanup notes = %q, want skipped restore notes for boot.bin and boot-ctxr.bin", res.Notes)
		}
		if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("candidate.json still present: %v", err)
		}
		if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, bootCtxrPrev)); err != nil {
			t.Errorf("%s should be kept when live %s does not match recorded known-good hash: %v", bootCtxrPrev, bootCtxr, err)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); string(got) != "newer boot.bin" {
			t.Errorf("boot.bin overwritten: %q, want newer boot.bin", got)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, bootCtxr)); string(got) != "newer boot-ctxr.bin" {
			t.Errorf("boot-ctxr.bin overwritten by stale backup: %q, want newer boot-ctxr.bin", got)
		}
	})

	t.Run("resurrected job A record preserves job B backup sharing the same known-good hash", func(t *testing.T) {
		f, savedRecA := stageAndCleanup(t)
		// Job B is now live on the ESP, staged from the same known-good images
		// so boot-prev.bin and boot-ctxr-prev.bin match job A's recorded kgSHA
		// while live boot.bin and boot-ctxr.bin hold job B's candidate image.
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, "boot.bin"), []byte("job-B candidate boot.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("job-B candidate boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootBinPrev), []byte("old boot.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxrPrev), []byte("old boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		statePath := filepath.Join(f.h.WorkDir, candidateState)
		if err := os.WriteFile(statePath, savedRecA, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := f.h.cleanup(context.Background(), "j1", false); err != nil {
			t.Fatalf("cleanup with resurrected job A record while job B is live: %v", err)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); string(got) != "job-B candidate boot.bin" {
			t.Errorf("job B live boot.bin overwritten: %q", got)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, bootCtxr)); string(got) != "job-B candidate boot-ctxr.bin" {
			t.Errorf("job B live boot-ctxr.bin overwritten: %q", got)
		}
		for _, bak := range []string{bootBinPrev, bootCtxrPrev} {
			if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, bak)); err != nil {
				t.Errorf("job B recovery backup %s deleted while job B was live: %v", bak, err)
			}
		}
	})

	t.Run("corrupt or mismatched backup never overwrites live file during cleanup or leave", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			missingLive bool
			backupBytes []byte
		}{
			{
				name:        "live holds candidate and backup is truncated",
				missingLive: false,
				backupBytes: []byte("old"),
			},
			{
				name:        "live is missing and backup is corrupted",
				missingLive: true,
				backupBytes: []byte("corrupted backup bytes"),
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newCandidateMac(t)
				if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("old boot-ctxr.bin"), 0o644); err != nil {
					t.Fatal(err)
				}
				a := candidateArgs(t, candidatePkg(t, "linux-asahi", "k"), candidatePkg(t, "aura", "b"))
				a.Sighting = true
				if _, err := f.h.stage(context.Background(), "j1", a); err != nil {
					t.Fatal(err)
				}
				candBoot, err := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin"))
				if err != nil {
					t.Fatal(err)
				}
				if tc.missingLive {
					if err := os.Remove(filepath.Join(f.h.M1N1Dir, "boot.bin")); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootBinPrev), tc.backupBytes, 0o644); err != nil {
					t.Fatal(err)
				}
				// cleanup must reject the mismatched backup, leave boot.bin untouched, and keep state + backups.
				if err := f.h.cleanup(context.Background(), "j1", false); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
					t.Fatalf("cleanup err = %v, want sha256 mismatch", err)
				}
				if tc.missingLive {
					if _, err := os.Lstat(filepath.Join(f.h.M1N1Dir, "boot.bin")); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("missing boot.bin was created from mismatched backup: %v", err)
					}
				} else if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); !bytes.Equal(got, candBoot) {
					t.Errorf("live boot.bin overwritten by mismatched backup")
				}
				if _, err := os.Stat(filepath.Join(f.h.WorkDir, candidateState)); err != nil {
					t.Errorf("candidate.json removed despite mismatched backup: %v", err)
				}
				for _, bak := range []string{bootBinPrev, bootCtxrPrev} {
					if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, bak)); err != nil {
						t.Errorf("backup %s removed despite mismatched backup: %v", bak, err)
					}
				}
				// No temp files left behind by rejected copyFileSyncWithSHA.
				entries, err := os.ReadDir(f.h.M1N1Dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range entries {
					if strings.HasSuffix(e.Name(), ".new") {
						t.Errorf("temp file left behind after mismatched backup: %s", e.Name())
					}
				}

				// leave must reject the mismatched backup too, keeping candidate.json and live file untouched.
				m := newLabMac(t)
				m1n1Dir := filepath.Join(m.u.root, "boot", "efi", "m1n1")
				if err := os.MkdirAll(m1n1Dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if !tc.missingLive {
					if err := os.WriteFile(filepath.Join(m1n1Dir, "boot.bin"), candBoot, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(filepath.Join(m1n1Dir, bootCtxr), []byte("old boot-ctxr.bin"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(m1n1Dir, bootBinPrev), tc.backupBytes, 0o644); err != nil {
					t.Fatal(err)
				}
				savedRec, err := os.ReadFile(filepath.Join(f.h.WorkDir, candidateState))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(m.u.path(workDir, candidateState), savedRec, 0o600); err != nil {
					t.Fatal(err)
				}
				plan, err := leaveCleanup(leaveLayout{
					Config:     m.u.path(ConfigPath),
					LimineConf: m.lim.Conf,
					Stage:      m.lim.Stage,
					M1N1Dir:    m1n1Dir,
					WorkDir:    m.u.path(workDir),
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := plan.apply(false); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
					t.Fatalf("leave apply err = %v, want sha256 mismatch", err)
				}
				if _, err := os.Stat(m.u.path(workDir, candidateState)); err != nil {
					t.Errorf("leave removed candidate.json despite mismatched backup: %v", err)
				}
				if tc.missingLive {
					if _, err := os.Lstat(filepath.Join(m1n1Dir, "boot.bin")); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("leave created boot.bin from mismatched backup: %v", err)
					}
				} else if got, _ := os.ReadFile(filepath.Join(m1n1Dir, "boot.bin")); !bytes.Equal(got, candBoot) {
					t.Errorf("leave overwrote boot.bin with mismatched backup")
				}
			})
		}
	})

	t.Run("zero-byte live boot file is restored from verified backup or fails when backup is missing or corrupt", func(t *testing.T) {
		// Happy path: zero-byte boot.bin and boot-ctxr.bin are restored from verified backups.
		f := newCandidateMac(t)
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("old boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		a := candidateArgs(t, candidatePkg(t, "linux-asahi", "k"), candidatePkg(t, "aura", "b"))
		a.Sighting = true
		if _, err := f.h.stage(context.Background(), "j1", a); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, "boot.bin"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := f.h.cleanup(context.Background(), "j1", false); err != nil {
			t.Fatalf("cleanup with zero-byte live files failed: %v", err)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); string(got) != "old boot.bin" {
			t.Errorf("boot.bin = %q, want old boot.bin", got)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, bootCtxr)); string(got) != "old boot-ctxr.bin" {
			t.Errorf("boot-ctxr.bin = %q, want old boot-ctxr.bin", got)
		}
		if _, err := os.Stat(filepath.Join(f.h.WorkDir, candidateState)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("candidate.json still present after zero-byte restore: %v", err)
		}
		for _, bak := range []string{bootBinPrev, bootCtxrPrev} {
			if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, bak)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("backup %s still present after verified zero-byte restore: %v", bak, err)
			}
		}

		// Failure paths: zero-byte live boot.bin with missing or corrupt backup must fail and keep candidate.json + backups.
		for _, tc := range []struct {
			name    string
			corrupt bool
		}{
			{name: "missing backup", corrupt: false},
			{name: "corrupt backup", corrupt: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newCandidateMac(t)
				if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("old boot-ctxr.bin"), 0o644); err != nil {
					t.Fatal(err)
				}
				a := candidateArgs(t, candidatePkg(t, "linux-asahi", "k"), candidatePkg(t, "aura", "b"))
				a.Sighting = true
				if _, err := f.h.stage(context.Background(), "j1", a); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, "boot.bin"), nil, 0o644); err != nil {
					t.Fatal(err)
				}
				if tc.corrupt {
					if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootBinPrev), []byte("corrupt"), 0o644); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := os.Remove(filepath.Join(f.h.M1N1Dir, bootBinPrev)); err != nil {
						t.Fatal(err)
					}
				}
				err := f.h.cleanup(context.Background(), "j1", false)
				if err == nil {
					t.Fatalf("cleanup succeeded for zero-byte boot.bin with %s", tc.name)
				}
				if !tc.corrupt && (!strings.Contains(err.Error(), "boot.bin is empty") || strings.Contains(err.Error(), "still the candidate's")) {
					t.Errorf("missing backup for empty boot.bin err = %q, want 'boot.bin is empty'", err.Error())
				}
				if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); len(got) != 0 {
					t.Errorf("zero-byte boot.bin unexpectedly overwritten: %q", got)
				}
				if _, err := os.Stat(filepath.Join(f.h.WorkDir, candidateState)); err != nil {
					t.Errorf("candidate.json removed despite failed zero-byte restore: %v", err)
				}
				if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, bootCtxrPrev)); err != nil {
					t.Errorf("%s removed despite failed zero-byte restore: %v", bootCtxrPrev, err)
				}
			})
		}
	})

	t.Run("cleanup still fails when live file matches candidate image and backup is missing", func(t *testing.T) {
		f := newCandidateMac(t)
		if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("old boot-ctxr.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		a := candidateArgs(t, candidatePkg(t, "linux-asahi", "k"), candidatePkg(t, "aura", "b"))
		a.Sighting = true
		if _, err := f.h.stage(context.Background(), "j1", a); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(f.h.M1N1Dir, bootBinPrev)); err != nil {
			t.Fatal(err)
		}
		if err := f.h.cleanup(context.Background(), "j1", false); err == nil {
			t.Fatal("cleanup succeeded while candidate boot.bin was still live and boot-prev.bin was missing")
		}
		if _, err := os.Stat(filepath.Join(f.h.WorkDir, candidateState)); err != nil {
			t.Errorf("candidate.json removed despite failed restore: %v", err)
		}
	})

	t.Run("cleanup retry keeps syncing restored live boot file and ESP dir before deleting backups", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			failPath func(*candidateHost) string
			errMsg   string
		}{
			{
				name:     "live boot.bin sync fails after rename",
				failPath: func(h *candidateHost) string { return filepath.Join(h.M1N1Dir, "boot.bin") },
				errMsg:   "boot.bin sync EIO",
			},
			{
				name:     "ESP m1n1 directory sync fails after rename",
				failPath: func(h *candidateHost) string { return h.M1N1Dir },
				errMsg:   "m1n1 dir sync EIO",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newCandidateMac(t)
				if err := os.WriteFile(filepath.Join(f.h.M1N1Dir, bootCtxr), []byte("old boot-ctxr.bin"), 0o644); err != nil {
					t.Fatal(err)
				}
				a := candidateArgs(t, candidatePkg(t, "linux-asahi", "k"), candidatePkg(t, "aura", "b"))
				a.Sighting = true
				if _, err := f.h.stage(context.Background(), "j1", a); err != nil {
					t.Fatal(err)
				}
				target := tc.failPath(f.h)
				failSync := true
				syncCalls := 0
				f.h.Sync = func(p string) error {
					if p == target {
						syncCalls++
						if failSync {
							return errors.New(tc.errMsg)
						}
					}
					return syncFile(p)
				}

				// First cleanup renames the known-good image into place, then fails sync.
				if err := f.h.cleanup(context.Background(), "j1", false); err == nil || !strings.Contains(err.Error(), tc.errMsg) {
					t.Fatalf("first cleanup err = %v, want %q", err, tc.errMsg)
				}
				if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); string(got) != "old boot.bin" {
					t.Fatalf("boot.bin after first cleanup = %q, want old boot.bin", got)
				}
				if _, err := os.Stat(filepath.Join(f.h.WorkDir, candidateState)); err != nil {
					t.Fatalf("candidate.json removed before restore sync succeeded: %v", err)
				}
				for _, bak := range []string{bootBinPrev, bootCtxrPrev} {
					if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, bak)); err != nil {
						t.Fatalf("backup %s removed before restore sync succeeded: %v", bak, err)
					}
				}

				// Retry sees liveSHA == kgSHA and must still retry the failing sync
				// rather than removing candidate.json and backups early.
				callsAfterFirst := syncCalls
				if err := f.h.cleanup(context.Background(), "j1", false); err == nil || !strings.Contains(err.Error(), tc.errMsg) {
					t.Fatalf("retry cleanup err = %v, want %q", err, tc.errMsg)
				}
				if syncCalls <= callsAfterFirst {
					t.Fatalf("retry cleanup did not re-sync %s (%d -> %d)", target, callsAfterFirst, syncCalls)
				}
				if _, err := os.Stat(filepath.Join(f.h.WorkDir, candidateState)); err != nil {
					t.Fatalf("candidate.json removed on failed retry: %v", err)
				}
				for _, bak := range []string{bootBinPrev, bootCtxrPrev} {
					if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, bak)); err != nil {
						t.Fatalf("backup %s removed on failed retry: %v", bak, err)
					}
				}

				// Once sync recovers, cleanup completes and removes candidate.json and backups.
				failSync = false
				if err := f.h.cleanup(context.Background(), "j1", false); err != nil {
					t.Fatalf("cleanup after sync recovery failed: %v", err)
				}
				if _, err := os.Stat(filepath.Join(f.h.WorkDir, candidateState)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("candidate.json still present after recovery: %v", err)
				}
				for _, bak := range []string{bootBinPrev, bootCtxrPrev} {
					if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, bak)); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("backup %s still present after recovery: %v", bak, err)
					}
				}
				if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); string(got) != "old boot.bin" {
					t.Errorf("boot.bin = %q, want old boot.bin", got)
				}
				if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, bootCtxr)); string(got) != "old boot-ctxr.bin" {
					t.Errorf("boot-ctxr.bin = %q, want old boot-ctxr.bin", got)
				}
			})
		}
	})

	t.Run("legacy unhashed candidate record missing backup returns clear operator guidance in cleanup and leave", func(t *testing.T) {
		f := newCandidateMac(t)
		if err := os.MkdirAll(f.h.WorkDir, 0o755); err != nil {
			t.Fatal(err)
		}
		legacyRec, err := json.Marshal(candidateRecord{Job: "j-legacy", Set: "s1", BootLoader: true})
		if err != nil {
			t.Fatal(err)
		}
		statePath := filepath.Join(f.h.WorkDir, candidateState)
		if err := os.WriteFile(statePath, legacyRec, 0o600); err != nil {
			t.Fatal(err)
		}
		err = f.h.cleanup(context.Background(), "j-legacy", false)
		if err == nil || !strings.Contains(err.Error(), "legacy candidate.json") || !strings.Contains(err.Error(), statePath) {
			t.Fatalf("cleanup err = %v, want legacy candidate.json guidance referencing %s", err, statePath)
		}
		if _, err := os.Stat(statePath); err != nil {
			t.Errorf("legacy candidate.json removed despite missing backup: %v", err)
		}
		if got, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); string(got) != "old boot.bin" {
			t.Errorf("boot.bin modified: %q", got)
		}

		// lab-agent leave returns the same operator guidance and keeps candidate.json + live boot.bin intact.
		m := newLabMac(t)
		m1n1Dir := filepath.Join(m.u.root, "boot", "efi", "m1n1")
		if err := os.MkdirAll(m1n1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m1n1Dir, "boot.bin"), []byte("old boot.bin"), 0o644); err != nil {
			t.Fatal(err)
		}
		leaveStatePath := m.u.path(workDir, candidateState)
		if err := os.WriteFile(leaveStatePath, legacyRec, 0o600); err != nil {
			t.Fatal(err)
		}
		plan, err := leaveCleanup(leaveLayout{
			Config:     m.u.path(ConfigPath),
			LimineConf: m.lim.Conf,
			Stage:      m.lim.Stage,
			M1N1Dir:    m1n1Dir,
			WorkDir:    m.u.path(workDir),
		})
		if err != nil {
			t.Fatal(err)
		}
		err = plan.apply(false)
		if err == nil || !strings.Contains(err.Error(), "legacy candidate.json") || !strings.Contains(err.Error(), leaveStatePath) {
			t.Fatalf("leave apply err = %v, want legacy candidate.json guidance referencing %s", err, leaveStatePath)
		}
		if _, err := os.Stat(leaveStatePath); err != nil {
			t.Errorf("leave removed legacy candidate.json despite missing backup: %v", err)
		}
		if got, _ := os.ReadFile(filepath.Join(m1n1Dir, "boot.bin")); string(got) != "old boot.bin" {
			t.Errorf("leave modified boot.bin: %q", got)
		}
	})

	t.Run("leave shares hash-guarded restore for resurrected record with zero or one stale backup", func(t *testing.T) {
		_, savedRec := stageAndCleanup(t)
		for _, tc := range []struct {
			name         string
			liveBoot     string
			liveCtxr     string
			leaveOneBack bool
		}{
			{
				name:         "both backups gone and live matches known-good",
				liveBoot:     "old boot.bin",
				liveCtxr:     "old boot-ctxr.bin",
				leaveOneBack: false,
			},
			{
				name:         "one stale backup left over newer live image",
				liveBoot:     "newer boot.bin",
				liveCtxr:     "newer boot-ctxr.bin",
				leaveOneBack: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				m := newLabMac(t)
				m1n1Dir := filepath.Join(m.u.root, "boot", "efi", "m1n1")
				if err := os.MkdirAll(m1n1Dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(m1n1Dir, "boot.bin"), []byte(tc.liveBoot), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(m1n1Dir, bootCtxr), []byte(tc.liveCtxr), 0o644); err != nil {
					t.Fatal(err)
				}
				if tc.leaveOneBack {
					if err := os.WriteFile(filepath.Join(m1n1Dir, bootCtxrPrev), []byte("old boot-ctxr.bin"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				statePath := m.u.path(workDir, candidateState)
				if err := os.WriteFile(statePath, savedRec, 0o600); err != nil {
					t.Fatal(err)
				}
				plan, err := leaveCleanup(leaveLayout{
					Config:     m.u.path(ConfigPath),
					LimineConf: m.lim.Conf,
					Stage:      m.lim.Stage,
					M1N1Dir:    m1n1Dir,
					WorkDir:    m.u.path(workDir),
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := plan.apply(false); err != nil {
					t.Fatalf("leave apply: %v", err)
				}
				m.gone(t, workDir+"/"+candidateState)
				if got, _ := os.ReadFile(filepath.Join(m1n1Dir, "boot.bin")); string(got) != tc.liveBoot {
					t.Errorf("boot.bin = %q, want %q", got, tc.liveBoot)
				}
				if got, _ := os.ReadFile(filepath.Join(m1n1Dir, bootCtxr)); string(got) != tc.liveCtxr {
					t.Errorf("boot-ctxr.bin = %q, want %q", got, tc.liveCtxr)
				}
			})
		}
	})
}

func TestCleanupKernelReturnsListingAndRemovalErrors(t *testing.T) {
	t.Run("full cleanup returns stage directory listing error", func(t *testing.T) {
		isolateAgentHostGlobals(t)
		workDir := t.TempDir()
		notADir := filepath.Join(t.TempDir(), "stage-file")
		if err := os.WriteFile(notADir, []byte("not a directory"), 0o644); err != nil {
			t.Fatal(err)
		}
		writeKnownGoodForTest(t, workDir, notADir)
		fb := &fakeBootloader{}
		l := &Linux{
			WorkDir:    workDir,
			detectBoot: func() (bootloader, error) { return fb, nil },
			identity:   func() (string, string, string) { return "b1", "7.2.11-kg", "root=UUID=abcd" },
		}
		if err := l.cleanupKernel("", true); err == nil {
			t.Fatal("cleanupKernel(\"\", true) returned nil when stage directory could not be read")
		}
	})

	t.Run("full and single-job cleanup return staged job removal error", func(t *testing.T) {
		isolateAgentHostGlobals(t)
		workDir := t.TempDir()
		stage := filepath.Join(t.TempDir(), limineStageDir)
		writeKnownGoodForTest(t, workDir, stage)
		// Putting a regular file at <workDir>/jobs makes os.RemoveAll(l.jobDir(j))
		// fail with ENOTDIR even when tests run as root.
		if err := os.WriteFile(filepath.Join(workDir, "jobs"), []byte("not a directory"), 0o644); err != nil {
			t.Fatal(err)
		}
		fb := &fakeBootloader{}
		l := &Linux{
			WorkDir:    workDir,
			detectBoot: func() (bootloader, error) { return fb, nil },
			identity:   func() (string, string, string) { return "b1", "7.2.11-kg", "root=UUID=abcd" },
		}

		// Single-job cleanup propagates the removal error.
		if err := os.MkdirAll(filepath.Join(stage, "j-single"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := l.cleanupKernel("j-single", false); err == nil || !strings.Contains(err.Error(), "removing staged job j-single") {
			t.Fatalf("single-job cleanupKernel err = %v, want removing staged job j-single", err)
		}

		// Full cleanup propagates the removal error too.
		if err := os.MkdirAll(filepath.Join(stage, "j-full"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := l.cleanupKernel("", true); err == nil || !strings.Contains(err.Error(), "removing staged job j-full") {
			t.Fatalf("full cleanupKernel err = %v, want removing staged job j-full", err)
		}
	})
}

func TestListStageJobsAndSweepsIgnoreRegularFilesInStageDir(t *testing.T) {
	isolateAgentHostGlobals(t)
	workDir := t.TempDir()
	esp := t.TempDir()
	stage := filepath.Join(esp, limineStageDir)
	if err := os.MkdirAll(filepath.Join(stage, "j-stale"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "j-stale", "uki.efi"), []byte("stale uki"), 0o644); err != nil {
		t.Fatal(err)
	}
	setupPath := filepath.Join(stage, "macos-setup")
	replyPath := filepath.Join(stage, "macos-setup-reply")
	if err := os.WriteFile(setupPath, []byte("setup-token"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replyPath, []byte("reply-signature"), 0o644); err != nil {
		t.Fatal(err)
	}

	jobs, err := listStageJobs(stage)
	if err != nil {
		t.Fatalf("listStageJobs: %v", err)
	}
	if len(jobs) != 1 || jobs[0] != "j-stale" {
		t.Fatalf("listStageJobs = %v, want [j-stale]", jobs)
	}

	writeKnownGoodForTest(t, workDir, stage)
	fb := &fakeBootloader{}
	l := &Linux{
		WorkDir:    workDir,
		detectBoot: func() (bootloader, error) { return fb, nil },
		identity:   func() (string, string, string) { return "b1", "7.2.11-kg", "root=UUID=abcd" },
	}

	// Pre-stage sweep removes stale job dir and keeps macos-setup* files intact.
	l.sweepBeforeStage(fb, stage, "j-new", "", "root=UUID=abcd")
	if _, err := os.Stat(filepath.Join(stage, "j-stale")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("j-stale not removed by sweepBeforeStage: %v", err)
	}
	if got, err := os.ReadFile(setupPath); err != nil || string(got) != "setup-token" {
		t.Errorf("macos-setup changed after sweepBeforeStage: got=%q err=%v", got, err)
	}
	if got, err := os.ReadFile(replyPath); err != nil || string(got) != "reply-signature" {
		t.Errorf("macos-setup-reply changed after sweepBeforeStage: got=%q err=%v", got, err)
	}

	// Full cleanupKernel("", true) also leaves macos-setup* files untouched.
	if err := os.MkdirAll(filepath.Join(stage, "j-stale2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := l.cleanupKernel("", true); err != nil {
		t.Fatalf("cleanupKernel(\"\", true): %v", err)
	}
	if _, err := os.Stat(filepath.Join(stage, "j-stale2")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("j-stale2 not removed by cleanupKernel: %v", err)
	}
	if got, err := os.ReadFile(setupPath); err != nil || string(got) != "setup-token" {
		t.Errorf("macos-setup changed after cleanupKernel: got=%q err=%v", got, err)
	}
	if got, err := os.ReadFile(replyPath); err != nil || string(got) != "reply-signature" {
		t.Errorf("macos-setup-reply changed after cleanupKernel: got=%q err=%v", got, err)
	}
}
