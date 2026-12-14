package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/omacom/omarchy-maclab/internal/agent"
	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/sshsig"
)

func testKeyPair(t *testing.T) (ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv, sshsig.PublicKey(pub)
}

func TestLabLendFailsClosedWithoutReleaseKey(t *testing.T) {
	calledServer := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calledServer = true
		http.Error(w, "should not be reached", 500)
	}))
	defer srv.Close()

	var out, errw bytes.Buffer
	env := lendEnv{
		getenv: func(string) string { return "" },
		precheck: func(string) agent.UnprivilegedCheck {
			return agent.UnprivilegedCheck{Compatible: []string{"apple,j314s"}}
		},
		runLabTest: func([]string, string) error { return nil },
		releaseKey: "",
		out:        &out,
		errw:       &errw,
	}
	if err := runLabLend(context.Background(), []string{"--server", srv.URL}, env); err == nil || !strings.Contains(err.Error(), "no pinned release key") {
		t.Fatalf("expected fail-closed release key error, got %v", err)
	}
	if calledServer {
		t.Fatal("server reached despite missing release key")
	}
}

func TestLabLendStopsOnPrecheckBeforeServerAndContinuesWithAndTest(t *testing.T) {
	_, releasePub := testKeyPair(t)
	calledServer := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calledServer = true
		http.Error(w, "should not be reached", 500)
	}))
	defer srv.Close()

	var out, errw bytes.Buffer
	tested := false
	env := lendEnv{
		getenv: func(string) string { return "" },
		precheck: func(string) agent.UnprivilegedCheck {
			return agent.UnprivilegedCheck{Stops: []string{"the disk waits for a passphrase"}}
		},
		runLabTest: func([]string, string) error { tested = true; return nil },
		releaseKey: releasePub,
		out:        &out,
		errw:       &errw,
	}

	if err := runLabLend(context.Background(), []string{"--server", srv.URL}, env); err == nil || !strings.Contains(err.Error(), "pre-check failed") {
		t.Fatalf("expected pre-check stop, got %v", err)
	}
	if calledServer || tested || !strings.Contains(errw.String(), "passphrase") {
		t.Fatalf("server called=%v tested=%v errw=%q", calledServer, tested, errw.String())
	}

	// With --and-test, a precheck stop still continues into lab test.
	if err := runLabLend(context.Background(), []string{"--server", srv.URL, "--and-test"}, env); err != nil {
		t.Fatalf("--and-test on precheck stop: %v", err)
	}
	if calledServer || !tested {
		t.Fatalf("server called=%v tested=%v, want false/true", calledServer, tested)
	}
}

// An encrypted disk is the one stop lab lend can fix itself: it offers
// lab-only auto-unlock, says plainly what that gives up, takes only a typed
// "yes", and then needs one restart before lending.
func TestLabLendOffersLabOnlyAutounlockForAnEncryptedDisk(t *testing.T) {
	_, releasePub := testKeyPair(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("server reached: %s", r.URL)
	}))
	defer srv.Close()

	const why = "/ is on dm-crypt: root unlocks with a passphrase"
	passphraseStop := "the disk waits for a passphrase at every start (" + why + ")"
	const readError = "<read error>"
	type result struct {
		err                error
		prompts, out, errw string
		enabled, rebooted  int
	}
	run := func(answers []string, stops []string, enableErr error, args ...string) result {
		t.Helper()
		var out, errw, prompts bytes.Buffer
		var r result
		env := lendEnv{
			getenv: func(string) string { return "" },
			precheck: func(string) agent.UnprivilegedCheck {
				return agent.UnprivilegedCheck{Stops: stops, Passphrase: why, PassphraseRootLimine: true}
			},
			ask: func(prompt string) (string, error) {
				prompts.WriteString(prompt)
				if len(answers) == 0 {
					return "", io.EOF
				}
				a := answers[0]
				answers = answers[1:]
				if a == readError {
					return "", errors.New("open /dev/tty: device not configured")
				}
				return a, nil
			},
			runAutounlock: func(context.Context) error { r.enabled++; return enableErr },
			reboot:        func() error { r.rebooted++; return nil },
			runLabTest:    func([]string, string) error { return nil },
			releaseKey:    releasePub,
			out:           &out,
			errw:          &errw,
		}
		r.err = runLabLend(context.Background(), append([]string{"--server", srv.URL}, args...), env)
		r.prompts, r.out, r.errw = prompts.String(), out.String(), errw.String()
		return r
	}
	only := []string{passphraseStop}

	// yes, then Enter to restart: enabled once, restarted, told what to run after.
	r := run([]string{"yes", ""}, only, nil)
	if r.err != nil || r.enabled != 1 || r.rebooted != 1 {
		t.Fatalf("yes + Enter: err=%v enabled=%d rebooted=%d errw=%q", r.err, r.enabled, r.rebooted, r.errw)
	}
	for _, want := range []string{
		"anyone",
		"anything of your own",
		"EFI partition readable by root only",
		"Turning it off later protects the disk from whoever has the Mac next",
		"copied the disk key",
		"Snapper snapshot",
		"sign-in",
		"Maintainer's OK",
		"lab autounlock disable",
		"Type yes",
	} {
		if !strings.Contains(r.prompts, want) {
			t.Fatalf("offer missing %q: %q", want, r.prompts)
		}
	}
	if !strings.Contains(r.out, "lab lend") {
		t.Fatalf("should say what to run after the restart: %q", r.out)
	}

	// Only a typed yes counts: Enter, "y" and EOF leave the Mac alone.
	for _, a := range [][]string{{""}, {"y"}, nil} {
		r = run(a, only, nil)
		if r.enabled != 0 || r.rebooted != 0 || r.err == nil || !strings.Contains(r.err.Error(), "pre-check failed") {
			t.Fatalf("answer %q: err=%v enabled=%d rebooted=%d", a, r.err, r.enabled, r.rebooted)
		}
	}

	// Partial data paired with a read error ("yes" + io.EOF) must fail closed.
	{
		var out, errw bytes.Buffer
		enabled := 0
		env := lendEnv{
			getenv: func(string) string { return "" },
			precheck: func(string) agent.UnprivilegedCheck {
				return agent.UnprivilegedCheck{Stops: only, Passphrase: why, PassphraseRootLimine: true}
			},
			ask: func(string) (string, error) {
				return "yes", io.EOF
			},
			runAutounlock: func(context.Context) error { enabled++; return nil },
			reboot:        func() error { return nil },
			releaseKey:    releasePub,
			out:           &out,
			errw:          &errw,
		}
		err := runLabLend(context.Background(), []string{"--server", srv.URL}, env)
		if enabled != 0 || err == nil || !strings.Contains(err.Error(), "pre-check failed") {
			t.Fatalf("yes + io.EOF: err=%v enabled=%d", err, enabled)
		}
	}

	// MACLAB_URL is preserved in the follow-up command when --server is omitted.
	{
		var out, errw bytes.Buffer
		answers := []string{"yes", "n"}
		env := lendEnv{
			getenv: func(k string) string {
				if k == "MACLAB_URL" {
					return srv.URL
				}
				return ""
			},
			precheck: func(string) agent.UnprivilegedCheck {
				return agent.UnprivilegedCheck{Stops: only, Passphrase: why, PassphraseRootLimine: true}
			},
			ask: func(string) (string, error) {
				a := answers[0]
				answers = answers[1:]
				return a, nil
			},
			runAutounlock: func(context.Context) error { return nil },
			reboot:        func() error { return nil },
			releaseKey:    releasePub,
			out:           &out,
			errw:          &errw,
		}
		if err := runLabLend(context.Background(), nil, env); err != nil {
			t.Fatalf("MACLAB_URL lend: %v", err)
		}
		if !strings.Contains(out.String(), "lab lend --server '"+srv.URL+"'\n") {
			t.Fatalf("MACLAB_URL not preserved in follow-up: %q", out.String())
		}
	}

	// An explicit default --server is still printed so a shell's MACLAB_URL
	// pointing at another lab doesn't win after the restart.
	{
		var out, errw bytes.Buffer
		answers := []string{"yes", "n"}
		env := lendEnv{
			getenv: func(k string) string {
				if k == "MACLAB_URL" {
					return "https://other.example"
				}
				return ""
			},
			precheck: func(string) agent.UnprivilegedCheck {
				return agent.UnprivilegedCheck{Stops: only, Passphrase: why, PassphraseRootLimine: true}
			},
			ask: func(string) (string, error) {
				a := answers[0]
				answers = answers[1:]
				return a, nil
			},
			runAutounlock: func(context.Context) error { return nil },
			reboot:        func() error { return nil },
			releaseKey:    releasePub,
			out:           &out,
			errw:          &errw,
		}
		if err := runLabLend(context.Background(), []string{"--server", defaultLendServer}, env); err != nil {
			t.Fatalf("explicit default --server lend: %v", err)
		}
		if !strings.Contains(out.String(), "lab lend --server '"+defaultLendServer+"'\n") {
			t.Fatalf("explicit default --server dropped from follow-up: %q", out.String())
		}
	}

	// Non-root-on-Limine passphrase stop (e.g. GRUB /boot or root plus another
	// encrypted volume): no offer, normal pre-check stop instead.
	{
		var out, errw, prompts bytes.Buffer
		enabled := 0
		env := lendEnv{
			getenv: func(string) string { return "" },
			precheck: func(string) agent.UnprivilegedCheck {
				return agent.UnprivilegedCheck{Stops: only, Passphrase: why, PassphraseRootLimine: false}
			},
			ask: func(prompt string) (string, error) {
				prompts.WriteString(prompt)
				return "yes", nil
			},
			runAutounlock: func(context.Context) error { enabled++; return nil },
			reboot:        func() error { return nil },
			releaseKey:    releasePub,
			out:           &out,
			errw:          &errw,
		}
		err := runLabLend(context.Background(), []string{"--server", srv.URL}, env)
		if enabled != 0 || prompts.Len() != 0 || err == nil || !strings.Contains(err.Error(), "pre-check failed") {
			t.Fatalf("non-root-on-Limine stop: err=%v enabled=%d prompts=%q", err, enabled, prompts.String())
		}
	}

	// yes, then n: enabled, not restarted, told to restart.
	r = run([]string{"yes", "n"}, only, nil)
	if r.err != nil || r.enabled != 1 || r.rebooted != 0 || !strings.Contains(r.out, "Restart") {
		t.Fatalf("yes + n: err=%v enabled=%d rebooted=%d out=%q", r.err, r.enabled, r.rebooted, r.out)
	}

	// The restart question failing to read (Ctrl-D, or no terminal) is not an
	// Enter: the Mac is not restarted, and the person is told to do it.
	for _, a := range [][]string{{"yes"}, {"yes", readError}} {
		r = run(a, only, nil)
		if r.err != nil || r.enabled != 1 || r.rebooted != 0 || !strings.Contains(r.out, "Restart the Mac when you're ready") {
			t.Fatalf("answers %q: err=%v enabled=%d rebooted=%d out=%q", a, r.err, r.enabled, r.rebooted, r.out)
		}
	}

	// The script failing stops lending, offers no restart, and says that some
	// changes may remain unless the script printed "Nothing changed".
	r = run([]string{"yes", ""}, only, errors.New("exit status 1"))
	if r.err == nil || r.rebooted != 0 || !strings.Contains(r.errw, "didn't finish") ||
		!strings.Contains(r.errw, "Nothing changed") || !strings.Contains(r.errw, "some changes may remain") ||
		!strings.Contains(r.errw, "lab autounlock status") || !strings.Contains(r.errw, "lab autounlock disable") ||
		!strings.Contains(r.errw, "docs/encrypted-macs.md") || strings.Contains(r.errw, "was not turned on") {
		t.Fatalf("failed enable: err=%v rebooted=%d errw=%q", r.err, r.rebooted, r.errw)
	}

	// Another stop besides the disk: no offer, since lending would still stop.
	r = run([]string{"yes", ""}, []string{passphraseStop, "missing tar"}, nil)
	if r.enabled != 0 || r.prompts != "" || r.err == nil {
		t.Fatalf("other stops: err=%v enabled=%d prompts=%q", r.err, r.enabled, r.prompts)
	}

	// --and-test: after enabling, the restart comes first, so no test yet.
	r = run([]string{"yes", "n"}, only, nil, "--and-test")
	if r.err != nil || r.enabled != 1 || !strings.Contains(r.out, "lab lend --server '"+srv.URL+"' --and-test") {
		t.Fatalf("--and-test: err=%v enabled=%d out=%q", r.err, r.enabled, r.out)
	}

	// The line to run again keeps the options the person gave.
	r = run([]string{"yes", "n"}, only, nil, "--allow-plain-http")
	if !strings.Contains(r.out, "lab lend --server '"+srv.URL+"' --allow-plain-http\n") {
		t.Fatalf("--allow-plain-http: out=%q", r.out)
	}
}

func TestLendAgainCommandKeepsOptionsQuoted(t *testing.T) {
	for _, c := range []struct {
		bin, server, ca string
		plain, andTest  bool
		want            string
	}{
		{"", "", "", false, false, "lab lend"},
		{"lab", defaultLendServer, "", false, false, "lab lend --server '" + defaultLendServer + "'"},
		{"lab", "", "", false, true, "lab lend --and-test"},
		{"'/opt/my lab/bin/lab'", "https://lab.example", "/etc/lab ca.pem", true, true, "'/opt/my lab/bin/lab' lend --server 'https://lab.example' --ca-file '/etc/lab ca.pem' --allow-plain-http --and-test"},
		{"lab", "http://x/'; reboot; '", "", false, false, `lab lend --server 'http://x/'\''; reboot; '\'''`},
	} {
		if got := lendAgainCommand(c.bin, c.server, c.ca, c.plain, c.andTest); got != c.want {
			t.Errorf("lendAgainCommand(%q, %q, %q, %v, %v) = %q, want %q", c.bin, c.server, c.ca, c.plain, c.andTest, got, c.want)
		}
	}

	// Relative --ca-file is resolved to an absolute path.
	rel := filepath.Join("certs", "ca.pem")
	wantAbs, err := filepath.Abs(rel)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := lendAgainCommand("lab", "", rel, false, false), "lab lend --ca-file "+shellQuote(wantAbs); got != want {
		t.Errorf("relative --ca-file: got %q, want %q", got, want)
	}
}

func TestLendLabBinary(t *testing.T) {
	dir := t.TempDir()
	binA := filepath.Join(dir, "lab")
	binB := filepath.Join(dir, "other-lab")
	linkA := filepath.Join(dir, "lab-link")
	if err := os.WriteFile(binA, []byte("a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binB, []byte("b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(binA, linkA); err != nil {
		t.Fatal(err)
	}

	if got := lendLabBinary(func() (string, error) { return binA, nil }, func(string) (string, error) { return binA, nil }); got != "lab" {
		t.Errorf("same file: got %q, want %q", got, "lab")
	}
	if got := lendLabBinary(func() (string, error) { return binA, nil }, func(string) (string, error) { return linkA, nil }); got != "lab" {
		t.Errorf("symlink to same file: got %q, want %q", got, "lab")
	}
	if got, want := lendLabBinary(func() (string, error) { return binA, nil }, func(string) (string, error) { return binB, nil }), shellQuote(binA); got != want {
		t.Errorf("different file on PATH: got %q, want %q", got, want)
	}
	if got, want := lendLabBinary(func() (string, error) { return binA, nil }, func(string) (string, error) { return "", exec.ErrNotFound }), shellQuote(binA); got != want {
		t.Errorf("not on PATH: got %q, want %q", got, want)
	}
	if got := lendLabBinary(func() (string, error) { return "", errors.New("boom") }, func(string) (string, error) { return binA, nil }); got != "lab" {
		t.Errorf("executable error: got %q, want %q", got, "lab")
	}
}

type rwPair struct {
	r io.Reader
	w io.Writer
}

func (p rwPair) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p rwPair) Write(b []byte) (int, error) { return p.w.Write(b) }

func TestAskOnRW(t *testing.T) {
	// Normal yes/no lines.
	for _, tc := range []struct {
		in, want string
	}{
		{"yes\n", "yes"},
		{"no\n", "no"},
		{"\n", ""},
	} {
		var out bytes.Buffer
		got, err := askOnRW(rwPair{r: strings.NewReader(tc.in), w: &out}, "Q: ")
		if err != nil || got != tc.want || out.String() != "Q: " {
			t.Errorf("input %q: got (%q, %v) prompt=%q, want (%q, nil)", tc.in, got, err, out.String(), tc.want)
		}
	}

	// Partial data without newline returns an error (io.EOF).
	var out bytes.Buffer
	got, err := askOnRW(rwPair{r: strings.NewReader("yes"), w: &out}, "Q: ")
	if !errors.Is(err, io.EOF) || got != "" {
		t.Errorf("EOF without newline: got (%q, %v), want (\"\", io.EOF)", got, err)
	}

	// Overlong line (>256 bytes) is rejected and the rest of the line is
	// discarded so nothing leaks into the next prompt.
	overlong := "yes" + strings.Repeat(" ", 300) + "no\nsecond\n"
	stream := strings.NewReader(overlong)
	out.Reset()
	got, err = askOnRW(rwPair{r: stream, w: &out}, "First: ")
	if err == nil || got != "" {
		t.Fatalf("overlong line: got (%q, %v), want error", got, err)
	}
	got, err = askOnRW(rwPair{r: stream, w: &out}, "Second: ")
	if err != nil || got != "second" {
		t.Fatalf("after overlong line: got (%q, %v), want (\"second\", nil)", got, err)
	}
}

func TestLabLendPreChecksOtherLabTTYAndTestEngineBeforePairing(t *testing.T) {
	_, releasePub := testKeyPair(t)
	calledServer := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calledServer = true
		http.Error(w, "should not be reached", 500)
	}))
	defer srv.Close()

	var gotNeedTTY bool
	var out, errw bytes.Buffer
	env := lendEnv{
		getenv: func(string) string { return "" },
		precheck: func(string) agent.UnprivilegedCheck {
			return agent.UnprivilegedCheck{Compatible: []string{"apple,j314s"}, OtherLab: true}
		},
		checkTTY: func(needTTY bool) error {
			gotNeedTTY = needTTY
			return errors.New("need tty for other lab")
		},
		checkTest:  func() error { return nil },
		runLabTest: func([]string, string) error { return nil },
		releaseKey: releasePub,
		out:        &out,
		errw:       &errw,
	}
	if err := runLabLend(context.Background(), []string{"--server", srv.URL}, env); err == nil || !strings.Contains(err.Error(), "need tty") {
		t.Fatalf("expected TTY refusal for OtherLab, got %v", err)
	}
	if !gotNeedTTY || calledServer {
		t.Fatalf("gotNeedTTY=%v calledServer=%v", gotNeedTTY, calledServer)
	}

	// Missing lab test engine must fail before pairing when --and-test is passed.
	env.checkTTY = func(bool) error { return nil }
	env.checkTest = func() error { return errors.New(testNoEngine) }
	if err := runLabLend(context.Background(), []string{"--server", srv.URL, "--and-test"}, env); err == nil || !strings.Contains(err.Error(), "no test suite") {
		t.Fatalf("expected testNoEngine before pairing, got %v", err)
	}
	if calledServer {
		t.Fatal("server reached despite missing test engine")
	}
}

func fakeArm64AgentBytes(withCap bool) []byte {
	hdr := make([]byte, 64)
	copy(hdr[0:4], []byte{0x7f, 'E', 'L', 'F'})
	hdr[4] = 2     // ELFCLASS64
	hdr[5] = 1     // ELFDATA2LSB
	hdr[6] = 1     // EV_CURRENT
	hdr[16] = 2    // ET_EXEC
	hdr[18] = 0xb7 // EM_AARCH64
	hdr[20] = 1    // EV_CURRENT
	hdr[52] = 64   // e_ehsize
	if withCap {
		hdr = append(hdr, []byte("omarchy-maclab-agent-capability:")...)
		hdr = append(hdr, []byte("lend-v1")...)
	}
	return hdr
}

func TestLabLendVerifiesAgentSignatureStagesPayloadAndPinsTestKey(t *testing.T) {
	releasePriv, releasePub := testKeyPair(t)
	macPriv, macPub := testKeyPair(t)
	agentBytes := fakeArm64AgentBytes(true)
	agentSum := sha256.Sum256(agentBytes)
	wantSHA := hex.EncodeToString(agentSum[:])
	agentSig := sshsig.Sign(releasePriv, agent.ReleaseNamespace, agentBytes)
	const (
		challenge   = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		enrollToken = "enr_0123456789abcdef0123456789abcdef"
		termsSHA    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		enrolledKey = "/home/tester/.local/state/lab/machine-key"
	)

	proved := false
	polls := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/lend/start":
			var req api.LendStartRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			if req.MachinePublicKey != macPub || !slices.Equal(req.Compatible, []string{"apple,j314s"}) || !req.Portable {
				http.Error(w, "bad start request", 400)
				return
			}
			json.NewEncoder(w).Encode(api.LendStart{
				ID:         "sess-secret-id",
				Code:       "ABCD-2345",
				ConfirmURL: srv.URL + "/lend/confirm",
				Challenge:  challenge,
				Expires:    time.Now().Add(10 * time.Minute),
			})
		case r.Method == "POST" && r.URL.Path == "/api/lend/session/proof":
			if r.Header.Get("Authorization") != "Bearer sess-secret-id" {
				http.Error(w, "missing bearer", 401)
				return
			}
			var proof api.SignInProof
			if err := json.NewDecoder(r.Body).Decode(&proof); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			if err := sshsig.Verify(macPub, api.SignInNamespace, strings.NewReader(challenge), []byte(proof.Signature)); err != nil {
				http.Error(w, "bad proof", 403)
				return
			}
			proved = true
			json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		case r.Method == "GET" && r.URL.Path == "/api/lend/session":
			if r.Header.Get("Authorization") != "Bearer sess-secret-id" {
				http.Error(w, "missing bearer", 401)
				return
			}
			polls++
			if polls == 1 {
				json.NewEncoder(w).Encode(api.LendStatus{ID: "sess-secret-id", State: api.LendStateWaiting})
				return
			}
			json.NewEncoder(w).Encode(api.LendStatus{
				ID:          "sess-secret-id",
				State:       api.LendStateApproved,
				Name:        "m1-pro",
				Token:       enrollToken,
				TermsSHA256: termsSHA,
				Handle:      "edith",
				Verified:    true,
				Expires:     time.Now().Add(10 * time.Minute),
				Message:     "Confirmed for m1-pro as @edith.",
			})
		case r.Method == "GET" && r.URL.Path == "/api/join/lab-agent":
			if r.Header.Get("Authorization") != "Bearer "+enrollToken {
				http.Error(w, "unauthorized", 401)
				return
			}
			w.Write(agentBytes)
		case r.Method == "GET" && r.URL.Path == "/api/join/lab-agent.sig":
			if r.Header.Get("Authorization") != "Bearer "+enrollToken {
				http.Error(w, "unauthorized", 401)
				return
			}
			w.Write(agentSig)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	var gotReq sudoSetupRequest
	var gotPayloadFileMode os.FileMode
	var gotPayloadFileBytes []byte
	var testedKey string
	tested := false
	var out, errw bytes.Buffer
	env := lendEnv{
		getenv: func(string) string { return "" },
		precheck: func(string) agent.UnprivilegedCheck {
			return agent.UnprivilegedCheck{Compatible: []string{"apple,j314s"}, Portable: true}
		},
		checkTTY:  func(bool) error { return nil },
		checkTest: func() error { return nil },
		ensureKey: func(func(string) string) (string, ed25519.PrivateKey, string, error) {
			return enrolledKey, macPriv, macPub, nil
		},
		stateDir: func(func(string) string) string { return stateDir },
		runSetup: func(_ context.Context, req sudoSetupRequest) error {
			gotReq = req
			st, err := os.Stat(req.PayloadPath)
			if err != nil {
				return err
			}
			gotPayloadFileMode = st.Mode().Perm()
			gotPayloadFileBytes, err = os.ReadFile(req.PayloadPath)
			return err
		},
		runLabTest: func(_ []string, keyPath string) error {
			tested = true
			testedKey = keyPath
			return nil
		},
		releaseKey: releasePub,
		pid:        4242,
		out:        &out,
		errw:       &errw,
	}

	if err := runLabLend(context.Background(), []string{"--server", srv.URL, "--and-test"}, env); err != nil {
		t.Fatalf("runLabLend: %v", err)
	}
	if !proved {
		t.Fatal("session proof was not submitted before polling")
	}
	if !strings.Contains(out.String(), "ABCD-2345") || !strings.Contains(out.String(), srv.URL+"/lend/confirm") {
		t.Errorf("terminal output missing code/url:\n%s", out.String())
	}
	if strings.Contains(out.String(), enrollToken) {
		t.Error("enrollment token leaked into terminal output")
	}
	for _, want := range []string{"--lend-stdin", "--expected-sha256", wantSHA, "--no-qr", "--prompt-tty", "--wait-pid", "4242", "--accept-terms", termsSHA} {
		if !slices.Contains(gotReq.Args, want) {
			t.Errorf("setup args missing %q: %v", want, gotReq.Args)
		}
	}
	if gotReq.ExpectedSHA256 != wantSHA || gotReq.ReleaseKey != releasePub || gotReq.ReleaseNamespace != agent.ReleaseNamespace || gotReq.ReleaseSigner != agent.ReleaseSigner {
		t.Errorf("root staging request metadata mismatch: %+v", gotReq)
	}
	if gotPayloadFileMode != 0o600 {
		t.Errorf("payload file mode = %04o, want 0600", gotPayloadFileMode)
	}
	if slices.Contains(gotReq.Args, "--gui-user") || slices.Contains(gotReq.Args, "--sign-in-file") {
		t.Errorf("setup args must not pass caller-controlled --gui-user or --sign-in-file: %v", gotReq.Args)
	}
	var payload struct {
		Token  string          `json:"token"`
		SignIn api.SignInProof `json:"sign_in"`
	}
	if err := json.Unmarshal(gotPayloadFileBytes, &payload); err != nil {
		t.Fatalf("parse staged payload file: %v", err)
	}
	if payload.Token != enrollToken || payload.SignIn.PublicKey != macPub {
		t.Errorf("payload mismatch: %+v", payload)
	}
	if err := sshsig.Verify(macPub, api.SignInNamespace, strings.NewReader(challenge), []byte(payload.SignIn.Signature)); err != nil {
		t.Errorf("proof signature invalid: %v", err)
	}
	if !tested || testedKey != enrolledKey {
		t.Errorf("tested=%v testedKey=%q, want true & %q", tested, testedKey, enrolledKey)
	}
	// Pending lend state must be cleaned up on success.
	if _, err := os.Stat(filepath.Join(stateDir, "pending-lend.json")); !os.IsNotExist(err) {
		t.Errorf("pending-lend.json still present after successful setup: %v", err)
	}

	// Tampered signature must be rejected before setup runs.
	_, badPub := testKeyPair(t)
	env.releaseKey = badPub
	setupRan := false
	env.runSetup = func(context.Context, sudoSetupRequest) error { setupRan = true; return nil }
	polls = 1
	if err := runLabLend(context.Background(), []string{"--server", srv.URL}, env); err == nil || !strings.Contains(err.Error(), "not signed by the release key") {
		t.Fatalf("expected signature rejection, got %v", err)
	}
	if setupRan {
		t.Fatal("setup ran despite bad lab-agent signature")
	}
}

func TestLabLendResumesInterruptedSetupWithoutRePairing(t *testing.T) {
	releasePriv, releasePub := testKeyPair(t)
	macPriv, macPub := testKeyPair(t)
	agentBytes := fakeArm64AgentBytes(true)
	agentSig := sshsig.Sign(releasePriv, agent.ReleaseNamespace, agentBytes)
	const (
		challenge   = "1111111111111111111111111111111111111111111111111111111111111111"
		enrollToken = "enr_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		termsSHA    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)

	starts := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/lend/start":
			starts++
			json.NewEncoder(w).Encode(api.LendStart{
				ID: "s1", Code: "ABCD-2345", ConfirmURL: srv.URL + "/lend/confirm",
				Challenge: challenge, Expires: time.Now().Add(10 * time.Minute),
			})
		case r.Method == "POST" && r.URL.Path == "/api/lend/session/proof":
			json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		case r.Method == "GET" && r.URL.Path == "/api/lend/session":
			json.NewEncoder(w).Encode(api.LendStatus{
				ID: "s1", State: api.LendStateApproved, Name: "m1-pro",
				Token: enrollToken, TermsSHA256: termsSHA, Expires: time.Now().Add(10 * time.Minute),
			})
		case r.Method == "GET" && r.URL.Path == "/api/join/lab-agent":
			w.Write(agentBytes)
		case r.Method == "GET" && r.URL.Path == "/api/join/lab-agent.sig":
			w.Write(agentSig)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	setupCalls := 0
	var out bytes.Buffer
	env := lendEnv{
		getenv: func(string) string { return "" },
		precheck: func(string) agent.UnprivilegedCheck {
			return agent.UnprivilegedCheck{Compatible: []string{"apple,j314s"}}
		},
		checkTTY: func(bool) error { return nil },
		ensureKey: func(func(string) string) (string, ed25519.PrivateKey, string, error) {
			return filepath.Join(stateDir, "machine-key"), macPriv, macPub, nil
		},
		stateDir: func(func(string) string) string { return stateDir },
		runSetup: func(context.Context, sudoSetupRequest) error {
			setupCalls++
			if setupCalls == 1 {
				return errors.New("sudo interrupted by Ctrl-C")
			}
			return nil
		},
		runLabTest: func([]string, string) error { return nil },
		releaseKey: releasePub,
		out:        &out,
		errw:       io.Discard,
	}

	// First run approves in browser, persists per-lab pending receipt, then sudo fails.
	if err := runLabLend(context.Background(), []string{"--server", srv.URL}, env); err == nil {
		t.Fatal("expected first run to fail on interrupted sudo")
	}
	pendingPath := pendingLendPath(env, srv.URL)
	st, err := os.Stat(pendingPath)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("pending-lend receipt stat = %v (%v), want 0600", st, err)
	}
	// A same-lab pre-check stop for a DIFFERENT lab must NOT remove this receipt.
	otherEnv := env
	otherEnv.precheck = func(string) agent.UnprivilegedCheck {
		return agent.UnprivilegedCheck{Stops: []string{"this Mac is already in this lab"}}
	}
	_ = runLabLend(context.Background(), []string{"--server", "https://other.example.org"}, otherEnv)
	if _, err := os.Stat(pendingPath); err != nil {
		t.Fatalf("same-lab stop for another server deleted unrelated pending receipt: %v", err)
	}
	// A same-lab stop with --and-test must NOT discard the receipt or launch an ungated lab test.
	ungatedRan := false
	sameLabEnv := otherEnv
	sameLabEnv.runLabTest = func([]string, string) error { ungatedRan = true; return nil }
	if err := runLabLend(context.Background(), []string{"--server", srv.URL, "--and-test"}, sameLabEnv); err == nil {
		t.Fatal("expected same-lab --and-test to refuse instead of running ungated lab test")
	}
	if ungatedRan {
		t.Fatal("same-lab --and-test launched ungated lab test")
	}
	if _, err := os.Stat(pendingPath); err != nil {
		t.Fatalf("same-lab stop prematurely removed pending receipt: %v", err)
	}
	if starts != 1 {
		t.Fatalf("starts = %d, want 1", starts)
	}

	// Second run resumes directly without starting a new lend session!
	out.Reset()
	if err := runLabLend(context.Background(), []string{"--server", srv.URL}, env); err != nil {
		t.Fatalf("resumed run failed: %v", err)
	}
	if starts != 1 || setupCalls != 2 {
		t.Fatalf("starts=%d setupCalls=%d, want 1 and 2", starts, setupCalls)
	}
	if !strings.Contains(out.String(), "Resuming interrupted lending") {
		t.Errorf("expected resume message, got %q", out.String())
	}
	if _, err := os.Stat(pendingPath); !os.IsNotExist(err) {
		t.Errorf("pending-lend.json was not removed after successful resume")
	}
}

func TestLabLendRequestNeededExitsCleanlyWithoutSudo(t *testing.T) {
	_, releasePub := testKeyPair(t)
	macPriv, macPub := testKeyPair(t)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/lend/start":
			json.NewEncoder(w).Encode(api.LendStart{
				ID: "s1", Code: "WXYZ-6789", ConfirmURL: srv.URL + "/lend/confirm",
				Challenge: strings.Repeat("a", 64), Expires: time.Now().Add(10 * time.Minute),
			})
		case r.Method == "POST" && r.URL.Path == "/api/lend/session/proof":
			json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		case r.Method == "GET" && r.URL.Path == "/api/lend/session":
			json.NewEncoder(w).Encode(api.LendStatus{
				ID: "s1", State: api.LendStateRequestNeeded,
				Message: "Lending needs leave from a Maintainer first.",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	setupRan := false
	var out bytes.Buffer
	env := lendEnv{
		getenv: func(string) string { return "" },
		precheck: func(string) agent.UnprivilegedCheck {
			return agent.UnprivilegedCheck{Compatible: []string{"apple,j314s"}}
		},
		checkTTY: func(bool) error { return nil },
		ensureKey: func(func(string) string) (string, ed25519.PrivateKey, string, error) {
			return "/tmp/k", macPriv, macPub, nil
		},
		stateDir:   func(func(string) string) string { return t.TempDir() },
		runSetup:   func(context.Context, sudoSetupRequest) error { setupRan = true; return nil },
		runLabTest: func([]string, string) error { return nil },
		releaseKey: releasePub,
		out:        &out,
		errw:       io.Discard,
	}
	if err := runLabLend(context.Background(), []string{"--server", srv.URL}, env); err != nil {
		t.Fatalf("expected clean exit on RequestNeeded, got %v", err)
	}
	if setupRan || !strings.Contains(out.String(), "needs leave") {
		t.Fatalf("setupRan=%v out=%q", setupRan, out.String())
	}
}

func TestWaitForLendSessionDecodesHeldNDJSONStreamAndRetriesTransientErrors(t *testing.T) {
	oldRetry := lendRetryBase
	lendRetryBase = 5 * time.Millisecond
	t.Cleanup(func() { lendRetryBase = oldRetry })

	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer s1" || !strings.Contains(r.Header.Get("Accept"), lendHeldType) {
			http.Error(w, "missing auth or accept", 400)
			return
		}
		polls++
		switch polls {
		case 1:
			// Transient Cloudflare 524 HTML error page.
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("CF-Ray", "abc123-BNE")
			w.WriteHeader(524)
			io.WriteString(w, "<html><body>A timeout occurred</body></html>")
			return
		case 2:
			// Truncated NDJSON stream (keepalives only, connection dropped).
			w.Header().Set("Content-Type", lendHeldType)
			io.WriteString(w, "\n\n")
			return
		case 3:
			w.Header().Set("Content-Type", lendHeldType)
			io.WriteString(w, "\n\n")
			raw, _ := json.Marshal(api.LendStatus{ID: "s1", State: api.LendStateWaiting})
			json.NewEncoder(w).Encode(api.HeldLine{Result: raw})
			return
		default:
			w.Header().Set("Content-Type", lendHeldType)
			io.WriteString(w, "\n")
			raw, _ := json.Marshal(api.LendStatus{ID: "s1", State: api.LendStateApproved, Token: "enr_abc", Name: "m1-pro"})
			json.NewEncoder(w).Encode(api.HeldLine{Result: raw})
		}
	}))
	defer srv.Close()

	st, err := waitForLendSession(context.Background(), srv.Client(), srv.URL, "s1", time.Now().Add(time.Minute))
	if err != nil {
		t.Fatalf("waitForLendSession: %v", err)
	}
	if polls != 4 || st.State != api.LendStateApproved || st.Token != "enr_abc" {
		t.Fatalf("polls=%d st=%+v", polls, st)
	}

	// HTML edge errors must be formatted cleanly, never dumping raw HTML.
	eh := http.Header{}
	eh.Set("Content-Type", "text/html")
	eh.Set("CF-Ray", "999-BNE")
	edgeResp := &http.Response{
		StatusCode: 524,
		Header:     eh,
		Body:       io.NopCloser(strings.NewReader("<html><body>Cloudflare error</body></html>")),
	}
	got := readLendError(edgeResp)
	if strings.Contains(got, "<html") || !strings.Contains(got, "HTTP 524, ray 999-BNE") {
		t.Errorf("readLendError(HTML) = %q", got)
	}
}

func TestRootStageScriptVerifiesBeforeExecAndRejectsTampering(t *testing.T) {
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("sha256sum unavailable")
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen unavailable")
	}
	releasePriv, releasePub := testKeyPair(t)
	trustBase := t.TempDir()
	if err := os.Chmod(trustBase, 0o700); err != nil {
		t.Fatal(err)
	}
	symTarget := filepath.Join(trustBase, "sym-target")
	if err := os.MkdirAll(symTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	symRoot := filepath.Join(trustBase, "sym-root")
	if err := os.Symlink(symTarget, symRoot); err != nil {
		t.Fatal(err)
	}
	worldWritable := filepath.Join(trustBase, "world-writable")
	if err := os.MkdirAll(worldWritable, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(worldWritable, 0o777); err != nil {
		t.Fatal(err)
	}
	// Root-owned/self-owned 0700 leaf beneath a world-writable ancestor must be rejected.
	leafUnderWritable := filepath.Join(worldWritable, "safe-leaf")
	if err := os.MkdirAll(leafUnderWritable, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(leafUnderWritable, 0o700); err != nil {
		t.Fatal(err)
	}
	// Safe-looking leaf beneath a symlinked ancestor must also be rejected.
	leafUnderSymTarget := filepath.Join(symTarget, "leaf")
	if err := os.MkdirAll(leafUnderSymTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	leafUnderSym := filepath.Join(symRoot, "leaf")
	missingRoot := filepath.Join(trustBase, "does-not-exist")
	// Setgid parent directory must still produce exact 0700 stage (not 2700).
	stageParent := filepath.Join(trustBase, "trusted", "stage-parent")
	if err := os.MkdirAll(stageParent, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(stageParent), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stageParent, os.ModeSetgid|0o700); err != nil {
		t.Fatal(err)
	}

	const defaultTrustStop = `trust_stop="/"`
	const defaultRoots = `stage_roots="/run /var/lib /usr/local/lib /usr/local/bin"`
	if !strings.Contains(rootStageScript, defaultTrustStop) || !strings.Contains(rootStageScript, defaultRoots) {
		t.Fatalf("rootStageScript missing expected trust_stop/stage_roots markers")
	}
	withRoots := func(roots ...string) string {
		s := strings.Replace(rootStageScript, defaultTrustStop, fmt.Sprintf(`trust_stop="%s"`, trustBase), 1)
		return strings.Replace(s, defaultRoots, fmt.Sprintf(`stage_roots="%s"`, strings.Join(roots, " ")), 1)
	}
	script := withRoots(symRoot, worldWritable, leafUnderWritable, leafUnderSym, missingRoot, stageParent)

	srcDir := t.TempDir()
	marker := filepath.Join(srcDir, "ran.txt")
	meta := filepath.Join(srcDir, "meta.txt")
	createdDir := filepath.Join(srcDir, "created-dir")
	agentBytes := []byte(fmt.Sprintf(`#!/bin/sh
cat > %s
stage_dir=$(dirname "$0")
mkdir %s
printf 'umask=%%s\nstage=%%s\nbin=%%s\npayload=%%s\ndir=%%s\nparent=%%s\n' \
  "$(umask)" \
  "$(stat -c '%%a' "$stage_dir")" \
  "$(stat -c '%%a' "$0")" \
  "$(stat -c '%%a' "$stage_dir/payload.json")" \
  "$(stat -c '%%a' %s)" \
  "$(dirname "$stage_dir")" > %s
`, marker, createdDir, createdDir, meta))
	agentSum := sha256.Sum256(agentBytes)
	wantSHA := hex.EncodeToString(agentSum[:])
	agentSig := sshsig.Sign(releasePriv, agent.ReleaseNamespace, agentBytes)

	agentPath := filepath.Join(srcDir, "lab-agent")
	sigPath := filepath.Join(srcDir, "lab-agent.sig")
	payloadPath := filepath.Join(srcDir, "payload.json")
	if err := os.WriteFile(agentPath, agentBytes, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sigPath, agentSig, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(payloadPath, []byte(`{"token":"enr_secret"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runWithShell := func(sh, sc, ap, sp, pp, sha string) ([]byte, error) {
		cmd := exec.Command(sh, "-c", sc, "lab-lend-stage",
			ap, sp, pp, agent.ReleaseSigner, agent.ReleaseNamespace, releasePub, sha, "--arg1")
		cmd.Env = append(os.Environ(), fmt.Sprintf("SUDO_UID=%d", os.Getuid()))
		return cmd.CombinedOutput()
	}
	run := func(sc, ap, sp, pp, sha string) ([]byte, error) {
		return runWithShell("/bin/sh", sc, ap, sp, pp, sha)
	}

	// On non-Linux hosts without GNU dd iflag=nofollow,nonblock on the standard
	// PATH used by rootStageScript (e.g. macOS BSD dd), rootStageScript must fail
	// closed without executing a single byte.
	ddProbe := exec.Command("/bin/sh", "-c", "PATH=/usr/sbin:/usr/bin:/sbin:/bin; dd if=/dev/null of=/dev/null iflag=nofollow,nonblock status=none")
	if err := ddProbe.Run(); err != nil {
		if out, rerr := run(script, agentPath, sigPath, payloadPath, wantSHA); rerr == nil {
			t.Fatalf("rootStageScript succeeded without GNU dd nofollow/nonblock:\n%s", out)
		}
		if _, serr := os.Stat(marker); !os.IsNotExist(serr) {
			t.Fatal("rootStageScript executed binary despite lacking dd nofollow/nonblock")
		}
		return
	}

	// 1. Valid signed binary skips unsafe/missing roots (including safe leaves
	// under writable or symlinked ancestors), clears setgid on the stage dir,
	// executes under restored umask 0022 while staged files remain restrictive,
	// and works across available POSIX shells (/bin/sh, bash, dash).
	shells := []string{"/bin/sh"}
	for _, candidate := range []string{"bash", "dash"} {
		if p, err := exec.LookPath(candidate); err == nil {
			shells = append(shells, p)
		}
	}
	for _, sh := range shells {
		if out, err := runWithShell(sh, script, agentPath, sigPath, payloadPath, wantSHA); err != nil {
			t.Fatalf("valid rootStageScript (%s) failed: %v\n%s", sh, err, out)
		}
		got, err := os.ReadFile(marker)
		if err != nil || strings.TrimSpace(string(got)) != `{"token":"enr_secret"}` {
			t.Fatalf("%s marker payload = %q (%v)", sh, got, err)
		}
		metaBytes, err := os.ReadFile(meta)
		if err != nil {
			t.Fatalf("%s reading meta: %v", sh, err)
		}
		metaText := string(metaBytes)
		for _, want := range []string{
			"umask=0022\n",
			"stage=700\n",
			"bin=500\n",
			"payload=600\n",
			"dir=755\n",
			"parent=" + stageParent + "\n",
		} {
			if !strings.Contains(metaText, want) {
				t.Errorf("%s stage metadata missing %q:\n%s", sh, want, metaText)
			}
		}
		for _, dir := range []string{leafUnderWritable, leafUnderSymTarget, stageParent} {
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Errorf("%s leftover entries in %s: %v", sh, dir, entries)
			}
		}
		_ = os.Remove(marker)
		_ = os.Remove(meta)
		_ = os.RemoveAll(createdDir)
	}

	// 2. Simulated noexec on first candidate cleans up its probe dir and falls
	// back to the next executable candidate.
	noexecRoot := filepath.Join(trustBase, "noexec-root")
	if err := os.MkdirAll(noexecRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(noexecRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	noexecScript := withRoots(noexecRoot, stageParent)
	noexecScript = strings.Replace(noexecScript, `"$stage/.exec-probe" 2>/dev/null; then`, `[ "$base" != "`+noexecRoot+`" ] && "$stage/.exec-probe" 2>/dev/null; then`, 1)
	if out, err := run(noexecScript, agentPath, sigPath, payloadPath, wantSHA); err != nil {
		t.Fatalf("noexec fallback failed: %v\n%s", err, out)
	}
	if metaBytes, err := os.ReadFile(meta); err != nil || !strings.Contains(string(metaBytes), "parent="+stageParent+"\n") {
		t.Fatalf("noexec fallback meta = %q (%v)", metaBytes, err)
	}
	if entries, _ := os.ReadDir(noexecRoot); len(entries) != 0 {
		t.Errorf("leftover probe dir in noexecRoot: %v", entries)
	}
	_ = os.Remove(marker)
	_ = os.Remove(meta)
	_ = os.RemoveAll(createdDir)

	// 3. When all candidate stage roots fail the exec probe (or have untrusted
	// ancestors), fail closed with no execution and no leftover directories.
	for _, tc := range []struct {
		name   string
		script string
	}{
		{"all-noexec", strings.Replace(withRoots(noexecRoot), `"$stage/.exec-probe" 2>/dev/null; then`, `false; then`, 1)},
		{"untrusted-ancestors", withRoots(leafUnderWritable, leafUnderSym)},
	} {
		if out, err := run(tc.script, agentPath, sigPath, payloadPath, wantSHA); err == nil || !strings.Contains(string(out), "no executable root-owned staging directory") {
			t.Fatalf("%s: expected fail-closed error, got err=%v out=%s", tc.name, err, out)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("%s: executed binary unexpectedly", tc.name)
		}
		if entries, _ := os.ReadDir(noexecRoot); len(entries) != 0 {
			t.Errorf("%s: leftover dir in noexecRoot: %v", tc.name, entries)
		}
	}

	// 4. SIGTERM terminates rootStageScript both before launch and while the
	// signed child is running, forwarding the signal and removing $stage.
	termRan := filepath.Join(srcDir, "after-term.txt")
	termScript := strings.Replace(withRoots(stageParent), `copy_reg "$agent_src"`, `kill -TERM $$; touch `+termRan+`; copy_reg "$agent_src"`, 1)
	if out, err := run(termScript, agentPath, sigPath, payloadPath, wantSHA); err == nil {
		t.Fatalf("expected SIGTERM to terminate rootStageScript, got nil error:\n%s", out)
	}
	if _, err := os.Stat(termRan); !os.IsNotExist(err) {
		t.Fatal("rootStageScript continued executing after SIGTERM")
	}
	if entries, _ := os.ReadDir(stageParent); len(entries) != 0 {
		t.Errorf("leftover stage dir after pre-launch SIGTERM: %v", entries)
	}

	startedFile := filepath.Join(srcDir, "child-started.txt")
	afterSleepFile := filepath.Join(srcDir, "child-after-sleep.txt")
	sleepAgentBytes := []byte(fmt.Sprintf("#!/bin/sh\necho $$ > %s\nsleep 15\ntouch %s\n", startedFile, afterSleepFile))
	sleepAgentSum := sha256.Sum256(sleepAgentBytes)
	sleepAgentSig := sshsig.Sign(releasePriv, agent.ReleaseNamespace, sleepAgentBytes)
	sleepAgentPath := filepath.Join(srcDir, "sleep-agent")
	sleepSigPath := filepath.Join(srcDir, "sleep-agent.sig")
	if err := os.WriteFile(sleepAgentPath, sleepAgentBytes, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sleepSigPath, sleepAgentSig, 0o400); err != nil {
		t.Fatal(err)
	}
	liveCmd := exec.Command("/bin/sh", "-c", withRoots(stageParent), "lab-lend-stage",
		sleepAgentPath, sleepSigPath, payloadPath,
		agent.ReleaseSigner, agent.ReleaseNamespace, releasePub, hex.EncodeToString(sleepAgentSum[:]))
	liveCmd.Env = append(os.Environ(), fmt.Sprintf("SUDO_UID=%d", os.Getuid()))
	if err := liveCmd.Start(); err != nil {
		t.Fatalf("starting live SIGTERM test: %v", err)
	}
	var childPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(startedFile); err == nil {
			if n, err := fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &childPID); err == nil && n == 1 && childPID > 0 {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if childPID == 0 {
		_ = liveCmd.Process.Kill()
		_ = liveCmd.Wait()
		t.Fatalf("sleep-agent did not record PID before deadline")
	}
	if err := liveCmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("sending SIGTERM: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- liveCmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected SIGTERM during child run to exit non-zero")
		}
	case <-time.After(5 * time.Second):
		_ = liveCmd.Process.Kill()
		t.Fatal("rootStageScript did not forward SIGTERM and exit promptly")
	}
	if err := syscall.Kill(childPID, 0); !errors.Is(err, syscall.ESRCH) {
		_ = syscall.Kill(childPID, syscall.SIGKILL)
		t.Fatalf("child pid %d still alive after wrapper SIGTERM (kill 0 err=%v)", childPID, err)
	}
	if _, err := os.Stat(afterSleepFile); !os.IsNotExist(err) {
		t.Fatal("child continued after SIGTERM was sent to wrapper")
	}
	if entries, _ := os.ReadDir(stageParent); len(entries) != 0 {
		t.Errorf("leftover stage dir after mid-run SIGTERM: %v", entries)
	}

	// 5. Swapped/tampered binary must fail BEFORE executing a single byte.
	tampered := filepath.Join(srcDir, "tampered")
	if err := os.WriteFile(tampered, []byte("#!/bin/sh\necho PWNED > "+marker+"\n"), 0o500); err != nil {
		t.Fatal(err)
	}
	if _, err := run(script, tampered, sigPath, payloadPath, wantSHA); err == nil {
		t.Fatal("tampered binary was not rejected")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("tampered binary executed!")
	}

	// 6. Matching SHA with invalid signature must also fail BEFORE executing.
	tamperedSum := sha256.Sum256([]byte("#!/bin/sh\necho PWNED > " + marker + "\n"))
	if _, err := run(script, tampered, sigPath, payloadPath, hex.EncodeToString(tamperedSum[:])); err == nil {
		t.Fatal("unsigned binary with matching sha was not rejected")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("unsigned binary executed!")
	}

	// 7. Symlink input must be rejected.
	sym := filepath.Join(srcDir, "sym-agent")
	if err := os.Symlink(agentPath, sym); err != nil {
		t.Fatal(err)
	}
	if _, err := run(script, sym, sigPath, payloadPath, wantSHA); err == nil {
		t.Fatal("symlink agent was not rejected")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("symlink agent executed!")
	}
}

func TestLabLendRejectsSignedBinaryWithoutAgentCapabilityMarker(t *testing.T) {
	releasePriv, releasePub := testKeyPair(t)
	macPriv, macPub := testKeyPair(t)
	// Signed valid arm64 ELF WITHOUT lab-agent's lend-v1 capability marker (e.g. lab CLI or older lab-agent).
	wrongAgent := fakeArm64AgentBytes(false)
	wrongSig := sshsig.Sign(releasePriv, agent.ReleaseNamespace, wrongAgent)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/join/lab-agent":
			w.Write(wrongAgent)
		case "/api/join/lab-agent.sig":
			w.Write(wrongSig)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ran := false
	env := lendEnv{
		releaseKey: releasePub,
		runSetup:   func(context.Context, sudoSetupRequest) error { ran = true; return nil },
	}
	proof := api.SignInProof{PublicKey: macPub, Signature: string(sshsig.Sign(macPriv, api.SignInNamespace, []byte("c")))}
	st := api.LendStatus{State: api.LendStateApproved, Token: "enr_tok", TermsSHA256: strings.Repeat("a", 64)}
	if err := finishLendSetup(context.Background(), srv.Client(), srv.URL, st, proof, "", false, false, env); err == nil {
		t.Fatal("expected finishLendSetup to reject signed binary missing lend-v1 capability marker")
	}
	if ran {
		t.Fatal("runSetup called for binary missing lend-v1 capability marker")
	}
}

// SIGTERM during lend's auto-unlock setup must reach the privileged child
// through its context, as it does for `lab autounlock enable`.
func TestLabLendAutounlockSetupStopsOnSIGTERM(t *testing.T) {
	started := make(chan struct{})
	prev := newAutounlockEnv
	newAutounlockEnv = func() autounlockEnv {
		return autounlockEnv{
			goos:   "linux",
			euid:   0,
			script: []byte("#!/bin/bash\n"),
			runCommand: func(ctx context.Context, _ string, _ []string, _ io.Reader, _, _ io.Writer) error {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			},
			out:  io.Discard,
			errw: io.Discard,
		}
	}
	t.Cleanup(func() { newAutounlockEnv = prev })

	keepAlive := make(chan os.Signal, 1)
	signal.Notify(keepAlive, syscall.SIGTERM)
	defer signal.Stop(keepAlive)

	done := make(chan error, 1)
	go func() { done <- enableAutounlockForLend(context.Background()) }()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("setup child never started")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want it to wrap context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SIGTERM did not stop the auto-unlock child")
	}
}
