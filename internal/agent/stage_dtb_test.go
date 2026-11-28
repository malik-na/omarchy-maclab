package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeKernelDTBMac struct {
	h     *kernelDTBHost
	stage string
	mods  string
	env   []string
	fail  error
}

func newKernelDTBMac(t *testing.T) *fakeKernelDTBMac {
	t.Helper()
	dir := t.TempDir()
	f := &fakeKernelDTBMac{stage: filepath.Join(dir, "stage"), mods: filepath.Join(dir, "modules", "7.3.0-lab")}
	m1n1Dir := filepath.Join(dir, "esp", "m1n1")
	boot := filepath.Join(dir, "asahi-boot")
	for _, d := range []string{m1n1Dir, boot, filepath.Join(f.stage, "j1"), filepath.Join(f.mods, "dtbs", "apple")} {
		os.MkdirAll(d, 0o755)
	}
	os.WriteFile(filepath.Join(m1n1Dir, "boot.bin"), []byte("package boot.bin"), 0o644)
	os.WriteFile(filepath.Join(boot, "m1n1.bin"), testM1N1, 0o644)
	os.WriteFile(filepath.Join(boot, "u-boot-nodtb.bin"), testUBoot, 0o644)
	os.WriteFile(filepath.Join(f.mods, "dtbs", "apple", "t8103-j313.dtb"), testDTB(80), 0o644)
	os.WriteFile(filepath.Join(f.mods, "dtbs", "apple", "t8103-j274.dtb"), testDTB(64), 0o644)
	f.h = &kernelDTBHost{M1N1Dir: m1n1Dir, BootFiles: boot, Config: filepath.Join(dir, "m1n1.conf"), Run: f.run}
	return f
}

func (f *fakeKernelDTBMac) run(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	f.env = env
	if f.fail != nil {
		return []byte("it broke"), f.fail
	}
	get := func(k string) string {
		for _, e := range env {
			if v, ok := strings.CutPrefix(e, k+"="); ok {
				return v
			}
		}
		return ""
	}
	m, _ := os.ReadFile(get("M1N1"))
	u, _ := os.ReadFile(get("U_BOOT"))
	paths, _ := filepath.Glob(get("DTBS"))
	var dtbs []byte
	for _, p := range paths {
		b, _ := os.ReadFile(p)
		dtbs = append(dtbs, b...)
	}
	return nil, os.WriteFile(args[0], testBootBin(m, dtbs, u, "chosen.foo=1\n"), 0o644)
}

func (f *fakeKernelDTBMac) bootBin() string {
	b, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin"))
	return string(b)
}

// A lab kernel built from a kernel tree ships its own device trees; m1n1 must
// hand those to it, not the package's, and cleanup puts the package's back.
func TestKernelDTBsGoInBootBin(t *testing.T) {
	f := newKernelDTBMac(t)
	if err := f.h.stage(context.Background(), f.stage, "j1", f.mods); err != nil {
		t.Fatal(err)
	}
	want := testBootBin(testM1N1, append(testDTB(64), testDTB(80)...), testUBoot, "chosen.foo=1\n")
	if got := f.bootBin(); !bytes.Equal([]byte(got), want) {
		t.Fatalf("boot.bin is %d bytes, not the one built with the kernel's device trees", len(got))
	}
	if !strings.Contains(strings.Join(f.env, "\n"), "DTBS="+filepath.Join(f.mods, "dtbs", "apple", "*.dtb")) {
		t.Errorf("update-m1n1 did not get the kernel's device trees: %q", f.env)
	}
	if prev, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, bootBinPrev)); string(prev) != "package boot.bin" {
		t.Errorf("boot-prev.bin is %q", prev)
	}
	if _, err := os.Stat(filepath.Join(f.h.M1N1Dir, bootBinStaged)); err == nil {
		t.Error("the staged boot.bin was left behind")
	}
	os.MkdirAll(filepath.Join(f.stage, "j2"), 0o755)
	if err := f.h.stage(context.Background(), f.stage, "j2", f.mods); err == nil || !strings.Contains(err.Error(), "j1 still holds boot.bin") {
		t.Errorf("a second job staged over j1's boot.bin: %v", err)
	}
	if err := f.h.cleanup(f.stage, "j1"); err != nil {
		t.Fatal(err)
	}
	if got := f.bootBin(); got != "package boot.bin" {
		t.Errorf("cleanup left boot.bin %d bytes, not the package's", len(got))
	}
	if _, err := os.Stat(filepath.Join(f.stage, "j1", kernelDTBMarker)); err == nil {
		t.Error("cleanup left the marker")
	}
}

func TestKernelDTBsLeaveBootBin(t *testing.T) {
	for name, c := range map[string]func(f *fakeKernelDTBMac){
		"no m1n1":         func(f *fakeKernelDTBMac) { f.h.M1N1Dir = "" },
		"no device trees": func(f *fakeKernelDTBMac) { os.RemoveAll(filepath.Join(f.mods, "dtbs")) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newKernelDTBMac(t)
			dir := f.h.M1N1Dir
			c(f)
			if err := f.h.stage(context.Background(), f.stage, "j1", f.mods); err != nil {
				t.Fatal(err)
			}
			if f.env != nil {
				t.Error("update-m1n1 ran")
			}
			if b, _ := os.ReadFile(filepath.Join(dir, "boot.bin")); string(b) != "package boot.bin" {
				t.Errorf("boot.bin changed")
			}
			if err := f.h.cleanup(f.stage, "j1"); err != nil {
				t.Error(err)
			}
		})
	}
	t.Run("update-m1n1 fails", func(t *testing.T) {
		f := newKernelDTBMac(t)
		f.fail = errors.New("exit status 1")
		err := f.h.stage(context.Background(), f.stage, "j1", f.mods)
		if err == nil || !strings.Contains(err.Error(), "boot.bin is unchanged") {
			t.Fatalf("err %v", err)
		}
		if f.bootBin() != "package boot.bin" {
			t.Error("boot.bin changed")
		}
		if _, err := os.Stat(filepath.Join(f.stage, "j1", kernelDTBMarker)); err == nil {
			t.Error("a failed build left the marker")
		}
	})
}
