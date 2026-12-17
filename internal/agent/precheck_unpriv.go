package agent

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// UnprivilegedFacts is what `lab lend` reads on a Mac without root before
// starting GitHub sign-in, so a non-Omarchy machine or passphrase-encrypted
// disk stops immediately without opening a browser or prompting for sudo.
type UnprivilegedFacts struct {
	OS                   string
	EUID                 int
	Compatible           []string
	NotOmarchy           string
	ServerMarker         string
	AgentUnitSeen        bool
	Cmdline              string
	Passphrase           string
	PassphraseRootLimine bool
	Missing              []string
	OnBattery            bool
	Portable             bool
}

// UnprivilegedCheck is the result of `lab lend`'s pre-sign-in check.
type UnprivilegedCheck struct {
	Compatible []string
	Portable   bool
	OtherLab   bool
	// Passphrase says why the disk waits for a passphrase at every start, when
	// it does. PassphraseRootLimine is true only when a single Limine root
	// volume is the sole passphrase stop, which lab-only auto-unlock can fix.
	Passphrase           string
	PassphraseRootLimine bool
	Stops                []string
	Warnings             []string
}

// ReadUnprivilegedFacts inspects this Mac without root for `lab lend`.
func ReadUnprivilegedFacts() UnprivilegedFacts {
	home, _ := os.UserHomeDir()
	f := UnprivilegedFacts{
		OS:   runtime.GOOS,
		EUID: os.Geteuid(),
	}
	if c := readTrim("/proc/device-tree/compatible"); c != "" {
		for _, s := range strings.Split(c, "\x00") {
			if s = strings.TrimSpace(s); s != "" {
				f.Compatible = append(f.Compatible, s)
			}
		}
	}
	if f.OS != "linux" {
		return f
	}
	f.NotOmarchy = notOmarchy("/", home)
	f.ServerMarker = readTrim(filepath.Join(workDir, serverFile))
	f.AgentUnitSeen = exists(unitPath)
	f.Cmdline = readTrim("/proc/cmdline")
	root, _ := findMount("/")
	boot, _ := findMount("/boot")
	f.Passphrase, f.PassphraseRootLimine = unprivilegedPassphraseCheck("/", root.Source, boot.Source)
	f.Missing = unprivilegedMissingTools()
	f.OnBattery = onBattery("/sys/class/power_supply")
	f.Portable = hasSystemBattery("/sys/class/power_supply")
	return f
}

type unprivBootloader int

const (
	unprivBootloaderUnknown unprivBootloader = iota
	unprivBootloaderLimine
	unprivBootloaderGrub
)

func unprivilegedPassphraseCheck(root, rootSource, bootSource string) (why string, rootOnLimineOnly bool) {
	// If /etc/crypttab.initramfs exists but is unreadable without root (e.g.
	// 0600 lab-only-autounlock keyfile entries), defer the passphrase check to
	// root `lab-agent setup` rather than reporting a false positive.
	if unreadableFile(filepath.Join(root, "etc/crypttab.initramfs")) || unreadableFile(filepath.Join(root, "etc/crypttab")) {
		return "", false
	}
	loader := detectUnprivilegedBootloader(root)
	p := encryptedRootCheck(root, rootSource, bootSource, loader == unprivBootloaderGrub)
	return p.why, loader == unprivBootloaderLimine && p.rootOnLimineOnly
}

// detectUnprivilegedBootloader identifies whether root boots Limine or GRUB
// without needing root privileges. Unlike detectBootloader, it tolerates an
// unreadable (0700) ESP and never treats /etc/default/grub alone as proof of
// GRUB, because supported Omarchy Limine Macs keep /etc/default/grub as the
// shared cmdline source for omarchy-mac-limine-cmdline.
func detectUnprivilegedBootloader(root string) unprivBootloader {
	return detectUnprivilegedBootloaderWith(root, omarchyLimineGate(root))
}

func detectUnprivilegedBootloaderWith(root string, limineGate func() (found, active bool)) unprivBootloader {
	espDirs := []string{"boot/efi", "efi", "boot"}
	efiLoaderChecked := false
	for _, esp := range espDirs {
		bin, err := os.ReadFile(filepath.Join(root, esp, "EFI/BOOT/BOOTAA64.EFI"))
		if err == nil {
			if bytes.Contains(bin, []byte("limine.conf")) {
				return unprivBootloaderLimine
			}
			efiLoaderChecked = true
		}
	}
	if !efiLoaderChecked {
		for _, esp := range espDirs {
			for _, rel := range limineConfPaths {
				if regularFileExists(filepath.Join(root, esp, rel)) {
					return unprivBootloaderLimine
				}
			}
		}
		if omarchyLimineActive(root, limineGate) {
			return unprivBootloaderLimine
		}
	}
	for _, rel := range []string{
		"boot/grub/grub.cfg",
		"efi/grub/grub.cfg",
		"boot/efi/grub/grub.cfg",
		"boot/efi/EFI/arch/grub.cfg",
		"efi/EFI/arch/grub.cfg",
	} {
		if regularFileExists(filepath.Join(root, rel)) {
			return unprivBootloaderGrub
		}
	}
	return unprivBootloaderUnknown
}

func omarchyLimineActive(root string, limineGate func() (found, active bool)) bool {
	if limineGate != nil {
		if found, active := limineGate(); found {
			return active
		}
	}
	return regularFileExists(filepath.Join(root, "var/lib/omarchy/limine.enabled")) &&
		regularFileExists(filepath.Join(root, "etc/default/limine")) &&
		executableFileExists(filepath.Join(root, "usr/bin/limine-update"))
}

func omarchyLimineGate(root string) func() (found, active bool) {
	return func() (bool, bool) {
		if root != "/" {
			return false, false
		}
		bin, err := exec.LookPath("omarchy-mac-limine-active")
		if err != nil {
			return false, false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return true, exec.CommandContext(ctx, bin).Run() == nil
	}
}

func regularFileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func executableFileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

func unreadableFile(path string) bool {
	if _, err := os.Stat(path); err != nil {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return os.IsPermission(err)
	}
	f.Close()
	return false
}

func hasSystemBattery(dir string) bool {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	var names []string
	for _, e := range ents {
		if readTrim(filepath.Join(dir, e.Name(), "type")) == "Battery" {
			names = append(names, e.Name())
		}
	}
	return pickSystemBattery(dir, names) != ""
}

func unprivilegedMissingTools() []string {
	var missing []string
	for _, bin := range []string{"sudo", "findmnt", "tar", "depmod", "journalctl", "ssh-keygen", "sha256sum"} {
		if _, err := exec.LookPath(bin); err != nil {
			missing = append(missing, "missing "+bin)
		}
	}
	if _, err := exec.LookPath("mkinitcpio"); err != nil {
		if _, err := exec.LookPath("dracut"); err != nil {
			missing = append(missing, "no initramfs generator (mkinitcpio or dracut)")
		}
	}
	return missing
}

// UnprivilegedPrecheck runs `lab lend`'s pre-sign-in checks on this Mac.
func UnprivilegedPrecheck(server string) UnprivilegedCheck {
	return EvaluateUnprivilegedPrecheck(ReadUnprivilegedFacts(), server)
}

// EvaluateUnprivilegedPrecheck judges f before `lab lend` talks to labd.
func EvaluateUnprivilegedPrecheck(f UnprivilegedFacts, server string) UnprivilegedCheck {
	const tests = ": the lab tests Omarchy on Apple Silicon Macs"
	out := UnprivilegedCheck{Compatible: f.Compatible, Portable: f.Portable}
	apple := slices.ContainsFunc(f.Compatible, func(c string) bool { return strings.HasPrefix(c, "apple,") })
	switch {
	case f.OS != "linux":
		out.Stops = []string{"this system is " + f.OS + ", not Linux" + tests}
		return out
	case !apple:
		out.Stops = []string{"this is not an Apple Silicon Mac (its device tree names no Apple machine)" + tests}
		return out
	case f.NotOmarchy != "":
		out.Stops = []string{"this system is not Omarchy (" + f.NotOmarchy + ")" + tests}
		return out
	case f.EUID == 0:
		out.Stops = []string{"run lab lend as yourself, not as root: it asks for sudo itself, and the Mac is lent by the person who runs it"}
		return out
	}
	stop := func(format string, a ...any) { out.Stops = append(out.Stops, fmt.Sprintf(format, a...)) }
	base := strings.TrimRight(server, "/")
	if f.ServerMarker != "" && sameLab(f.ServerMarker, server) {
		stop("this Mac is already in this lab: My Macs shows it (%s/my-macs)", base)
	} else if f.ServerMarker != "" || f.AgentUnitSeen {
		out.OtherLab = true
	}
	if tag := jobTag(f.Cmdline); tag != "" {
		stop("this Mac is running a lab kernel (job %s): restart into your own kernel first", tag)
	}
	if f.Passphrase != "" {
		out.Passphrase = f.Passphrase
		out.PassphraseRootLimine = f.PassphraseRootLimine
		stop("the disk waits for a passphrase at every start (%s), and the lab restarts the Mac unattended. Two ways out: reinstall Omarchy without encryption, or run `lab autounlock enable` (then reboot) on a lab-only install (whoever holds the Mac can then read that disk)", f.Passphrase)
	}
	out.Stops = append(out.Stops, f.Missing...)
	if f.OnBattery {
		out.Warnings = append(out.Warnings, "this Mac is on battery: jobs start only on AC power")
	}
	return out
}
