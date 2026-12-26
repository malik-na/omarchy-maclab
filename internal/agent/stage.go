package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/blake2b"

	"github.com/omacom/omarchy-maclab/internal/api"
)

// Kernel artifacts use the Arch package layout: exactly one
// usr/lib/modules/<release>/ holding the modules and vmlinuz (or Image).
// A linux-*.pkg.tar.zst works as-is; `lab pack` builds one from an O= tree.

func (l *Linux) jobDir(job string) string { return filepath.Join(l.WorkDir, "jobs", job) }

func (l *Linux) Stage(ctx context.Context, job string, a api.StageArgs, fetch Fetcher) (res api.StageResult, err error) {
	l.stageMu.Lock()
	defer l.stageMu.Unlock()
	if err := ctx.Err(); err != nil {
		return res, err
	}
	var rollback func()
	rolledBack := false
	runRollback := func() {
		if err != nil && rollback != nil && !rolledBack {
			rolledBack = true
			rollback()
		}
	}
	// Outer defer catches flush failures; inner defer runs before flushed so
	// ordinary staging rollbacks are synced to disk by flushed(&err).
	defer runRollback()
	defer flushed(&err)
	defer runRollback()
	if strings.ContainsAny(job, "/. ") || job == "" {
		return res, fmt.Errorf("bad job id %q", job)
	}
	b, err := detectBootloader()
	if err != nil {
		return res, err
	}
	if p := b.problems(); len(p) > 0 {
		return res, fmt.Errorf("one-shot hook not ready: %s", strings.Join(p, "; "))
	}
	kg, err := l.knownGood()
	if err != nil {
		return res, err
	}
	stage := stageDirFor(kg)
	_, running, bootCmdline := l.Identity()
	current := jobTag(bootCmdline)
	if l.sweepStaleStagedJobs(b, stage, job, current, bootCmdline) {
		if lim, ok := b.(*limineLayout); ok {
			_ = lim.writeEntries()
		} else if g, ok := b.(*grubLayout); ok {
			_ = g.writeEntriesFrom(stage)
		}
	}
	if lim, ok := b.(*limineLayout); ok && lim.ESP.Target != "" {
		_ = sweepUnownedM1N1Leftovers(l.WorkDir, filepath.Join(lim.ESP.Target, "m1n1"), bootCmdline)
	}
	bootDir := filepath.Join(stage, job)
	if err := os.MkdirAll(bootDir, 0o755); err != nil {
		return res, err
	}
	sweepOrphanModules(running, kg.Kernel, stage)
	if lim, ok := b.(*limineLayout); ok {
		rollback = func() {
			l.removeJobIn(stage, job)
			lim.writeEntries()
		}
		if a.Installed != nil {
			in := *a.Installed
			in.Cmdline = withLabBootParams(in.Cmdline, labBootOpenTimeout(a))
			return l.stageInstalled(job, &in, lim, bootDir)
		}
		return l.stageLimine(ctx, job, a, kg, lim, stage, bootDir, fetch)
	}
	if a.Installed != nil {
		return res, errors.New("installed-kernel jobs need Limine (they boot the installer's UKI entry)")
	}
	g := b.(*grubLayout)
	rollback = func() {
		l.removeJobIn(stage, job)
		g.writeEntriesFrom(stage)
	}

	linux, initrd := kg.GrubLinux, kg.GrubInitrd
	uuid, fstype := g.Boot.UUID, g.Boot.FSType
	if kg.RootUUID != "" {
		uuid, fstype = kg.RootUUID, kg.RootFS
	}
	krel := kg.Kernel
	if a.Artifact != "" {
		krel, err = l.install(ctx, job, a.Artifact, fetch, func(krel, image string) error {
			return grubBootFiles(ctx, krel, image, bootDir)
		})
		if err != nil {
			l.removeJobIn(stage, job)
			return res, err
		}
		if werr := writeStagedKrel(bootDir, job, krel, running); werr != nil {
			l.removeJobIn(stage, job)
			return res, werr
		}
		var lerr error
		if linux, uuid, fstype, lerr = grubLocate(filepath.Join(bootDir, "vmlinuz")); lerr != nil {
			l.removeJobIn(stage, job)
			return res, lerr
		}
		initrd = filepath.Join(filepath.Dir(linux), "initramfs.img")
	}

	cmdline, err := stageCmdline(kg.Cmdline, stockCmdline, a, job)
	if err != nil {
		l.removeJobIn(stage, job)
		return res, err
	}
	title := fmt.Sprintf("maclab %s: %s", job, krel)
	if a.Artifact == "" {
		if err := os.WriteFile(filepath.Join(bootDir, "krel"), []byte(krel), 0o644); err != nil {
			l.removeJobIn(stage, job)
			return res, fmt.Errorf("record staged kernel: %w", err)
		}
	}
	if err := os.WriteFile(filepath.Join(bootDir, "entry.cfg"), []byte(g.entryText(job, title, linux, initrd, cmdline, uuid, fstype)), 0o644); err != nil {
		l.removeJobIn(stage, job)
		return res, err
	}
	if err := g.writeEntriesFrom(stage); err != nil {
		l.removeJobIn(stage, job)
		return res, err
	}
	return api.StageResult{KernelRelease: krel, Entry: entryPrefix + job, Cmdline: cmdline, NoAppleWDT: a.Artifact != "" && !hasAppleWDT(krel)}, nil
}

// stageLimine stages a job as a UKI on the ESP and lists it in limine.conf.
// Without an artifact it boots the known-good kernel through the one-shot.
func (l *Linux) stageLimine(ctx context.Context, job string, a api.StageArgs, kg *KnownGood, lim *limineLayout, stage, bootDir string, fetch Fetcher) (api.StageResult, error) {
	var res api.StageResult
	cmdline, err := stageCmdline(kg.Cmdline, stockCmdline, a, job)
	if err != nil {
		l.removeJobIn(stage, job)
		return res, err
	}
	uki := filepath.Join(bootDir, "uki.efi")
	krel := kg.Kernel
	if a.Artifact != "" {
		krel, err = l.install(ctx, job, a.Artifact, fetch, func(krel, image string) error {
			return writeUKI(ctx, krel, image, cmdline, uki)
		})
	} else {
		err = writeUKI(ctx, krel, filepath.Join("/usr/lib/modules", krel, "vmlinuz"), cmdline, uki)
	}
	if err != nil {
		l.removeJobIn(stage, job)
		lim.writeEntries()
		return res, err
	}
	title := fmt.Sprintf("maclab %s: %s", job, krel)
	_, running, _ := l.Identity()
	if err := writeStagedKrel(bootDir, job, krel, running); err != nil {
		l.removeJobIn(stage, job)
		lim.writeEntries()
		return res, err
	}
	if err := os.WriteFile(filepath.Join(bootDir, limineEntry), []byte(lim.entryText(job, title)), 0o644); err != nil {
		l.removeJobIn(stage, job)
		lim.writeEntries()
		return res, err
	}
	if err := lim.writeEntries(); err != nil {
		l.removeJobIn(stage, job)
		lim.writeEntries()
		return res, err
	}
	return api.StageResult{KernelRelease: krel, Entry: entryPrefix + job, Cmdline: cmdline, NoAppleWDT: a.Artifact != "" && !hasAppleWDT(krel)}, nil
}

// hasAppleWDT is whether an installed lab kernel builds apple_wdt, by its
// build .config or, without one, modules.builtin and the modules. A kernel
// that shows neither counts as having it: the lab can't tell.
func hasAppleWDT(krel string) bool {
	dir := filepath.Join("/usr/lib/modules", krel)
	if b, err := os.ReadFile(filepath.Join(dir, "build", ".config")); err == nil {
		return kernelHasAppleWDT(string(b))
	}
	builtin, err := os.ReadFile(filepath.Join(dir, "modules.builtin"))
	if err != nil || strings.Contains(string(builtin), "/apple_wdt.ko") {
		return true
	}
	m, _ := filepath.Glob(filepath.Join(dir, "kernel", "drivers", "watchdog", "apple_wdt.ko*"))
	return len(m) > 0
}

// installedMarker in a job's stage dir says its entry boots an installed UKI.
const installedMarker = "installed"

// stageInstalled lists a one-shot lab entry that boots the installer's own UKI
// (the same file, same path and #hash pin) with the cmdline labd built from the
// installer's and the Lab boot parameters: nothing is copied, rebuilt or
// regenerated.
func (l *Linux) stageInstalled(job string, in *api.InstalledStage, lim *limineLayout, bootDir string) (api.StageResult, error) {
	var res api.StageResult
	if in.Path == "" || in.UKISHA256 == "" || in.Cmdline == "" || strings.ContainsAny(in.Path+in.Cmdline, "\n\r") {
		return res, errors.New("installed stage needs a one-line path, uki_sha256 and cmdline")
	}
	f := limineFile(lim.ESP.Target, in.Path)
	sum, err := fileSHA256(f)
	if err != nil {
		return res, fmt.Errorf("installer UKI %s: %w", f, err)
	}
	if sum != in.UKISHA256 {
		return res, fmt.Errorf("installer UKI %s is %s, not the frozen %s", f, sum, in.UKISHA256)
	}
	// Limine checks the path's #pin itself, but on these Macs a mismatch only
	// warns (hash_mismatch_panic: no): check it here, before arming anything.
	b2, err := fileBlake2b(f)
	if err != nil {
		return res, fmt.Errorf("installer UKI %s: %w", f, err)
	}
	if _, pin, _ := strings.Cut(in.Path, "#"); pin != b2 {
		return res, fmt.Errorf("installer UKI %s measures BLAKE2b %s, but its path pins %q", f, b2, pin)
	}
	title := fmt.Sprintf("maclab %s: installed %s", job, in.Release)
	entry := fmt.Sprintf("/%s%s\n    comment: %s\n    protocol: efi\n    path: %s\n    cmdline: %s\n",
		entryPrefix, job, strings.NewReplacer("\n", " ", "#", "").Replace(title), in.Path, in.Cmdline)
	os.WriteFile(filepath.Join(bootDir, "krel"), []byte(in.Release), 0o644)
	if err := os.WriteFile(filepath.Join(bootDir, installedMarker), []byte(in.Path+"\n"), 0o644); err != nil {
		return res, err
	}
	if err := os.WriteFile(filepath.Join(bootDir, limineEntry), []byte(entry), 0o644); err != nil {
		return res, err
	}
	if err := lim.writeEntries(); err != nil {
		return res, err
	}
	return api.StageResult{KernelRelease: in.Release, Entry: entryPrefix + job, Cmdline: in.Cmdline}, nil
}

func fileBlake2b(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h, _ := blake2b.New512(nil)
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// limineFile maps a Limine path such as boot():/EFI/Linux/x.efi#<hash> to its file on the ESP.
func limineFile(esp, p string) string {
	p, _, _ = strings.Cut(p, "#")
	if i := strings.Index(p, "):"); i >= 0 && strings.Contains(p[:i], "(") {
		p = p[i+2:]
	}
	return filepath.Join(esp, strings.TrimLeft(p, "/"))
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// stageCmdline is the cmdline a test boot gets. It starts from a base: the
// known-good kernel's cmdline, the distro's stock one ("default"), or a literal.
// It removes the base parameters a.CmdlineStrip names, then adds the lab's own
// (testCmdline). Proving a kernel needs none of a Mac's bring-up parameters is
// "default", or the known-good base with those parameters stripped.
func stageCmdline(knownGood string, stock func() (string, error), a api.StageArgs, job string) (string, error) {
	base := knownGood
	switch b := strings.TrimSpace(a.CmdlineBase); b {
	case "", "known-good":
	case "default":
		s, err := stock()
		if err != nil {
			return "", err
		}
		base = s
	default:
		base = b
	}
	base = stripParams(base, a.CmdlineStrip)
	if !hasParam(base, "root") {
		return "", fmt.Errorf("the test cmdline would have no root= (base %q, strip %q)", a.CmdlineBase, a.CmdlineStrip)
	}
	return testCmdline(withDiskUnlock(base, knownGood), a, job), nil
}

// withDiskUnlock adds to a test boot's base the known-good boot's disk
// unlocking (rd.luks.name/uuid/key/options) for each volume the base doesn't
// set up itself. On an auto-unlocked Mac the known-good cmdline has
// lab-only-autounlock's rd.luks.key=<uuid>=<file>, and every initramfs
// mkinitcpio builds holds that file, the test kernel's too; a stock or literal
// base, or a strip glob such as rd.*, would leave the boot at the passphrase
// prompt with no one there to type it.
func withDiskUnlock(base, knownGood string) string {
	out := strings.Fields(base)
	have := map[string]bool{}
	for _, f := range out {
		if k := diskUnlockKey(f); k != "" {
			have[k] = true
		}
	}
	for _, f := range strings.Fields(knownGood) {
		if k := diskUnlockKey(f); k != "" && !have[k] {
			out = append(out, f)
			have[k] = true
		}
	}
	return strings.Join(out, " ")
}

// diskUnlockKey is what a cmdline token sets up for systemd-cryptsetup, as
// "<what> <uuid>" ("*" for every volume), or "" when it sets up none.
func diskUnlockKey(tok string) string {
	k, v, _ := strings.Cut(tok, "=")
	k = strings.TrimPrefix(k, "rd.")
	uuidOf := func(v string) string {
		if u, _, ok := strings.Cut(v, "="); ok && !strings.HasPrefix(v, "/") {
			return luksUUID(u)
		}
		return "*"
	}
	switch k {
	case "luks.uuid":
		return "volume " + luksUUID(v)
	case "luks.name":
		u, _, _ := strings.Cut(v, "=")
		return "volume " + luksUUID(u)
	case "luks.key":
		return "key " + uuidOf(v)
	case "luks.options":
		return "options " + uuidOf(v)
	}
	return ""
}

// stripParams drops the parameters whose name (before "=") or whole text
// matches one of the globs.
func stripParams(cmdline string, globs []string) string {
	var out []string
	for _, f := range strings.Fields(cmdline) {
		name, _, _ := strings.Cut(f, "=")
		drop := false
		for _, g := range globs {
			if m, _ := path.Match(g, name); m {
				drop = true
			} else if m, _ := path.Match(g, f); m {
				drop = true
			}
		}
		if !drop {
			out = append(out, f)
		}
	}
	return strings.Join(out, " ")
}

func hasParam(cmdline, name string) bool {
	for _, f := range strings.Fields(cmdline) {
		if k, _, _ := strings.Cut(f, "="); k == name {
			return true
		}
	}
	return false
}

var reStockCmdline = regexp.MustCompile(`(?m)^\s*KERNEL_CMDLINE\[default\]=(["'])(.*)["']\s*$`)

// stockCmdline is the distro's default cmdline for a kernel with no entry of
// its own: KERNEL_CMDLINE[default] in /etc/default/limine on Omarchy.
func stockCmdline() (string, error) {
	b, err := os.ReadFile("/etc/default/limine")
	if err != nil {
		return "", fmt.Errorf("cmdline base \"default\" reads KERNEL_CMDLINE[default] from /etc/default/limine: %w", err)
	}
	m := reStockCmdline.FindSubmatch(b)
	if m == nil {
		return "", errors.New("no KERNEL_CMDLINE[default] in /etc/default/limine")
	}
	return string(m[2]), nil
}

// testCmdline starts from the base cmdline, adds the Lab boot parameters
// (panics reboot, early hangs reset, the Lab boot marker), and tags the boot so
// labd can tell which entry came up. It keeps the base's quiet, splash
// and loglevel, so a test boot starts the way the user's own boots do (an M1
// Pro's desktop failed to start only with them removed); dmesg and the journal
// record every level anyway. A serial console, or a.Verbose, makes the
// boot verbose instead: no quiet or splash, and loglevel=7. The watchdog
// parameters replace the base's: systemd stays off the watchdog so the agent
// can hold it, and the boot gets its deadline, from labd's
// --watchdog-open-timeout or else its boot timeout (see labBootOpenTimeout).
func testCmdline(base string, a api.StageArgs, job string) string {
	verbose := a.Serial || a.Verbose
	var out []string
	for _, f := range strings.Fields(base) {
		switch {
		case strings.HasPrefix(f, "BOOT_IMAGE="), strings.HasPrefix(f, "initrd="), isLabBootParamName(f):
			continue
		case verbose && (strings.HasPrefix(f, "loglevel=") || f == "quiet" || f == "splash"):
			continue
		}
		out = append(out, f)
	}
	if verbose {
		out = append(out, "loglevel=7")
	}
	// systemd stays off the watchdog, so the agent can hold it (see watchdog.go).
	params := labBootParams(labBootOpenTimeout(a))
	out = append(out, params[0], "systemd.watchdog_sec=0")
	out = append(out, params[1:]...)
	if a.Serial {
		out = append(out, "console=ttySAC0,115200", "console=tty0")
	}
	if s := strings.TrimSpace(a.Cmdline); s != "" {
		out = append(out, s)
	}
	return strings.Join(append(out, "maclab.job="+job), " ")
}

// install puts an artifact's modules in place and hands its kernel image to
// boot, which writes the loader's boot files while the image still exists.
// Once the modules are in place, any later failure removes them again: the
// job's record (its stage dir's krel) is only written after install succeeds,
// so removeJob could not find them.
func (l *Linux) install(ctx context.Context, job, sha string, fetch Fetcher, boot func(krel, image string) error) (_ string, err error) {
	work := l.jobDir(job)
	os.RemoveAll(work)
	x := filepath.Join(work, "x")
	if err := os.MkdirAll(x, 0o755); err != nil {
		return "", err
	}
	defer os.RemoveAll(x)
	art := filepath.Join(work, "artifact")
	if err := fetch(ctx, sha, art); err != nil {
		return "", err
	}
	defer os.Remove(art)
	if out, err := combinedGroup(exec.CommandContext(ctx, "tar", "-xf", art, "-C", x)); err != nil {
		return "", fmt.Errorf("extract: %v: %s", err, out)
	}

	var dirs []string
	for _, pat := range []string{"usr/lib/modules/*", "lib/modules/*"} {
		m, _ := filepath.Glob(filepath.Join(x, pat))
		for _, d := range m {
			if st, err := os.Stat(d); err == nil && st.IsDir() {
				dirs = append(dirs, d)
			}
		}
	}
	if len(dirs) != 1 {
		return "", fmt.Errorf("artifact must contain exactly one usr/lib/modules/<release>/, found %d", len(dirs))
	}
	src := dirs[0]
	krel := filepath.Base(src)

	// The image must be a regular file, not a link: a FIFO or a device
	// would hang the copy that opens it.
	var image string
	for _, c := range []string{filepath.Join(src, "vmlinuz"), filepath.Join(src, "Image"), filepath.Join(x, "boot", "Image"), filepath.Join(x, "Image")} {
		if st, err := os.Lstat(c); err == nil {
			if !st.Mode().IsRegular() {
				rel, _ := filepath.Rel(x, c)
				return "", fmt.Errorf("%s in the artifact is not a regular file", rel)
			}
			image = c
			break
		}
	}
	if image == "" {
		return "", fmt.Errorf("no vmlinuz or Image in usr/lib/modules/%s/", krel)
	}

	// Never touch a kernel the lab did not install: installing over the
	// running or known-good kernel's modules is how a Mac stops booting.
	_, running, _ := l.Identity()
	if krel == running {
		return "", fmt.Errorf("artifact kernel release %s is the running kernel; build with a unique LOCALVERSION", krel)
	}
	dst := filepath.Join(modulesRoot, krel)
	if _, err := os.Stat(dst); err == nil {
		owner := readTrim(filepath.Join(dst, markerFile))
		if owner == "" {
			return "", fmt.Errorf("%s already exists and was not installed by the lab; build with a unique LOCALVERSION", dst)
		}
		if owner != job {
			return "", fmt.Errorf("%s belongs to lab job %s; clean that job up first", dst, owner)
		}
		os.RemoveAll(dst)
	}
	if err := os.Rename(src, dst); err != nil {
		if out, err := combinedGroup(exec.CommandContext(ctx, "cp", "-a", src, dst)); err != nil {
			os.RemoveAll(dst) // a copy cut part way; dst was not there before
			return "", fmt.Errorf("install modules: %v: %s", err, out)
		}
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dst)
		}
	}()
	if err := os.WriteFile(filepath.Join(dst, markerFile), []byte(job), 0o644); err != nil {
		return "", fmt.Errorf("mark modules: %w", err)
	}
	if image == filepath.Join(src, filepath.Base(image)) {
		image = filepath.Join(dst, filepath.Base(image))
	}
	if out, err := combinedGroup(exec.CommandContext(ctx, "depmod", "-a", krel)); err != nil {
		return "", fmt.Errorf("depmod: %v: %s", err, out)
	}
	if err := boot(krel, image); err != nil {
		return "", err
	}
	return krel, nil
}

// grubBootFiles copies the kernel next to its entry and builds its initramfs.
func grubBootFiles(ctx context.Context, krel, image, bootDir string) error {
	if out, err := combinedGroup(exec.CommandContext(ctx, "cp", image, filepath.Join(bootDir, "vmlinuz"))); err != nil {
		return fmt.Errorf("copy image: %v: %s", err, out)
	}
	ictx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	initrd := filepath.Join(bootDir, "initramfs.img")
	var cmd *exec.Cmd
	if _, err := exec.LookPath("mkinitcpio"); err == nil {
		cmd = exec.CommandContext(ictx, "mkinitcpio", "-k", krel, "-g", initrd)
	} else {
		cmd = exec.CommandContext(ictx, "dracut", "--force", "--kver", krel, initrd)
	}
	if out, err := combinedGroup(cmd); err != nil {
		return fmt.Errorf("initramfs: %v: %s", err, lastLines(string(out), 15))
	}
	return nil
}

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, "\n")
}

// sweepStaleStagedJobs removes stale per-job stage directories under stage,
// preserving keepJob (being staged now), current (the currently booted job),
// and any job owned by an active candidate.json or candidate boot. When
// candidate state is active without a known job ID, all stage directories are
// left untouched.
func (l *Linux) sweepStaleStagedJobs(b bootloader, stage, keepJob, current, cmdline string) bool {
	if stage == "" {
		return false
	}
	candActive, candJob := readCandidateOwnership(l.WorkDir, cmdline)
	if candActive && candJob == "" {
		return false
	}
	entries, err := os.ReadDir(stage)
	if err != nil {
		return false
	}
	changed := false
	for _, entry := range entries {
		j := entry.Name()
		if j == "" || strings.ContainsAny(j, "/. ") {
			continue
		}
		if j == keepJob || (current != "" && j == current) || (candActive && j == candJob) {
			continue
		}
		if b != nil && b.armed() == entryPrefix+j {
			_ = b.disarm()
		}
		l.removeJobIn(stage, j)
		changed = true
	}
	return changed
}

// sweepOrphanModules removes the modules of lab jobs that are no longer
// staged: marked with markerFile, with no stage dir for the job. Never the
// running or known-good kernel, never an unmarked dir, and nothing without
// running, known-good and stage paths to guard against.
func sweepOrphanModules(running, knownGood, stage string) {
	if running == "" || knownGood == "" || stage == "" {
		return
	}
	marks, _ := filepath.Glob(filepath.Join(modulesRoot, "*", markerFile))
	for _, m := range marks {
		dir, job := filepath.Dir(m), readTrim(m)
		if krel := filepath.Base(dir); job == "" || strings.ContainsAny(job, "/. ") || krel == running || krel == knownGood {
			continue
		}
		if _, err := os.Stat(filepath.Join(stage, job)); os.IsNotExist(err) {
			os.RemoveAll(dir)
		}
	}
}

// removeJobModules deletes krel's modules dir when it belongs to job and is
// not the running kernel.
func removeJobModules(job, krel, running string) {
	if krel == "" || krel == running {
		return
	}
	dst := filepath.Join(modulesRoot, krel)
	if readTrim(filepath.Join(dst, markerFile)) == job {
		os.RemoveAll(dst)
	}
}

// writeStagedKrel records krel in bootDir/krel; if writing fails, it cleans up
// the modules installed for job since removeJob won't find krel on disk.
func writeStagedKrel(bootDir, job, krel, running string) error {
	if err := os.WriteFile(filepath.Join(bootDir, "krel"), []byte(krel), 0o644); err != nil {
		removeJobModules(job, krel, running)
		return fmt.Errorf("record staged kernel: %w", err)
	}
	return nil
}

func stageDirFor(kg *KnownGood) string {
	if kg != nil && kg.StageDir != "" {
		return kg.StageDir
	}
	return defaultStage
}

// removeJob deletes everything a job staged, except modules of the running kernel.
func (l *Linux) removeJob(job string) error {
	return l.removeJobIn(stageDir(), job)
}

func (l *Linux) removeJobIn(stage, job string) error {
	bootDir := filepath.Join(stage, job)
	krel := readTrim(filepath.Join(bootDir, "krel"))
	_, running, _ := l.Identity()
	removeJobModules(job, krel, running)
	os.RemoveAll(bootDir)
	os.RemoveAll(l.jobDir(job))
	return nil
}

func (l *Linux) Cleanup(job string, all bool) (err error) {
	l.guards.settle(settleWait)
	defer flushed(&err)
	return cleanupAfterMesa(l.cleanupMesa(job, all), func() error { return l.cleanupKernel(job, all) })
}

// A preserved/unreadable Mesa prefix is an error, not permission to skip the
// independent kernel/entry/one-shot cleanup. Return both failures honestly.
func cleanupAfterMesa(mesaErr error, kernelCleanup func() error) error {
	return errors.Join(mesaErr, kernelCleanup())
}

func (l *Linux) cleanupKernel(job string, all bool) error {
	l.stageMu.Lock()
	defer l.stageMu.Unlock()
	g, err := detectBootloader()
	if err != nil {
		return err
	}
	kg, kgErr := l.knownGood()
	stage := stageDir()
	if kgErr == nil {
		stage = stageDirFor(kg)
	}
	_, running, cmdline := l.Identity()
	current := jobTag(cmdline)
	candActive, candJob := readCandidateOwnership(l.WorkDir, cmdline)
	var jobs []string
	if all {
		dirs, _ := filepath.Glob(filepath.Join(stage, "*"))
		for _, d := range dirs {
			jobs = append(jobs, filepath.Base(d))
		}
	} else if job != "" {
		jobs = []string{job}
	}
	espChanged := all
	for _, j := range jobs {
		if j == current {
			continue // still running on it
		}
		if all && candActive && (candJob == "" || j == candJob) {
			continue // owned by active (or unreadable) candidate.json
		}
		if g.armed() == entryPrefix+j {
			g.disarm()
			espChanged = true
		}
		if _, err := os.Lstat(filepath.Join(stage, j)); !errors.Is(err, os.ErrNotExist) {
			espChanged = true
		}
		l.removeJobIn(stage, j)
	}
	var m1n1Err error
	if all {
		if lim, ok := g.(*limineLayout); ok && lim.ESP.Target != "" {
			m1n1Err = sweepUnownedM1N1Leftovers(l.WorkDir, filepath.Join(lim.ESP.Target, "m1n1"), cmdline)
		}
	}
	if kgErr == nil {
		sweepOrphanModules(running, kg.Kernel, stage)
	}
	if all && (!candActive || (candJob != "" && g.armed() != entryPrefix+candJob)) {
		g.disarm()
	}
	if gr, ok := g.(*grubLayout); ok {
		return errors.Join(m1n1Err, gr.writeEntriesFrom(stage))
	}
	if !espChanged {
		if lim, ok := g.(*limineLayout); ok {
			for _, j := range jobs {
				if j == current {
					continue
				}
				if has, err := lim.hasEntry(j); err != nil || has {
					espChanged = true
					break
				}
			}
		} else {
			espChanged = true
		}
	}
	if !espChanged {
		return m1n1Err
	}
	return errors.Join(m1n1Err, g.writeEntries())
}
