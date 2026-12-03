package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/omacom/omarchy-maclab/scripts"
)

func TestLabAutounlockEmbedPresent(t *testing.T) {
	if len(scripts.LabOnlyAutounlock) == 0 {
		t.Fatal("scripts.LabOnlyAutounlock is empty")
	}
	if !bytes.HasPrefix(scripts.LabOnlyAutounlock, []byte("#!/bin/bash\n")) {
		t.Fatal("scripts.LabOnlyAutounlock does not start with #!/bin/bash")
	}
}

func TestLabAutounlockArgs(t *testing.T) {
	cases := []struct {
		args   []string
		action string
		yes    bool
		help   bool
		err    bool
	}{
		{args: []string{"status"}, action: "status"},
		{args: []string{"enable"}, action: "enable"},
		{args: []string{"disable", "--yes"}, action: "disable", yes: true},
		{args: []string{"--yes", "enable"}, action: "enable", yes: true},
		{args: []string{"--help"}, help: true},
		{args: []string{"-h"}, help: true},
		{args: nil, err: true},
		{args: []string{"--yes"}, err: true},
		{args: []string{"status", "enable"}, err: true},
		{args: []string{"bogus"}, err: true},
	}
	for _, tc := range cases {
		action, yes, help, err := parseAutounlockArgs(tc.args)
		if (err != nil) != tc.err {
			t.Errorf("parseAutounlockArgs(%v) err=%v, want err=%v", tc.args, err, tc.err)
			continue
		}
		if action != tc.action || yes != tc.yes || help != tc.help {
			t.Errorf("parseAutounlockArgs(%v) = (%q, %v, %v), want (%q, %v, %v)",
				tc.args, action, yes, help, tc.action, tc.yes, tc.help)
		}
	}
}

func TestLabAutounlockRefusesNonLinux(t *testing.T) {
	var out, errw bytes.Buffer
	called := false
	err := runLabAutounlock(context.Background(), []string{"status"}, autounlockEnv{
		goos:     "darwin",
		euid:     501,
		script:   []byte("#!/bin/bash\n"),
		sudoPath: func() (string, error) { return "/usr/bin/sudo", nil },
		runCommand: func(context.Context, string, []string, io.Reader, io.Writer, io.Writer) error {
			called = true
			return nil
		},
		out:  &out,
		errw: &errw,
	})
	if err == nil || !strings.Contains(err.Error(), "this system is darwin") {
		t.Fatalf("got err=%v, want darwin refusal", err)
	}
	if called {
		t.Fatal("command was invoked on non-Linux")
	}
}

func TestLabAutounlockInvokesSudoAndPassesEmbeddedScript(t *testing.T) {
	var out, errw bytes.Buffer
	var gotBin string
	var gotArgs []string
	var gotStdin []byte
	wantScript := []byte("#!/bin/bash\necho ok\n")

	err := runLabAutounlock(context.Background(), []string{"enable", "--yes"}, autounlockEnv{
		goos:     "linux",
		euid:     1000,
		script:   wantScript,
		sudoPath: func() (string, error) { return "/usr/bin/sudo", nil },
		runCommand: func(_ context.Context, name string, args []string, stdin io.Reader, _, _ io.Writer) error {
			gotBin = name
			gotArgs = slices.Clone(args)
			var rerr error
			gotStdin, rerr = io.ReadAll(stdin)
			return rerr
		},
		out:  &out,
		errw: &errw,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotBin != "/usr/bin/sudo" {
		t.Fatalf("bin = %q, want /usr/bin/sudo", gotBin)
	}
	wantPrefix := []string{"--", "/bin/sh", "-c", autounlockRunScript, "lab-autounlock", "enable", "--yes"}
	if !slices.Equal(gotArgs, wantPrefix) {
		t.Fatalf("args = %q, want %q", gotArgs, wantPrefix)
	}
	if !bytes.Equal(gotStdin, wantScript) {
		t.Fatalf("stdin = %q, want %q", gotStdin, wantScript)
	}
}

func TestLabAutounlockSkipsSudoWhenRoot(t *testing.T) {
	var out, errw bytes.Buffer
	var gotBin string
	var gotArgs []string

	err := runLabAutounlock(context.Background(), []string{"status"}, autounlockEnv{
		goos:   "linux",
		euid:   0,
		script: []byte("#!/bin/bash\n"),
		sudoPath: func() (string, error) {
			return "", errors.New("sudo should not be looked up as root")
		},
		runCommand: func(_ context.Context, name string, args []string, _ io.Reader, _, _ io.Writer) error {
			gotBin = name
			gotArgs = slices.Clone(args)
			return nil
		},
		out:  &out,
		errw: &errw,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotBin != "/bin/sh" {
		t.Fatalf("bin = %q, want /bin/sh", gotBin)
	}
	wantArgs := []string{"-c", autounlockRunScript, "lab-autounlock", "status"}
	if !slices.Equal(gotArgs, wantArgs) {
		t.Fatalf("args = %q, want %q", gotArgs, wantArgs)
	}
}
