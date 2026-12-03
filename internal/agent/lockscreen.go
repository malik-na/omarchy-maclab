package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
)

// A Volunteer's Mac never loses its lock screen to the lab. Tests need a
// logged-in Wayland session for the GUI user, not an unlocked screen, so a
// Lab boot logs the GUI user in and locks the session at once. The autologin
// is decided per boot from the command line and lives under /run, so any boot
// of the Volunteer's own entry (a deadline fallback, a power cut) can't have it.

// SDDM reads /etc/sddm.conf.d, never /run/sddm.conf.d, so the drop-in is
// reached through a link in /etc. On any other boot the link dangles, and SDDM
// lists its config files with QDir::Files, which skips dangling links.

// AutologinDropIn is the SDDM drop-in a Lab boot gets.
type AutologinDropIn struct {
	Path    string // under /run, so it never outlives the boot
	Link    string // where SDDM reads it: a link to Path, named to sort after Omarchy's own
	Content string
}

const (
	labBootAutologinPath      = "/run/sddm.conf.d/zz-maclab-lab-boot-autologin.conf"
	labBootAutologinLink      = "/etc/sddm.conf.d/zz-maclab-lab-boot-autologin.conf"
	greetdConfigPath          = "/etc/greetd/config.toml"
	greetdSessionCommand      = "/usr/share/omarchy/default/splash/login-session"
	displayManagerServiceLink = "/etc/systemd/system/display-manager.service"
	labBootGreetdConfigPath   = "/run/maclab-lab-boot-greetd.toml"
	labBootGreetdEnvPath      = "/run/maclab-lab-boot-greetd.env"
	labBootGreetdDropInPath   = "/etc/systemd/system/greetd.service.d/zz-maclab-lab-boot.conf"
)

type displayManager int

const (
	dmSDDM displayManager = iota
	dmGreetd
)

// detectDisplayManager decides whether this Mac boots SDDM or greetd.
// display-manager.service is authoritative because Macs upgraded from SDDM to
// greetd still carry leftover files under /etc/sddm.conf.d/.
func detectDisplayManager(dmLinkTarget string, hasGreetdConfig bool) displayManager {
	switch filepath.Base(dmLinkTarget) {
	case "greetd.service":
		return dmGreetd
	case "sddm.service":
		return dmSDDM
	}
	if hasGreetdConfig {
		return dmGreetd
	}
	return dmSDDM
}

func currentDisplayManager() displayManager {
	target, _ := os.Readlink(displayManagerServiceLink)
	return detectDisplayManager(target, exists(greetdConfigPath))
}

func needsLabBootAutologin(cmdline, kind, guiUser string, encrypted bool) bool {
	return IsLabBoot(cmdline) && kind == api.KindVolunteer && guiUser != "" && validLinuxUser(guiUser) && !encrypted
}

// labBootAutologin is the SDDM drop-in a boot needs, if any: only a Lab boot
// of a Volunteer's unencrypted Mac with a GUI user. A Lab-owned Mac keeps its
// permanent autologin, and an encrypted Mac keeps the one Omarchy's installer
// set (the disk password prompt is its auth boundary).
func labBootAutologin(cmdline, kind, guiUser string, encrypted bool) (AutologinDropIn, bool) {
	if !needsLabBootAutologin(cmdline, kind, guiUser, encrypted) {
		return AutologinDropIn{}, false
	}
	return AutologinDropIn{Path: labBootAutologinPath, Link: labBootAutologinLink, Content: fmt.Sprintf(
		"# maclab: this is a Lab boot, so the GUI user is logged in (and locked at once). Gone with the boot.\n[Autologin]\nUser=%s\nSession=%s\nRelogin=false\n",
		guiUser, desktopSession())}, true
}

func greetdSessionCmd(has func(string) bool) (string, error) {
	if has(greetdSessionCommand) {
		return greetdSessionCommand, nil
	}
	return "", fmt.Errorf("greetd Lab-boot autologin needs %s", greetdSessionCommand)
}

// parseTOMLTableName parses a TOML table ([name]) or array-of-tables ([[name]])
// header line, unquoting basic ("...") or literal ('...') table names and
// ignoring trailing comments outside quotes.
func parseTOMLTableName(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "[") {
		return "", false
	}
	inSingle, inDouble, escaped := false, false, false
	end := len(trimmed)
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		switch {
		case escaped:
			escaped = false
		case inDouble && c == '\\':
			escaped = true
		case !inSingle && c == '"':
			inDouble = !inDouble
		case !inDouble && c == '\'':
			inSingle = !inSingle
		case !inSingle && !inDouble && c == '#':
			end = i
		}
		if end != len(trimmed) {
			break
		}
	}
	hdr := strings.TrimSpace(trimmed[:end])
	if strings.HasPrefix(hdr, "[[") && strings.HasSuffix(hdr, "]]") {
		return strings.TrimSpace(hdr[2 : len(hdr)-2]), true
	}
	if !strings.HasPrefix(hdr, "[") || !strings.HasSuffix(hdr, "]") {
		return "", false
	}
	inner := strings.TrimSpace(hdr[1 : len(hdr)-1])
	if len(inner) >= 2 && inner[0] == '"' && inner[len(inner)-1] == '"' {
		if u, err := strconv.Unquote(inner); err == nil {
			inner = u
		}
	} else if len(inner) >= 2 && inner[0] == '\'' && inner[len(inner)-1] == '\'' {
		inner = inner[1 : len(inner)-1]
	}
	return inner, true
}

// greetdLabBootConfig takes the Mac's /etc/greetd/config.toml and returns a
// per-boot config that keeps its terminal, general and default_session settings
// while replacing or appending [initial_session] to log guiUser in once on this
// Lab boot.
func greetdLabBootConfig(baseConfig, guiUser, sessionCmd string) string {
	var kept []string
	skip := false
	for _, line := range strings.Split(strings.ReplaceAll(baseConfig, "\r\n", "\n"), "\n") {
		if name, ok := parseTOMLTableName(line); ok {
			skip = name == "initial_session"
		}
		if !skip {
			kept = append(kept, line)
		}
	}
	base := strings.TrimRight(strings.Join(kept, "\n"), "\n")
	if base != "" {
		base += "\n\n"
	}
	return base + fmt.Sprintf(
		"# maclab: this is a Lab boot, so the GUI user is logged in (and locked at once). Gone with the boot.\n[initial_session]\ncommand = %s\nuser = %s\n",
		strconv.Quote(sessionCmd), strconv.Quote(guiUser),
	)
}

func greetdLabBootEnv(configPath string) string {
	return fmt.Sprintf("MACLAB_GREETD_ARGS=\"--config %s\"\n", configPath)
}

// labBootGreetdDropIn lets greetd start with the per-boot config under /run on
// a Lab boot of an unencrypted Volunteer's Mac. On any other boot the /run env
// file is absent, $MACLAB_GREETD_ARGS is empty, and greetd starts normally with
// /etc/greetd/config.toml.
// Note: Arch/Omarchy's upstream greetd.service uses `ExecStart=greetd` with no
// arguments; overriding ExecStart here passes no extra flags when the /run env
// file is absent.
func labBootGreetdDropIn() string {
	return "# maclab: on a Lab boot of a Volunteer's Mac, start greetd with the per-boot config under /run.\n[Service]\nEnvironmentFile=-" + labBootGreetdEnvPath + "\nExecStart=\nExecStart=greetd $MACLAB_GREETD_ARGS\n"
}

func ensureGreetdDropIn(dropInPath string, reload func() error) (bool, error) {
	want := labBootGreetdDropIn()
	if have, err := os.ReadFile(dropInPath); err == nil && string(have) == want {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(dropInPath), 0o755); err != nil {
		return false, err
	}
	if err := writeAtomic(dropInPath, []byte(want)); err != nil {
		return false, err
	}
	if reload != nil {
		if err := reload(); err != nil {
			return true, err
		}
	}
	return true, nil
}

func writeGreetdLabBoot(baseConfigPath, runConfigPath, runEnvPath, guiUser, sessionCmd string) error {
	base, err := os.ReadFile(baseConfigPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", baseConfigPath, err)
	}
	cfgText := greetdLabBootConfig(string(base), guiUser, sessionCmd)
	if err := os.MkdirAll(filepath.Dir(runConfigPath), 0o755); err != nil {
		return err
	}
	if err := writeAtomic(runConfigPath, []byte(cfgText)); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(runEnvPath), 0o755); err != nil {
		os.Remove(runConfigPath)
		return err
	}
	if err := writeAtomic(runEnvPath, []byte(greetdLabBootEnv(runConfigPath))); err != nil {
		os.Remove(runConfigPath) // no half-done autologin: the lock unit keys off runEnvPath
		return err
	}
	return nil
}

func labBootAutologinActive() bool {
	return labBootAutologinActiveAt(labBootAutologinPath, labBootGreetdEnvPath)
}

func labBootAutologinActiveAt(paths ...string) bool {
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// lockCommand is Omarchy's own lock: Quickshell's omarchy-system-lock on
// current Omarchy, hyprlock on older ones.
func lockCommand(has func(name string) bool) ([]string, bool) {
	for _, name := range []string{"omarchy-system-lock", "hyprlock"} {
		if has(name) {
			return []string{name}, true
		}
	}
	return nil, false
}

const (
	labBootSessionUnitName = "maclab-lab-boot-session.service"
	labBootSessionUnitPath = "/etc/systemd/system/" + labBootSessionUnitName
	labBootLockUnitName    = "maclab-lab-boot-lock.service"
	labBootLockUnitPath    = "/etc/systemd/system/" + labBootLockUnitName
)

// labBootSessionUnit writes the autologin drop-in, before the display manager starts.
func labBootSessionUnit() string {
	return `[Unit]
Description=Omarchy Mac Lab: log the GUI user in on a Lab boot of a Volunteer's Mac
DefaultDependencies=no
After=local-fs.target
Before=sddm.service greetd.service display-manager.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=` + binPath + ` lab-boot-session

[Install]
WantedBy=sysinit.target
`
}

// labBootLockUnit locks the session the drop-in logged in.
func labBootLockUnit() string {
	return `[Unit]
Description=Omarchy Mac Lab: lock the GUI user's session on a Lab boot of a Volunteer's Mac
After=display-manager.service

[Service]
ExecStart=` + binPath + ` lab-boot-lock

[Install]
WantedBy=graphical.target
`
}

func desktopSession() string {
	if b, err := os.ReadFile("/var/lib/sddm/state.conf"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "Session="); ok && v != "" {
				return filepath.Base(strings.TrimSpace(v))
			}
		}
	}
	return "hyprland-uwsm.desktop"
}

// rootEncrypted is whether the root filesystem sits on a LUKS device. When it
// can't tell, it says yes: the lab then adds no autologin.
func rootEncrypted() bool {
	src, err := exec.Command("findmnt", "-no", "SOURCE", "/").Output()
	if err != nil {
		return true
	}
	dev, _, _ := strings.Cut(strings.TrimSpace(string(src)), "[")
	out, err := exec.Command("lsblk", "-srno", "TYPE", dev).Output()
	return err != nil || strings.Contains(string(out), "crypt")
}

// WriteLabBootAutologin is the unit before the display manager: on a Lab boot
// of an unencrypted Volunteer's Mac it writes the per-boot autologin config
// under /run (for greetd or SDDM).
func WriteLabBootAutologin(cfg *Config, say func(string, ...any)) error {
	b, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return err
	}
	return writeLabBootAutologin(string(b), cfg, rootEncrypted(), currentDisplayManager(), exists, labBootAutologinPaths{
		greetdBaseConfig: greetdConfigPath,
		greetdRunConfig:  labBootGreetdConfigPath,
		greetdRunEnv:     labBootGreetdEnvPath,
		greetdDropIn:     labBootGreetdDropInPath,
		sddmRunPath:      labBootAutologinPath,
		sddmLinkPath:     labBootAutologinLink,
	}, func() error {
		out, err := exec.Command("systemctl", "daemon-reload").CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemctl daemon-reload: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}, say)
}

type labBootAutologinPaths struct {
	greetdBaseConfig string
	greetdRunConfig  string
	greetdRunEnv     string
	greetdDropIn     string
	sddmRunPath      string
	sddmLinkPath     string
}

func writeLabBootAutologin(cmdline string, cfg *Config, encrypted bool, dm displayManager, hasFile func(string) bool, p labBootAutologinPaths, reload func() error, say func(string, ...any)) error {
	if !IsLabBoot(cmdline) {
		return nil
	}
	if !needsLabBootAutologin(cmdline, cfg.Enrollment.Kind, cfg.GUIUser, encrypted) {
		say("Lab boot with no autologin drop-in (not an unencrypted Volunteer's Mac with a valid GUI user)")
		return nil
	}
	if dm == dmGreetd {
		sessionCmd, err := greetdSessionCmd(hasFile)
		if err != nil {
			return err
		}
		if _, err := ensureGreetdDropIn(p.greetdDropIn, reload); err != nil {
			return err
		}
		if err := writeGreetdLabBoot(p.greetdBaseConfig, p.greetdRunConfig, p.greetdRunEnv, cfg.GUIUser, sessionCmd); err != nil {
			return err
		}
		say("Lab boot: %s (via %s) logs in as %s with greetd, locked at once", p.greetdRunConfig, p.greetdRunEnv, cfg.GUIUser)
		return nil
	}
	d, ok := labBootAutologin(cmdline, cfg.Enrollment.Kind, cfg.GUIUser, encrypted)
	if !ok {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p.sddmRunPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p.sddmRunPath, []byte(d.Content), 0o644); err != nil {
		return err
	}
	if err := linkDropIn(p.sddmLinkPath, p.sddmRunPath); err != nil {
		os.Remove(p.sddmRunPath) // no half-done autologin: the lock unit keys off this file
		return err
	}
	say("Lab boot: %s (via %s) logs in as %s, locked at once", p.sddmRunPath, p.sddmLinkPath, cfg.GUIUser)
	return nil
}

// linkDropIn makes link a symlink to target, replacing whatever is at link.
// Anything else there would be read by SDDM on every boot, not just this one.
func linkDropIn(link, target string) error {
	if got, err := os.Readlink(link); err == nil && got == target {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Symlink(target, link)
}

// labBootLockedPath is the lock unit's note of how locking went: "locked", or
// "failed: <why>". The tests of a job wait for it.
const labBootLockedPath = "/run/maclab-lab-boot-lock"

// lockHoldTime is how long the lock process must stay up to count as locked.
const lockHoldTime = 5 * time.Second

// LockLabBootSession locks the GUI user's session once the drop-in has logged
// it in, and notes the result in labBootLockedPath. A session it can't lock is
// terminated: a Lab boot never leaves a Volunteer's session unlocked. A boot
// without the drop-in has nothing to lock.
func LockLabBootSession(cfg *Config, say func(string, ...any)) error {
	if !labBootAutologinActive() {
		return nil
	}
	err := lockSession(cfg.GUIUser, say)
	if err == nil {
		return nil // locked (with hyprlock, and lifted again by the Volunteer)
	}
	say("%v: terminating the session", err)
	os.WriteFile(labBootLockedPath, []byte("failed: "+err.Error()), 0o644)
	exec.Command("loginctl", "terminate-user", cfg.GUIUser).Run()
	return err
}

// lockSession runs the lock as user and returns once it is up
// (omarchy-system-lock) or when the Volunteer unlocks (hyprlock), or with an
// error if the lock did not come up.
func lockSession(user string, say func(string, ...any)) error {
	argv, ok := lockCommand(func(n string) bool { _, err := exec.LookPath(n); return err == nil })
	if !ok {
		return fmt.Errorf("neither omarchy-system-lock nor hyprlock is installed")
	}
	u, genv, err := guiEnv(user, 2*time.Minute)
	if err != nil {
		return err
	}
	asUser := func(args ...string) *exec.Cmd {
		return exec.Command("runuser", append([]string{"-u", u.Username, "--", "env"}, append(genv, args...)...)...)
	}
	if argv[0] == "omarchy-system-lock" {
		// It asks Omarchy's shell to lock and returns at once, so the shell,
		// not the process, says whether the lock is up. omarchy-shell refuses
		// to run without the session's OMARCHY_PATH, which genv lacks.
		inSession := func(args ...string) *exec.Cmd {
			out, _ := asUser("systemctl", "--user", "show-environment").Output()
			return asUser(append([]string{"OMARCHY_PATH=" + omarchyPath(out)}, args...)...)
		}
		err := confirmShellLock(func() { inSession(argv...).Run() }, func() (shellLock, error) {
			out, err := inSession("omarchy-shell", "lock", "status").Output()
			if err != nil {
				return shellLock{}, err
			}
			return parseShellLock(out)
		}, shellLockWait, time.Second)
		if err != nil {
			return err
		}
		say("locked %s's session with %s", u.Username, argv[0])
		return os.WriteFile(labBootLockedPath, []byte("locked"), 0o644)
	}
	cmd := asUser(argv...)
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		return fmt.Errorf("%s exited at once: %v", argv[0], err)
	case <-time.After(lockHoldTime):
	}
	say("locked %s's session with %s", u.Username, argv[0])
	os.WriteFile(labBootLockedPath, []byte("locked"), 0o644)
	<-exited // the lock stays up until the Volunteer unlocks
	return nil
}

// shellLockWait bounds how long Omarchy's shell gets to come up and confirm
// the lock once the session exists.
const shellLockWait = 30 * time.Second

// shellLock is what `omarchy-shell lock status` reports.
type shellLock struct {
	Locked    bool   `json:"locked"`    // also true once a lock is only requested
	Requested bool   `json:"requested"` // the shell has started locking
	Secure    bool   `json:"secure"`    // the compositor confirmed every output is covered
	LastEvent string `json:"lastEvent"`
}

// omarchyPath is OMARCHY_PATH from the user manager's environment (`systemctl
// --user show-environment`, where uwsm puts the session's), else where
// Omarchy installs itself.
func omarchyPath(showEnv []byte) string {
	for _, l := range strings.Split(string(showEnv), "\n") {
		if v, ok := strings.CutPrefix(l, "OMARCHY_PATH="); ok && v != "" {
			return v
		}
	}
	return "/usr/share/omarchy"
}

func parseShellLock(b []byte) (shellLock, error) {
	var s shellLock
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("omarchy-shell lock status: %w", err)
	}
	return s, nil
}

// confirmShellLock asks for the lock until the shell has started locking, and
// returns once the compositor has secured it. A shell that is not up yet
// fails status; asking again while a lock is underway is left out, since the
// shell takes a second request while locked as a sleep request.
func confirmShellLock(request func(), status func() (shellLock, error), wait, every time.Duration) error {
	deadline := time.Now().Add(wait)
	var last string
	for {
		s, err := status()
		switch {
		case err == nil && s.Secure:
			return nil
		case err != nil:
			last = err.Error()
		default:
			last = "not secured, last event " + s.LastEvent
			if !s.Locked && !s.Requested {
				request()
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("Omarchy's shell did not confirm the lock within %s (%s)", wait, last)
		}
		time.Sleep(every)
	}
}

// labBootLockWait bounds how long a job's tests wait for the lock.
const labBootLockWait = 3 * time.Minute

// awaitLabBootLock holds a job's tests back on a Lab boot that logged the GUI
// user in, until the session is locked. If the lock can't be confirmed in
// time, the session is terminated and the job fails.
func (l *Linux) awaitLabBootLock(ctx context.Context) error {
	if !labBootAutologinActive() {
		return nil
	}
	return l.awaitLock(ctx, labBootLockedPath, labBootLockWait)
}

// awaitLock is awaitLabBootLock's wait, reading the lock unit's note at
// locked for up to wait.
func (l *Linux) awaitLock(ctx context.Context, locked string, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		b, _ := os.ReadFile(locked)
		switch got := string(b); {
		case got == "locked":
			return nil
		case strings.HasPrefix(got, "failed"):
			return fmt.Errorf("the Volunteer's session could not be locked (%s); no test ran on it", got)
		case time.Now().After(deadline):
			tool(nil, nil, "loginctl", "terminate-user", l.GUIUser)
			return fmt.Errorf("the Volunteer's session was not locked within %s; it was terminated and no test ran on it", wait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
