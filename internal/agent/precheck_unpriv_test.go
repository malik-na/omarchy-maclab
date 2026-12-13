package agent

import (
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
