package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
	t.Run("removes unowned lab leftovers and preserves live and non-lab files", func(t *testing.T) {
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

		leftovers := []string{
			bootBinPrev,
			bootBinStaged,
			bootCtxrPrev,
			bootCtxrStaged,
			".boot-ctxr-candidate.bin.111.new",
			".boot-prev.bin.222.new",
			".boot.bin.333.new",
		}
		for _, name := range leftovers {
			if err := os.WriteFile(filepath.Join(m1n1Dir, name), []byte("leftover"), 0o644); err != nil {
				t.Fatal(err)
			}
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

		if err := sweepUnownedM1N1Leftovers(workDir, m1n1Dir, ""); err != nil {
			t.Fatalf("sweepUnownedM1N1Leftovers: %v", err)
		}

		for _, name := range leftovers {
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

	t.Run("preserves files when candidate.json is active or corrupt, lock is held, or booted on candidate", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			cmdline string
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
				name: "corrupt candidate.json",
				setup: func(t *testing.T, workDir string) func() {
					if err := os.WriteFile(filepath.Join(workDir, candidateState), []byte("{corrupt"), 0o600); err != nil {
						t.Fatal(err)
					}
					return func() {}
				},
			},
			{
				name: "candidate lock held",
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
				m1n1Dir := filepath.Join(t.TempDir(), "m1n1")
				if err := os.MkdirAll(m1n1Dir, 0o755); err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{bootBinPrev, bootCtxrPrev, ".boot-ctxr-candidate.bin.1.new"} {
					if err := os.WriteFile(filepath.Join(m1n1Dir, name), []byte("keep"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				cleanup := tc.setup(t, workDir)
				defer cleanup()

				if err := sweepUnownedM1N1Leftovers(workDir, m1n1Dir, tc.cmdline); err != nil {
					t.Fatalf("sweepUnownedM1N1Leftovers: %v", err)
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
		m1n1Dir := filepath.Join(t.TempDir(), "m1n1")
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

		if err := sweepUnownedM1N1Leftovers(workDir, m1n1Dir, ""); err != nil {
			t.Fatalf("sweepUnownedM1N1Leftovers: %v", err)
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

func TestSweepStaleStagedJobsPreservesActiveCurrentAndNonLabUKIs(t *testing.T) {
	esp := t.TempDir()
	stage := filepath.Join(esp, limineStageDir)
	efiLinux := filepath.Join(esp, "EFI", "Linux")
	workDir := t.TempDir()
	if err := os.MkdirAll(efiLinux, 0o755); err != nil {
		t.Fatal(err)
	}
	nonLabUKI := filepath.Join(efiLinux, "omarchy_linux-aurora.efi")
	if err := os.WriteFile(nonLabUKI, []byte("distro-uki"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, j := range []string{"j-stale-1", "j-stale-2", "j-current", "j-cand", "j-next"} {
		d := filepath.Join(stage, j)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "uki.efi"), []byte("uki"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(candidateRecord{Job: "j-cand", Set: "s1"})
	if err := os.WriteFile(filepath.Join(workDir, candidateState), b, 0o600); err != nil {
		t.Fatal(err)
	}

	l := &Linux{WorkDir: workDir}
	if changed := l.sweepStaleStagedJobs(nil, stage, "j-next", "j-current", ""); !changed {
		t.Fatal("sweepStaleStagedJobs reported no changes, want true")
	}

	for _, gone := range []string{"j-stale-1", "j-stale-2"} {
		if _, err := os.Stat(filepath.Join(stage, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stale stage dir %s still exists: %v", gone, err)
		}
	}
	for _, keep := range []string{"j-current", "j-cand", "j-next"} {
		if _, err := os.Stat(filepath.Join(stage, keep)); err != nil {
			t.Errorf("protected stage dir %s was removed: %v", keep, err)
		}
	}
	if got, err := os.ReadFile(nonLabUKI); err != nil || string(got) != "distro-uki" {
		t.Errorf("non-lab UKI altered: %q, %v", got, err)
	}
}

func TestSweepStaleStagedJobsPreservesAllWhenCandidateStateCorrupt(t *testing.T) {
	stage := t.TempDir()
	workDir := t.TempDir()
	stale := filepath.Join(stage, "j-old")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, candidateState), []byte("not-json"), 0o600); err != nil {
		t.Fatal(err)
	}

	l := &Linux{WorkDir: workDir}
	if changed := l.sweepStaleStagedJobs(nil, stage, "j-new", "", ""); changed {
		t.Fatal("sweepStaleStagedJobs modified stage dir despite corrupt candidate.json")
	}
	if _, err := os.Stat(stale); err != nil {
		t.Errorf("stage dir removed despite corrupt candidate.json: %v", err)
	}
}

func TestSweepStaleStagedJobsPreservesCandidateBootWithoutStateFile(t *testing.T) {
	t.Run("preserves tagged candidate job when booted on candidate", func(t *testing.T) {
		stage := t.TempDir()
		workDir := t.TempDir()
		for _, j := range []string{"j-stale", "j-cand"} {
			if err := os.MkdirAll(filepath.Join(stage, j), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		l := &Linux{WorkDir: workDir}
		cmdline := "root=UUID=abcd rootflags=subvol=@lab-candidate maclab.job=j-cand"
		if changed := l.sweepStaleStagedJobs(nil, stage, "", "", cmdline); !changed {
			t.Fatal("sweepStaleStagedJobs reported no changes, want stale job removed")
		}
		if _, err := os.Stat(filepath.Join(stage, "j-stale")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stale stage dir remained: %v", err)
		}
		if _, err := os.Stat(filepath.Join(stage, "j-cand")); err != nil {
			t.Errorf("candidate stage dir removed despite candidate boot cmdline: %v", err)
		}
	})

	t.Run("preserves all stage dirs when booted on untagged candidate", func(t *testing.T) {
		stage := t.TempDir()
		workDir := t.TempDir()
		stale := filepath.Join(stage, "j-old")
		if err := os.MkdirAll(stale, 0o755); err != nil {
			t.Fatal(err)
		}
		l := &Linux{WorkDir: workDir}
		cmdline := "root=UUID=abcd rootflags=subvol=/@lab-candidate"
		if changed := l.sweepStaleStagedJobs(nil, stage, "j-new", "", cmdline); changed {
			t.Fatal("sweepStaleStagedJobs modified stage dir despite untagged candidate boot")
		}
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

	t.Run("candidate.json WorkDir sync failure keeps backups until cleanup clears state", func(t *testing.T) {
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
}

func TestCleanupKernelAllSweepsM1N1AndPreservesActiveCandidate(t *testing.T) {
	esp := t.TempDir()
	stage := filepath.Join(esp, limineStageDir)
	m1n1Dir := filepath.Join(esp, "m1n1")
	efiLinux := filepath.Join(esp, "EFI", "Linux")
	workDir := t.TempDir()
	for _, d := range []string{stage, m1n1Dir, efiLinux} {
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
	if err := os.WriteFile(filepath.Join(m1n1Dir, bootCtxr), []byte("live boot-ctxr.bin"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{bootBinPrev, bootCtxrPrev, ".boot-ctxr-candidate.bin.999.new"} {
		if err := os.WriteFile(filepath.Join(m1n1Dir, name), []byte("leftover"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, j := range []string{"j-stale", "j-cand", "j-current"} {
		d := filepath.Join(stage, j)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "uki.efi"), []byte("uki"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// With active candidate.json, sweepStaleStagedJobs preserves j-cand and j-current,
	// and sweepUnownedM1N1Leftovers preserves m1n1 leftovers.
	b, _ := json.Marshal(candidateRecord{Job: "j-cand", Set: "s1", BootLoader: true, BootCtxr: true})
	if err := os.WriteFile(filepath.Join(workDir, candidateState), b, 0o600); err != nil {
		t.Fatal(err)
	}
	l := &Linux{WorkDir: workDir}
	l.sweepStaleStagedJobs(nil, stage, "", "j-current", "")
	if err := sweepUnownedM1N1Leftovers(workDir, m1n1Dir, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(stage, "j-stale")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stale stage dir remained: %v", err)
	}
	for _, keep := range []string{"j-cand", "j-current"} {
		if _, err := os.Stat(filepath.Join(stage, keep)); err != nil {
			t.Errorf("protected stage dir %s removed: %v", keep, err)
		}
	}
	if _, err := os.Stat(filepath.Join(m1n1Dir, bootBinPrev)); err != nil {
		t.Errorf("active candidate's %s removed: %v", bootBinPrev, err)
	}

	// Once candidate.json is gone, unowned m1n1 leftovers are swept while live files and non-lab UKIs stay.
	if err := os.Remove(filepath.Join(workDir, candidateState)); err != nil {
		t.Fatal(err)
	}
	if err := sweepUnownedM1N1Leftovers(workDir, m1n1Dir, ""); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{bootBinPrev, bootCtxrPrev, ".boot-ctxr-candidate.bin.999.new"} {
		if _, err := os.Stat(filepath.Join(m1n1Dir, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unowned m1n1 leftover %s remained: %v", gone, err)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(m1n1Dir, "boot.bin")); string(got) != "live boot.bin" {
		t.Errorf("live boot.bin altered: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(m1n1Dir, bootCtxr)); string(got) != "live boot-ctxr.bin" {
		t.Errorf("live boot-ctxr.bin altered: %q", got)
	}
	if got, _ := os.ReadFile(nonLabUKI); string(got) != "distro-uki" {
		t.Errorf("non-lab UKI altered: %q", got)
	}
}
