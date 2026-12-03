package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/omacom/omarchy-maclab/scripts"
)

const autounlockUsage = `usage: lab autounlock status|enable|disable [--yes]

  status   report the current LUKS auto-unlock state (changes nothing)
  enable   add a lab-only auto-unlock key slot and rebuild boot images
  disable  remove the auto-unlock key slot and restore the passphrase prompt

Only for a lab-only Omarchy install with nothing personal on it: while enabled,
anyone who holds the Mac can read its disk.
`

const autounlockRunScript = `set -eu
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
unset BASH_ENV ENV CDPATH IFS
umask 077
self_uid=$(id -u)
tmp=
child_pid=
child_done=
cleanup() {
  if [ -n "$tmp" ]; then
    rm -rf "$tmp"
    tmp=
  fi
}
signal_tree() {
  sig=$1
  queue=$2
  all=$2
  while [ -n "$queue" ]; do
    next=
    for p in $queue; do
      for c in $(ps -o pid= --ppid "$p" 2>/dev/null || true); do
        next="$next $c"
        all="$c $all"
      done
    done
    queue=$next
  done
  for p in $all; do
    kill -"$sig" "$p" 2>/dev/null || true
  done
}
on_sig() {
  sig=$1
  pid=${child_pid:-${!:-}}
  if [ -z "$child_done" ] && [ -n "$pid" ]; then
    signal_tree "$sig" "$pid"
    i=0
    while [ "$i" -lt 20 ] && kill -0 "$pid" 2>/dev/null; do
      sleep 0.1 2>/dev/null || sleep 1
      i=$((i + 1))
    done
    if kill -0 "$pid" 2>/dev/null; then
      signal_tree KILL "$pid"
    fi
    wait "$pid" 2>/dev/null || true
    child_done=1
  fi
  cleanup
  trap - "$sig"
  kill -"$sig" $$
}
trap 'cleanup' EXIT
trap 'on_sig INT' INT
trap 'on_sig TERM' TERM
trap 'on_sig HUP' HUP
check_trusted_tree() {
  cur=$1
  case "$cur" in /*) ;; *) return 1 ;; esac
  while :; do
    [ -L "$cur" ] && return 1
    [ -d "$cur" ] || return 1
    cu=$(stat -c '%u' "$cur" 2>/dev/null || echo "")
    [ "$cu" = "$self_uid" ] || return 1
    cp=$(stat -c '%a' "$cur" 2>/dev/null || echo "")
    case "$cp" in ''|*[!0-7]*) return 1 ;; esac
    [ $(( 0$cp & 022 )) -eq 0 ] || return 1
    if [ "$cur" = "/" ]; then
      return 0
    fi
    cur=$(dirname "$cur")
  done
}
for base in /run /var/lib /usr/local/lib; do
  check_trusted_tree "$base" || continue
  tmp=$(mktemp -d "$base/.lab-autounlock.XXXXXX" 2>/dev/null) || { tmp=; continue; }
  chmod 0700 "$tmp" 2>/dev/null && break
  cleanup
done
if [ -z "$tmp" ]; then
  echo "lab-only-autounlock: could not create a root-owned staging directory" >&2
  exit 1
fi
cat > "$tmp/lab-only-autounlock"
chmod 0400 "$tmp/lab-only-autounlock"
bash_bin=""
for b in /usr/bin/bash /bin/bash; do
  if [ -x "$b" ]; then
    bash_bin="$b"
    break
  fi
done
if [ -z "$bash_bin" ]; then
  echo "lab-only-autounlock: bash not found in /usr/bin or /bin" >&2
  exit 1
fi
umask 022
# lab-only-autounlock opens /dev/tty itself for prompts; give it /dev/null on
# stdin so non-interactive invocations (e.g. status without a controlling tty)
# never fail trying to open /dev/tty.
"$bash_bin" "$tmp/lab-only-autounlock" "$@" </dev/null &
child_pid=$!
set +e
wait "$child_pid"
rc=$?
set -e
child_done=1
exit "$rc"
`

type autounlockEnv struct {
	goos       string
	euid       int
	script     []byte
	sudoPath   func() (string, error)
	runCommand func(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error
	out        io.Writer
	errw       io.Writer
}

func defaultAutounlockEnv() autounlockEnv {
	return autounlockEnv{
		goos:     runtime.GOOS,
		euid:     os.Geteuid(),
		script:   scripts.LabOnlyAutounlock,
		sudoPath: trustedSudoPath,
		runCommand: func(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Stdin = stdin
			cmd.Stdout = stdout
			cmd.Stderr = stderr
			cmd.Cancel = func() error {
				if cmd.Process == nil {
					return nil
				}
				return cmd.Process.Signal(syscall.SIGTERM)
			}
			cmd.WaitDelay = 5 * time.Second
			return cmd.Run()
		},
		out:  os.Stdout,
		errw: os.Stderr,
	}
}

func labAutounlock(ctx context.Context, args []string) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runLabAutounlock(ctx, args, defaultAutounlockEnv())
}

func parseAutounlockArgs(args []string) (action string, yes bool, help bool, err error) {
	for _, a := range args {
		switch a {
		case "-h", "--help", "help":
			return "", false, true, nil
		case "--yes":
			yes = true
		case "status", "enable", "disable":
			if action != "" {
				return "", false, false, errors.New("usage: lab autounlock status|enable|disable [--yes]")
			}
			action = a
		default:
			return "", false, false, errors.New("usage: lab autounlock status|enable|disable [--yes]")
		}
	}
	if action == "" {
		return "", false, false, errors.New("usage: lab autounlock status|enable|disable [--yes]")
	}
	return action, yes, false, nil
}

func runLabAutounlock(ctx context.Context, args []string, env autounlockEnv) error {
	action, yes, help, err := parseAutounlockArgs(args)
	if help {
		fmt.Fprint(env.out, autounlockUsage)
		return nil
	}
	if err != nil {
		return err
	}
	if env.goos != "linux" {
		return fmt.Errorf("lab autounlock runs on an Apple Silicon Mac under Omarchy (this system is %s)", env.goos)
	}
	if len(env.script) == 0 {
		return errors.New("embedded lab-only-autounlock script is empty")
	}

	scriptArgs := []string{action}
	if yes {
		scriptArgs = append(scriptArgs, "--yes")
	}

	var bin string
	var cmdArgs []string
	if env.euid == 0 {
		bin = "/bin/sh"
		cmdArgs = append([]string{"-c", autounlockRunScript, "lab-autounlock"}, scriptArgs...)
	} else {
		sudoBin, err := env.sudoPath()
		if err != nil {
			return err
		}
		bin = sudoBin
		cmdArgs = append([]string{"--", "/bin/sh", "-c", autounlockRunScript, "lab-autounlock"}, scriptArgs...)
	}

	if err := env.runCommand(ctx, bin, cmdArgs, bytes.NewReader(env.script), env.out, env.errw); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("autounlock %s failed (exit %d)", action, exitErr.ExitCode())
		}
		return fmt.Errorf("autounlock %s: %w", action, err)
	}
	return nil
}
