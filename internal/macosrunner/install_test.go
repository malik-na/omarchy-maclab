package macosrunner

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/omacom/omarchy-maclab/internal/testhome"
)

func TestMain(m *testing.M) { testhome.Main(m) }

const runnerLabel = "org.omarchy.maclab.macos-runner"

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above test")
		}
		dir = parent
	}
}

func TestInstallScriptPassesShellcheck(t *testing.T) {
	script := filepath.Join(repoRoot(t), "release", "macos-runner", "install.sh")
	if out, err := exec.Command("bash", "-n", script).CombinedOutput(); err != nil {
		t.Fatalf("bash -n %s: %v\n%s", script, err, out)
	}
	if _, err := exec.LookPath("shellcheck"); err != nil {
		t.Skip("shellcheck is not installed")
	}
	if out, err := exec.Command("shellcheck", "--shell=bash", script).CombinedOutput(); err != nil {
		t.Fatalf("shellcheck %s: %v\n%s", script, err, out)
	}
}

func signedRunnerBundle(t *testing.T) (bundleDir string, runnerBytes, plistBytes []byte) {
	t.Helper()
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen is not installed")
	}
	top := repoRoot(t)
	keyDir := t.TempDir()
	keyPath := filepath.Join(keyDir, "release_key")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "test", "-f", keyPath).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	pubRaw, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	pubFields := strings.Fields(string(pubRaw))
	if len(pubFields) < 2 {
		t.Fatalf("unexpected public key: %q", pubRaw)
	}
	testKey := pubFields[0] + " " + pubFields[1]

	realAllowed, err := os.ReadFile(filepath.Join(top, "release", "allowed_signers"))
	if err != nil {
		t.Fatal(err)
	}
	realFields := strings.Fields(string(realAllowed))
	if len(realFields) < 4 {
		t.Fatalf("unexpected allowed_signers: %q", realAllowed)
	}
	realKey := realFields[2] + " " + realFields[3]

	scriptSrc, err := os.ReadFile(filepath.Join(top, "release", "macos-runner", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	patchedScript := strings.Replace(string(scriptSrc), realKey, testKey, 1)
	if patchedScript == string(scriptSrc) {
		t.Fatal("install.sh did not contain release/allowed_signers key")
	}

	bundleDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(bundleDir, "install.sh"), []byte(patchedScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bundleDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	runnerBytes = []byte("#!/bin/sh\necho lab-macos-runner\n")
	plistBytes, err = os.ReadFile(filepath.Join(top, "release", "macos-runner", runnerLabel+".plist"))
	if err != nil {
		t.Fatal(err)
	}
	runnerPath := filepath.Join(bundleDir, "bin", "lab-macos-runner")
	plistPath := filepath.Join(bundleDir, runnerLabel+".plist")
	if err := os.WriteFile(runnerPath, runnerBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath, plistBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{runnerPath, plistPath} {
		if out, err := exec.Command("ssh-keygen", "-Y", "sign", "-f", keyPath, "-n", "omarchy-m-test-release", p).CombinedOutput(); err != nil {
			t.Fatalf("sign %s: %v\n%s", p, err, out)
		}
	}
	return bundleDir, runnerBytes, plistBytes
}

type fakeEnvOpts struct {
	printStaysLoaded string // integer countdown or "forever"
	useRealXattr     bool
	xattrDeleteFails bool
	quarantineSrc    bool
}

func writeExec(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func setupInstallEnv(t *testing.T, bundleDir string, opts fakeEnvOpts) (sysroot, logFile string, env []string) {
	t.Helper()
	sysroot = t.TempDir()
	stateDir := t.TempDir()
	fakeBin := t.TempDir()
	logFile = filepath.Join(stateDir, "calls.log")
	countFile := filepath.Join(stateDir, "loaded_count")
	if opts.printStaysLoaded == "" {
		opts.printStaysLoaded = "0"
	}
	if err := os.WriteFile(countFile, []byte(opts.printStaysLoaded+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	realInstall, err := exec.LookPath("install")
	if err != nil {
		t.Fatalf("no install binary: %v", err)
	}

	writeExec(t, filepath.Join(fakeBin, "uname"), "#!/bin/sh\necho Darwin\n")
	writeExec(t, filepath.Join(fakeBin, "sleep"), `#!/bin/sh
printf 'sleep %s\n' "$*" >> "$FAKE_LOG"
`)
	writeExec(t, filepath.Join(fakeBin, "launchctl"), `#!/bin/sh
printf 'launchctl %s\n' "$*" >> "$FAKE_LOG"
case "$1" in
  bootout)
    exit 0
    ;;
  print)
    cur="$(cat "$FAKE_COUNT")"
    if [ "$cur" = "forever" ]; then
      exit 0
    fi
    if [ "$cur" -gt 0 ]; then
      echo $((cur - 1)) > "$FAKE_COUNT"
      exit 0
    fi
    exit 113
    ;;
  enable)
    exit 0
    ;;
  bootstrap)
    echo 1 > "$FAKE_COUNT"
    exit 0
    ;;
esac
exit 1
`)

	if opts.useRealXattr {
		// Assert -o root -g wheel on file installs, strip them for unprivileged test,
		// and delegate to real macOS install(1) which copies real xattrs.
		writeExec(t, filepath.Join(fakeBin, "install"), `#!/bin/bash
set -euo pipefail
args=()
saw_o=0 saw_g=0 is_dir=0
while (( $# )); do
  case "$1" in
    -d) is_dir=1; args+=("$1"); shift ;;
    -o) [[ "$2" == root ]] || { echo "unexpected -o $2" >&2; exit 99; }; saw_o=1; shift 2 ;;
    -g) [[ "$2" == wheel ]] || { echo "unexpected -g $2" >&2; exit 99; }; saw_g=1; shift 2 ;;
    *) args+=("$1"); shift ;;
  esac
done
if (( ! is_dir )); then
  (( saw_o && saw_g )) || { echo "missing -o root -g wheel" >&2; exit 99; }
fi
exec `+realInstall+` "${args[@]}"
`)
		if opts.quarantineSrc {
			for _, rel := range []string{"bin/lab-macos-runner", runnerLabel + ".plist"} {
				p := filepath.Join(bundleDir, rel)
				if out, err := exec.Command("/usr/bin/xattr", "-w", "com.apple.quarantine", "0081;67500000;Safari;1234", p).CombinedOutput(); err != nil {
					t.Fatalf("xattr -w %s: %v\n%s", p, err, out)
				}
			}
		}
	} else {
		// Cross-platform fake xattr backed by files in FAKE_XATTR_DIR (outside sysroot)
		// so Linux and macOS both test quarantine propagation, detection, deletion,
		// and failure handling without leaving test artifacts inside sysroot.
		xattrDir := filepath.Join(stateDir, "xattrs")
		if err := os.MkdirAll(xattrDir, 0o755); err != nil {
			t.Fatal(err)
		}
		xkeyGo := func(p string) string {
			dir, err := filepath.EvalSymlinks(filepath.Dir(p))
			if err != nil {
				dir = filepath.Dir(p)
			}
			return strings.ReplaceAll(filepath.Join(dir, filepath.Base(p)), "/", "_")
		}
		if opts.quarantineSrc {
			for _, rel := range []string{"bin/lab-macos-runner", runnerLabel + ".plist"} {
				p := filepath.Join(bundleDir, rel)
				if err := os.WriteFile(filepath.Join(xattrDir, xkeyGo(p)), []byte("com.apple.quarantine\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
		xkeyFn := `xkey() {
  local d b
  d="$(cd "$(dirname "$1")" && pwd -P)"
  b="$(basename "$1")"
  printf '%s/%s' "$d" "$b" | tr '/' '_'
}
`
		realCp, err := exec.LookPath("cp")
		if err != nil {
			t.Fatalf("no cp binary: %v", err)
		}
		// Copy fake xattrs when cp stages files into $work.
		writeExec(t, filepath.Join(fakeBin, "cp"), `#!/bin/bash
set -euo pipefail
`+xkeyFn+realCp+` "$@"
src="" dst=""
for a in "$@"; do
  [[ "$a" == -- || "$a" == -* ]] && continue
  if [[ -z "$src" ]]; then src="$a"; else dst="$a"; fi
done
if [[ -n "$src" && -n "$dst" ]]; then
  sk="$FAKE_XATTR_DIR/$(xkey "$src")"
  dk="$FAKE_XATTR_DIR/$(xkey "$dst")"
  if [[ -f "$sk" ]]; then
    `+realCp+` -- "$sk" "$dk"
  fi
fi
`)
		writeExec(t, filepath.Join(fakeBin, "install"), `#!/bin/bash
set -euo pipefail
`+xkeyFn+`args=()
nonopt=()
saw_o=0 saw_g=0 is_dir=0
while (( $# )); do
  case "$1" in
    -d) is_dir=1; args+=("$1"); shift ;;
    -m) args+=("$1" "$2"); shift 2 ;;
    -o) [[ "$2" == root ]] || { echo "unexpected -o $2" >&2; exit 99; }; saw_o=1; shift 2 ;;
    -g) [[ "$2" == wheel ]] || { echo "unexpected -g $2" >&2; exit 99; }; saw_g=1; shift 2 ;;
    *) args+=("$1"); nonopt+=("$1"); shift ;;
  esac
done
if (( ! is_dir )); then
  (( saw_o && saw_g )) || { echo "missing -o root -g wheel" >&2; exit 99; }
fi
`+realInstall+` "${args[@]}"
if (( ! is_dir )) && (( ${#nonopt[@]} == 2 )); then
  sk="$FAKE_XATTR_DIR/$(xkey "${nonopt[0]}")"
  dk="$FAKE_XATTR_DIR/$(xkey "${nonopt[1]}")"
  if [[ -f "$sk" ]]; then
    `+realCp+` -- "$sk" "$dk"
  fi
fi
`)
		realMv, err := exec.LookPath("mv")
		if err != nil {
			t.Fatalf("no mv binary: %v", err)
		}
		writeExec(t, filepath.Join(fakeBin, "mv"), `#!/bin/bash
set -euo pipefail
`+xkeyFn+`nonopt=()
for a in "$@"; do
  [[ "$a" == -* ]] && continue
  nonopt+=("$a")
done
sk="" dk=""
if (( ${#nonopt[@]} == 2 )); then
  sk="$FAKE_XATTR_DIR/$(xkey "${nonopt[0]}")"
  dk="$FAKE_XATTR_DIR/$(xkey "${nonopt[1]}")"
fi
`+realMv+` "$@"
if [[ -n "$sk" && -f "$sk" ]]; then
  `+realMv+` -f "$sk" "$dk"
elif [[ -n "$dk" ]]; then
  rm -f "$dk"
fi
`)
		failDel := "0"
		if opts.xattrDeleteFails {
			failDel = "1"
		}
		writeExec(t, filepath.Join(fakeBin, "xattr"), `#!/bin/bash
set -euo pipefail
`+xkeyFn+`printf 'xattr %s\n' "$*" >> "$FAKE_LOG"
if [[ "${1:-}" == -d ]]; then
  attr="$2"
  k="$FAKE_XATTR_DIR/$(xkey "$3")"
  if [[ "`+failDel+`" == 1 ]]; then
    echo "xattr: simulated permission denied" >&2
    exit 1
  fi
  if [[ ! -f "$k" ]] || ! grep -qxF "$attr" "$k"; then
    echo "xattr: $3: No such xattr: $attr" >&2
    exit 1
  fi
  grep -vxF "$attr" "$k" > "$k.tmp" || true
  if [[ -s "$k.tmp" ]]; then
    `+realMv+` -f "$k.tmp" "$k"
  else
    rm -f "$k" "$k.tmp"
  fi
  exit 0
fi
k="$FAKE_XATTR_DIR/$(xkey "$1")"
if [[ -f "$k" ]]; then
  cat "$k"
fi
`)
		env = append(env, "FAKE_XATTR_DIR="+xattrDir)
	}

	env = append(os.Environ(), append(env,
		"PATH="+fakeBin+":"+os.Getenv("PATH"),
		"LAB_SYSROOT="+sysroot,
		"FAKE_LOG="+logFile,
		"FAKE_COUNT="+countFile,
	)...)
	return sysroot, logFile, env
}

func assertNoStagedFiles(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		ents, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range ents {
			if strings.Contains(e.Name(), ".new") {
				t.Errorf("leftover staged file %s in %s", e.Name(), dir)
			}
		}
	}
}

func TestInstallScriptInstallsClearsQuarantineAndWaitsForBootout(t *testing.T) {
	runCase := func(t *testing.T, useRealXattr bool) {
		bundleDir, wantRunner, wantPlist := signedRunnerBundle(t)
		sysroot, logFile, env := setupInstallEnv(t, bundleDir, fakeEnvOpts{
			printStaysLoaded: "3",
			useRealXattr:     useRealXattr,
			quarantineSrc:    true,
		})
		cmd := exec.Command(filepath.Join(bundleDir, "install.sh"))
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("install.sh failed: %v\n%s", err, out)
		}

		dstRunner := filepath.Join(sysroot, "usr/local/lab/bin/lab-macos-runner")
		dstPlist := filepath.Join(sysroot, "Library/LaunchDaemons", runnerLabel+".plist")
		gotRunner, err := os.ReadFile(dstRunner)
		if err != nil || !bytes.Equal(gotRunner, wantRunner) {
			t.Fatalf("installed runner mismatch: %v", err)
		}
		if st, err := os.Stat(dstRunner); err != nil || st.Mode().Perm() != 0o755 {
			t.Errorf("runner mode = %v, err = %v; want 0755", st.Mode().Perm(), err)
		}
		gotPlist, err := os.ReadFile(dstPlist)
		if err != nil || !bytes.Equal(gotPlist, wantPlist) {
			t.Fatalf("installed plist mismatch: %v", err)
		}
		if st, err := os.Stat(dstPlist); err != nil || st.Mode().Perm() != 0o644 {
			t.Errorf("plist mode = %v, err = %v; want 0644", st.Mode().Perm(), err)
		}

		if useRealXattr {
			for _, p := range []string{dstRunner, dstPlist} {
				if out, err := exec.Command("/usr/bin/xattr", "-p", "com.apple.quarantine", p).CombinedOutput(); err == nil {
					t.Errorf("%s still carries com.apple.quarantine: %s", p, out)
				}
			}
		} else {
			xattrDir := ""
			for _, kv := range env {
				if v, ok := strings.CutPrefix(kv, "FAKE_XATTR_DIR="); ok {
					xattrDir = v
				}
			}
			for _, p := range []string{dstRunner, dstPlist} {
				dir, err := filepath.EvalSymlinks(filepath.Dir(p))
				if err != nil {
					dir = filepath.Dir(p)
				}
				k := strings.ReplaceAll(filepath.Join(dir, filepath.Base(p)), "/", "_")
				if _, err := os.Stat(filepath.Join(xattrDir, k)); !os.IsNotExist(err) {
					t.Errorf("%s still has fake quarantine marker", p)
				}
			}
		}

		assertNoStagedFiles(t, filepath.Dir(dstRunner), filepath.Dir(dstPlist))

		logBytes, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatal(err)
		}
		logText := string(logBytes)
		bootoutIdx := strings.Index(logText, "launchctl bootout system/"+runnerLabel+"\n")
		enableIdx := strings.Index(logText, "launchctl enable system/"+runnerLabel+"\n")
		bootstrapIdx := strings.Index(logText, "launchctl bootstrap system "+dstPlist+"\n")
		if bootoutIdx < 0 || enableIdx < 0 || bootstrapIdx < 0 {
			t.Fatalf("missing expected launchctl calls:\n%s", logText)
		}
		if !(bootoutIdx < enableIdx && enableIdx < bootstrapIdx) {
			t.Errorf("launchctl call order wrong:\n%s", logText)
		}
		if n := strings.Count(logText, "sleep 0.2\n"); n != 3 {
			t.Errorf("slept %d times, want 3:\n%s", n, logText)
		}
	}

	t.Run("fake xattr", func(t *testing.T) { runCase(t, false) })
	if runtime.GOOS == "darwin" {
		t.Run("real macOS xattr", func(t *testing.T) { runCase(t, true) })
	}
}

func TestInstallScriptSucceedsWithoutQuarantine(t *testing.T) {
	bundleDir, _, _ := signedRunnerBundle(t)
	sysroot, logFile, env := setupInstallEnv(t, bundleDir, fakeEnvOpts{
		useRealXattr:  runtime.GOOS == "darwin",
		quarantineSrc: false,
	})
	cmd := exec.Command(filepath.Join(bundleDir, "install.sh"))
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("install.sh failed without quarantine: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(sysroot, "usr/local/lab/bin/lab-macos-runner")); err != nil {
		t.Fatalf("runner not installed: %v", err)
	}
	logBytes, _ := os.ReadFile(logFile)
	if strings.Contains(string(logBytes), "xattr -d") {
		t.Errorf("called xattr -d on unquarantined file:\n%s", logBytes)
	}
}

func TestInstallScriptStopsWhenBootoutTimesOut(t *testing.T) {
	bundleDir, _, _ := signedRunnerBundle(t)
	sysroot, logFile, env := setupInstallEnv(t, bundleDir, fakeEnvOpts{
		printStaysLoaded: "forever",
		quarantineSrc:    true,
	})
	dstRunner := filepath.Join(sysroot, "usr/local/lab/bin/lab-macos-runner")
	dstPlist := filepath.Join(sysroot, "Library/LaunchDaemons", runnerLabel+".plist")
	if err := os.MkdirAll(filepath.Dir(dstRunner), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dstPlist), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstRunner, []byte("old-runner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstPlist, []byte("old-plist"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(filepath.Join(bundleDir, "install.sh"))
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("install.sh succeeded despite bootout timeout:\n%s", out)
	}
	if !strings.Contains(string(out), "still loaded after bootout") {
		t.Errorf("unexpected error output:\n%s", out)
	}
	if got, _ := os.ReadFile(dstRunner); string(got) != "old-runner" {
		t.Errorf("runner overwritten on bootout timeout: %q", got)
	}
	if got, _ := os.ReadFile(dstPlist); string(got) != "old-plist" {
		t.Errorf("plist overwritten on bootout timeout: %q", got)
	}
	logBytes, _ := os.ReadFile(logFile)
	if strings.Contains(string(logBytes), "launchctl bootstrap") {
		t.Errorf("called bootstrap after bootout timeout:\n%s", logBytes)
	}
	if n := strings.Count(string(logBytes), "sleep 0.2\n"); n != 125 {
		t.Errorf("slept %d times (%.1fs), want 125 (25.0s)", n, float64(n)*0.2)
	}
}

func TestInstallScriptFailsAndCleansUpWhenXattrDeleteFails(t *testing.T) {
	bundleDir, _, _ := signedRunnerBundle(t)
	sysroot, logFile, env := setupInstallEnv(t, bundleDir, fakeEnvOpts{
		quarantineSrc:    true,
		xattrDeleteFails: true,
	})
	dstRunner := filepath.Join(sysroot, "usr/local/lab/bin/lab-macos-runner")
	dstPlist := filepath.Join(sysroot, "Library/LaunchDaemons", runnerLabel+".plist")
	if err := os.MkdirAll(filepath.Dir(dstRunner), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstRunner, []byte("old-runner"), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(filepath.Join(bundleDir, "install.sh"))
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("install.sh succeeded despite xattr -d failure:\n%s", out)
	}
	if got, _ := os.ReadFile(dstRunner); string(got) != "old-runner" {
		t.Errorf("runner replaced despite xattr failure: %q", got)
	}
	if _, err := os.Stat(dstPlist); !os.IsNotExist(err) {
		t.Errorf("plist created despite runner xattr failure")
	}
	assertNoStagedFiles(t, filepath.Dir(dstRunner), filepath.Dir(dstPlist))
	logBytes, _ := os.ReadFile(logFile)
	if strings.Contains(string(logBytes), "launchctl bootstrap") {
		t.Errorf("called bootstrap after xattr failure:\n%s", logBytes)
	}
}

func TestInstallScriptRefusesSymlinkSource(t *testing.T) {
	bundleDir, _, _ := signedRunnerBundle(t)
	elsewhere := filepath.Join(t.TempDir(), "real-runner")
	runnerPath := filepath.Join(bundleDir, "bin", "lab-macos-runner")
	if err := os.Rename(runnerPath, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, runnerPath); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(filepath.Join(bundleDir, "install.sh"), "--check").CombinedOutput()
	if err == nil {
		t.Fatalf("install.sh accepted symlink source:\n%s", out)
	}
	if !strings.Contains(string(out), "nothing was installed") {
		t.Errorf("unexpected message:\n%s", out)
	}
}

func TestInstallScriptUninstallWaitsForBootout(t *testing.T) {
	t.Run("removes files once unloaded", func(t *testing.T) {
		bundleDir, _, _ := signedRunnerBundle(t)
		sysroot, logFile, env := setupInstallEnv(t, bundleDir, fakeEnvOpts{
			printStaysLoaded: "2",
		})
		dstRunner := filepath.Join(sysroot, "usr/local/lab/bin/lab-macos-runner")
		dstPlist := filepath.Join(sysroot, "Library/LaunchDaemons", runnerLabel+".plist")
		supportDir := filepath.Join(sysroot, "Library/Application Support/Omarchy Mac Lab")
		for _, d := range []string{filepath.Dir(dstRunner), filepath.Dir(dstPlist)} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(supportDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dstRunner, []byte("runner"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dstPlist, []byte("plist"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(supportDir, "macos-runner.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}

		cmd := exec.Command(filepath.Join(bundleDir, "install.sh"), "--uninstall")
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("--uninstall failed: %v\n%s", err, out)
		}
		for _, p := range []string{dstRunner, dstPlist, supportDir} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("%s was not removed", p)
			}
		}
		logBytes, _ := os.ReadFile(logFile)
		if !strings.Contains(string(logBytes), "launchctl bootout system/"+runnerLabel+"\n") {
			t.Errorf("missing service-target bootout:\n%s", logBytes)
		}
		if n := strings.Count(string(logBytes), "sleep 0.2\n"); n != 2 {
			t.Errorf("slept %d times, want 2", n)
		}
	})

	t.Run("leaves files alone when bootout times out", func(t *testing.T) {
		bundleDir, _, _ := signedRunnerBundle(t)
		sysroot, _, env := setupInstallEnv(t, bundleDir, fakeEnvOpts{
			printStaysLoaded: "forever",
		})
		dstRunner := filepath.Join(sysroot, "usr/local/lab/bin/lab-macos-runner")
		dstPlist := filepath.Join(sysroot, "Library/LaunchDaemons", runnerLabel+".plist")
		for _, d := range []string{filepath.Dir(dstRunner), filepath.Dir(dstPlist)} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(dstRunner, []byte("runner"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dstPlist, []byte("plist"), 0o644); err != nil {
			t.Fatal(err)
		}

		cmd := exec.Command(filepath.Join(bundleDir, "install.sh"), "--uninstall")
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("--uninstall succeeded despite timeout:\n%s", out)
		}
		if _, err := os.Stat(dstRunner); err != nil {
			t.Errorf("runner removed despite bootout timeout: %v", err)
		}
		if _, err := os.Stat(dstPlist); err != nil {
			t.Errorf("plist removed despite bootout timeout: %v", err)
		}
	})
}
