package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	osuser "os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/labhttp"
)

const (
	ConfigPath  = "/etc/maclab/agent.json"
	binPath     = "/usr/local/bin/lab-agent"
	unitPath    = "/etc/systemd/system/lab-agent.service"
	sysctlPath  = "/etc/sysctl.d/90-maclab.conf"
	watchdogCfg = "/etc/systemd/system.conf.d/90-maclab-watchdog.conf"
	journalCfg  = "/etc/systemd/journald.conf.d/90-maclab.conf"
	workDir     = "/var/lib/maclab"
	serverFile  = "server" // non-secret Lab address marker under workDir, readable without root
	gettyDropIn = "/etc/systemd/system/serial-getty@ttySAC0.service.d/maclab.conf"
	sddmConf    = "/etc/sddm.conf.d/zz-maclab-autologin.conf"
	stayAwake   = ".local/state/omarchy/indicators/stay-awake" // in the GUI user's home
	// What setup found already on, in workDir, so uninstall leaves it on.
	gettyWasEnabled = "serial-getty.pre-maclab"
	stayAwakeWasOn  = "stay-awake.pre-maclab"
	// Whom setup turned stay-awake on for, in workDir, so uninstall turns it
	// off with or without autologin.
	stayAwakeUser = "stay-awake.maclab"
)

const unit = `[Unit]
Description=Omarchy Mac Lab: the agent
Wants=network-online.target
After=network-online.target

[Service]
ExecStartPre=-/var/lib/maclab/lab-agent-prev guard --start
ExecStart=/usr/local/bin/lab-agent run
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
`

type SetupOptions struct {
	Server    string
	Token     string
	GUIUser   string
	Autologin bool // log GUIUser into the desktop on boot; implies StayAwake
	StayAwake bool // turn GUIUser's idle lock and screensaver off
	// VolatileJournal leaves journald alone; preflight then warns that a
	// failed lab boot's journal is lost.
	VolatileJournal bool
	// CAFile is a PEM file of CA certificates for labd's https certificate,
	// kept in agent.json; empty keeps what it holds. AllowPlainHTTP allows an
	// http:// labd on another machine on purpose. Setup always records it,
	// so a Mac set up again chooses again (see transport.go).
	CAFile         string
	AllowPlainHTTP bool
	// AcceptTerms is the owner's acceptance of the lab's terms given
	// beforehand, for a run without a terminal: their sha256. Without it,
	// setup shows the terms on TTY (nil: the controlling terminal) and the
	// owner types yes, before setup changes anything.
	AcceptTerms string
	// PromptTTY opens /dev/tty even when AcceptTerms is set (used by `lab lend`
	// so moving from another lab can still ask once on the terminal).
	PromptTTY bool
	// NoQR omits the ntfy topic QR code at the end of a Volunteer setup.
	NoQR bool
	// SignIn is the desktop user's Machine key signature over labd's lend
	// challenge, sent atomically on enrollment.
	SignIn *api.SignInProof
	// WaitPID holds off lab-agent's first check-in until the caller's process
	// exits (used by `lab lend --and-test` so baseline reboots cannot interrupt
	// `lab test`).
	WaitPID int
	// ExpectedSHA256, when set by `lab lend`, causes setup to read its own
	// running binary once, verify its SHA-256 against ExpectedSHA256 before
	// making any changes, and install those exact bytes without reopening a
	// user-controlled path.
	ExpectedSHA256 string
	verifiedSelf   []byte
	TTY            io.ReadWriter
	// Mac is the Mac to set up; nil is this one.
	Mac SetupMac
	Log func(format string, args ...any)
}

var reLinuxUsername = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

func validLinuxUser(name string) bool {
	return reLinuxUsername.MatchString(name)
}

// resolveDesktopUser resolves and validates the desktop account on the
// privileged side: explicit GUIUser if given, otherwise the invoking non-root
// account from SUDO_UID (fallback SUDO_USER). Rejects malformed usernames or
// root so caller-controlled environment variables can never inject systemd
// directives.
func resolveDesktopUser(explicit string) (string, error) {
	if explicit != "" {
		if !validLinuxUser(explicit) {
			return "", fmt.Errorf("invalid --gui-user %q", explicit)
		}
		if runtime.GOOS == "linux" {
			u, err := osuser.Lookup(explicit)
			if err != nil {
				return "", fmt.Errorf("--gui-user %q: %w", explicit, err)
			}
			if u.Uid == "0" {
				return "", errors.New("--gui-user must not be root")
			}
		}
		return explicit, nil
	}
	if runtime.GOOS != "linux" {
		return "", nil
	}
	if suid := strings.TrimSpace(os.Getenv("SUDO_UID")); suid != "" && suid != "0" {
		if u, err := osuser.LookupId(suid); err == nil && u.Uid != "0" && validLinuxUser(u.Username) {
			return u.Username, nil
		}
	}
	if suser := strings.TrimSpace(os.Getenv("SUDO_USER")); suser != "" && suser != "root" && validLinuxUser(suser) {
		if u, err := osuser.Lookup(suser); err == nil && u.Uid != "0" {
			return u.Username, nil
		}
	}
	return "", nil
}

const maxSelfBinaryBytes = 128 << 20

// readVerifiedSelf reads the currently executing binary once (via /proc/self/exe
// on Linux) and checks its SHA-256 against expectedHex when non-empty.
func readVerifiedSelf(expectedHex string) ([]byte, error) {
	path := "/proc/self/exe"
	if runtime.GOOS != "linux" {
		var err error
		if path, err = os.Executable(); err != nil {
			return nil, err
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSelfBinaryBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxSelfBinaryBytes {
		return nil, fmt.Errorf("lab-agent binary exceeds %d bytes", maxSelfBinaryBytes)
	}
	if expectedHex != "" {
		sum := sha256.Sum256(b)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(expectedHex)) {
			return nil, errors.New("running lab-agent binary does not match the verified signature digest; nothing was changed")
		}
	}
	return b, nil
}

// Setup makes this Mac a lab device. With a token it is the Join command:
// the pre-checks, the terms, leaving another lab and the enrollment come
// first (see join.go), and nothing on the Mac changes before the terms are
// accepted. Every step is idempotent, and every file it changes outside the
// lab's own paths is backed up first.
func Setup(ctx context.Context, o SetupOptions) error {
	if o.Log == nil {
		o.Log = func(string, ...any) {}
	}
	say := o.Log
	realLinux := o.Mac == nil
	if o.ExpectedSHA256 != "" && realLinux {
		verified, err := readVerifiedSelf(o.ExpectedSHA256)
		if err != nil {
			return err
		}
		o.verifiedSelf = verified
	}
	if o.GUIUser != "" {
		if realLinux {
			guiUser, err := resolveDesktopUser(o.GUIUser)
			if err != nil {
				return err
			}
			o.GUIUser = guiUser
		} else if !validLinuxUser(o.GUIUser) {
			return fmt.Errorf("invalid --gui-user %q", o.GUIUser)
		}
	}
	m := o.Mac
	if m == nil {
		m = &Linux{WorkDir: workDir, GUIUser: o.GUIUser}
	}
	_, work := m.Home()
	f := m.JoinFacts(o.Token)
	if o.Token == "" && f.EUID != 0 {
		return fmt.Errorf("setup must run as root")
	}

	cfg := f.Enrolled
	// For tokenless maintenance on an existing enrollment, preserve the
	// recorded desktop account unless --gui-user was passed explicitly.
	if o.GUIUser == "" {
		switch {
		case o.Token == "" && cfg != nil && cfg.GUIUser != "":
			o.GUIUser = cfg.GUIUser
		case realLinux:
			guiUser, err := resolveDesktopUser("")
			if err != nil {
				return err
			}
			o.GUIUser = guiUser
		}
		if lx, ok := m.(*Linux); ok {
			lx.GUIUser = o.GUIUser
		}
	}
	if err := refuseMoveInSetup(cfg, o.Token, o.Server); err != nil {
		return err
	}
	if o.Token != "" && o.Server == "" {
		return fmt.Errorf("--token needs --server")
	}
	// How this Mac reaches labd, settled before anything is sent to it.
	server := o.Server
	if server == "" && cfg != nil {
		server = cfg.Server
	}
	var caPEM []byte
	if o.CAFile != "" {
		b, err := labhttp.ReadCAFile(o.CAFile)
		if err != nil {
			return err
		}
		caPEM = b
	} else if cfg != nil && (o.Server == "" || sameLab(o.Server, cfg.Server)) {
		caPEM = []byte(cfg.ServerCA)
	}
	if server != "" {
		if err := labhttp.CheckServer(server, o.AllowPlainHTTP); err != nil {
			return fmt.Errorf("%w\n(setup records this choice in agent.json; a Mac that used plain http before needs --allow-plain-http to keep it)", err)
		}
	}
	// The owner answers on the terminal, never on stdin, which may carry the
	// token. Acceptance given beforehand is a run without one, unless
	// PromptTTY requests /dev/tty (for asking before leaving another lab).
	tty := newTerminal(o.TTY)
	if o.TTY == nil && o.Token != "" && (o.AcceptTerms == "" || o.PromptTTY) {
		if t := openTTY(); t != nil {
			defer t.Close()
			tty = newTerminal(t)
		}
	}
	if o.Token != "" {
		joined, err := join(ctx, o, m, f, labhttp.Policy{CAPEM: caPEM, AllowPlainHTTP: o.AllowPlainHTTP}, tty)
		if err != nil {
			return err
		}
		cfg = joined
	}
	if cfg == nil {
		return fmt.Errorf("not enrolled: pass --server and --token")
	}
	applyServer(cfg, caPEM, o.AllowPlainHTTP)
	if cfg.Enrollment.IsVolunteer() {
		if err := refuseOnVolunteer(o.Autologin, o.StayAwake); err != nil {
			return err
		}
	}
	if err := m.SetUp(ctx, o, cfg); err != nil {
		return err
	}
	if o.Token != "" && cfg.Enrollment.IsVolunteer() {
		if !o.NoQR {
			var code strings.Builder
			if err := printTopicQR(&code, cfg.Enrollment.Subscribe()); err != nil {
				return err
			}
			say("%s", code.String())
		}
		sayWindow(work, cfg, say)
	}
	// Only now is the activation key no longer needed: a setup that stopped
	// anywhere before here can run again with the same token and enroll with
	// the same key, until lab-agent's first check-in uses the token up.
	activationDone(work)
	return nil
}

// Home is where a Mac keeps agent.json and the lab's work directory.
func (l *Linux) Home() (configPath, work string) {
	if l.WorkDir != "" {
		return ConfigPath, l.WorkDir
	}
	return ConfigPath, workDir
}

// JoinFacts reads this Mac for the Join command's pre-checks. It changes
// nothing: files are read, findmnt and the PATH are asked, and the
// lab-agent installed, when it is another program, is asked its number.
func (l *Linux) JoinFacts(token string) JoinFacts {
	_, work := l.Home()
	f := JoinFacts{OS: runtime.GOOS, EUID: os.Geteuid(), SudoUID: os.Getenv("SUDO_UID")}
	if c := readTrim("/proc/device-tree/compatible"); c != "" {
		f.Compatible = strings.Split(c, "\x00")
	}
	home := ""
	if u, err := osuser.Lookup(os.Getenv("SUDO_USER")); err == nil {
		home = u.HomeDir
	}
	f.NotOmarchy = notOmarchy("/", home)
	if cfg, err := LoadConfig(ConfigPath); err == nil {
		f.Enrolled = cfg
	}
	f.Resuming = resuming(work, token)
	f.Installed = installedVersion()
	_, _, f.Cmdline = l.Identity()
	if f.OS != "linux" {
		return f
	}
	b, err := detectBootloader()
	if err != nil {
		f.Bootloader = []string{"it was not found (" + err.Error() + ")"}
	} else {
		root, _ := findMount("/")
		boot, _ := findMount("/boot")
		_, grub := b.(*grubLayout)
		f.Passphrase = encryptedRoot("/", root.Source, boot.Source, grub)
		f.Bootloader = bootloaderStops(b)
	}
	f.Missing = missingTools(b)
	var known string
	if kg, err := l.knownGood(); err == nil {
		known = kg.Kernel
	}
	f.Space = stageRoom(b, known)
	f.Snapshot = l.SnapshotEligible()
	f.OnBattery = onBattery("/sys/class/power_supply")
	return f
}

// bootloaderStops is why b cannot restart the Mac unattended, read before
// setup changes anything. What setup itself puts right is no reason to stop
// before it.
func bootloaderStops(b bootloader) []string {
	var stops, problems []string
	switch l := b.(type) {
	case *limineLayout:
		if why := l.enrollment("/etc/default/limine"); why != "" {
			stops = append(stops, why)
		}
		problems = l.problems()
	case *grubLayout:
		problems = l.hookProblems()
	}
	for _, why := range problems {
		if !strings.Contains(why, "run lab-agent setup") {
			stops = append(stops, why)
		}
	}
	return stops
}

// LeaveOther leaves the lab cfg names as `lab-agent leave` does, that lab
// told first. Its lab-agent is stopped before anything is removed, so that
// it arms no boot entry and removes nothing behind setup.
func (l *Linux) LeaveOther(ctx context.Context, cfg *Config) error {
	if insideAgentUnit() {
		return errors.New("run the Join command in a terminal on the Mac or over SSH, not through the other lab: leaving stops its lab-agent, which would end this command. Nothing was changed")
	}
	return leaveOtherLab(ctx, cfg, func() error {
		if exists(unitPath) {
			if err := run("systemctl", "stop", "lab-agent.service"); err != nil {
				return fmt.Errorf("that lab was told this Mac left, but its lab-agent did not stop: %w. Finish with `sudo lab-agent leave`, then run the Join command again", err)
			}
		}
		return l.LeaveLab(false)
	})
}

// SetUp makes the changes that turn this Mac into a lab device enrolled as
// cfg: the one-shot boot, the known-good kernel, the watchdog, the journal,
// agent.json and the lab's units.
func (l *Linux) SetUp(ctx context.Context, o SetupOptions, cfg *Config) error {
	say := o.Log
	if err := l.SnapshotEligible(); err != nil {
		say("NOT ELIGIBLE for Installed runs: @ cannot be snapshotted, so it could not be rolled back (%v)", err)
	} else {
		say("@ can be snapshotted: eligible for Installed runs")
	}

	b, err := detectBootloader()
	if err != nil {
		return err
	}
	if hard, _ := unattended(b); len(hard) > 0 {
		return fmt.Errorf("this Mac cannot reboot unattended; fix this and run setup again:\n  - %s", strings.Join(hard, "\n  - "))
	}
	if err := ensureWorkDir(l.WorkDir); err != nil {
		return err
	}
	switch g := b.(type) {
	case *grubLayout:
		say("bootloader: GRUB in %s, one-shot flag in %s (ESP %s)", g.Dir, g.EnvFile, g.ESP.UUID)
		if err := g.installHook(); err != nil {
			return fmt.Errorf("install one-shot hook: %w", err)
		}
		say("installed one-shot hook in %s/custom.cfg (backup: custom.cfg.pre-maclab)", g.Dir)
	case *limineLayout:
		say("bootloader: Limine (%s), menu %s, one-shot via LoaderEntryOneShot", g.Loader, g.Conf)
		if g.VarFile != "" {
			say("U-Boot keeps EFI variables in RAM; the lab persists them to %s (backup: %s.pre-maclab)", g.VarFile, filepath.Base(g.VarFile))
		}
		if err := g.install(); err != nil {
			return fmt.Errorf("prepare Limine staging: %w", err)
		}
		say("test kernels are staged as UKIs in %s and listed at the end of %s", g.Stage, filepath.Base(g.Conf))
	}

	_, kernel, cmdline := l.Identity()
	if tag := jobTag(cmdline); tag != "" {
		return fmt.Errorf("running a lab kernel (job %s); reboot into your normal kernel before setup", tag)
	}
	if err := recordKnownGood(l, b, kernel, cmdline); err != nil {
		return err
	}
	say("known-good kernel: %s", kernel)
	if _, ok := b.(*grubLayout); ok && stageDir() != defaultStage {
		say("test kernels are staged in %s (/boot is short on space)", stageDir())
	}

	if err := writeAtomic(sysctlPath, []byte("# maclab: reboot 10s after a panic instead of hanging\nkernel.panic = 10\n")); err != nil {
		return err
	}
	exec.Command("sysctl", "-q", "-p", sysctlPath).Run()
	say("kernel.panic = 10")

	if _, err := os.Stat("/dev/watchdog0"); err == nil {
		os.MkdirAll(filepath.Dir(watchdogCfg), 0o755)
		conf := "# maclab: the hardware watchdog resets the Mac if systemd stops responding\n[Manager]\nRuntimeWatchdogSec=30s\nRebootWatchdogSec=2min\n"
		if err := writeAtomic(watchdogCfg, []byte(conf)); err != nil {
			return err
		}
		exec.Command("systemctl", "daemon-reexec").Run()
		say("hardware watchdog armed via systemd (30s)")
	} else {
		say("no /dev/watchdog0: hangs after boot need out-of-band reset or a human")
	}

	if move, err := persistJournal("/", o.VolatileJournal); err != nil {
		say("journal: %v", err)
	} else if move {
		if err := moveJournal(); err != nil {
			return fmt.Errorf("journal: %w (running setup again retries it)", err)
		}
		say("journal: kept on disk across reboots (labd reads a failed lab boot's journal)")
	}

	if err := serialGetty(o.GUIUser); err != nil {
		say("serial console shell: %v", err)
	} else {
		say("serial console shell on ttySAC0 (lab shell reaches it through the controller Mac)")
	}
	if o.StayAwake || o.Autologin {
		if o.GUIUser == "" {
			return fmt.Errorf("--stay-awake and --autologin need --gui-user")
		}
		if err := keepAwake(o.GUIUser); err != nil {
			return fmt.Errorf("stay-awake: %w", err)
		}
		say("idle lock and screensaver off for %s (Omarchy stay-awake)", o.GUIUser)
	}
	if o.Autologin {
		if err := autologin(o.GUIUser); err != nil {
			return fmt.Errorf("autologin: %w", err)
		}
		say("desktop autologin for %s", o.GUIUser)
	}

	verifiedSelf := o.verifiedSelf
	if len(verifiedSelf) == 0 && o.ExpectedSHA256 != "" {
		var err error
		if verifiedSelf, err = readVerifiedSelf(o.ExpectedSHA256); err != nil {
			return err
		}
	}
	if o.GUIUser != "" {
		cfg.GUIUser = o.GUIUser
	}
	// Publish (or clear) the wait-for-test gate BEFORE writing agent.json so
	// an existing lab-agent restarting in that window sees the gate as soon as
	// it reads the new DeviceID and cannot check in before `lab test` ends.
	if o.WaitPID > 0 {
		uid := -1
		if s := os.Getenv("SUDO_UID"); s != "" {
			if n, err := strconv.Atoi(s); err == nil {
				uid = n
			}
		}
		if err := recordWaitPID(waitPIDFile, cfg.DeviceID, o.WaitPID, uid, time.Now()); err != nil {
			return err
		}
	} else {
		clearOtherDeviceWaitPID(waitPIDFile, cfg.DeviceID)
	}
	if err := cfg.Save(ConfigPath); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(l.WorkDir, leftFile)); err != nil && !os.IsNotExist(err) { // enrolling again after leaving
		return err
	}

	if err := installBinary(verifiedSelf); err != nil {
		return err
	}
	if err := writeAtomic(unitPath, []byte(unit)); err != nil {
		return err
	}
	if err := writeAtomic(labBootDeadlineUnitPath, []byte(labBootDeadlineUnit())); err != nil {
		return err
	}
	if err := writeAtomic(labBootSessionUnitPath, []byte(labBootSessionUnit())); err != nil {
		return err
	}
	if _, err := ensureGreetdDropIn(labBootGreetdDropInPath, nil); err != nil {
		return err
	}
	if err := writeAtomic(labBootLockUnitPath, []byte(labBootLockUnit())); err != nil {
		return err
	}
	if err := writeAtomic(guardUnitPath, []byte(guardUnit)); err != nil {
		return err
	}
	if err := writeAtomic(guardTimerPath, []byte(guardTimer)); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, append([]string{"enable"}, labUnitNames...), {"restart", "lab-agent.service"}} {
		if out, err := exec.Command("systemctl", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	// Write the non-secret server marker only after systemd has enabled and
	// started lab-agent.service, so an interrupted setup never blocks retry.
	if err := writeAtomic(filepath.Join(l.WorkDir, serverFile), []byte(strings.TrimRight(cfg.Server, "/")+"\n")); err != nil {
		return err
	}
	say("lab-agent.service enabled and running")
	say("%s and %s enabled: a Lab boot of a Volunteer's Mac logs the GUI user in, locked at once", labBootSessionUnitName, labBootLockUnitName)
	say("%s enabled: a Lab boot that misses its deadline reboots to the known-good kernel", labBootDeadlineUnitName)

	p, w := l.Preflight()
	if len(p) > 0 {
		say("preflight problems:\n  - %s", strings.Join(p, "\n  - "))
	} else if cfg.Enrollment.IsVolunteer() {
		say("preflight OK. The lab runs this Mac's first check itself, in its first open window: it restarts twice.")
	} else {
		say("preflight OK. Next: `lab baseline %s` proves the one-shot boot before any test kernel runs.", cfg.Name)
	}
	if len(w) > 0 {
		say("preflight warnings:\n  - %s", strings.Join(w, "\n  - "))
	}
	return nil
}

// persistJournal turns journald's persistent storage on with a drop-in,
// unless leave is set or the journal is already kept on disk without one: the
// drop-in existing means setup made it. It says whether journald still has to
// take the drop-in up and move this boot's journal to disk: setup wrote it
// just now, or restarting journald failed in an earlier run.
func persistJournal(root string, leave bool) (bool, error) {
	if leave {
		return false, nil
	}
	p := filepath.Join(root, journalCfg)
	wrote := false
	if volatileJournal(root) != "" {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return false, err
		}
		conf := "# maclab: keep the journal on disk, so labd can read a failed lab boot's journal from the next boot\n[Journal]\nStorage=persistent\n"
		if err := os.WriteFile(p, []byte(conf), 0o644); err != nil {
			return false, err
		}
		if why := volatileJournal(root); why != "" {
			return false, fmt.Errorf("wrote %s, but the journal is still not kept on disk (%s)", journalCfg, why)
		}
		wrote = true
	}
	if _, err := os.Stat(p); err != nil {
		return false, nil // kept on disk without the lab's drop-in
	}
	return wrote || journalInRun(root), nil
}

// moveJournal has journald take up setup's drop-in and move this boot's
// journal from /run to /var/log/journal. The directory comes first, with
// systemd-tmpfiles' attributes: on btrfs its NOCOW flag then reaches every
// journal file created in it, the first one included.
func moveJournal() error {
	if err := os.MkdirAll("/var/log/journal", 0o755); err != nil {
		return err
	}
	exec.Command("systemd-tmpfiles", "--create", "--prefix", "/var/log/journal").Run()
	for _, c := range [][]string{{"systemctl", "restart", "systemd-journald"}, {"journalctl", "--flush"}} {
		if out, err := exec.Command(c[0], c[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %v: %s", strings.Join(c, " "), err, out)
		}
	}
	return nil
}

// RecordKnownGood re-records the known-good kernel after a promotion: the Mac
// must be running exactly kernel, outside a lab boot. The previous record is
// kept as known-good.json.prev.
func (l *Linux) RecordKnownGood(kernel string) error {
	_, running, cmdline := l.Identity()
	if err := recordable(kernel, running, cmdline); err != nil {
		return err
	}
	b, err := detectBootloader()
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(l.knownGoodPath()); err == nil {
		if err := os.WriteFile(l.knownGoodPath()+".prev", old, 0o644); err != nil {
			return err
		}
	}
	return recordKnownGood(l, b, kernel, cmdline)
}

// recordable says whether the running kernel may become known-good as kernel.
func recordable(kernel, running, cmdline string) error {
	switch {
	case kernel == "" || running != kernel:
		return fmt.Errorf("running %s, not %q: boot it before recording it as known-good", running, kernel)
	case jobTag(cmdline) != "":
		return fmt.Errorf("running a lab boot (job %s), not the installed entry", jobTag(cmdline))
	}
	return nil
}

func recordKnownGood(l *Linux, bl bootloader, kernel, cmdline string) error {
	kg, err := computeKnownGood(bl, kernel, cmdline)
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(kg, "", "  ")
	// replaced whole: preflight never reads half a record
	tmp := l.knownGoodPath() + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, l.knownGoodPath())
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// DescribeKnownGood shows what setup would record, without changing anything.
func DescribeKnownGood() (string, error) {
	bl, err := detectBootloader()
	if err != nil {
		return "", err
	}
	_, kernel, cmdline := (&Linux{}).Identity()
	kg, err := computeKnownGood(bl, kernel, cmdline)
	if err != nil {
		return "", err
	}
	b, _ := json.MarshalIndent(kg, "", "  ")
	return string(b), nil
}

func computeKnownGood(b bootloader, kernel, cmdline string) (*KnownGood, error) {
	if lim, ok := b.(*limineLayout); ok {
		return limineKnownGood(lim, kernel, cmdline)
	}
	g := b.(*grubLayout)
	var bootImage string
	for _, f := range strings.Fields(cmdline) {
		if v, ok := strings.CutPrefix(f, "BOOT_IMAGE="); ok {
			bootImage = v
		}
	}
	if bootImage == "" {
		return nil, fmt.Errorf("no BOOT_IMAGE= on the cmdline; cannot tell which kernel file is running")
	}
	img, m, err := locateGrubFile(bootImage)
	if err != nil {
		return nil, fmt.Errorf("running kernel image (GRUB %s): %w", bootImage, err)
	}
	// Prefer the initrd the running kernel's own GRUB entry loads.
	grubInitrd := entryInitrd(filepath.Join(g.Dir, "grub.cfg"), bootImage)
	if grubInitrd == "" {
		guess := filepath.Join(filepath.Dir(img), "initramfs-"+strings.TrimPrefix(filepath.Base(img), "vmlinuz-")+".img")
		if _, err := os.Stat(guess); err != nil {
			return nil, fmt.Errorf("cannot find the initramfs for %s: no GRUB entry boots it and %s does not exist", img, guess)
		}
		grubInitrd = g.grubPath(guess)
	}
	for _, p := range strings.Fields(grubInitrd) {
		if _, _, err := locateGrubFile(p); err != nil {
			return nil, fmt.Errorf("initrd %s: %w", p, err)
		}
	}
	kg := KnownGood{Kernel: kernel, GrubLinux: bootImage, GrubInitrd: grubInitrd, Cmdline: cmdline}
	if m.UUID != g.Boot.UUID {
		kg.RootUUID, kg.RootFS = m.UUID, m.FSType
	}
	kg.StageDir = chooseStage()
	return &kg, nil
}

// limineKnownGood records the running kernel. Its UKI is the menu's default,
// which a Limine Mac boots whenever no one-shot is set; the lab only needs
// its release (to build a baseline UKI) and its cmdline.
func limineKnownGood(lim *limineLayout, kernel, cmdline string) (*KnownGood, error) {
	if _, err := os.Stat(filepath.Join("/usr/lib/modules", kernel, "vmlinuz")); err != nil {
		return nil, fmt.Errorf("running kernel %s has no /usr/lib/modules/%s/vmlinuz to build a baseline UKI from", kernel, kernel)
	}
	if strings.Contains(cmdline, "maclab.job=") {
		return nil, fmt.Errorf("the running kernel is a lab kernel")
	}
	return &KnownGood{Kernel: kernel, Cmdline: cmdline, Loader: lim.name(), StageDir: lim.Stage}, nil
}

// chooseStage keeps test kernels on /boot when it has room, else on the root
// filesystem. A lab kernel plus initramfs is about 70 MB.
func chooseStage() string {
	if _, err := os.Stat(defaultStage); err == nil {
		return defaultStage // already in use
	}
	free := func(p string) uint64 {
		var st syscall.Statfs_t
		if syscall.Statfs(p, &st) != nil {
			return 0
		}
		return st.Bavail * uint64(st.Bsize)
	}
	if free("/boot") >= 1<<30 {
		return defaultStage
	}
	if free("/var/lib") >= 4<<30 {
		return altStage
	}
	return defaultStage
}

// locateGrubFile finds the local file behind a GRUB path such as
// /@/boot-test/k/vmlinuz, trying the filesystems that hold /boot and /.
func locateGrubFile(gp string) (string, mount, error) {
	seen := map[string]bool{}
	for _, dir := range []string{"/boot", "/"} {
		m, err := findMount(dir)
		if err != nil || seen[m.Source] {
			continue
		}
		seen[m.Source] = true
		sub := ""
		if s := reSubvol.FindStringSubmatch(m.Source); s != nil && s[1] != "/" {
			sub = s[1]
		}
		if !strings.HasPrefix(gp, sub+"/") {
			continue
		}
		local := filepath.Join(m.Target, strings.TrimPrefix(gp, sub))
		if _, err := os.Stat(local); err == nil {
			return local, m, nil
		}
	}
	return "", mount{}, fmt.Errorf("not found on the /boot or / filesystem")
}

// entryInitrd returns the initrd paths of the grub.cfg entry that boots image.
func entryInitrd(cfg, image string) string {
	b, err := os.ReadFile(cfg)
	if err != nil {
		return ""
	}
	in := false
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 0:
		case f[0] == "}":
			in = false
		case (f[0] == "linux" || f[0] == "linux16") && len(f) > 1:
			in = f[1] == image
		case f[0] == "initrd" && in && len(f) > 1:
			return strings.Join(f[1:], " ")
		}
	}
	return ""
}

// installedVersion is the number of the lab-agent installed at binPath, ""
// when there is none or it is the program running.
func installedVersion() string {
	self, err := os.Executable()
	if err != nil || self == binPath {
		return ""
	}
	if _, err := os.Stat(binPath); err != nil {
		return ""
	}
	number, _, err := versionOf(context.Background(), binPath)
	if err != nil {
		return ""
	}
	return number
}

// installBinary puts this program at binPath, never over a newer lab-agent.
// When verifiedBytes is non-empty, those exact already-verified bytes are
// written without reopening a user-controlled path.
func installBinary(verifiedBytes []byte) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self == binPath {
		return ensureBinaryMode(binPath)
	}
	if have := installedVersion(); have != "" && !api.VersionAtLeast(Version, have) {
		return fmt.Errorf("lab-agent %s is installed, and this one is %s, older: an older lab-agent is never installed over a newer one", have, Version)
	}
	dst, err := os.CreateTemp(filepath.Dir(binPath), ".lab-agent.new-*")
	if err != nil {
		return err
	}
	tmp := dst.Name()
	if len(verifiedBytes) > 0 {
		if _, err := dst.Write(verifiedBytes); err != nil {
			dst.Close()
			os.Remove(tmp)
			return err
		}
	} else {
		src, err := os.Open(self)
		if err != nil {
			dst.Close()
			os.Remove(tmp)
			return err
		}
		_, err = io.Copy(dst, src)
		src.Close()
		if err != nil {
			dst.Close()
			os.Remove(tmp)
			return err
		}
	}
	if err := dst.Chmod(0o755); err != nil {
		dst.Close()
		os.Remove(tmp)
		return err
	}
	if err := dst.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, binPath); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

const fullPermMask = os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky

func ensureBinaryMode(path string) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != os.Geteuid() {
		return fmt.Errorf("%s is owned by uid %d, want %d", path, sys.Uid, os.Geteuid())
	}
	if st.Mode()&fullPermMask != 0o755 {
		return f.Chmod(0o755)
	}
	return nil
}

// tightenWorkDirSecrets ensures secret files (and any interrupted legacy
// temporary copies of them) inside dirFile are mode 0600 (with no
// setuid/setgid/sticky bits) before the directory itself is widened to 0755,
// using openat(dirFD, ..., O_NOFOLLOW|O_NONBLOCK) so ancestor/leaf symlinks
// are never followed and FIFOs cannot block.
func tightenWorkDirSecrets(dirFile *os.File) error {
	dirFD := int(dirFile.Fd())
	targets := []string{ntfyTopicFile, auditFile, leftFile}
	if _, err := dirFile.Seek(0, io.SeekStart); err != nil {
		return err
	}
	names, err := dirFile.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, name := range names {
		if strings.HasPrefix(name, ntfyTopicFile+".tmp-") || strings.HasPrefix(name, leftFile+".tmp") {
			targets = append(targets, name)
		}
	}
	for _, name := range targets {
		fd, err := unix.Openat(dirFD, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			return err
		}
		f := os.NewFile(uintptr(fd), name)
		st, statErr := f.Stat()
		if statErr == nil && st.Mode().IsRegular() && st.Mode()&fullPermMask != 0o600 {
			statErr = f.Chmod(0o600)
		}
		_ = f.Close()
		if statErr != nil {
			return statErr
		}
	}
	return nil
}

func openOwnedDir(dir string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("%s is not a real directory: %w", dir, err)
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != os.Geteuid() {
		f.Close()
		return nil, nil, fmt.Errorf("%s is owned by uid %d, want %d", dir, sys.Uid, os.Geteuid())
	}
	return f, st, nil
}

// ensureWorkDir creates dir and ensures it is a real owned directory with mode
// 0755 (after tightening secret children to 0600), so non-root `lab` and
// `/install/lab` can read the non-secret server marker even if setup ran under
// a restrictive umask.
func ensureWorkDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, st, err := openOwnedDir(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := tightenWorkDirSecrets(f); err != nil {
		return err
	}
	if st.Mode()&fullPermMask != 0o755 {
		return f.Chmod(0o755)
	}
	return nil
}

// writeAtomicAt writes data to name inside dirFD with exact mode 0644 via an
// exclusive temporary file and renameat, keeping all operations anchored to
// dirFD without re-resolving parent paths.
func writeAtomicAt(dirFD int, name string, data []byte) error {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := "." + name + ".tmp-" + hex.EncodeToString(rnd[:])
	fd, err := unix.Openat(dirFD, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o644)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = unix.Renameat(dirFD, tmp, dirFD, name)
	}
	if err != nil {
		_ = unix.Unlinkat(dirFD, tmp, 0)
	}
	return err
}

// ensureServerMarker keeps workDir traversable (0755 on a verified real owned
// directory, after tightening secret children to 0600) and ensures the
// non-secret server marker matches server with exact mode 0644, keeping every
// child check and write anchored to the verified directory FD.
func ensureServerMarker(workDir, server string) {
	f, st, err := openOwnedDir(workDir)
	if err != nil {
		return
	}
	defer f.Close()
	dirFD := int(f.Fd())
	if err := tightenWorkDirSecrets(f); err != nil {
		return
	}
	if st.Mode()&fullPermMask != 0o755 {
		if err := f.Chmod(0o755); err != nil {
			return
		}
	}
	want := strings.TrimRight(server, "/") + "\n"
	needsWrite := true
	if mfd, err := unix.Openat(dirFD, serverFile, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0); err == nil {
		mf := os.NewFile(uintptr(mfd), serverFile)
		if mst, serr := mf.Stat(); serr == nil && mst.Mode().IsRegular() && mst.Mode()&fullPermMask == 0o644 {
			if cur, rerr := io.ReadAll(io.LimitReader(mf, 4096)); rerr == nil && string(cur) == want {
				needsWrite = false
			}
		}
		_ = mf.Close()
	}
	if needsWrite {
		_ = writeAtomicAt(dirFD, serverFile, []byte(want))
	}
}

// serialGetty puts a shell on the debug UART, so a Mac can be reached over
// its out-of-band controller even with its network down. It logs in as the
// GUI user when there is one: anyone with the controller or the cable is
// already physically at the machine.
func serialGetty(user string) error {
	if _, err := os.Stat("/dev/ttySAC0"); err != nil {
		return fmt.Errorf("no /dev/ttySAC0 debug UART")
	}
	login := ""
	if user != "" {
		if !validLinuxUser(user) {
			return fmt.Errorf("invalid desktop username %q", user)
		}
		login = "--autologin " + user + " "
	}
	// Uninstall disables the getty again, unless it was enabled before the lab's first setup.
	if _, err := os.Stat(gettyDropIn); os.IsNotExist(err) {
		if out, _ := exec.Command("systemctl", "is-enabled", "serial-getty@ttySAC0.service").Output(); strings.TrimSpace(string(out)) == "enabled" {
			os.WriteFile(filepath.Join(workDir, gettyWasEnabled), []byte("enabled\n"), 0o644)
		}
	}
	os.MkdirAll(filepath.Dir(gettyDropIn), 0o755)
	conf := "# maclab: a shell on the debug UART, reached through the controller Mac over USB-C.\n" +
		"# Works with no network. Anyone holding the oobd token or the cable gets this shell.\n" +
		"[Service]\nExecStart=\nExecStart=-/sbin/agetty -o \"-p -f -- \\\\u\" " + login + "115200 - ${TERM}\n"
	if err := os.WriteFile(gettyDropIn, []byte(conf), 0o644); err != nil {
		return err
	}
	exec.Command("systemctl", "daemon-reload").Run()
	if out, err := exec.Command("systemctl", "enable", "--now", "serial-getty@ttySAC0.service").CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, out)
	}
	return exec.Command("systemctl", "restart", "serial-getty@ttySAC0.service").Run()
}

// refuseOnVolunteer is the check setup runs, on a Volunteer Mac, of the flags
// it was given: the lab never removes a Volunteer's lock screen for good.
func refuseOnVolunteer(autologin, stayAwake bool) error {
	switch {
	case autologin:
		return fmt.Errorf("--autologin is refused on a Volunteer's Mac: it would remove the lock screen for good")
	case stayAwake:
		return fmt.Errorf("--stay-awake is refused on a Volunteer's Mac: it would turn the idle lock off for good")
	}
	return nil
}

// autologin logs the GUI user into their last desktop session on boot, so
// GUI tests always find a session.
func autologin(user string) error {
	if _, err := osuser.Lookup(user); err != nil {
		return err
	}
	session := "hyprland-uwsm.desktop"
	if b, err := os.ReadFile("/var/lib/sddm/state.conf"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "Session="); ok && v != "" {
				session = filepath.Base(strings.TrimSpace(v))
			}
		}
	}
	conf := fmt.Sprintf("# maclab: log straight into the desktop so GUI tests have a session after every lab reboot.\n[Autologin]\nUser=%s\nSession=%s\nRelogin=false\n", user, session)
	os.MkdirAll(filepath.Dir(sddmConf), 0o755)
	return os.WriteFile(sddmConf, []byte(conf), 0o644)
}

// keepAwake turns Omarchy's idle lock and screensaver off for user, so GUI
// tests find the session unlocked. Uninstall turns it off again, unless the
// user had it on before the lab first turned it on.
func keepAwake(user string) error {
	u, err := osuser.Lookup(user)
	if err != nil {
		return err
	}
	// A Mac the lab set up before stayAwakeUser existed has sddmConf instead.
	if !exists(filepath.Join(workDir, stayAwakeUser)) && !exists(sddmConf) {
		if exists(filepath.Join(u.HomeDir, stayAwake)) {
			os.WriteFile(filepath.Join(workDir, stayAwakeWasOn), []byte(user+"\n"), 0o644)
		}
	}
	if err := os.WriteFile(filepath.Join(workDir, stayAwakeUser), []byte(user+"\n"), 0o644); err != nil {
		return err
	}
	// Omarchy's stay-awake state file: the same thing `omarchy toggle idle stay-awake` sets.
	dir := filepath.Join(u.HomeDir, filepath.Dir(stayAwake))
	return exec.Command("runuser", "-u", user, "--", "sh", "-c", "mkdir -p '"+dir+"' && touch '"+dir+"/stay-awake'").Run()
}

// applyServer records how the Mac reaches labd in cfg: the CA it trusts and
// whether plain http is allowed, always written. Nothing else in cfg changes;
// moving to another labd is lab-agent move's (see move.go).
func applyServer(cfg *Config, caPEM []byte, allowPlain bool) {
	cfg.ServerCA = string(caPEM)
	cfg.AllowPlainHTTP = &allowPlain
}

// refuseMoveInSetup is why setup won't take server for an enrolled Mac
// without a token, or nil: moving to labd's new URL is lab-agent move's,
// since setup would also redo the bootloader, known-good kernel and the rest.
func refuseMoveInSetup(cfg *Config, token, server string) error {
	if cfg == nil || token != "" || server == "" || strings.TrimRight(server, "/") == strings.TrimRight(cfg.Server, "/") {
		return nil
	}
	return fmt.Errorf("this Mac is enrolled with labd at %s: to move it to %s, run `sudo lab-agent move --server %s` (it changes only labd's address). Nothing was changed", cfg.Server, server, server)
}
