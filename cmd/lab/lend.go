package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"rsc.io/qr"

	"github.com/omacom/omarchy-maclab/internal/agent"
	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/labhttp"
	"github.com/omacom/omarchy-maclab/internal/labtest"
	"github.com/omacom/omarchy-maclab/internal/sshsig"
)

const defaultLendServer = "https://lab.omarchy-mac.org"

// lendPollWait is how long one held poll asks labd to wait before answering.
var lendPollWait = 25 * time.Second

// lendRetryBase is the initial backoff on a transient poll/tunnel error.
var lendRetryBase = time.Second

type sudoSetupRequest struct {
	AgentPath        string
	SigPath          string
	PayloadPath      string
	Payload          string // raw JSON for unit test inspection; production runSudoSetup reads PayloadPath
	ReleaseKey       string
	ReleaseSigner    string
	ReleaseNamespace string
	ExpectedSHA256   string
	Args             []string
}

type lendEnv struct {
	getenv     func(string) string
	precheck   func(server string) agent.UnprivilegedCheck
	checkTTY   func(needTTY bool) error
	checkTest  func() error
	ensureKey  func(getenv func(string) string) (string, ed25519.PrivateKey, string, error)
	stateDir   func(getenv func(string) string) string
	runSetup   func(ctx context.Context, req sudoSetupRequest) error
	runLabTest func(args []string, keyPath string) error
	// ask, runAutounlock and reboot let lab lend fix an encrypted disk itself
	// (offerAutounlock); with ask nil there is no offer.
	ask           func(prompt string) (string, error)
	runAutounlock func(ctx context.Context) error
	reboot        func() error
	executable    func() (string, error)
	lookPath      func(string) (string, error)
	releaseKey    string
	pid           int
	now           func() time.Time
	out           io.Writer
	errw          io.Writer
}

func defaultLendEnv() lendEnv {
	return lendEnv{
		getenv:   os.Getenv,
		precheck: agent.UnprivilegedPrecheck,
		checkTTY: checkLendInteractive,
		checkTest: func() error {
			if len(labtest.Engine) == 0 {
				return errors.New(testNoEngine)
			}
			if _, err := exec.LookPath("python3"); err != nil {
				return errors.New(testNoPython)
			}
			dir, err := labtest.Dir(os.Getenv)
			if err != nil {
				return err
			}
			if _, err := labtest.Unpack(labtest.Engine, dir); err != nil {
				return err
			}
			return nil
		},
		ensureKey: func(getenv func(string) string) (string, ed25519.PrivateKey, string, error) {
			if u, err := user.Current(); err == nil && u.HomeDir != "" {
				return labtest.EnsureHomeMachineKey(u.HomeDir)
			}
			return labtest.EnsureMachineKey(getenv)
		},
		stateDir:      defaultLendStateDir,
		runSetup:      runSudoSetup,
		runLabTest:    labTestForLend,
		ask:           askOnTTY,
		runAutounlock: enableAutounlockForLend,
		reboot: func() error {
			p, err := trustedSystemctlPath()
			if err != nil {
				return err
			}
			return exec.Command(p, "reboot").Run()
		},
		executable: os.Executable,
		lookPath:   exec.LookPath,
		releaseKey: agent.ReleaseKey,
		pid:        os.Getpid(),
		now:        time.Now,
		out:        os.Stdout,
		errw:       os.Stderr,
	}
}

func defaultLendStateDir(getenv func(string) string) string {
	if u, err := user.Current(); err == nil && filepath.IsAbs(u.HomeDir) {
		return filepath.Join(u.HomeDir, ".local", "state", "lab")
	}
	if s := getenv("XDG_STATE_HOME"); filepath.IsAbs(s) {
		return filepath.Join(s, "lab")
	}
	if h := getenv("HOME"); filepath.IsAbs(h) {
		return filepath.Join(h, ".local", "state", "lab")
	}
	return ""
}

// trustedSudoPath locates sudo only in trusted system directories, never from
// the caller's PATH.
func trustedSudoPath() (string, error) {
	for _, p := range []string{"/usr/bin/sudo", "/bin/sudo", "/usr/local/bin/sudo"} {
		st, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0 {
			return p, nil
		}
	}
	return "", errors.New("sudo was not found in /usr/bin, /bin, or /usr/local/bin")
}

// trustedSystemctlPath locates systemctl only in trusted system directories,
// never from the caller's PATH.
func trustedSystemctlPath() (string, error) {
	for _, p := range []string{"/usr/bin/systemctl", "/bin/systemctl"} {
		st, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0 {
			return p, nil
		}
	}
	return "", errors.New("systemctl was not found in /usr/bin or /bin")
}

func checkLendInteractive(needTTY bool) error {
	if f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0); err == nil {
		f.Close()
		return nil
	}
	if needTTY {
		return errors.New("this operation needs an interactive terminal (over SSH, connect with ssh -t)")
	}
	// Non-PTY SSH can still succeed if passwordless sudo is configured and
	// this Mac is not moving from another lab.
	if sudoPath, err := trustedSudoPath(); err == nil {
		if err := exec.Command(sudoPath, "-n", "true").Run(); err == nil {
			return nil
		}
	}
	return errors.New("lab lend needs an interactive terminal for sudo (over SSH, connect with ssh -t)")
}

type pendingLendRecord struct {
	Server      string          `json:"server"`
	Name        string          `json:"name"`
	Token       string          `json:"token"`
	TermsSHA256 string          `json:"terms_sha256"`
	Handle      string          `json:"handle,omitempty"`
	SignIn      api.SignInProof `json:"sign_in"`
	Expires     time.Time       `json:"expires"`
}

func pendingLendPath(env lendEnv, server string) string {
	if env.stateDir == nil {
		return ""
	}
	dir := env.stateDir(env.getenv)
	if dir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.TrimRight(server, "/")))
	return filepath.Join(dir, "pending-lend-"+hex.EncodeToString(sum[:6])+".json")
}

func loadPendingLend(path, server, pubKey string, now time.Time) *pendingLendRecord {
	if path == "" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > 16<<10 {
		return nil
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != os.Geteuid() {
		return nil
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(f, 16<<10))
	if err != nil {
		return nil
	}
	var rec pendingLendRecord
	if json.Unmarshal(b, &rec) != nil || rec.Token == "" || rec.TermsSHA256 == "" {
		return nil
	}
	if strings.TrimRight(rec.Server, "/") != strings.TrimRight(server, "/") {
		return nil
	}
	if rec.SignIn.PublicKey != pubKey || rec.SignIn.Signature == "" {
		return nil
	}
	if !rec.Expires.IsZero() && now.After(rec.Expires) {
		_ = os.Remove(path)
		return nil
	}
	return &rec
}

func savePendingLend(path string, rec pendingLendRecord) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if st, err := os.Lstat(dir); err != nil {
		return err
	} else if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a real directory", dir)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".pending-lend-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func labLend(ctx context.Context, args []string) error {
	return runLabLend(ctx, args, defaultLendEnv())
}

func runLabLend(ctx context.Context, args []string, env lendEnv) error {
	if env.now == nil {
		env.now = time.Now
	}
	fs := flag.NewFlagSet("lend", flag.ContinueOnError)
	fs.SetOutput(env.errw)
	serverFlag := fs.String("server", "", "the Lab address (default "+defaultLendServer+")")
	caFile := fs.String("ca-file", "", "PEM file of CA certificates for labd's https certificate")
	allowPlain := fs.Bool("allow-plain-http", false, "allow an http:// labd on another machine")
	andTest := fs.Bool("and-test", false, "run lab test right after lending finishes (holding off lab-agent check-in until the test exits)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("usage: lab lend [--server URL] [--and-test]")
	}

	server := strings.TrimSpace(*serverFlag)
	if server == "" {
		server = strings.TrimSpace(env.getenv("MACLAB_URL"))
	}
	if server == "" {
		server = defaultLendServer
	}
	server = strings.TrimRight(server, "/")

	var caPEM []byte
	if *caFile != "" {
		var err error
		if caPEM, err = labhttp.ReadCAFile(*caFile); err != nil {
			return err
		}
	}
	policy := labhttp.Policy{CAPEM: caPEM, AllowPlainHTTP: *allowPlain}
	if err := labhttp.CheckServer(server, *allowPlain); err != nil {
		return err
	}
	// Fail closed: never download and run a privileged lab-agent without a
	// compiled-in release key pin.
	if strings.TrimSpace(env.releaseKey) == "" {
		return errors.New("this lab binary has no pinned release key of Omarchy Mac Lab, so it refuses to download and run lab-agent as root; install an official release from https://lab.omarchy-mac.org/install/lab")
	}

	// Unprivileged pre-checks run first, before touching GitHub or sudo.
	pre := env.precheck(server)
	for _, w := range pre.Warnings {
		fmt.Fprintf(env.out, "Warning: %s\n", w)
	}
	pendingFile := pendingLendPath(env, server)
	if len(pre.Stops) == 1 && pre.Passphrase != "" && pre.PassphraseRootLimine && env.ask != nil {
		again := lendAgainCommand(lendLabBinary(env.executable, env.lookPath), server, *caFile, *allowPlain, *andTest)
		if handled, err := offerAutounlock(ctx, env, again); handled {
			return err
		}
	}
	if len(pre.Stops) > 0 {
		alreadyInLab := slices.ContainsFunc(pre.Stops, func(s string) bool { return strings.Contains(s, "already in this lab") })
		fmt.Fprintf(env.errw, "This Mac cannot be lent to the lab yet:\n  - %s\nNothing was changed, and the lab was told nothing.\n", strings.Join(pre.Stops, "\n  - "))
		if *andTest {
			if alreadyInLab {
				fmt.Fprintln(env.errw, "Run `lab test` separately once this Mac's baseline finishes or after pausing it (`sudo lab-agent pause --until YYYY-MM-DD`).")
				return errors.New("pre-check failed")
			}
			fmt.Fprintln(env.out, "\nContinuing to lab test...")
			return env.runLabTest(nil, "")
		}
		return errors.New("pre-check failed")
	}
	if env.checkTTY != nil {
		// Moving from another lab asks once on /dev/tty, and --and-test runs
		// interactive lab test prompts right after enrollment.
		if err := env.checkTTY(pre.OtherLab || *andTest); err != nil {
			if *andTest {
				fmt.Fprintf(env.errw, "%v\nContinuing to lab test...\n", err)
				return env.runLabTest(nil, "")
			}
			return err
		}
	}
	if *andTest && env.checkTest != nil {
		if err := env.checkTest(); err != nil {
			return err
		}
	}

	keyPath, privKey, pubKey, err := env.ensureKey(env.getenv)
	if err != nil {
		return fmt.Errorf("Machine key: %w", err)
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		if env.getenv("SSH_CONNECTION") != "" || env.getenv("SSH_TTY") != "" {
			fmt.Fprintf(env.out, "Lending as account %s (Machine key %s; SSH session — make sure this is the desktop account on this Mac)\n", u.Username, keyPath)
		} else {
			fmt.Fprintf(env.out, "Lending as account %s (Machine key %s)\n", u.Username, keyPath)
		}
	}

	httpClient, err := policy.Client(60 * time.Second)
	if err != nil {
		return err
	}

	// If an earlier run was approved in the browser and then interrupted
	// before setup finished, resume with the saved token and proof before
	// asking the user to pair again.
	if rec := loadPendingLend(pendingFile, server, pubKey, env.now()); rec != nil {
		fmt.Fprintf(env.out, "Resuming interrupted lending for %s...\n", rec.Name)
		st := api.LendStatus{
			State:       api.LendStateApproved,
			Name:        rec.Name,
			Token:       rec.Token,
			TermsSHA256: rec.TermsSHA256,
			Handle:      rec.Handle,
			Expires:     rec.Expires,
		}
		err := finishLendSetup(ctx, httpClient, server, st, rec.SignIn, *caFile, *allowPlain, *andTest, env)
		if err == nil {
			if pendingFile != "" {
				_ = os.Remove(pendingFile)
			}
			if *andTest {
				fmt.Fprintln(env.out, "Starting lab test (lab-agent will check in once the test finishes)...")
				return env.runLabTest(nil, keyPath)
			}
			return nil
		}
		if errors.Is(err, errLendTokenDead) {
			if pendingFile != "" {
				_ = os.Remove(pendingFile)
			}
			fmt.Fprintln(env.out, "Previous pending approval expired or was already used; starting a fresh confirmation...")
		} else {
			return err
		}
	}

	start, err := lendStartSession(ctx, httpClient, server, api.LendStartRequest{
		Compatible:       pre.Compatible,
		MachinePublicKey: pubKey,
		Portable:         pre.Portable,
	})
	if err != nil {
		return err
	}

	sig := sshsig.Sign(privKey, api.SignInNamespace, []byte(start.Challenge))
	proof := api.SignInProof{PublicKey: pubKey, Signature: string(sig)}
	if err := submitLendProof(ctx, httpClient, server, start.ID, proof); err != nil {
		return err
	}

	fmt.Fprintln(env.out, "")
	fmt.Fprintln(env.out, "Open this address in a browser (on this Mac, another computer, or your phone):")
	fmt.Fprintf(env.out, "  %s\n\n", start.ConfirmURL)
	fmt.Fprintf(env.out, "Sign in with GitHub and enter this code:\n  %s\n\n", start.Code)
	if qrText, err := renderTerminalQR(start.ConfirmURL); err == nil {
		fmt.Fprint(env.out, qrText)
		fmt.Fprintln(env.out, "")
	}
	fmt.Fprintf(env.out, "Waiting for confirmation (expires in %d minutes; Ctrl-C cancels)...\n", max(int(time.Until(start.Expires).Minutes())+1, 1))

	st, err := waitForLendSession(ctx, httpClient, server, start.ID, start.Expires)
	if err != nil {
		return err
	}
	switch st.State {
	case api.LendStateRequestNeeded:
		fmt.Fprintln(env.out, st.Message)
		if *andTest {
			fmt.Fprintln(env.out, "Continuing to lab test...")
			return env.runLabTest(nil, keyPath)
		}
		return nil
	case api.LendStateRefused:
		if *andTest {
			fmt.Fprintln(env.out, st.Message)
			fmt.Fprintln(env.out, "Continuing to lab test...")
			return env.runLabTest(nil, keyPath)
		}
		return errors.New(st.Message)
	case api.LendStateApproved:
	default:
		return fmt.Errorf("unexpected lend session state %q", st.State)
	}

	if st.Message != "" {
		fmt.Fprintln(env.out, st.Message)
	}
	if err := savePendingLend(pendingFile, pendingLendRecord{
		Server:      server,
		Name:        st.Name,
		Token:       st.Token,
		TermsSHA256: st.TermsSHA256,
		Handle:      st.Handle,
		SignIn:      proof,
		Expires:     st.Expires,
	}); err != nil {
		return fmt.Errorf("saving resume receipt before setup (%s): %w (nothing was changed; fix permissions and run lab lend again)", pendingFile, err)
	}
	if err := finishLendSetup(ctx, httpClient, server, st, proof, *caFile, *allowPlain, *andTest, env); err != nil {
		if errors.Is(err, errLendTokenDead) && pendingFile != "" {
			_ = os.Remove(pendingFile)
		}
		return err
	}
	if pendingFile != "" {
		_ = os.Remove(pendingFile)
	}
	if *andTest {
		fmt.Fprintln(env.out, "Starting lab test (lab-agent will check in once the test finishes)...")
		return env.runLabTest(nil, keyPath)
	}
	return nil
}

var errLendTokenDead = errors.New("enrollment token expired or already used")

func finishLendSetup(ctx context.Context, c *http.Client, server string, st api.LendStatus, proof api.SignInProof, caFile string, allowPlain, andTest bool, env lendEnv) error {
	if strings.TrimSpace(env.releaseKey) == "" {
		return errors.New("refusing to run lab-agent without a pinned release key")
	}
	dir, err := os.MkdirTemp("", "lab-lend-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}

	agentPath := filepath.Join(dir, "lab-agent")
	if err := downloadWithToken(ctx, c, server+"/api/join/lab-agent", st.Token, agentPath); err != nil {
		return fmt.Errorf("downloading lab-agent: %w", err)
	}
	sigPath := filepath.Join(dir, "lab-agent.sig")
	if err := downloadWithToken(ctx, c, server+"/api/join/lab-agent.sig", st.Token, sigPath); err != nil {
		return fmt.Errorf("downloading lab-agent signature: %w", err)
	}
	sigBytes, err := os.ReadFile(sigPath)
	if err != nil {
		return err
	}
	f, err := os.Open(agentPath)
	if err != nil {
		return err
	}
	agentBytes, err := io.ReadAll(io.LimitReader(f, 128<<20+1))
	f.Close()
	if err != nil {
		return err
	}
	if len(agentBytes) > 128<<20 {
		return errors.New("downloaded lab-agent exceeds maximum size")
	}
	// Verify the release signature, ELF AArch64 lab-agent lend-v1 capability,
	// and SHA-256 digest all against the exact same byte snapshot.
	if verr := sshsig.Verify(env.releaseKey, agent.ReleaseNamespace, bytes.NewReader(agentBytes), sigBytes); verr != nil {
		return fmt.Errorf("the lab-agent downloaded from %s is not signed by the release key of Omarchy Mac Lab (%v); nothing was run", server, verr)
	}
	if err := verifyDownloadedArm64AgentBytes(agentBytes); err != nil {
		return fmt.Errorf("the lab-agent downloaded from %s failed artifact verification (%v); nothing was run", server, err)
	}
	agentSum := sha256.Sum256(agentBytes)
	expectedSHA := hex.EncodeToString(agentSum[:])
	if err := os.Chmod(agentPath, 0o500); err != nil {
		return err
	}

	stdinPayload, err := json.Marshal(struct {
		Token  string          `json:"token"`
		SignIn api.SignInProof `json:"sign_in"`
	}{
		Token:  st.Token,
		SignIn: proof,
	})
	if err != nil {
		return err
	}
	payloadPath := filepath.Join(dir, "lend-payload.json")
	if err := os.WriteFile(payloadPath, append(stdinPayload, '\n'), 0o600); err != nil {
		return err
	}

	setupArgs := []string{
		"setup",
		"--server", server,
		"--lend-stdin",
		"--expected-sha256", expectedSHA,
		"--accept-terms", st.TermsSHA256,
		"--prompt-tty",
		"--no-qr",
	}
	if caFile != "" {
		setupArgs = append(setupArgs, "--ca-file", caFile)
	}
	if allowPlain {
		setupArgs = append(setupArgs, "--allow-plain-http")
	}
	if andTest && env.pid > 0 {
		setupArgs = append(setupArgs, "--wait-pid", strconv.Itoa(env.pid))
	}
	return env.runSetup(ctx, sudoSetupRequest{
		AgentPath:        agentPath,
		SigPath:          sigPath,
		PayloadPath:      payloadPath,
		Payload:          string(stdinPayload),
		ReleaseKey:       env.releaseKey,
		ReleaseSigner:    agent.ReleaseSigner,
		ReleaseNamespace: agent.ReleaseNamespace,
		ExpectedSHA256:   expectedSHA,
		Args:             setupArgs,
	})
}

// verifyDownloadedArm64AgentBytes ensures the signed bytes downloaded from
// /api/join/lab-agent are actually a Linux AArch64 lab-agent binary carrying
// the lend-v1 capability marker (refusing older agents, wrong architectures,
// or a signed lab CLI binary).
func verifyDownloadedArm64AgentBytes(b []byte) error {
	ef, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("not an ELF binary: %w", err)
	}
	defer ef.Close()
	if ef.Machine != elf.EM_AARCH64 {
		return fmt.Errorf("unexpected ELF architecture %s (want AArch64)", ef.Machine)
	}
	marker := append([]byte("omarchy-maclab-agent-capability:"), "lend-v1"...)
	if !bytes.Contains(b, marker) {
		return errors.New("binary lacks lab-agent lend-v1 capability marker")
	}
	return nil
}

// rootStageScript runs as root under sudo BEFORE executing a single byte of
// lab-agent: it verifies ownership of the staged inputs and copies lab-agent,
// its signature, and the lend secret payload into a root-owned 0700 directory
// on an executable filesystem (preferring /run, falling back to /var/lib,
// /usr/local/lib, or /usr/local/bin if /run is mounted noexec, validating every
// ancestor component up to / before probing) using non-blocking no-follow
// bounded dd (failing closed if unavailable), verifies BOTH the exact SHA-256
// digest and the OpenSSH release signature on the root-owned copy using
// ssh-keygen -Y verify against the compiled-in release key, restores umask 022
// so lab-agent setup creates /var/lib/maclab, /usr/local/bin/lab-agent, and
// systemd units with standard permissions while staged files keep their
// explicit restrictive modes, and only then runs the root-owned lab-agent
// reading the secret payload directly from the root-owned 0600 file (keeping
// secrets out of sudo's stdin I/O audit stream).
const rootStageScript = `set -eu
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
umask 077
agent_src=$1; sig_src=$2; payload_src=$3
signer=$4; ns=$5; pubkey=$6; want_sha=$7
shift 7
if ! dd if=/dev/null of=/dev/null iflag=nofollow,nonblock status=none 2>/dev/null; then
  echo "refused: dd does not support iflag=nofollow,nonblock" >&2
  exit 1
fi
want_uid=${SUDO_UID:-0}
self_uid=$(id -u)
stage=
child_pid=
child_done=
cleanup() {
  if [ -n "$stage" ]; then
    rm -rf "$stage"
    stage=
  fi
}
on_sig() {
  sig=$1
  pid=${child_pid:-${!:-}}
  if [ -z "$child_done" ] && [ -n "$pid" ]; then
    kill -"$sig" "$pid" 2>/dev/null || true
    i=0
    while [ "$i" -lt 20 ] && kill -0 "$pid" 2>/dev/null; do
      sleep 0.1 2>/dev/null || sleep 1
      i=$((i + 1))
    done
    if kill -0 "$pid" 2>/dev/null; then
      kill -KILL "$pid" 2>/dev/null || true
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
trust_stop="/"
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
    if [ "$cur" = "$trust_stop" ] || [ "$cur" = "/" ]; then
      return 0
    fi
    cur=$(dirname "$cur")
  done
}
stage_roots="/run /var/lib /usr/local/lib /usr/local/bin"
for base in $stage_roots; do
  check_trusted_tree "$base" || continue
  stage=$(mktemp -d "$base/.lab-agent-stage.XXXXXX" 2>/dev/null) || { stage=; continue; }
  if chmod 00700 "$stage" 2>/dev/null &&
     printf '#!/bin/sh\nexit 0\n' > "$stage/.exec-probe" 2>/dev/null &&
     chmod 500 "$stage/.exec-probe" 2>/dev/null &&
     "$stage/.exec-probe" 2>/dev/null; then
    rm -f "$stage/.exec-probe"
    break
  fi
  cleanup
done
if [ -z "$stage" ]; then
  echo "refused: no executable root-owned staging directory found" >&2
  exit 1
fi
check_owner() {
  p=$1
  u=$(stat -c '%u' "$p" 2>/dev/null) || { echo "refused: cannot stat staged input" >&2; exit 1; }
  if [ "$u" != "$want_uid" ] && [ "$u" != "0" ]; then
    echo "refused: staged input owner mismatch" >&2
    exit 1
  fi
}
copy_reg() {
  src=$1; dst=$2; mode=$3; max=$4
  parent=$(dirname "$src")
  if [ -L "$parent" ] || [ ! -d "$parent" ]; then
    echo "refused: staged input directory is not a real directory" >&2
    exit 1
  fi
  check_owner "$parent"
  if [ -L "$src" ] || [ ! -f "$src" ]; then
    echo "refused: staged input is not a regular file" >&2
    exit 1
  fi
  check_owner "$src"
  blocks=$(( (max / 65536) + 2 ))
  dd if="$src" of="$dst" bs=65536 count="$blocks" iflag=nofollow,nonblock status=none
  if [ -L "$dst" ] || [ ! -f "$dst" ]; then
    echo "refused: copied input is not a regular file" >&2
    exit 1
  fi
  sz=$(wc -c < "$dst")
  if [ "$sz" -gt "$max" ]; then
    echo "refused: staged input exceeds size limit" >&2
    exit 1
  fi
  chmod "$mode" "$dst"
}
copy_reg "$agent_src" "$stage/lab-agent" 500 134217728
copy_reg "$sig_src" "$stage/lab-agent.sig" 400 16384
copy_reg "$payload_src" "$stage/payload.json" 600 16384
got_sha=$(sha256sum "$stage/lab-agent" | awk '{print $1}')
if [ "$got_sha" != "$want_sha" ]; then
  echo "refused: lab-agent digest changed before execution" >&2
  exit 1
fi
printf '%s namespaces="%s" %s\n' "$signer" "$ns" "$pubkey" > "$stage/signers"
chmod 400 "$stage/signers"
if ! ssh-keygen -Y verify -f "$stage/signers" -I "$signer" -n "$ns" -s "$stage/lab-agent.sig" < "$stage/lab-agent" >/dev/null 2>&1; then
  echo "refused: lab-agent signature did not verify as root" >&2
  exit 1
fi
umask 022
"$stage/lab-agent" "$@" < "$stage/payload.json" &
child_pid=$!
set +e
wait "$child_pid"
rc=$?
set -e
child_done=1
exit "$rc"
`

// offerAutounlock offers lab-only auto-unlock when an encrypted disk is all
// that stops lending. handled is false when the person said no, so the usual
// pre-check stop follows; otherwise lending stops here, for a restart.
// again is the lab lend line to run after the restart.
func offerAutounlock(ctx context.Context, env lendEnv, again string) (handled bool, err error) {
	answer, askErr := env.ask(`
This Mac's disk is encrypted: it asks for its password every time it starts.
The lab restarts the Mac by itself, with no one there to type it.

The lab can set this Mac up to unlock by itself instead:
  - Never use this on an install you use for anything of your own. While it is
    enabled, anyone who has the Mac in their hands can read everything on its
    disk (the disk key sits in the boot images on the unencrypted EFI
    partition).
  - Keep the EFI partition readable by root only (lab jobs run tools as the
    GUI user).
  - Turning it off later protects the disk from whoever has the Mac next, but
    not from anyone who had it while this was on:
    they could have copied the disk key.
  - Restoring a Snapper snapshot taken while this is enabled brings the key
    file back; run ` + "`lab autounlock disable`" + ` again after such a restore.

Lending still needs sign-in and, the first time, a Maintainer's OK. If the lab
can't take this Mac, or when it leaves the lab, turn auto-unlock off with
` + "`lab autounlock disable`" + ` (see https://github.com/omacom/omarchy-maclab/blob/main/docs/encrypted-macs.md).

Make this a lab-only Mac that unlocks by itself?
Type yes and press Enter, or just press Enter to stop: `)
	if askErr != nil || strings.TrimSpace(answer) != "yes" {
		return false, nil
	}
	fmt.Fprintln(env.out, "\nYou'll be asked for your login password first, then for the disk password you type when the Mac starts.")
	if err := env.runAutounlock(ctx); err != nil {
		fmt.Fprintf(env.errw, "\nAuto-unlock setup didn't finish (%v). The lab was told nothing.\nIf the lines above don't say \"Nothing changed\", some changes may remain: `lab autounlock status` shows the current state, and `lab autounlock disable` undoes it.\nSee https://github.com/omacom/omarchy-maclab/blob/main/docs/encrypted-macs.md or send a screenshot of the lines above to whoever invited you.\n", err)
		return true, errors.New("lab-only auto-unlock failed")
	}
	fmt.Fprintf(env.out, "\nDone. The Mac needs one restart, and after it, it starts without the disk password.\nOnce it has restarted, open a terminal and run:\n\n    %s\n\n", again)
	answer, askErr = env.ask("Restart now? Press Enter to restart, or type n to restart later: ")
	if a := strings.ToLower(strings.TrimSpace(answer)); askErr != nil || a == "n" || a == "no" {
		fmt.Fprintln(env.out, "Restart the Mac when you're ready, then run the line above.")
		return true, nil
	}
	if env.reboot != nil {
		if err := env.reboot(); err != nil {
			fmt.Fprintf(env.out, "The Mac couldn't be restarted from here (%v). Restart it from the menu, then run the line above.\n", err)
		}
	}
	return true, nil
}

// lendLabBinary returns "lab" when `lab` on PATH resolves to the running
// executable, and the shell-quoted executable path otherwise.
func lendLabBinary(executable func() (string, error), lookPath func(string) (string, error)) string {
	if executable == nil {
		return "lab"
	}
	exe, err := executable()
	if err != nil || exe == "" {
		return "lab"
	}
	if lookPath != nil {
		if onPath, err := lookPath("lab"); err == nil {
			exeInfo, err1 := os.Stat(exe)
			pathInfo, err2 := os.Stat(onPath)
			if err1 == nil && err2 == nil && os.SameFile(exeInfo, pathInfo) {
				return "lab"
			}
		}
	}
	return shellQuote(exe)
}

// lendAgainCommand is the lab lend line to run after the restart, with the
// resolved binary and options so it reaches the same lab.
func lendAgainCommand(labBin, server, caFile string, allowPlain, andTest bool) string {
	if labBin == "" {
		labBin = "lab"
	}
	parts := []string{labBin, "lend"}
	if server != "" {
		parts = append(parts, "--server", shellQuote(server))
	}
	if caFile != "" {
		if abs, err := filepath.Abs(caFile); err == nil {
			caFile = abs
		}
		parts = append(parts, "--ca-file", shellQuote(caFile))
	}
	if allowPlain {
		parts = append(parts, "--allow-plain-http")
	}
	if andTest {
		parts = append(parts, "--and-test")
	}
	return strings.Join(parts, " ")
}

// shellQuote single-quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

const maxPromptLine = 256

// askOnTTY writes prompt to the terminal and reads one newline-terminated line
// from it.
func askOnTTY(prompt string) (string, error) {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return askOnRW(f, prompt)
}

func askOnRW(rw io.ReadWriter, prompt string) (string, error) {
	if _, err := io.WriteString(rw, prompt); err != nil {
		return "", err
	}
	var buf []byte
	var b [1]byte
	overlong := false
	for {
		n, err := rw.Read(b[:])
		if n > 0 {
			if b[0] == '\n' {
				if overlong {
					return "", errors.New("input line too long")
				}
				return string(buf), nil
			}
			if len(buf) < maxPromptLine {
				buf = append(buf, b[0])
			} else {
				overlong = true
			}
		}
		if err != nil {
			return "", err
		}
	}
}

// enableAutounlockForLend runs `lab autounlock enable --yes`. The person
// already typed yes in the offer; sudo and cryptsetup ask for their passwords
// on the terminal.
func enableAutounlockForLend(ctx context.Context) error {
	return labAutounlock(ctx, []string{"enable", "--yes"})
}

func runSudoSetup(ctx context.Context, req sudoSetupRequest) error {
	sudoPath, err := trustedSudoPath()
	if err != nil {
		return err
	}
	cmdArgs := []string{
		"--", "/bin/sh", "-c", rootStageScript, "lab-lend-stage",
		req.AgentPath, req.SigPath, req.PayloadPath,
		req.ReleaseSigner, req.ReleaseNamespace, req.ReleaseKey, req.ExpectedSHA256,
	}
	cmdArgs = append(cmdArgs, req.Args...)
	cmd := exec.CommandContext(ctx, sudoPath, cmdArgs...)
	cmd.Stdin = nil
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func lendStartSession(ctx context.Context, c *http.Client, server string, req api.LendStartRequest) (*api.LendStart, error) {
	body, _ := json.Marshal(req)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, server+"/api/lend/start", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "lab/"+version)
	resp, err := c.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("reaching %s: %w", server, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s", readLendError(resp))
	}
	var out api.LendStart
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&out); err != nil {
		return nil, fmt.Errorf("labd's answer: %w", err)
	}
	return &out, nil
}

func submitLendProof(ctx context.Context, c *http.Client, server, id string, proof api.SignInProof) error {
	body, _ := json.Marshal(proof)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, server+"/api/lend/session/proof", bytes.NewReader(body))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+id)
	httpReq.Header.Set("User-Agent", "lab/"+version)
	resp, err := c.Do(httpReq)
	if err != nil {
		return fmt.Errorf("proving Machine key at %s: %w", server, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(readLendError(resp))
	}
	return nil
}

const lendHeldType = "application/x-ndjson"

var errTransientLendPoll = errors.New("connection lost while waiting for confirmation")

func waitForLendSession(ctx context.Context, c *http.Client, server, id string, expires time.Time) (api.LendStatus, error) {
	waitSec := max(int(lendPollWait.Seconds()), 1)
	u := fmt.Sprintf("%s/api/lend/session?wait=%d", server, waitSec)
	// Allow a bounded grace past the code expiry so a terminal recovering from
	// a transient tunnel drop can still retrieve an approval submitted right
	// before the deadline.
	retryUntil := time.Time{}
	pollCtx := ctx
	var cancel context.CancelFunc
	if !expires.IsZero() {
		retryUntil = expires.Add(15 * time.Second)
		pollCtx, cancel = context.WithDeadline(ctx, retryUntil)
		defer cancel()
	}
	backoff := lendRetryBase
	for {
		if !retryUntil.IsZero() && time.Now().After(retryUntil) {
			return api.LendStatus{}, errors.New("Nobody confirmed lending in time. Nothing was changed: run lab lend again.")
		}
		httpReq, err := http.NewRequestWithContext(pollCtx, http.MethodGet, u, nil)
		if err != nil {
			return api.LendStatus{}, err
		}
		httpReq.Header.Set("Authorization", "Bearer "+id)
		httpReq.Header.Set("User-Agent", "lab/"+version)
		httpReq.Header.Set("Accept", lendHeldType+", application/json")
		resp, err := c.Do(httpReq)
		if err != nil {
			if ctx.Err() != nil {
				return api.LendStatus{}, ctx.Err()
			}
			if pollCtx.Err() != nil || (!retryUntil.IsZero() && time.Now().After(retryUntil)) {
				return api.LendStatus{}, fmt.Errorf("waiting for confirmation at %s: %w", server, err)
			}
			if !sleepLendRetry(pollCtx, backoff) {
				if ctx.Err() != nil {
					return api.LendStatus{}, ctx.Err()
				}
				return api.LendStatus{}, errors.New("Nobody confirmed lending in time. Nothing was changed: run lab lend again.")
			}
			backoff = min(backoff*2, 5*time.Second)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			code := resp.StatusCode
			msg := readLendError(resp)
			resp.Body.Close()
			if isTransientHTTPStatus(code) && (retryUntil.IsZero() || !time.Now().After(retryUntil)) {
				if !sleepLendRetry(pollCtx, backoff) {
					if ctx.Err() != nil {
						return api.LendStatus{}, ctx.Err()
					}
					return api.LendStatus{}, errors.New("Nobody confirmed lending in time. Nothing was changed: run lab lend again.")
				}
				backoff = min(backoff*2, 5*time.Second)
				continue
			}
			return api.LendStatus{}, errors.New(msg)
		}
		st, err := decodeLendStatus(resp)
		resp.Body.Close()
		if err != nil {
			if errors.Is(err, errTransientLendPoll) && (retryUntil.IsZero() || !time.Now().After(retryUntil)) {
				if !sleepLendRetry(pollCtx, backoff) {
					if ctx.Err() != nil {
						return api.LendStatus{}, ctx.Err()
					}
					return api.LendStatus{}, errors.New("Nobody confirmed lending in time. Nothing was changed: run lab lend again.")
				}
				backoff = min(backoff*2, 5*time.Second)
				continue
			}
			return api.LendStatus{}, err
		}
		backoff = lendRetryBase
		if st.State != api.LendStateWaiting {
			return st, nil
		}
	}
}

func isTransientHTTPStatus(code int) bool {
	return code == http.StatusBadGateway || code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout || (code >= 520 && code <= 530)
}

func sleepLendRetry(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func decodeLendStatus(resp *http.Response) (api.LendStatus, error) {
	if strings.HasPrefix(resp.Header.Get("Content-Type"), lendHeldType) {
		br := bufio.NewReader(io.LimitReader(resp.Body, 64<<10))
		var last []byte
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				break
			}
			if line = bytes.TrimSpace(line); len(line) > 0 {
				last = line
			}
		}
		var hl api.HeldLine
		if last == nil || json.Unmarshal(last, &hl) != nil || (hl.Error == "" && hl.Result == nil) {
			return api.LendStatus{}, errTransientLendPoll
		}
		if hl.Error != "" {
			return api.LendStatus{}, errors.New(hl.Error)
		}
		var st api.LendStatus
		if err := json.Unmarshal(hl.Result, &st); err != nil {
			return api.LendStatus{}, fmt.Errorf("labd's answer: %w", err)
		}
		return st, nil
	}
	var st api.LendStatus
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&st); err != nil {
		return api.LendStatus{}, errTransientLendPoll
	}
	return st, nil
}

func downloadWithToken(ctx context.Context, c *http.Client, target, token, dst string) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("User-Agent", "lab/"+version)
	resp, err := c.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg := readLendError(resp)
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return fmt.Errorf("%w: %s", errLendTokenDead, msg)
		}
		return errors.New(msg)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(resp.Body, 128<<20))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func readLendError(resp *http.Response) string {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if (resp.StatusCode >= 520 && resp.StatusCode <= 530) || strings.HasPrefix(ct, "text/html") || strings.HasPrefix(http.DetectContentType(b), "text/html") {
		where := fmt.Sprintf("HTTP %d", resp.StatusCode)
		if ray := resp.Header.Get("CF-Ray"); ray != "" && len(ray) <= 64 && !strings.ContainsAny(ray, "<> \t\r\n") {
			where += ", ray " + ray
		}
		return fmt.Sprintf("Omarchy Mac Lab cannot be reached right now (%s). Try again in a moment.", where)
	}
	msg := strings.TrimSpace(string(b))
	var j struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(b, &j) == nil && j.Error != "" {
		msg = j.Error
	}
	if msg == "" {
		return fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return msg
}

func renderTerminalQR(line string) (string, error) {
	c, err := qr.Encode(line, qr.L)
	if err != nil {
		return "", err
	}
	const quiet = 2
	light := func(x, y int) bool { return x < 0 || y < 0 || x >= c.Size || y >= c.Size || !c.Black(x, y) }
	var b strings.Builder
	for y := -quiet; y < c.Size+quiet; y += 2 {
		b.WriteString("\x1b[40;97m")
		for x := -quiet; x < c.Size+quiet; x++ {
			switch top, bottom := light(x, y), light(x, y+1); {
			case top && bottom:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bottom:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		b.WriteString("\x1b[0m\n")
	}
	return b.String(), nil
}
