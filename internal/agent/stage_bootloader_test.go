package agent

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// boardDTB is a device tree of n bytes whose root lists compat.
func boardDTB(n int, compat string) []byte {
	b := testDTB(n)
	copy(b[40:], compat)
	return b
}

// testKernelRoot is a system with its own m1n1 and U-Boot and a lab-built
// kernel krel whose dtbs_install put its device trees in dtbs/apple.
func testKernelRoot(t *testing.T, krel string, dtbs map[string][]byte) string {
	t.Helper()
	root := t.TempDir()
	boot := filepath.Join(root, "usr/lib/asahi-boot")
	os.MkdirAll(boot, 0o755)
	os.WriteFile(filepath.Join(boot, "m1n1.bin"), testM1N1, 0o644)
	os.WriteFile(filepath.Join(boot, "u-boot-nodtb.bin"), testUBoot, 0o644)
	d := filepath.Join(root, "usr/lib/modules", krel, "dtbs", "apple")
	os.MkdirAll(d, 0o755)
	for name, b := range dtbs {
		os.WriteFile(filepath.Join(d, name), b, 0o644)
	}
	return root
}

func TestATestKernelsDeviceTreesGoInBootBinAndComeOutWithTheJob(t *testing.T) {
	f := newCandidateMac(t)
	krel := "7.3.0-lab30dd09b1-8c67"
	j313 := boardDTB(128, "apple,j313\x00apple,t8103\x00apple,arm-platform\x00")
	j293 := boardDTB(96, "apple,j293\x00apple,t8103\x00apple,arm-platform\x00")
	root := testKernelRoot(t, krel, map[string][]byte{"t8103-j293.dtb": j293, "t8103-j313.dtb": j313})
	bootDir := t.TempDir()

	swapped, err := testBootLoader(context.Background(), f.h, root, krel, "apple,j313", f.h.WorkDir, bootDir)
	if err != nil || !swapped {
		t.Fatalf("swapped %v, err %v: a test kernel staged as a UKI alone boots with the package's device tree", swapped, err)
	}
	now, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin"))
	want := testBootBin(testM1N1, append(append([]byte{}, j293...), j313...), testUBoot, "chosen.foo=1\n")
	if !bytes.Equal(now, want) {
		t.Fatalf("boot.bin is %d bytes, want the Mac's m1n1 and U-Boot with the test kernel's device trees (%d)", len(now), len(want))
	}
	if prev, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, bootBinPrev)); string(prev) != "old boot.bin" {
		t.Fatalf("boot-prev.bin = %q", prev)
	}
	env := strings.Join(f.envs["update-m1n1"], " ")
	for _, w := range []string{
		"M1N1=" + filepath.Join(root, "usr/lib/asahi-boot/m1n1.bin"),
		"U_BOOT=" + filepath.Join(root, "usr/lib/asahi-boot/u-boot-nodtb.bin"),
		"DTBS=" + filepath.Join(root, "usr/lib/modules", krel, "dtbs", "apple", "*.dtb"),
	} {
		if !strings.Contains(env, w) {
			t.Errorf("update-m1n1 env has no %s: %q", w, env)
		}
	}

	if err := restoreTestBootLoader(bootDir); err != nil {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); string(now) != "old boot.bin" {
		t.Fatalf("removing the job left boot.bin %d bytes, not the known-good one", len(now))
	}
	if _, err := os.Stat(filepath.Join(bootDir, bootLoaderMarker)); err == nil {
		t.Fatal("the marker outlived the restore")
	}
}

func TestATestKernelWithoutThisMacsDeviceTreeLeavesBootBinAlone(t *testing.T) {
	krel := "7.3.0-labx"
	for _, c := range []struct{ name, board string }{
		{"another board's trees only", "apple,j313"},
		{"not an Apple Silicon board", "raspberrypi,4-model-b"},
	} {
		f := newCandidateMac(t)
		root := testKernelRoot(t, krel, map[string][]byte{"t8103-j293.dtb": boardDTB(96, "apple,j293\x00apple,t8103\x00")})
		bootDir := t.TempDir()
		swapped, err := testBootLoader(context.Background(), f.h, root, krel, c.board, f.h.WorkDir, bootDir)
		if err != nil || swapped || f.ran("update-m1n1") != nil {
			t.Fatalf("%s: swapped %v, err %v, update-m1n1 %q", c.name, swapped, err, f.ran("update-m1n1"))
		}
		if now, _ := os.ReadFile(filepath.Join(f.h.M1N1Dir, "boot.bin")); string(now) != "old boot.bin" {
			t.Fatalf("%s: boot.bin changed", c.name)
		}
		if err := restoreTestBootLoader(bootDir); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
}

func TestATestKernelsBootBinWaitsForACandidatesToGoBack(t *testing.T) {
	f := newCandidateMac(t)
	krel := "7.3.0-laby"
	root := testKernelRoot(t, krel, map[string][]byte{"t8103-j313.dtb": boardDTB(128, "apple,j313\x00")})
	os.MkdirAll(f.h.WorkDir, 0o755)
	if err := writeJSONAtomic(filepath.Join(f.h.WorkDir, candidateState), candidateRecord{Job: "j0", Set: "s", BootLoader: true}); err != nil {
		t.Fatal(err)
	}
	_, err := testBootLoader(context.Background(), f.h, root, krel, "apple,j313", f.h.WorkDir, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "j0") || f.ran("update-m1n1") != nil {
		t.Fatalf("err = %v, update-m1n1 %q", err, f.ran("update-m1n1"))
	}
}
