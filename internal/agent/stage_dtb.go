package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// On an Apple Silicon Mac the kernel does not bring its device tree: m1n1
// hands it the one boot.bin carries, the known-good kernel package's. A lab
// kernel that ships device trees of its own (kbuild's dtbs_install, under
// usr/lib/modules/<krel>/dtbs) would otherwise boot on the package's, without
// the nodes it was built for (apple,t8103-sleep for apple-sleep, say). So a
// lab stage builds boot.bin from the known-good m1n1, U-Boot and m1n1.conf
// with the lab kernel's device trees, keeps the old one as boot-prev.bin, and
// the job's cleanup puts it back.

// kernelDTBMarker in a job's stage dir says the job changed boot.bin.
const kernelDTBMarker = "boot-loader"

// kernelDTBHost is where a lab stage finds m1n1's boot.bin and the parts it
// is built from; tests fake Run.
type kernelDTBHost struct {
	Run       func(ctx context.Context, env []string, name string, args ...string) ([]byte, error)
	M1N1Dir   string // <esp>/m1n1; "" on a Mac that does not boot through m1n1
	BootFiles string // the known-good m1n1.bin and u-boot-nodtb.bin: /usr/lib/asahi-boot
	Config    string // the known-good m1n1.conf: /etc/m1n1.conf
}

// linuxKernelDTBHost is this Mac's: only an arm64 Mac whose ESP has
// m1n1/boot.bin boots through m1n1; any other has no M1N1Dir, and its lab
// stages change nothing but the UKI, as before.
func linuxKernelDTBHost() *kernelDTBHost {
	h := &kernelDTBHost{
		Run: func(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Env = env
			return combinedGroup(cmd)
		},
		BootFiles: "/usr/lib/asahi-boot", Config: "/etc/m1n1.conf",
	}
	if runtime.GOARCH != "arm64" {
		return h
	}
	esp, err := findESP()
	if err != nil {
		return h
	}
	if _, err := os.Stat(filepath.Join(esp.Target, "m1n1", "boot.bin")); err == nil {
		h.M1N1Dir = filepath.Join(esp.Target, "m1n1")
	}
	return h
}

// kernelDTBs is the glob of the device trees kernel dir mods ships, as
// update-m1n1 takes it, or "" when it ships none.
func kernelDTBs(mods string) string {
	for _, g := range []string{filepath.Join(mods, "dtbs", "apple", "*.dtb"), filepath.Join(mods, "dtbs", "*.dtb")} {
		if m, _ := filepath.Glob(g); len(m) > 0 {
			return g
		}
	}
	return ""
}

// stage builds boot.bin for job's kernel, its modules in mods, when the Mac
// boots through m1n1 and the kernel ships device trees. A build that is not
// sound leaves boot.bin as it was.
func (h *kernelDTBHost) stage(ctx context.Context, stage, job, mods string) error {
	if h.M1N1Dir == "" {
		return nil
	}
	dtbs := kernelDTBs(mods)
	if dtbs == "" {
		return nil
	}
	others, _ := filepath.Glob(filepath.Join(stage, "*", kernelDTBMarker))
	for _, o := range others {
		if j := filepath.Base(filepath.Dir(o)); j != job {
			return fmt.Errorf("lab job %s still holds boot.bin; clean it up first", j)
		}
	}
	m1n1 := filepath.Join(h.BootFiles, "m1n1.bin")
	uboot := filepath.Join(h.BootFiles, "u-boot-nodtb.bin")
	for _, f := range []string{m1n1, uboot} {
		if _, err := os.Stat(f); err != nil {
			return fmt.Errorf("no %s, so no boot.bin can be built with the kernel's device trees; boot.bin is unchanged", f)
		}
	}
	cur := filepath.Join(h.M1N1Dir, "boot.bin")
	prev := filepath.Join(h.M1N1Dir, bootBinPrev)
	staged := filepath.Join(h.M1N1Dir, bootBinStaged)
	marker := filepath.Join(stage, job, kernelDTBMarker)
	if err := copyFile(cur, prev); err != nil {
		return fmt.Errorf("keeping boot.bin: %w", err)
	}
	if err := syncFile(prev); err != nil {
		return err
	}
	// The marker once boot-prev.bin is the known-good one: cleanup reads it
	// to put boot.bin back.
	if err := os.WriteFile(marker, []byte(dtbs+"\n"), 0o644); err != nil {
		return err
	}
	fail := func(err error) error {
		os.Remove(staged)
		os.Remove(staged + ".new")
		os.Remove(marker)
		return err
	}
	os.Remove(staged)
	env := append(os.Environ(), "M1N1="+m1n1, "U_BOOT="+uboot, "DTBS="+dtbs, "CONFIG="+h.Config)
	if out, err := h.Run(ctx, env, "update-m1n1", staged); err != nil {
		return fail(fmt.Errorf("update-m1n1: %v: %s; boot.bin is unchanged", err, lastLines(string(out), 15)))
	}
	if err := checkBootBin(staged, m1n1, uboot); err != nil {
		return fail(fmt.Errorf("the boot.bin built with the kernel's device trees is not sound, so boot.bin is unchanged: %w", err))
	}
	if err := syncFile(staged); err != nil {
		return fail(err)
	}
	if err := os.Rename(staged, cur); err != nil {
		return fail(err)
	}
	return syncFile(cur)
}

// cleanup puts the known-good boot.bin back after job changed it. The marker
// stays when that fails, so a later cleanup tries again.
func (h *kernelDTBHost) cleanup(stage, job string) error {
	marker := filepath.Join(stage, job, kernelDTBMarker)
	if _, err := os.Stat(marker); err != nil {
		return nil
	}
	if h.M1N1Dir == "" {
		return fmt.Errorf("lab job %s changed boot.bin, but no m1n1/boot.bin is on the ESP to put back", job)
	}
	if err := restoreBootBin(h.M1N1Dir); err != nil {
		return err
	}
	return os.Remove(marker)
}

// restoreBootBin puts the known-good boot.bin, kept as boot-prev.bin, back.
func restoreBootBin(dir string) error {
	prev := filepath.Join(dir, bootBinPrev)
	staged := filepath.Join(dir, bootBinStaged)
	if _, err := os.Stat(prev); err != nil {
		return fmt.Errorf("putting the known-good boot loader back: %w; boot.bin is still the lab kernel's", err)
	}
	if err := copyFile(prev, staged); err != nil {
		return err
	}
	if err := syncFile(staged); err != nil {
		return err
	}
	cur := filepath.Join(dir, "boot.bin")
	if err := os.Rename(staged, cur); err != nil {
		return err
	}
	return syncFile(cur)
}
