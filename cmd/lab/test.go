package main

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"github.com/omacom/omarchy-maclab/internal/labtest"
)

// The lines lab test says where it cannot run the suite.
const (
	testOnMacOS = "lab test runs the test suite on the Mac under test, under Omarchy: run it there, with the lab for Linux " +
		"(curl -fsSL https://lab.omarchy-mac.org/install/lab | bash). The suite for macOS is not in lab yet."
	testNoEngine = "This lab carries no test suite: lab test runs on an Apple Silicon Mac under Omarchy, with a Lab release's " +
		"lab for Linux on arm64 (curl -fsSL https://lab.omarchy-mac.org/install/lab | bash)."
	testNoPython = "lab test needs python3, which isn't installed. Install it with: sudo pacman -S python"
)

// labTestCommand is what `lab test ARGS` runs: the engine lab carries, unpacked
// under the person's data folder, with its arguments as they were given.
// It asks no lab and needs no login: the engine uploads and signs in by
// itself, as omarchy-m-test does.
func labTestCommand(goos string, engine []byte, getenv func(string) string, environ []string, lookPath func(string) (string, error), args []string) (argv, env []string, err error) {
	return labTestCommandWithKey(goos, engine, getenv, environ, lookPath, "", args)
}

func labTestCommandWithKey(goos string, engine []byte, getenv func(string) string, environ []string, lookPath func(string) (string, error), keyPath string, args []string) (argv, env []string, err error) {
	if goos != "linux" {
		return nil, nil, errors.New(testOnMacOS)
	}
	if len(engine) == 0 {
		return nil, nil, errors.New(testNoEngine)
	}
	python, err := lookPath("python3")
	if err != nil {
		return nil, nil, errors.New(testNoPython)
	}
	dir, err := labtest.Dir(getenv)
	if err != nil {
		return nil, nil, err
	}
	prog, err := labtest.Unpack(engine, dir)
	if err != nil {
		return nil, nil, err
	}
	if keyPath == "" {
		keyPath = labtest.MachineKey(getenv)
	}
	return append([]string{python, prog}, args...), labtest.Env(environ, keyPath), nil
}

// labTest runs the suite in lab's place, so that the engine has the
// terminal, its signals and its exit status.
func labTest(args []string) error {
	return labTestWithKey(args, "")
}

// labTestWithKey runs the suite using keyPath as LAB_MACHINE_KEY (when non-empty),
// preserving standalone `lab test`'s stdin untouched.
func labTestWithKey(args []string, keyPath string) error {
	argv, env, err := labTestCommandWithKey(runtime.GOOS, labtest.Engine, os.Getenv, os.Environ(), exec.LookPath, keyPath, args)
	if err != nil {
		return err
	}
	return syscall.Exec(argv[0], argv, env)
}

// labTestForLend runs `lab test` at the end of `lab lend --and-test`. If stdin
// is not an actual terminal (e.g. /dev/null or a pipe when invoked from an
// installer wrapper), it attaches /dev/tty to stdin so interactive prompts
// still work instead of immediately reading EOF.
func labTestForLend(args []string, keyPath string) error {
	argv, env, err := labTestCommandWithKey(runtime.GOOS, labtest.Engine, os.Getenv, os.Environ(), exec.LookPath, keyPath, args)
	if err != nil {
		return err
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			return errors.New("lab test needs an interactive terminal (over SSH, connect with ssh -t)")
		}
		if err := unix.Dup2(int(tty.Fd()), int(os.Stdin.Fd())); err != nil {
			tty.Close()
			return err
		}
		tty.Close()
	}
	return syscall.Exec(argv[0], argv, env)
}
