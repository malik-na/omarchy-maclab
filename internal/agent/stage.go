package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	defer flushed(&err)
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
	bootDir := filepath.Join(stageDir(), job)
	if err := os.MkdirAll(bootDir, 0o755); err != nil {
		return res, err
	}
	if lim, ok := b.(*limineLayout); ok {
		if a.Installed != nil {
			in := *a.Installed
			in.Cmdline = withLabBootParams(in.Cmdline, labBootOpenTimeout(a))
			return l.stageInstalled(job, &in, lim, bootDir)
		}
		return l.stageLimine(ctx, job, a, kg, lim, bootDir, fetch)
	}
	if a.Installed != nil {
		return res, errors.New("installed-kernel jobs need Limine (they boot the installer's UKI entry)")
	}
	g := b.(*grubLayout)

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
			l.removeJob(job)
			return res, err
		}
		var lerr error
		if linux, uuid, fstype, lerr = grubLocate(filepath.Join(bootDir, "vmlinuz")); lerr != nil {
			l.removeJob(job)
			return res, lerr
		}
		initrd = filepath.Join(filepath.Dir(linux), "initramfs.img")
	}

	cmdline, err := stageCmdline(kg.Cmdline, stockCmdline, a, job)
	if err != nil {
		l.removeJob(job)
		return res, err
	}
	title := fmt.Sprintf("maclab %s: %s", job, krel)
	os.WriteFile(filepath.Join(bootDir, "krel"), []byte(krel), 0o644)
	if err := os.WriteFile(filepath.Join(bootDir, "entry.cfg"), []byte(g.entryText(job, title, linux, initrd, cmdline, uuid, fstype)), 0o644); err != nil {
		return res, err
	}
	if err := g.writeEntries(); err != nil {
		return res, err
	}
	return api.StageResult{KernelRelease: krel, Entry: entryPrefix + job, Cmdline: cmdline, NoAppleWDT: a.Artifact != "" && !hasAppleWDT(krel)}, nil
}

// stageLimine stages a job as a UKI on the ESP and lists it in limine.conf.
// Without an artifact it boots the known-good kernel through the one-shot.
func (l *Linux) stageLimine(ctx context.Context, job string, a api.StageArgs, kg *KnownGood, lim *limineLayout, bootDir string, fetch Fetcher) (api.StageResult, error) {
	var res api.StageResult
	cmdline, err := stageCmdline(kg.Cmdline, stockCmdline, a, job)
	if err != nil {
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
	if err == nil && a.Artifact != "" {
		err = l.stageBootLoader(ctx, krel, bootDir)
	}
	if err != nil {
		l.removeJob(job)
		lim.writeEntries()
		return res, err
	}
	title := fmt.Sprintf("maclab %s: %s", job, krel)
	os.WriteFile(filepath.Join(bootDir, "krel"), []byte(krel), 0o644)
	if err := os.WriteFile(filepath.Join(bootDir, limineEntry), []byte(lim.entryText(job, title)), 0o644); err != nil {
		return res, err
	}
	if err := lim.writeEntries(); err != nil {
		return res, err
	}
	return api.StageResult{KernelRelease: krel, Entry: entryPrefix + job, Cmdline: cmdline, NoAppleWDT: a.Artifact != "" && !hasAppleWDT(krel)}, nil
}

// bootLoaderMarker in a job's stage dir names the m1n1 directory whose
// boot.bin the job rebuilt; removing the job puts boot-prev.bin back there.
const bootLoaderMarker = "boot-loader"

// stageBootLoader carries a test kernel's device trees in boot.bin. m1n1
// hands the kernel the device tree boot.bin holds, not one beside the UKI, so
// a test kernel staged as a UKI alone boots with the Mac's package device
// tree, and nodes only its own tree has (apple,t8103-sleep) never reach it.
func (l *Linux) stageBootLoader(ctx context.Context, krel, bootDir string) error {
	esp, err := findESP()
	if err != nil {
		return nil
	}
	h := &candidateHost{
		Run: func(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Env = env
			return combinedGroup(cmd)
		},
		M1N1Dir: filepath.Join(esp.Target, "m1n1"),
	}
	b, _ := os.ReadFile("/proc/device-tree/compatible")
	board, _, _ := strings.Cut(string(b), "\x00")
	_, err = testBootLoader(ctx, h, "/", krel, board, l.WorkDir, bootDir)
	return err
}

// testBootLoader rebuilds boot.bin under h.M1N1Dir from root's own m1n1,
// U-Boot and m1n1.conf (as pacman's hook does) and kernel krel's device
// trees, keeping the old one as boot-prev.bin, and marks bootDir so removing
// the job puts it back. Only on an Apple Silicon Mac (board apple,…) with a
// boot.bin, and only for a kernel that carries this board's device tree:
// otherwise nothing changes, and the test boots as before. true is a
// rebuilt boot.bin.
func testBootLoader(ctx context.Context, h *candidateHost, root, krel, board, workDir, bootDir string) (bool, error) {
	if !strings.HasPrefix(board, "apple,") {
		return false, nil
	}
	if _, err := os.Stat(filepath.Join(h.M1N1Dir, "boot.bin")); err != nil {
		return false, nil
	}
	for _, f := range []string{"usr/lib/asahi-boot/m1n1.bin", "usr/lib/asahi-boot/u-boot-nodtb.bin"} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			return false, nil
		}
	}
	dtbs := kernelDTBs(root, krel)
	if dtbs == "" || !dtbsHaveBoard(dtbs, board) {
		return false, nil
	}
	var rec candidateRecord
	if b, err := os.ReadFile(filepath.Join(workDir, candidateState)); err == nil && json.Unmarshal(b, &rec) == nil && rec.BootLoader {
		return false, fmt.Errorf("candidate %s's boot.bin is still in place; clean it up before a test kernel's", rec.Job)
	}
	// The marker first: removing the job reads it to put boot.bin back.
	if err := os.WriteFile(filepath.Join(bootDir, bootLoaderMarker), []byte(h.M1N1Dir+"\n"), 0o644); err != nil {
		return false, err
	}
	if err := h.swapBootLoader(ctx, root, krel); err != nil {
		os.Remove(filepath.Join(bootDir, bootLoaderMarker))
		return false, err
	}
	return true, nil
}

// dtbsHaveBoard is whether one of the device trees glob matches lists board
// as a compatible.
func dtbsHaveBoard(glob, board string) bool {
	m, _ := filepath.Glob(glob)
	for _, p := range m {
		if b, err := os.ReadFile(p); err == nil && bytes.Contains(b, []byte(board+"\x00")) {
			return true
		}
	}
	return false
}

// restoreTestBootLoader puts back the boot.bin a job's testBootLoader
// replaced, if it replaced one.
func restoreTestBootLoader(bootDir string) error {
	dir := readTrim(filepath.Join(bootDir, bootLoaderMarker))
	if dir == "" {
		return nil
	}
	if err := (&candidateHost{M1N1Dir: dir}).restoreBootLoader(); err != nil {
		return err
	}
	return os.Remove(filepath.Join(bootDir, bootLoaderMarker))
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
func (l *Linux) install(ctx context.Context, job, sha string, fetch Fetcher, boot func(krel, image string) error) (string, error) {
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
	dst := "/usr/lib/modules/" + krel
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
	os.WriteFile(filepath.Join(dst, markerFile), []byte(job), 0o644)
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

// removeJob deletes everything a job staged, except modules of the running kernel.
func (l *Linux) removeJob(job string) error {
	bootDir := filepath.Join(stageDir(), job)
	// boot.bin first: with it not back, the job stays to try again.
	if err := restoreTestBootLoader(bootDir); err != nil {
		return err
	}
	krel := readTrim(filepath.Join(bootDir, "krel"))
	_, running, _ := l.Identity()
	if krel != "" && krel != running {
		dst := "/usr/lib/modules/" + krel
		if readTrim(filepath.Join(dst, markerFile)) == job {
			os.RemoveAll(dst)
		}
	}
	os.RemoveAll(bootDir)
	os.RemoveAll(l.jobDir(job))
	return nil
}

func (l *Linux) Cleanup(job string, all bool) (err error) {
	defer flushed(&err)
	return cleanupAfterMesa(l.cleanupMesa(job, all), func() error { return l.cleanupKernel(job, all) })
}

// A preserved/unreadable Mesa prefix is an error, not permission to skip the
// independent kernel/entry/one-shot cleanup. Return both failures honestly.
func cleanupAfterMesa(mesaErr error, kernelCleanup func() error) error {
	return errors.Join(mesaErr, kernelCleanup())
}

func (l *Linux) cleanupKernel(job string, all bool) error {
	g, err := detectBootloader()
	if err != nil {
		return err
	}
	_, _, cmdline := l.Identity()
	current := jobTag(cmdline)
	var jobs []string
	var errs []error
	if all {
		dirs, _ := filepath.Glob(filepath.Join(stageDir(), "*"))
		for _, d := range dirs {
			jobs = append(jobs, filepath.Base(d))
		}
	} else if job != "" {
		jobs = []string{job}
	}
	for _, j := range jobs {
		if j == current {
			continue // still running on it
		}
		if g.armed() == entryPrefix+j {
			g.disarm()
		}
		errs = append(errs, l.removeJob(j))
	}
	if all {
		g.disarm()
	}
	return errors.Join(append(errs, g.writeEntries())...)
}
