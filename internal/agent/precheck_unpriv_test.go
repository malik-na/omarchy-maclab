package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEvaluateUnprivilegedPrecheck(t *testing.T) {
	good := func() UnprivilegedFacts {
		return UnprivilegedFacts{
			OS:         "linux",
			EUID:       1000,
			Compatible: []string{"apple,j314s", "apple,t6000", "apple,arm-platform"},
			Portable:   true,
		}
	}

	res := EvaluateUnprivilegedPrecheck(good(), "https://lab.omarchy-mac.org")
	if len(res.Stops) != 0 || len(res.Warnings) != 0 || !res.Portable {
		t.Fatalf("good Mac stopped/warned: %+v", res)
	}

	// LUKS passphrase stops immediately without sudo.
	f := good()
	f.Passphrase = "/ is on dm-crypt: root unlocks with a passphrase"
	f.PassphraseRootLimine = true
	res = EvaluateUnprivilegedPrecheck(f, "https://lab.omarchy-mac.org")
	if len(res.Stops) != 1 || !strings.Contains(res.Stops[0], "passphrase") || !strings.Contains(res.Stops[0], "lab autounlock enable") {
		t.Fatalf("LUKS check = %+v", res)
	}
	if res.Passphrase != f.Passphrase || !res.PassphraseRootLimine {
		t.Fatalf("LUKS check should carry root-on-Limine flag for lab lend's offer: %+v", res)
	}

	// Non-root or GRUB passphrase stop still stops, without marking root-on-Limine.
	f = good()
	f.Passphrase = "/etc/crypttab unlocks home with a passphrase"
	f.PassphraseRootLimine = false
	res = EvaluateUnprivilegedPrecheck(f, "https://lab.omarchy-mac.org")
	if len(res.Stops) != 1 || res.Passphrase != f.Passphrase || res.PassphraseRootLimine {
		t.Fatalf("non-root passphrase check = %+v", res)
	}

	// Already in this lab stops immediately via non-secret marker; another lab does not stop here.
	f = good()
	f.ServerMarker = "https://lab.omarchy-mac.org"
	res = EvaluateUnprivilegedPrecheck(f, "https://lab.omarchy-mac.org")
	if len(res.Stops) != 1 || !strings.Contains(res.Stops[0], "already in this lab") {
		t.Fatalf("same lab marker = %+v", res)
	}
	f.ServerMarker = "https://other.example"
	res = EvaluateUnprivilegedPrecheck(f, "https://lab.omarchy-mac.org")
	if len(res.Stops) != 0 {
		t.Fatalf("other lab marker should pass unpriv precheck: %+v", res)
	}

	// Running as root stops.
	f = good()
	f.EUID = 0
	res = EvaluateUnprivilegedPrecheck(f, "https://lab.omarchy-mac.org")
	if len(res.Stops) != 1 || !strings.Contains(res.Stops[0], "not as root") {
		t.Fatalf("root check = %+v", res)
	}

	// Non-Linux stops immediately.
	f = good()
	f.OS = "darwin"
	res = EvaluateUnprivilegedPrecheck(f, "https://lab.omarchy-mac.org")
	if len(res.Stops) != 1 || !strings.Contains(res.Stops[0], "not Linux") {
		t.Fatalf("darwin check = %+v", res)
	}

	// Battery warns but does not stop.
	f = good()
	f.OnBattery = true
	res = EvaluateUnprivilegedPrecheck(f, "https://lab.omarchy-mac.org")
	if len(res.Stops) != 0 || len(res.Warnings) != 1 {
		t.Fatalf("battery check = %+v", res)
	}
}

func TestParseProcStatStartTime(t *testing.T) {
	// Include spaces and parentheses inside comm field to verify LastIndexByte handling.
	line := "12345 (lab (test) worker) S 1 12345 12345 0 -1 4194304 100 0 0 0 10 5 0 0 20 0 4 0 987654321 100000 500 18446744073709551615"
	got, err := parseProcStatStartTime(line)
	if err != nil {
		t.Fatalf("parseProcStatStartTime: %v", err)
	}
	if got != "987654321" {
		t.Fatalf("got %q, want 987654321", got)
	}
	if _, err := parseProcStatStartTime("bad line"); err == nil {
		t.Fatal("expected error on bad line")
	}
}

func TestDetectUnprivilegedBootloader(t *testing.T) {
	cases := []struct {
		name      string
		files     map[string]string
		execs     []string
		lockESP   bool
		wantState unprivBootloader
	}{
		{
			name: "Limine with /etc/default/grub, limine.enabled, /etc/default/limine, limine-update, and unreadable ESP",
			files: map[string]string{
				"etc/default/grub":               "GRUB_CMDLINE_LINUX=\"quiet\"\n",
				"var/lib/omarchy/limine.enabled": "",
				"etc/default/limine":             "ENABLE_UKI=yes\n",
				"usr/bin/limine-update":          "#!/bin/sh\n",
			},
			execs:     []string{"usr/bin/limine-update"},
			lockESP:   true,
			wantState: unprivBootloaderLimine,
		},
		{
			name: "unknown bootloader without limine-update when ESP is unreadable",
			files: map[string]string{
				"etc/default/grub":               "GRUB_CMDLINE_LINUX=\"quiet\"\n",
				"var/lib/omarchy/limine.enabled": "",
				"etc/default/limine":             "ENABLE_UKI=yes\n",
			},
			lockESP:   true,
			wantState: unprivBootloaderUnknown,
		},
		{
			name: "unknown bootloader when limine-update is not executable and ESP is unreadable",
			files: map[string]string{
				"etc/default/grub":               "GRUB_CMDLINE_LINUX=\"quiet\"\n",
				"var/lib/omarchy/limine.enabled": "",
				"etc/default/limine":             "ENABLE_UKI=yes\n",
				"usr/bin/limine-update":          "#!/bin/sh\n",
			},
			lockESP:   true,
			wantState: unprivBootloaderUnknown,
		},
		{
			name: "unknown bootloader with only /etc/default/limine and unreadable ESP",
			files: map[string]string{
				"etc/default/grub":   "GRUB_CMDLINE_LINUX=\"quiet\"\n",
				"etc/default/limine": "ENABLE_UKI=yes\n",
			},
			lockESP:   true,
			wantState: unprivBootloaderUnknown,
		},
		{
			name: "unknown bootloader with only limine.enabled and unreadable ESP",
			files: map[string]string{
				"etc/default/grub":               "GRUB_CMDLINE_LINUX=\"quiet\"\n",
				"var/lib/omarchy/limine.enabled": "",
			},
			lockESP:   true,
			wantState: unprivBootloaderUnknown,
		},
		{
			name: "unknown bootloader with only limine-entry-tool.conf and unreadable ESP",
			files: map[string]string{
				"etc/default/grub":           "GRUB_CMDLINE_LINUX=\"quiet\"\n",
				"etc/limine-entry-tool.conf": "# limine-entry-tool\n",
			},
			lockESP:   true,
			wantState: unprivBootloaderUnknown,
		},
		{
			name: "GRUB when limine.enabled is pending activation alongside /boot/grub/grub.cfg and unreadable ESP",
			files: map[string]string{
				"etc/default/grub":               "GRUB_CMDLINE_LINUX=\"quiet\"\n",
				"var/lib/omarchy/limine.enabled": "",
				"boot/grub/grub.cfg":             "set default=0\n",
			},
			lockESP:   true,
			wantState: unprivBootloaderGrub,
		},
		{
			name: "Limine via readable BOOTAA64.EFI with /etc/default/grub present",
			files: map[string]string{
				"etc/default/grub":               "GRUB_CMDLINE_LINUX=\"quiet\"\n",
				"boot/efi/EFI/BOOT/BOOTAA64.EFI": "binary-with-limine.conf-string",
			},
			wantState: unprivBootloaderLimine,
		},
		{
			name: "Limine via readable /boot/efi/limine.conf with /etc/default/grub present",
			files: map[string]string{
				"etc/default/grub":     "GRUB_CMDLINE_LINUX=\"quiet\"\n",
				"boot/efi/limine.conf": "timeout: 3\n",
			},
			wantState: unprivBootloaderLimine,
		},
		{
			name: "Limine via readable /boot/limine.conf with /etc/default/grub present",
			files: map[string]string{
				"etc/default/grub": "GRUB_CMDLINE_LINUX=\"quiet\"\n",
				"boot/limine.conf": "timeout: 3\n",
			},
			wantState: unprivBootloaderLimine,
		},
		{
			name: "GRUB via /boot/grub/grub.cfg",
			files: map[string]string{
				"etc/default/grub":   "GRUB_CMDLINE_LINUX=\"quiet\"\n",
				"boot/grub/grub.cfg": "set default=0\n",
			},
			lockESP:   true,
			wantState: unprivBootloaderGrub,
		},
		{
			name: "GRUB via /boot/efi/EFI/arch/grub.cfg",
			files: map[string]string{
				"etc/default/grub":           "GRUB_CMDLINE_LINUX=\"quiet\"\n",
				"boot/efi/EFI/arch/grub.cfg": "set default=0\n",
			},
			wantState: unprivBootloaderGrub,
		},
		{
			name: "GRUB wins when readable BOOTAA64.EFI is not Limine despite stale /etc/default/limine",
			files: map[string]string{
				"etc/default/grub":               "GRUB_CMDLINE_LINUX=\"quiet\"\n",
				"etc/default/limine":             "ENABLE_UKI=yes\n",
				"boot/efi/EFI/BOOT/BOOTAA64.EFI": "GRUB-EFI-BINARY",
				"boot/grub/grub.cfg":             "set default=0\n",
			},
			wantState: unprivBootloaderGrub,
		},
		{
			name: "unknown bootloader when only /etc/default/grub exists and ESP is unreadable",
			files: map[string]string{
				"etc/default/grub": "GRUB_CMDLINE_LINUX=\"quiet\"\n",
			},
			lockESP:   true,
			wantState: unprivBootloaderUnknown,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := fakeRoot(t, tc.files)
			for _, rel := range tc.execs {
				if err := os.Chmod(filepath.Join(root, rel), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.lockESP {
				espDir := filepath.Join(root, "boot/efi")
				if err := os.MkdirAll(espDir, 0o700); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(espDir, 0o700) })
				if err := os.Chmod(espDir, 0o000); err != nil {
					t.Fatal(err)
				}
				if os.Geteuid() != 0 {
					if _, err := os.Stat(filepath.Join(espDir, "limine.conf")); !os.IsPermission(err) {
						t.Fatalf("expected EACCES on locked ESP, got %v", err)
					}
				}
			}
			if got := detectUnprivilegedBootloader(root); got != tc.wantState {
				t.Fatalf("detectUnprivilegedBootloader = %v, want %v", got, tc.wantState)
			}
		})
	}

	t.Run("omarchy-mac-limine-active gate on PATH overrides file fallback", func(t *testing.T) {
		root := fakeRoot(t, map[string]string{
			"etc/default/grub":               "GRUB_CMDLINE_LINUX=\"quiet\"\n",
			"var/lib/omarchy/limine.enabled": "",
			"etc/default/limine":             "ENABLE_UKI=yes\n",
			"usr/bin/limine-update":          "#!/bin/sh\n",
			"boot/grub/grub.cfg":             "set default=0\n",
		})
		if err := os.Chmod(filepath.Join(root, "usr/bin/limine-update"), 0o755); err != nil {
			t.Fatal(err)
		}
		if got := detectUnprivilegedBootloaderWith(root, func() (bool, bool) { return true, false }); got != unprivBootloaderGrub {
			t.Fatalf("inactive gate with grub.cfg: got %v, want %v", got, unprivBootloaderGrub)
		}

		bareRoot := fakeRoot(t, map[string]string{
			"etc/default/grub": "GRUB_CMDLINE_LINUX=\"quiet\"\n",
		})
		if got := detectUnprivilegedBootloaderWith(bareRoot, func() (bool, bool) { return true, true }); got != unprivBootloaderLimine {
			t.Fatalf("active gate: got %v, want %v", got, unprivBootloaderLimine)
		}
	})
}

func TestUnprivilegedPassphraseCheck(t *testing.T) {
	const luks = "/dev/mapper/root[/@]"
	makeLUKSRoot := func(t *testing.T, extra map[string]string) string {
		t.Helper()
		files := luksRoot(map[string]string{
			"proc/cmdline":     "rd.luks.name=0123=root root=/dev/mapper/root rw\n",
			"etc/default/grub": "GRUB_CMDLINE_LINUX=\"rd.luks.name=0123=root\"\n",
		})
		for k, v := range extra {
			files[k] = v
		}
		root := fakeRoot(t, files)
		if err := os.MkdirAll(filepath.Join(root, "dev/mapper"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../dm-0", filepath.Join(root, "dev/mapper/root")); err != nil {
			t.Fatal(err)
		}
		return root
	}
	lockESP := func(t *testing.T, root string) {
		t.Helper()
		espDir := filepath.Join(root, "boot/efi")
		if err := os.MkdirAll(espDir, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(espDir, 0o700) })
		if err := os.Chmod(espDir, 0o000); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("Limine with /etc/default/grub, limine.enabled, /etc/default/limine, limine-update, and locked ESP sets PassphraseRootLimine", func(t *testing.T) {
		root := makeLUKSRoot(t, map[string]string{
			"var/lib/omarchy/limine.enabled": "",
			"etc/default/limine":             "ENABLE_UKI=yes\n",
			"usr/bin/limine-update":          "#!/bin/sh\n",
		})
		if err := os.Chmod(filepath.Join(root, "usr/bin/limine-update"), 0o755); err != nil {
			t.Fatal(err)
		}
		lockESP(t, root)
		why, rootLimine := unprivilegedPassphraseCheck(root, luks, luks)
		if why == "" || !rootLimine {
			t.Fatalf("got (%q, %v), want non-empty why and rootOnLimineOnly=true", why, rootLimine)
		}
	})

	t.Run("limine.enabled and /etc/default/limine without limine-update and locked ESP clears PassphraseRootLimine", func(t *testing.T) {
		root := makeLUKSRoot(t, map[string]string{
			"var/lib/omarchy/limine.enabled": "",
			"etc/default/limine":             "ENABLE_UKI=yes\n",
		})
		lockESP(t, root)
		why, rootLimine := unprivilegedPassphraseCheck(root, luks, luks)
		if why == "" || rootLimine {
			t.Fatalf("got (%q, %v), want non-empty why and rootOnLimineOnly=false", why, rootLimine)
		}
	})

	t.Run("limine.enabled without /etc/default/limine and locked ESP clears PassphraseRootLimine", func(t *testing.T) {
		root := makeLUKSRoot(t, map[string]string{
			"var/lib/omarchy/limine.enabled": "",
		})
		lockESP(t, root)
		why, rootLimine := unprivilegedPassphraseCheck(root, luks, luks)
		if why == "" || rootLimine {
			t.Fatalf("got (%q, %v), want non-empty why and rootOnLimineOnly=false", why, rootLimine)
		}
	})

	t.Run("GRUB with /boot on dm-crypt clears PassphraseRootLimine and reports GRUB stop", func(t *testing.T) {
		root := makeLUKSRoot(t, map[string]string{
			"boot/grub/grub.cfg": "set default=0\n",
		})
		why, rootLimine := unprivilegedPassphraseCheck(root, luks, luks)
		if !strings.Contains(why, "GRUB") || rootLimine {
			t.Fatalf("got (%q, %v), want GRUB message and rootOnLimineOnly=false", why, rootLimine)
		}
	})

	t.Run("GRUB with plain /boot clears PassphraseRootLimine", func(t *testing.T) {
		root := makeLUKSRoot(t, map[string]string{
			"boot/grub/grub.cfg": "set default=0\n",
		})
		why, rootLimine := unprivilegedPassphraseCheck(root, luks, "/dev/nvme0n1p5")
		if why == "" || rootLimine {
			t.Fatalf("got (%q, %v), want non-empty why and rootOnLimineOnly=false", why, rootLimine)
		}
	})

	t.Run("unknown bootloader with only /etc/default/grub defaults PassphraseRootLimine to false", func(t *testing.T) {
		root := makeLUKSRoot(t, nil)
		lockESP(t, root)
		why, rootLimine := unprivilegedPassphraseCheck(root, luks, luks)
		if why == "" || strings.Contains(why, "GRUB") || rootLimine {
			t.Fatalf("got (%q, %v), want non-GRUB passphrase stop and rootOnLimineOnly=false", why, rootLimine)
		}
	})

	t.Run("unreadable crypttab.initramfs defers passphrase check", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("chmod 0000 does not block root")
		}
		root := makeLUKSRoot(t, map[string]string{
			"etc/default/limine":     "ENABLE_UKI=yes\n",
			"etc/crypttab.initramfs": "root UUID=0123 /etc/cryptsetup-keys.d/root.key luks\n",
		})
		p := filepath.Join(root, "etc/crypttab.initramfs")
		t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
		if err := os.Chmod(p, 0o000); err != nil {
			t.Fatal(err)
		}
		why, rootLimine := unprivilegedPassphraseCheck(root, luks, luks)
		if why != "" || rootLimine {
			t.Fatalf("got (%q, %v), want deferred check (\"\", false)", why, rootLimine)
		}
	})
}
