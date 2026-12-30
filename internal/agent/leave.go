package agent

// A Volunteer leaves the lab with `sudo lab-agent leave`, or the Maintainers
// end their Mac's enrollment and lab-agent learns of it at its next check-in.
// Either way lab-agent stops any job (it ends incomplete), puts the Mac back
// on its own system, removes the lab's boot entries, units, autologin drop-in
// and device secret, and tells labd. The Audit log and Access level stay: they
// are the Volunteer's, and `log` still reads them afterwards.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
)

// leaveLayout is where the lab put things on a Mac, as paths, so the plan of
// what leaving removes can be made (and tested) without touching a real Mac.
type leaveLayout struct {
	Config                string                      // the agent config holding the device secret
	Units                 []string                    // the lab's systemd unit files (lab-agent, deadlines, session, lock)
	UnitNames             []string                    // the same units by name, to stop and disable
	DropIns               []string                    // the Lab-boot autologin drop-in, sysctl and watchdog files the lab wrote
	LimineConf            string                      // limine.conf with the lab's marked block ("" if the Mac boots GRUB)
	Stage                 string                      // where staged UKIs / entries live
	GrubDir               string                      // /boot/grub ("" if the Mac boots Limine)
	GrubEnv               string                      // the lab's one-shot env file on the ESP
	M1N1Dir               string                      // <esp>/m1n1 for restoring swapped candidate boot files
	WorkDir               string                      // the lab's records under it go; the Audit log and Access level stay
	Cmdline               string                      // running boot's kernel cmdline (to detect Candidate boot)
	KnownGoodWorkDir      string                      // work directory on Known-good (@) when booted on a Candidate
	DeleteCandidateSubvol func(context.Context) error // removes @lab-candidate when candidate.json is cleaned on Known-good
}

// leavePlan is what leaving does to a Mac.
type leavePlan struct {
	Remove                []string                    // files and directories deleted
	Disable               []string                    // systemd units stopped and disabled
	Rewrite               map[string]string           // path -> its new whole content (the file keeps everything that is not the lab's)
	ByHand                []string                    // what is left for the Volunteer to remove
	WorkDir               string                      // mounted root's work directory (where leaveMac wrote left.json)
	CandidateWorkDir      string                      // Known-good work directory holding candidate.json and directory lock
	M1N1Dir               string                      // <esp>/m1n1 when candidate boot loader restoration is required
	Cmdline               string                      // running boot's kernel cmdline
	DeleteCandidateSubvol func(context.Context) error // removes @lab-candidate when candidate.json is cleaned on Known-good
}

const (
	serialGettyDropIn = "/etc/systemd/system/serial-getty@ttySAC0.service.d/maclab.conf"
	sddmAutologinConf = "/etc/sddm.conf.d/zz-maclab-autologin.conf"
)

// labUnitNames and labUnitPaths are every systemd unit setup installs and
// enables, by name and by unit file, lab-agent.service first. Leaving and
// uninstall both take all of them out.
var (
	labUnitNames = []string{"lab-agent.service", labBootDeadlineUnitName, labBootSessionUnitName, labBootLockUnitName, guardTimerName, guardUnitName}
	labUnitPaths = []string{unitPath, labBootDeadlineUnitPath, labBootSessionUnitPath, labBootLockUnitPath, guardTimerPath, guardUnitPath}
)

// defaultLeaveLayout is the layout setup writes on a real Mac.
func defaultLeaveLayout() leaveLayout {
	l := leaveLayout{
		Config:    ConfigPath,
		Units:     slices.Clone(labUnitPaths),
		UnitNames: slices.Clone(labUnitNames),
		DropIns: []string{
			labBootAutologinPath, labBootAutologinLink,
			labBootGreetdConfigPath, labBootGreetdEnvPath, labBootGreetdDropInPath,
			sysctlPath, watchdogCfg, serialGettyDropIn, sddmAutologinConf,
		},
		Stage:   stageDir(),
		WorkDir: "/var/lib/maclab",
	}
	switch b, _ := detectBootloader(); b := b.(type) {
	case *limineLayout:
		l.LimineConf, l.Stage = b.Conf, b.Stage
	case *grubLayout:
		l.GrubDir, l.GrubEnv = b.Dir, b.EnvFile
	}
	if esp, err := findESP(); err == nil {
		l.M1N1Dir = filepath.Join(esp.Target, "m1n1")
	}
	return l
}

var reGrubHook = regexp.MustCompile(`(?s)\n?` + regexp.QuoteMeta(hookMarker) + `.*?# maclab: end\n?`)

// leaveCleanup plans what leaving removes from the Mac described by l,
// reading the current limine.conf / custom.cfg from disk. It changes nothing.
func leaveCleanup(l leaveLayout) (leavePlan, error) {
	p := leavePlan{Rewrite: map[string]string{}}
	remove := func(paths ...string) {
		for _, f := range paths {
			if _, err := os.Lstat(f); f != "" && err == nil {
				p.Remove = append(p.Remove, f)
			}
		}
	}
	p.Disable = append(p.Disable, l.UnitNames...)
	remove(l.Units...)
	remove(l.DropIns...)
	remove(l.Config, l.Stage)
	p.WorkDir = l.WorkDir
	p.M1N1Dir = l.M1N1Dir
	p.Cmdline = l.Cmdline
	p.DeleteCandidateSubvol = l.DeleteCandidateSubvol
	candWorkDir := l.WorkDir
	if IsCandidateBoot(l.Cmdline) {
		if l.KnownGoodWorkDir == "" {
			return p, errors.New("cannot leave from a candidate boot without Known-good work directory")
		}
		if fi, err := os.Stat(l.KnownGoodWorkDir); err != nil || !fi.IsDir() {
			return p, fmt.Errorf("cannot leave from a candidate boot: Known-good work directory %s is not accessible", l.KnownGoodWorkDir)
		}
		candWorkDir = l.KnownGoodWorkDir
	}
	p.CandidateWorkDir = candWorkDir
	if candWorkDir != "" {
		statePath := filepath.Join(candWorkDir, candidateState)
		if data, err := os.ReadFile(statePath); err == nil {
			var rec candidateRecord
			if uerr := json.Unmarshal(data, &rec); uerr != nil || rec.Job == "" {
				return p, fmt.Errorf("cannot leave while %s is unreadable or incomplete", statePath)
			}
			if rec.BootLoader && l.M1N1Dir == "" {
				return p, fmt.Errorf("cannot leave while candidate job %s has an active boot loader swap and ESP m1n1 directory is unknown", rec.Job)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return p, fmt.Errorf("reading %s: %w", statePath, err)
		}
	}
	if l.WorkDir != "" {
		remove(filepath.Join(l.WorkDir, "known-good.json"), filepath.Join(l.WorkDir, "known-good.json.prev"), filepath.Join(l.WorkDir, labBootDir),
			filepath.Join(l.WorkDir, attemptFile), filepath.Join(l.WorkDir, outcomeFile), filepath.Join(l.WorkDir, lockFile), filepath.Join(l.WorkDir, filepath.Base(prevPath)), filepath.Join(l.WorkDir, serverFile))
	}

	if l.LimineConf != "" {
		conf, err := os.ReadFile(l.LimineConf)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return p, err
		}
		if reMaclabBlock.Match(conf) {
			p.Rewrite[l.LimineConf] = strings.TrimRight(reMaclabBlock.ReplaceAllString(string(conf), "\n"), "\n") + "\n"
		}
	}
	if l.GrubDir != "" {
		custom := filepath.Join(l.GrubDir, "custom.cfg")
		b, err := os.ReadFile(custom)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return p, err
		}
		if reGrubHook.Match(b) {
			rest := reGrubHook.ReplaceAllString(string(b), "\n")
			if strings.TrimSpace(rest) == "" {
				remove(custom) // the lab made it
			} else {
				p.Rewrite[custom] = strings.TrimRight(rest, "\n") + "\n"
			}
		}
		remove(custom+".pre-maclab", filepath.Join(l.GrubDir, maclabCfg), l.GrubEnv)
	}
	p.ByHand = leftByHand(l.WorkDir)
	return p, nil
}

// leftByHand is what leaving does not remove, for the Volunteer to.
func leftByHand(workDir string) []string {
	if workDir == "" {
		workDir = "/var/lib/maclab"
	}
	return []string{
		"The lab-agent package: remove it with your package manager (or delete /usr/local/bin/lab-agent). It no longer runs, but the program is still installed.",
		"Your Audit log, " + filepath.Join(workDir, auditFile) + ", stays on your Mac for you to read with `sudo lab-agent log`.",
		"Your Availability window and your Access level, " + filepath.Join(workDir, windowFile) + " and " + filepath.Join(workDir, accessFile) + ", stay as you set them.",
		"One command removes the Audit log and those settings: `sudo lab-agent uninstall`.",
	}
}

// apply carries the plan out on this Mac. The units go first so nothing of
// the lab restarts. lab-agent's own is only disabled, never stopped: it may be
// the process running this, and it exits by itself once it has left.
// keepAgent leaves lab-agent's unit in place, for when labd has not yet been
// told: it tells labd at the next chance and then finishes leaving.
func (p leavePlan) apply(keepAgent bool) error {
	if IsCandidateBoot(p.Cmdline) {
		if p.CandidateWorkDir == "" {
			return errors.New("cannot leave from a candidate boot without Known-good work directory")
		}
		if fi, err := os.Stat(p.CandidateWorkDir); err != nil || !fi.IsDir() {
			return fmt.Errorf("cannot leave from a candidate boot: Known-good work directory %s is not accessible", p.CandidateWorkDir)
		}
	}
	if p.CandidateWorkDir != "" && exists(p.CandidateWorkDir) {
		unlock, err := lockCandidateDir(context.Background(), p.CandidateWorkDir)
		if err != nil {
			return err
		}
		defer unlock()
		// On a Candidate boot, persist left.json and any Candidate-boot Audit
		// entries onto Known-good (@) BEFORE attempting ESP restoration or
		// rebooting so that even if restoration fails (or after labd already
		// accepted the leave), Known-good enters Farewell on boot and retains
		// the Maintainer's Audit entries after @lab-candidate is deleted.
		if IsCandidateBoot(p.Cmdline) && p.WorkDir != "" && p.WorkDir != p.CandidateWorkDir {
			if err := mirrorLeaveStateToKnownGood(p.WorkDir, p.CandidateWorkDir); err != nil {
				return err
			}
		}
		// Derive the restore/cleanup decision strictly from the locked read of
		// candidate.json so a cleanup that completed before we took the lock
		// never causes an obsolete backup to overwrite a newer live image.
		statePath := filepath.Join(p.CandidateWorkDir, candidateState)
		data, err := os.ReadFile(statePath)
		hasState := false
		if err == nil {
			hasState = true
			var rec candidateRecord
			if uerr := json.Unmarshal(data, &rec); uerr != nil || rec.Job == "" {
				return fmt.Errorf("cannot leave while %s is unreadable or incomplete", statePath)
			}
			if rec.BootLoader {
				if p.M1N1Dir == "" {
					return fmt.Errorf("cannot leave while candidate job %s has an active boot loader swap and ESP m1n1 directory is unknown", rec.Job)
				}
				h := &candidateHost{M1N1Dir: p.M1N1Dir, WorkDir: p.CandidateWorkDir}
				if _, rerr := h.restoreBootLoaderRecord(rec); rerr != nil {
					return rerr
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("reading %s: %w", statePath, err)
		}
		// Always delete any @lab-candidate snapshot on Known-good leave (even
		// if an interrupted stage created the snapshot before writing candidate.json).
		if !IsCandidateBoot(p.Cmdline) && p.DeleteCandidateSubvol != nil {
			if derr := p.DeleteCandidateSubvol(context.Background()); derr != nil {
				return derr
			}
		}
		if hasState {
			if rerr := os.Remove(statePath); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				return rerr
			}
			if serr := syncFile(filepath.Dir(statePath)); serr != nil {
				return serr
			}
		}
	}
	for _, u := range p.Disable {
		if u != "lab-agent.service" {
			exec.Command("systemctl", "disable", "--now", u).Run()
		} else if !keepAgent {
			exec.Command("systemctl", "disable", u).Run()
		}
	}
	var errs []error
	for path, content := range p.Rewrite {
		if err := rewriteBootFile(path, content); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		// the boot entries still list the staged kernels: keep them
		return errors.Join(errs...)
	}
	for _, f := range p.Remove {
		if keepAgent && f == unitPath {
			continue
		}
		if err := os.RemoveAll(f); err != nil {
			errs = append(errs, err)
		} else if filepath.Base(f) == filepath.Base(labBootGreetdDropInPath) {
			// Remove greetd.service.d only if empty; sibling Omarchy drop-ins stay.
			os.Remove(filepath.Dir(f))
		}
	}
	exec.Command("systemctl", "daemon-reload").Run()
	syncDisks()
	return errors.Join(errs...)
}

// rewriteBootFile replaces a boot file the lab edited. limine.conf is written
// under the same locks Omarchy's Limine tools take.
func rewriteBootFile(path, content string) error {
	if unlock, err := lockBootPartition(time.Minute); err == nil {
		defer unlock()
	} else if strings.HasSuffix(path, "limine.conf") {
		return err
	}
	return writeSynced(path, []byte(content))
}

// mirrorLeaveStateToKnownGood durably copies left.json and appends any new
// Candidate-boot audit.log entries from srcWorkDir onto Known-good's dstWorkDir.
func mirrorLeaveStateToKnownGood(srcWorkDir, dstWorkDir string) error {
	if srcWorkDir == "" || dstWorkDir == "" || srcWorkDir == dstWorkDir {
		return nil
	}
	if err := mergeAuditLog(srcWorkDir, dstWorkDir); err != nil {
		return fmt.Errorf("merging Audit log onto Known-good: %w", err)
	}
	srcLeft := filepath.Join(srcWorkDir, leftFile)
	if _, lerr := os.Lstat(srcLeft); lerr == nil {
		dstLeft := filepath.Join(dstWorkDir, leftFile)
		if cerr := (&candidateHost{}).copyFileSync(srcLeft, dstLeft, leftFile); cerr != nil {
			return fmt.Errorf("recording departure on Known-good: %w", cerr)
		}
	} else if !errors.Is(lerr, os.ErrNotExist) {
		return fmt.Errorf("checking %s: %w", srcLeft, lerr)
	}
	return nil
}

// mergeAuditLog appends any JSON lines present in srcWorkDir/audit.log that
// are not already present in dstWorkDir/audit.log, preserving Known-good's
// existing Audit log while keeping entries written during a Candidate boot.
func mergeAuditLog(srcWorkDir, dstWorkDir string) error {
	srcPath := filepath.Join(srcWorkDir, auditFile)
	srcData, err := os.ReadFile(srcPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	dstPath := filepath.Join(dstWorkDir, auditFile)
	seen := map[string]bool{}
	var dstData []byte
	if d, err := os.ReadFile(dstPath); err == nil {
		dstData = d
		for line := range strings.SplitSeq(string(dstData), "\n") {
			if t := strings.TrimSpace(line); t != "" {
				seen[t] = true
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var toAppend []byte
	if len(dstData) > 0 && dstData[len(dstData)-1] != '\n' {
		toAppend = append(toAppend, '\n')
	}
	for line := range strings.SplitSeq(string(srcData), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		toAppend = append(toAppend, t...)
		toAppend = append(toAppend, '\n')
	}
	if len(toAppend) == 0 || (len(toAppend) == 1 && toAppend[0] == '\n') {
		return nil
	}
	if err := refuseSymlink(dstPath, auditFile); err != nil {
		return err
	}
	f, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(toAppend)
	if serr := f.Sync(); err == nil {
		err = serr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return syncFile(dstWorkDir)
}

type knownGoodLeaver interface {
	RecordLeaveOnKnownGood(workDir string, rec *left) error
}

// RecordLeaveOnKnownGood persists the departure record and Candidate-boot
// Audit log entries onto Known-good (@) before notifying labd or restoring the
// ESP, so Known-good always enters Farewell after reboot even if restoration fails.
func (l *Linux) RecordLeaveOnKnownGood(srcWorkDir string, rec *left) error {
	work := srcWorkDir
	if work == "" {
		work = l.WorkDir
	}
	if work == "" {
		work = "/var/lib/maclab"
	}
	root, err := findMount("/")
	if err != nil {
		return fmt.Errorf("locating root mount: %w", err)
	}
	if root.FSType != "btrfs" {
		return fmt.Errorf("/ is %s, not btrfs", root.FSType)
	}
	runCmd := func(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Env = env
		return combinedGroup(cmd)
	}
	h := &candidateHost{Run: runCmd, Top: "/run/maclab-candidate", RootSource: root.Source}
	umount, err := h.mountTop(context.Background())
	if err != nil {
		return fmt.Errorf("mounting Known-good root: %w", err)
	}
	defer umount()
	kgWorkDir := filepath.Join(h.Top, "@", strings.TrimPrefix(work, "/"))
	if fi, err := os.Stat(kgWorkDir); err != nil || !fi.IsDir() {
		return fmt.Errorf("Known-good work directory %s is not accessible", kgWorkDir)
	}
	unlock, err := lockCandidateDir(context.Background(), kgWorkDir)
	if err != nil {
		return err
	}
	defer unlock()
	if err := mergeAuditLog(work, kgWorkDir); err != nil {
		return fmt.Errorf("merging Audit log onto Known-good: %w", err)
	}
	return (&candidateHost{}).writeJSONAtomicSync(filepath.Join(kgWorkDir, leftFile), rec)
}

// LeaveLab removes the lab from this Mac (see leaveCleanup). keepAgent keeps
// lab-agent itself until labd has been told.
func (l *Linux) LeaveLab(keepAgent bool) error {
	if b, err := detectBootloader(); err == nil {
		b.disarm() // no lab entry may be left armed to boot
	}
	layout := defaultLeaveLayout()
	if l.WorkDir != "" {
		layout.WorkDir = l.WorkDir
	}
	_, _, cmdline := l.Identity()
	layout.Cmdline = cmdline
	runCmd := func(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Env = env
		return combinedGroup(cmd)
	}
	if IsCandidateBoot(cmdline) {
		root, err := findMount("/")
		if err != nil {
			return fmt.Errorf("leaving from candidate boot: locating root mount: %w", err)
		}
		if root.FSType != "btrfs" {
			return fmt.Errorf("leaving from candidate boot: / is %s, not btrfs", root.FSType)
		}
		h := &candidateHost{Run: runCmd, Top: "/run/maclab-candidate", RootSource: root.Source}
		umount, err := h.mountTop(context.Background())
		if err != nil {
			return fmt.Errorf("leaving from candidate boot: mounting Known-good root: %w", err)
		}
		defer umount()
		layout.KnownGoodWorkDir = filepath.Join(h.Top, "@", strings.TrimPrefix(layout.WorkDir, "/"))
	} else {
		layout.DeleteCandidateSubvol = func(ctx context.Context) error {
			root, err := findMount("/")
			if err != nil || root.FSType != "btrfs" {
				return err
			}
			h := &candidateHost{Run: runCmd, Top: "/run/maclab-candidate", RootSource: root.Source}
			umount, err := h.mountTop(ctx)
			if err != nil {
				return err
			}
			defer umount()
			if _, err := os.Stat(h.cand()); err == nil {
				return h.run(ctx, nil, "btrfs", "subvolume", "delete", h.cand())
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		}
	}
	p, err := leaveCleanup(layout)
	if err != nil {
		return err
	}
	return p.apply(keepAgent)
}

// LeaveLab removes the lab's boot entries from the simulated Mac.
func (s *Sim) LeaveLab(keepAgent bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.staged, s.armed = map[string]simEntry{}, ""
	return nil
}

// LeavingStagedEntries is how many lab boot entries the Sim still has staged.
func (s *Sim) LeavingStagedEntries() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.staged)
}

// ---- the record of a Mac that left ----

// leftFile is, under the work directory, the record that this Mac has left
// the lab. It holds what lab-agent needs to tell labd until labd has been
// told, then nothing secret. Setup removes it when the Mac enrolls again.
const leftFile = "left.json"

type left struct {
	Server string `json:"server"`
	// ServerCA and AllowPlainHTTP are agent.json's, for telling labd.
	ServerCA       string    `json:"server_ca,omitempty"`
	AllowPlainHTTP *bool     `json:"allow_plain_http,omitempty"`
	DeviceID       string    `json:"device_id"`
	Name           string    `json:"name"`
	Secret         string    `json:"secret,omitempty"` // until labd has been told
	EndedBy        string    `json:"ended_by,omitempty"`
	Time           time.Time `json:"time"`
	Told           bool      `json:"told"` // labd knows: the Maintainers ended it, or it has been told
}

func readLeft(workDir string) (*left, error) {
	b, err := os.ReadFile(filepath.Join(workDir, leftFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r left
	return &r, json.Unmarshal(b, &r)
}

func writeLeft(workDir string, r *left) error {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(r, "", "  ")
	tmp := filepath.Join(workDir, leftFile+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(workDir, leftFile))
}

type leaveReport int

const (
	leaveTold leaveReport = iota
	leaveUnreachable
	leaveRefused
)

// tellLabdResult tells labd this Mac has left, distinguishing any response
// from a reachable lab (4xx/5xx other than 401) from a genuine transport
// failure (network/DNS/timeout). A 401 counts as told.
func (r *left) tellLabdResult(ctx context.Context) (leaveReport, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cfg := &Config{Server: r.Server, ServerCA: r.ServerCA, AllowPlainHTTP: r.AllowPlainHTTP}
	err := postJSON(ctx, cfg.client(0), strings.TrimRight(r.Server, "/")+"/api/agent/left", r.Secret, struct{}{}, nil)
	if err == nil {
		return leaveTold, nil
	}
	var se *statusError
	if errors.As(err, &se) {
		if se.Code == http.StatusUnauthorized {
			return leaveTold, nil
		}
		return leaveRefused, err
	}
	return leaveUnreachable, err
}

// tellLabd tells labd this Mac has left. A refusal of the secret counts as
// told: labd no longer knows the Mac.
func (r *left) tellLabd(ctx context.Context) bool {
	res, _ := r.tellLabdResult(ctx)
	return res == leaveTold
}

// finishLeaving tells labd of a Mac that left, retrying every few seconds
// until it can, and then removes lab-agent itself. Nothing to do when this
// Mac has not left.
func finishLeaving(ctx context.Context, c Clock, workDir string, sys System, logf func(string, ...any)) error {
	cleanedLocal := false
	_, _, cmdline := sys.Identity()
	onCandidate := IsCandidateBoot(cmdline)
	for {
		r, err := readLeft(workDir)
		if err != nil || r == nil {
			return err
		}
		if onCandidate {
			if kg, ok := sys.(knownGoodLeaver); ok {
				if err := kg.RecordLeaveOnKnownGood(workDir, r); err != nil {
					return fmt.Errorf("recording departure on Known-good: %w", err)
				}
			}
		}
		if !r.Told {
			if !r.tellLabd(ctx) {
				if !cleanedLocal {
					// Perform local cleanup immediately while offline (keeping
					// lab-agent enabled and left.json intact so it can still
					// notify labd once the network returns).
					if lerr := sys.LeaveLab(true); lerr != nil {
						logf("leaving: local cleanup while offline: %v", lerr)
					} else {
						cleanedLocal = true
						if _, _, curCmd := sys.Identity(); IsLabBoot(curCmd) {
							if rerr := sys.Reboot(); rerr != nil {
								logf("leaving: rebooting off Lab boot: %v", rerr)
							}
						}
					}
				}
				logf("this Mac has left the lab; labd has not been told yet, trying again")
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-c.After(5 * time.Second):
				}
				continue
			}
			r.Told, r.Secret = true, ""
			if err := writeLeft(workDir, r); err != nil {
				return err
			}
			if onCandidate {
				if kg, ok := sys.(knownGoodLeaver); ok {
					_ = kg.RecordLeaveOnKnownGood(workDir, r)
				}
			}
		}
		if err := sys.LeaveLab(false); err != nil {
			return err
		}
		if IsLabBoot(cmdline) {
			return sys.Reboot()
		}
		return nil
	}
}

// leaveMac does everything leaving does on the Mac itself: the record that it
// left, telling labd if it can, removing the lab, and the way back to the
// Mac's own system from a Lab boot. rec.Told says labd already knows.
func leaveMac(ctx context.Context, cfg *Config, sys System, rec *left) error {
	_, _, cmdline := sys.Identity()
	onCandidate := IsCandidateBoot(cmdline)
	if onCandidate {
		if kg, ok := sys.(knownGoodLeaver); ok {
			if err := kg.RecordLeaveOnKnownGood(cfg.workDir(), rec); err != nil {
				return fmt.Errorf("lab-agent could not record that this Mac left on Known-good: %w", err)
			}
		}
	}
	if err := writeLeft(cfg.workDir(), rec); err != nil {
		return fmt.Errorf("lab-agent could not record that this Mac left: %w", err)
	}
	if !rec.Told && rec.tellLabd(ctx) {
		rec.Told, rec.Secret = true, ""
		writeLeft(cfg.workDir(), rec)
		if onCandidate {
			if kg, ok := sys.(knownGoodLeaver); ok {
				_ = kg.RecordLeaveOnKnownGood(cfg.workDir(), rec)
			}
		}
	}
	err := sys.LeaveLab(!rec.Told)
	if err == nil {
		if IsLabBoot(cmdline) {
			err = sys.Reboot()
		}
	}
	return err
}

// leaveCmd is `leave --yes`: the Volunteer leaving the lab at once.
func leaveCmd(ctx context.Context, cfg *Config, sys System, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("leave needs your confirmation, and there is no terminal to ask on: run `sudo lab-agent leave --yes` to leave the lab")
	}
	if len(args) != 1 || args[0] != "--yes" {
		return errors.New("usage: leave [--yes]")
	}
	if macIsLabOwned(ctx, cfg) {
		return errors.New("a Lab-owned Mac has no Volunteer to leave: the Maintainers end its enrollment")
	}
	rec := &left{Server: cfg.Server, ServerCA: cfg.ServerCA, AllowPlainHTTP: cfg.AllowPlainHTTP, DeviceID: cfg.DeviceID, Name: cfg.Name, Secret: cfg.Secret, Time: cfg.clock().Now()}
	err := leaveMac(ctx, cfg, sys, rec)
	fmt.Fprintf(out, "%s has left the lab: any job stopped, the lab's boot entries, units and device secret are removed, and the Mac boots its own system.\n", cfg.Name)
	if !rec.Told {
		fmt.Fprintln(out, "labd could not be reached; lab-agent tells it as soon as it can, and finishes leaving then.")
	}
	fmt.Fprintln(out, "What stays on this Mac, yours to remove:")
	for _, s := range leftByHand(cfg.workDir()) {
		fmt.Fprintf(out, "  - %s\n", s)
	}
	return err
}

// macIsLabOwned is whether this Mac is Lab-owned, as labd says now or, when it
// can't be reached, as setup recorded.
func macIsLabOwned(ctx context.Context, cfg *Config) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var live api.AgentEnrollment
	if err := getJSON(ctx, cfg.client(0), strings.TrimRight(cfg.Server, "/")+"/api/agent/enrollment", cfg.Secret, &live); err == nil {
		return live.Kind == api.KindLabOwned
	}
	return cfg.Enrollment.Kind == api.KindLabOwned
}

// ---- the Maintainers ending the enrollment ----

// endedBy is the Maintainer named by labd's answer to a Mac whose enrollment
// they ended.
func endedBy(err error) (string, bool) {
	var se *statusError
	if errors.As(err, &se) && se.Code == http.StatusUnauthorized && se.Header.Get(api.EndedHeader) != "" {
		return se.Header.Get(api.EndedHeader), true
	}
	return "", false
}

// enrollmentEnded is lab-agent learning that Maintainer by ended this Mac's
// enrollment: it records it in the Audit log first, tells the Volunteer on
// the desktop (labd has told their ntfy topic), and leaves as the Volunteer
// would. It runs once.
func (a *Agent) enrollmentEnded(by string) {
	a.endedOnce.Do(func() {
		a.log.Printf("%s ended this Mac's enrollment", by)
		a.halt(errLeft)
		e := api.AuditEntry{Time: a.clock().Now(), Maintainer: by, Action: "ended this Mac's enrollment in the lab; lab-agent removed the lab from this Mac"}
		if err := appendAudit(a.workDir(), e); err != nil {
			a.log.Printf("Audit log: %v", err)
		}
		desktopNotice(a.sys, a.cfg.GUIUser, fmt.Sprintf("%s ended this Mac's enrollment in the lab. lab-agent is removing the lab from it; `sudo lab-agent log` records it.", by))
		rec := &left{Server: a.cfg.Server, ServerCA: a.cfg.ServerCA, AllowPlainHTTP: a.cfg.AllowPlainHTTP, DeviceID: a.cfg.DeviceID, Name: a.cfg.Name, EndedBy: by, Time: a.clock().Now(), Told: true}
		if err := leaveMac(a.life, a.cfg, a.sys, rec); err != nil {
			a.log.Printf("leaving: %v", err)
		}
		a.stop()
	})
}

// errLeft is why lab-agent stops what a Mac that left was running.
var errLeft = errors.New("this Mac left the lab")

// halt stops every command lab-agent is running.
func (a *Agent) halt(cause error) {
	a.mu.Lock()
	var all []runningCmd
	for _, r := range a.running {
		all = append(all, r)
	}
	a.mu.Unlock()
	for _, r := range all {
		r.stop(cause)
	}
}

// watchLeft sees the Volunteer leave (`lab-agent leave` runs in its own
// process), stops the lab's work and sees the leaving through.
func (a *Agent) watchLeft(ctx context.Context) {
	tick := a.clock().NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C():
		}
		if r, err := readLeft(a.workDir()); err != nil || r == nil {
			continue
		}
		a.hasLeft.Store(true)
		a.halt(errLeft)
		if err := finishLeaving(ctx, a.clock(), a.workDir(), a.sys, a.log.Printf); err != nil && ctx.Err() == nil {
			a.log.Printf("leaving: %v", err)
		}
		a.stop()
		return
	}
}

// Farewell is what lab-agent does when it starts on a Mac that has left but
// has not yet told labd: tell it, then finish leaving.
func Farewell(ctx context.Context, workDir string, sys System, logf func(string, ...any)) error {
	return finishLeaving(ctx, WallClock, workDir, sys, logf)
}

// HasLeft is whether the Mac has left the lab.
func HasLeft(workDir string) bool {
	r, err := readLeft(workDir)
	return err == nil && r != nil
}

// desktopNotice shows the Volunteer a notice on their desktop.
func desktopNotice(sys System, guiUser, text string) {
	if n, ok := sys.(interface{ Notify(string) }); ok {
		n.Notify(text)
		return
	}
	u, env, err := guiEnv(guiUser, 0)
	if err != nil {
		return
	}
	exec.Command("runuser", append([]string{"-u", u.Username, "--", "env"}, append(env, "notify-send", "-u", "critical", "Omarchy Mac Lab", text)...)...).Run()
}
