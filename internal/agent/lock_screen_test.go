package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
)

const lockScreenBase = "root=UUID=abc rw quiet"

func labBootLine() string { return lockScreenBase + " " + strings.Join(labBootParams(0), " ") }

func TestLabBootOnAVolunteersMacGetsAnAutologinDropIn(t *testing.T) {
	d, ok := labBootAutologin(labBootLine(), api.KindVolunteer, "ada", false)
	if !ok {
		t.Fatal("no autologin drop-in on a Lab boot of a Volunteer's Mac")
	}
	if !strings.Contains(d.Content, "[Autologin]") {
		t.Errorf("drop-in has no [Autologin] section:\n%s", d.Content)
	}
}

func TestAutologinDropInLogsInTheVolunteersGuiUser(t *testing.T) {
	d, ok := labBootAutologin(labBootLine(), api.KindVolunteer, "ada", false)
	if !ok {
		t.Fatal("no drop-in")
	}
	var users []string
	for _, l := range strings.Split(d.Content, "\n") {
		if u, ok := strings.CutPrefix(strings.TrimSpace(l), "User="); ok {
			users = append(users, u)
		}
	}
	if len(users) != 1 || users[0] != "ada" {
		t.Errorf("User= lines %v, want exactly [ada]:\n%s", users, d.Content)
	}
}

func TestAutologinDropInLivesUnderRunNeverEtc(t *testing.T) {
	d, ok := labBootAutologin(labBootLine(), api.KindVolunteer, "ada", false)
	if !ok {
		t.Fatal("no drop-in")
	}
	if !strings.HasPrefix(d.Path, "/run/") || strings.HasPrefix(d.Path, "/etc/") || !strings.HasSuffix(d.Path, ".conf") {
		t.Errorf("drop-in path %q: want a .conf under /run, so it never outlives the boot", d.Path)
	}
}

func TestBootWithoutTheLabBootMarkerCannotAutologin(t *testing.T) {
	for name, cmdline := range map[string]string{
		"the Volunteer's own default entry": lockScreenBase,
		"empty command line":                "",
		"a Lab boot's other params only":    lockScreenBase + " panic=10 watchdog.open_timeout=150",
		"marker with another value":         lockScreenBase + " maclab.lab_boot=0",
		"marker as a prefix":                lockScreenBase + " maclab.lab_boot=10",
		"marker as a suffix":                lockScreenBase + " xmaclab.lab_boot=1",
		"marker inside a longer token":      lockScreenBase + " foo=maclab.lab_boot=1",
		"marker name without value":         lockScreenBase + " maclab.lab_boot",
	} {
		if d, ok := labBootAutologin(cmdline, api.KindVolunteer, "ada", false); ok {
			t.Errorf("%s: drop-in written: %+v", name, d)
		}
	}
}

func TestLabBootDropInIsDecidedFromTheCmdlineAlone(t *testing.T) {
	// the marker is where the decision comes from, wherever it sits on the line
	for _, cmdline := range []string{"maclab.lab_boot=1", "maclab.lab_boot=1 " + lockScreenBase, lockScreenBase + " maclab.lab_boot=1  quiet"} {
		if !IsLabBoot(cmdline) {
			t.Fatalf("IsLabBoot(%q) is false", cmdline)
		}
		if _, ok := labBootAutologin(cmdline, api.KindVolunteer, "ada", false); !ok {
			t.Errorf("no drop-in for Lab boot %q", cmdline)
		}
	}
}

func TestVolunteerMacWithoutAGuiUserGetsNoAutologinDropIn(t *testing.T) {
	if d, ok := labBootAutologin(labBootLine(), api.KindVolunteer, "", false); ok {
		t.Errorf("drop-in with no user to log in: %+v", d)
	}
}

func TestEncryptedMacKeepsOmarchysOwnAutologin(t *testing.T) {
	if d, ok := labBootAutologin(labBootLine(), api.KindVolunteer, "ada", true); ok {
		t.Errorf("drop-in on an encrypted Mac, where the installer's autologin stands: %+v", d)
	}
}

func TestLabOwnedMacNeedsNoDropInBecauseItKeepsPermanentAutologin(t *testing.T) {
	if d, ok := labBootAutologin(labBootLine(), api.KindLabOwned, "ada", false); ok {
		t.Errorf("drop-in on a Lab-owned Mac: %+v", d)
	}
}

func TestLockUsesOmarchysQuickshellLockWhenItIsThere(t *testing.T) {
	argv, ok := lockCommand(func(n string) bool { return n == "omarchy-system-lock" || n == "hyprlock" })
	if !ok || len(argv) == 0 || argv[0] != "omarchy-system-lock" {
		t.Errorf("lock command %v (ok=%v), want omarchy-system-lock", argv, ok)
	}
	argv, ok = lockCommand(func(n string) bool { return n == "omarchy-system-lock" })
	if !ok || len(argv) == 0 || argv[0] != "omarchy-system-lock" {
		t.Errorf("lock command %v (ok=%v), want omarchy-system-lock", argv, ok)
	}
}

func TestLockFallsBackToHyprlockOnOlderOmarchy(t *testing.T) {
	argv, ok := lockCommand(func(n string) bool { return n == "hyprlock" })
	if !ok || len(argv) == 0 || argv[0] != "hyprlock" {
		t.Errorf("lock command %v (ok=%v), want hyprlock", argv, ok)
	}
}

func TestNoLockCommandMeansNoLockCommand(t *testing.T) {
	if argv, ok := lockCommand(func(string) bool { return false }); ok {
		t.Errorf("lock command %v with neither lock installed", argv)
	}
}

// SDDM reads /etc/sddm.conf.d and never /run/sddm.conf.d: a drop-in only under
// /run logs nobody in (seen on a real M3 Max, SDDM 0.21).
func TestAutologinDropInIsLinkedFromWhereSDDMReads(t *testing.T) {
	d, ok := labBootAutologin(labBootLine(), api.KindVolunteer, "ada", false)
	if !ok {
		t.Fatal("no drop-in")
	}
	if filepath.Dir(d.Link) != "/etc/sddm.conf.d" || filepath.Base(d.Link) != filepath.Base(d.Path) {
		t.Errorf("link %q to %q: want the drop-in's name in /etc/sddm.conf.d", d.Link, d.Path)
	}
	// SDDM reads its drop-ins in name order, the last one winning
	for _, omarchy := range []string{"autologin.conf", "99-omarchy-login.conf", "10-wayland.conf"} {
		if filepath.Base(d.Link) <= omarchy {
			t.Errorf("%s sorts before Omarchy's %s, which would override it", filepath.Base(d.Link), omarchy)
		}
	}
}

func TestDropInLinkResolvesOnlyWhileTheRunFileExists(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "run/sddm.conf.d/zz.conf")
	link := filepath.Join(root, "etc/sddm.conf.d/zz.conf")
	os.MkdirAll(filepath.Dir(target), 0o755)
	os.WriteFile(target, []byte("[Autologin]\nUser=ada\n"), 0o644)
	if err := linkDropIn(link, target); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(link); err != nil || !strings.Contains(string(b), "User=ada") {
		t.Fatalf("on a Lab boot the link reads %q, %v", b, err)
	}
	// the next boot: /run is empty, so the link dangles and SDDM skips it
	os.Remove(target)
	if _, err := os.Stat(link); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("after the Lab boot the link still resolves: %v", err)
	}
	if err := linkDropIn(link, target); err != nil {
		t.Errorf("relinking a dangling link: %v", err)
	}
}

// Anything else under the link's name would autologin on every boot.
func TestDropInLinkReplacesWhateverWasThere(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "run/zz.conf")
	link := filepath.Join(root, "etc/zz.conf")
	os.MkdirAll(filepath.Dir(link), 0o755)
	for name, put := range map[string]func(){
		"a regular file":         func() { os.WriteFile(link, []byte("[Autologin]\nUser=ada\n"), 0o644) },
		"a link to another file": func() { os.Symlink(filepath.Join(root, "elsewhere.conf"), link) },
	} {
		os.Remove(link)
		put()
		if err := linkDropIn(link, target); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, err := os.Readlink(link); err != nil || got != target {
			t.Errorf("%s: link is %q, %v; want a link to %s", name, got, err, target)
		}
	}
}

// What a current Omarchy shell answers, unlocked and once the compositor has
// secured the lock.
const (
	shellUnlocked = `{"locked":false,"requested":false,"pending":false,"sessionLocked":false,"secure":false,"realScreens":1,"passwordPam":true,"lastEvent":"init","lastEventAt":""}`
	shellSecured  = `{"locked":true,"requested":true,"pending":false,"sessionLocked":true,"secure":true,"realScreens":1,"passwordPam":true,"lastEvent":"locked","lastEventAt":""}`
)

func TestShellLockStatusParses(t *testing.T) {
	for in, want := range map[string]bool{shellUnlocked: false, shellSecured: true} {
		s, err := parseShellLock([]byte(in))
		if err != nil || s.Secure != want {
			t.Errorf("parse %s: secure %v, %v; want %v", in, s.Secure, err, want)
		}
	}
	if _, err := parseShellLock([]byte("not json")); err == nil {
		t.Error("garbage status parsed")
	}
}

// omarchy-system-lock returns at once; the lock counts once the shell, which
// may not be up yet, says the compositor secured it.
func TestShellLockIsConfirmedOnceSecured(t *testing.T) {
	answers := []func() (shellLock, error){
		func() (shellLock, error) { return shellLock{}, errors.New("shell not running") },
		func() (shellLock, error) { return shellLock{}, nil },
		func() (shellLock, error) { return shellLock{Locked: true, Requested: true}, nil },
		func() (shellLock, error) { return shellLock{Locked: true, Requested: true, Secure: true}, nil },
	}
	requests, i := 0, 0
	err := confirmShellLock(func() { requests++ }, func() (shellLock, error) { i++; return answers[i-1]() }, time.Second, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if i != len(answers) {
		t.Errorf("confirmed after %d status calls, want %d", i, len(answers))
	}
	// asked once the shell answered unlocked, never while the lock was underway
	if requests != 1 {
		t.Errorf("%d lock requests, want 1", requests)
	}
}

func TestShellLockNeverSecuredFails(t *testing.T) {
	requested := false
	err := confirmShellLock(func() { requested = true }, func() (shellLock, error) {
		return shellLock{Locked: requested, Requested: requested, LastEvent: "pending"}, nil
	}, 20*time.Millisecond, time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "pending") {
		t.Errorf("err %v, want a failure naming the shell's last event", err)
	}
}

// omarchy-shell exits 1 without OMARCHY_PATH, so every status call failed and
// the lock never came up (naeem-naeems-m3-max, job j1028-225951-4248).
func TestOmarchyPathComesFromTheSession(t *testing.T) {
	env := "HOME=/home/ada\nOMARCHY_PATH=/opt/omarchy\nPATH=/usr/bin\n"
	if got := omarchyPath([]byte(env)); got != "/opt/omarchy" {
		t.Errorf("OMARCHY_PATH %q, want the session's /opt/omarchy", got)
	}
	for _, env := range []string{"", "HOME=/home/ada\n", "OMARCHY_PATH=\n", "MY_OMARCHY_PATH=/x\n"} {
		if got := omarchyPath([]byte(env)); got != "/usr/share/omarchy" {
			t.Errorf("OMARCHY_PATH %q from %q, want Omarchy's own /usr/share/omarchy", got, env)
		}
	}
}

func TestDetectDisplayManagerPrefersDisplayManagerServiceSymlink(t *testing.T) {
	cases := []struct {
		name      string
		link      string
		hasGreetd bool
		want      displayManager
	}{
		{"greetd symlink", "/usr/lib/systemd/system/greetd.service", true, dmGreetd},
		{"greetd symlink without config", "/usr/lib/systemd/system/greetd.service", false, dmGreetd},
		{"sddm symlink wins over leftover greetd config", "/usr/lib/systemd/system/sddm.service", true, dmSDDM},
		{"no symlink falls back to greetd config", "", true, dmGreetd},
		{"no symlink and no greetd config uses sddm", "", false, dmSDDM},
	}
	for _, tc := range cases {
		if got := detectDisplayManager(tc.link, tc.hasGreetd); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestGreetdLabBootConfigAppendsAndReplacesInitialSession(t *testing.T) {
	const unencrypted = `# The login screen and autologin, written by omarchy-system-login
[terminal]
vt = 1
text_mode = false

[general]
service = "omarchy-login"

[default_session]
command = "/usr/share/omarchy/default/splash/greeter omarchy"
user = "greeter"
`
	got := greetdLabBootConfig(unencrypted, "omarchy", greetdSessionCommand)
	for _, want := range []string{
		"[terminal]\nvt = 1\ntext_mode = false",
		`service = "omarchy-login"`,
		`command = "/usr/share/omarchy/default/splash/greeter omarchy"`,
		"[initial_session]\ncommand = \"/usr/share/omarchy/default/splash/login-session\"\nuser = \"omarchy\"\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("greetd Lab-boot config missing %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "[initial_session]") != 1 {
		t.Errorf("expected 1 [initial_session] section:\n%s", got)
	}

	// An existing [initial_session] (even in the middle with comments/whitespace)
	// is replaced cleanly without leaving duplicate tables.
	const withExisting = `[terminal]
vt = 1

  [ initial_session ] # previous autologin
command = "/old/session"
user = "olduser"

[default_session]
command = "/usr/share/omarchy/default/splash/greeter omarchy"
user = "greeter"
`
	replaced := greetdLabBootConfig(withExisting, "omarchy", greetdSessionCommand)
	if strings.Count(replaced, "[initial_session]") != 1 || strings.Contains(replaced, "olduser") || strings.Contains(replaced, "/old/session") {
		t.Errorf("existing [initial_session] not cleanly replaced:\n%s", replaced)
	}
	if !strings.Contains(replaced, "[default_session]\ncommand = \"/usr/share/omarchy/default/splash/greeter omarchy\"") {
		t.Errorf("[default_session] after replaced [initial_session] was lost:\n%s", replaced)
	}

	// Quoted TOML headers (["initial_session"] and ['initial_session']) are
	// also replaced so the generated config never declares duplicate tables.
	for _, hdr := range []string{`["initial_session"]`, `['initial_session']`, `["initial_session"] # comment ]`} {
		in := "[terminal]\nvt = 1\n\n" + hdr + "\ncommand = \"/old/session\"\nuser = \"olduser\"\n\n[default_session]\ncommand = \"/usr/share/omarchy/default/splash/greeter omarchy\"\nuser = \"greeter\"\n"
		out := greetdLabBootConfig(in, "omarchy", greetdSessionCommand)
		if strings.Contains(out, hdr) || strings.Contains(out, "olduser") || strings.Count(out, "[initial_session]") != 1 {
			t.Errorf("quoted header %s not cleanly replaced:\n%s", hdr, out)
		}
	}
}

func TestWriteGreetdLabBootFilesLiveUnderRunAndCleanUpOnError(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "etc/greetd/config.toml")
	runCfg := filepath.Join(root, "run/maclab-lab-boot-greetd.toml")
	runEnv := filepath.Join(root, "run/maclab-lab-boot-greetd.env")

	// Missing base config fails closed and writes nothing under /run.
	if err := writeGreetdLabBoot(base, runCfg, runEnv, "omarchy", greetdSessionCommand); err == nil {
		t.Fatal("expected error when /etc/greetd/config.toml is missing")
	}
	if labBootAutologinActiveAt(runCfg, runEnv) {
		t.Fatal("missing base config left /run greetd files behind")
	}

	os.MkdirAll(filepath.Dir(base), 0o755)
	const orig = "[terminal]\nvt = 1\n\n[default_session]\ncommand = \"/usr/share/omarchy/default/splash/greeter omarchy\"\nuser = \"greeter\"\n"
	os.WriteFile(base, []byte(orig), 0o644)

	if err := writeGreetdLabBoot(base, runCfg, runEnv, "omarchy", greetdSessionCommand); err != nil {
		t.Fatalf("writeGreetdLabBoot: %v", err)
	}
	if !labBootAutologinActiveAt(filepath.Join(root, "run/sddm-missing"), runEnv) {
		t.Fatal("labBootAutologinActiveAt did not detect greetd env file")
	}
	envBytes, err := os.ReadFile(runEnv)
	if err != nil || string(envBytes) != "MACLAB_GREETD_ARGS=\"--config "+runCfg+"\"\n" {
		t.Errorf("env file = %q (%v)", envBytes, err)
	}
	cfgBytes, err := os.ReadFile(runCfg)
	if err != nil || !strings.Contains(string(cfgBytes), "[initial_session]") || !strings.Contains(string(cfgBytes), `user = "omarchy"`) {
		t.Errorf("run config = %q (%v)", cfgBytes, err)
	}
	// /etc/greetd/config.toml must remain untouched.
	afterOrig, _ := os.ReadFile(base)
	if string(afterOrig) != orig {
		t.Errorf("/etc/greetd/config.toml was modified:\n%s", afterOrig)
	}
}

func TestNeedsLabBootAutologinGuards(t *testing.T) {
	if !needsLabBootAutologin(labBootLine(), api.KindVolunteer, "omarchy", false) {
		t.Fatal("expected unencrypted Volunteer Lab boot with valid user to need autologin")
	}
	for name, ok := range map[string]bool{
		"normal boot":      needsLabBootAutologin(lockScreenBase, api.KindVolunteer, "omarchy", false),
		"encrypted Mac":    needsLabBootAutologin(labBootLine(), api.KindVolunteer, "omarchy", true),
		"Lab-owned Mac":    needsLabBootAutologin(labBootLine(), api.KindLabOwned, "omarchy", false),
		"empty user":       needsLabBootAutologin(labBootLine(), api.KindVolunteer, "", false),
		"invalid username": needsLabBootAutologin(labBootLine(), api.KindVolunteer, "bad\nuser", false),
	} {
		if ok {
			t.Errorf("%s: needsLabBootAutologin returned true, want false", name)
		}
	}
}

func TestWriteLabBootAutologinDispatchesGreetdAndSDDM(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "etc/greetd/config.toml")
	os.MkdirAll(filepath.Dir(base), 0o755)
	os.WriteFile(base, []byte("[terminal]\nvt = 1\n\n[default_session]\ncommand = \"/usr/share/omarchy/default/splash/greeter omarchy\"\nuser = \"greeter\"\n"), 0o644)

	cfg := &Config{GUIUser: "omarchy", Enrollment: api.AgentEnrollment{Enrollment: api.Enrollment{Kind: api.KindVolunteer}}}
	paths := labBootAutologinPaths{
		greetdBaseConfig: base,
		greetdRunConfig:  filepath.Join(root, "run/maclab-lab-boot-greetd.toml"),
		greetdRunEnv:     filepath.Join(root, "run/maclab-lab-boot-greetd.env"),
		greetdDropIn:     filepath.Join(root, "etc/systemd/system/greetd.service.d/zz-maclab-lab-boot.conf"),
		sddmRunPath:      filepath.Join(root, "run/sddm.conf.d/zz-maclab-lab-boot-autologin.conf"),
		sddmLinkPath:     filepath.Join(root, "etc/sddm.conf.d/zz-maclab-lab-boot-autologin.conf"),
	}

	// Missing Omarchy login-session fails closed without writing /run files or drop-in.
	reloads := 0
	err := writeLabBootAutologin(labBootLine(), cfg, false, dmGreetd, func(string) bool { return false }, paths, func() error { reloads++; return nil }, func(string, ...any) {})
	if err == nil {
		t.Fatal("expected error when login-session is missing")
	}
	if labBootAutologinActiveAt(paths.greetdRunEnv, paths.sddmRunPath) || reloads != 0 {
		t.Fatalf("missing login-session left artifacts or reloaded (%d)", reloads)
	}

	// With login-session present, greetd dispatch writes the /run files + drop-in, not SDDM.
	err = writeLabBootAutologin(labBootLine(), cfg, false, dmGreetd, func(p string) bool { return p == greetdSessionCommand }, paths, func() error { reloads++; return nil }, func(string, ...any) {})
	if err != nil {
		t.Fatalf("greetd dispatch: %v", err)
	}
	if reloads != 1 || !labBootAutologinActiveAt(paths.greetdRunEnv) {
		t.Fatalf("greetd dispatch reloads=%d active=%v", reloads, labBootAutologinActiveAt(paths.greetdRunEnv))
	}
	if _, err := os.Stat(paths.sddmRunPath); !os.IsNotExist(err) {
		t.Fatalf("greetd dispatch also wrote SDDM drop-in: %v", err)
	}

	// SDDM dispatch writes the SDDM drop-in + link.
	err = writeLabBootAutologin(labBootLine(), cfg, false, dmSDDM, func(string) bool { return true }, paths, func() error { reloads++; return nil }, func(string, ...any) {})
	if err != nil {
		t.Fatalf("SDDM dispatch: %v", err)
	}
	if !labBootAutologinActiveAt(paths.sddmRunPath) {
		t.Fatal("SDDM dispatch did not write SDDM drop-in")
	}
}

func TestLabBootGreetdUnitAndDropIn(t *testing.T) {
	unit := labBootSessionUnit()
	if !strings.Contains(unit, "Before=sddm.service greetd.service display-manager.service") {
		t.Errorf("session unit does not order before greetd.service:\n%s", unit)
	}
	dropIn := labBootGreetdDropIn()
	for _, want := range []string{
		"EnvironmentFile=-" + labBootGreetdEnvPath,
		"\nExecStart=\nExecStart=greetd $MACLAB_GREETD_ARGS\n",
	} {
		if !strings.Contains(dropIn, want) {
			t.Errorf("greetd drop-in missing %q:\n%s", want, dropIn)
		}
	}
}
