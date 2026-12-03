package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omacom/omarchy-maclab/internal/agent"
	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/labhttp"
	"github.com/omacom/omarchy-maclab/internal/sshsig"
	"github.com/omacom/omarchy-maclab/internal/testpki"
)

type lab struct {
	t      *testing.T
	s      *Server
	sim    *agent.Sim
	oob    *fakeMini // the mini's ports; the Mac is on its right one in a lab made with oob
	notes  []Notification
	mu     sync.Mutex
	cancel context.CancelFunc
	url    string
	name   string // the simulated Mac
	secret string // its device secret
	ctx    context.Context
	agent  *agent.Config // the simulated Mac's enrolled lab-agent
	// stopAgent stops the simulated Mac's lab-agent, as stopping
	// lab-agent.service does.
	stopAgent context.CancelFunc
	logs      *logBuf
	hc        *http.Client // the harness's client for labd; nil is apiClient
	// changeReport edits the next reports the simulated Mac signs (labConfig.reports).
	changeReport atomic.Pointer[func(map[string]any)]
	// offNet keeps the simulated Mac's requests from labd (offNetwork);
	// fromMac counts those labd is handling.
	offNet  atomic.Bool
	fromMac atomic.Int64
}

// offNetwork takes the simulated Mac off the network for good: nothing its
// lab-agent sends reaches labd from now on, and labd is told it last heard
// from the Mac never. It returns once no check-in labd was already handling
// is left to say otherwise.
func (l *lab) offNetwork() {
	l.t.Helper()
	l.offNet.Store(true)
	for end := time.Now().Add(time.Minute); l.fromMac.Load() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			l.t.Fatal("labd was still handling the Mac's requests a minute after it went off the network")
		}
	}
	v := l.s.dev(l.name)
	v.mu.Lock()
	v.d.LastSeen = time.Time{}
	v.mu.Unlock()
}

// network is the wire between the simulated Mac and labd: offNetwork cuts it.
func (l *lab) network(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/api/agent/") {
			// counted before the cut is looked at: offNetwork waits for
			// every request that got past it
			l.fromMac.Add(1)
			defer l.fromMac.Add(-1)
			if l.offNet.Load() {
				http.Error(w, "the Mac is off the network", http.StatusBadGateway)
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}

func (l *lab) reportChange(body map[string]any) {
	if change := l.changeReport.Load(); change != nil {
		(*change)(body)
	}
}

// client is the harness's HTTP client for labd: apiClient, or one trusting
// the lab's test CA when labd serves https.
func (l *lab) client() *http.Client {
	if l.hc != nil {
		return l.hc
	}
	return apiClient
}

// harnessMaintainer is the first Maintainer of every harness labd, and
// harnessToken its token: the one l.get and l.post send.
const (
	harnessMaintainer = "ada"
	harnessToken      = "lab_admin"
)

// logBuf collects labd's log so tests can read what it recorded.
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *logBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *logBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func newLab(t *testing.T, withOOB bool) *lab { return newLabNamed(t, withOOB, "sim-mac") }

// testKnobs shortens labd's timings for the tests. They're set once: an
// earlier test's labd can still be reading them while the next test starts.
var testKnobs sync.Once

// labClock is the clock a lab runs on unless a test gives it a fake one: the
// wall clock sped up LAB_TEST_CLOCK_SCALE times (default 10), so grace
// periods, boot timeouts and heartbeats pass that much sooner.
func labClock() agent.Clock {
	k, err := strconv.ParseFloat(os.Getenv("LAB_TEST_CLOCK_SCALE"), 64)
	if err != nil || k <= 0 {
		k = 10
	}
	if k == 1 {
		return agent.WallClock
	}
	return agent.NewScaledClock(k)
}

func newLabNamed(t *testing.T, withOOB bool, name string) *lab {
	return newLabWith(t, labConfig{oob: withOOB, name: name})
}

// labConfig shapes a lab; the zero value is one Lab-owned Mac named sim-mac
// on labClock, in a lab with no Out-of-band controller.
type labConfig struct {
	// oob gives the lab the mini's Out-of-band controller, and cables the
	// Mac to its right port, where it shows its name: it is sighted from
	// the start.
	oob       bool
	name      string
	clock     *agent.FakeClock // nil runs labd, lab-agent and the sim on labClock
	volunteer bool             // the Mac is a Volunteer's; drive its commands with l.volunteer
	// lender is the account id of the person who lends the Mac, a
	// Volunteer's, as a Join command made on "Lend a Mac" has it: the lab
	// knows the person (@vera) and they have leave to lend.
	lender int64
	// wrap puts a test's transport (a flaky link, a stalled download) in front
	// of labd's handler, so every request from the Mac and the Maintainers
	// goes through it.
	wrap func(http.Handler) http.Handler
	// config adjusts labd's Config before it starts.
	config func(*Config)
	// reports has the lab take reports and publish by itself, and the
	// simulated Mac's omarchy-m-test leave reports its Machine key signed
	// (publish_run_test.go).
	reports bool
	// tls serves labd over https with a certificate from this CA, which the
	// simulated Mac and the harness trust; prefix serves it under that path
	// of its public URL. Either sets --public-url.
	tls    *testpki.CA
	prefix string
	// agent adjusts the simulated Mac's lab-agent before it starts.
	agent func(*agent.Config)
	// model is the simulated Mac's device-tree model, which says its chip.
	model string
	// silent is for a test that silences the Mac on purpose: labd writes it
	// off after quietGrace on the lab's clock, not after the wall time a
	// lab on the sped-up clock otherwise gives a silent Mac.
	silent bool
}

// withConfig runs fn after any existing c.config.
func (c *labConfig) withConfig(fn func(*Config)) {
	prev := c.config
	c.config = func(cfg *Config) {
		if prev != nil {
			prev(cfg)
		}
		fn(cfg)
	}
}

// withDefaultConfig runs fn before any existing c.config, so caller settings win.
func (c *labConfig) withDefaultConfig(fn func(*Config)) {
	prev := c.config
	c.config = func(cfg *Config) {
		fn(cfg)
		if prev != nil {
			prev(cfg)
		}
	}
}

// waitServer waits for s's background goroutines to exit after its context has
// been cancelled (and its HTTP server closed, if any).
func waitServer(t *testing.T, s *Server) bool {
	t.Helper()
	done := make(chan struct{})
	go func() { s.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(time.Minute):
		t.Errorf("labd's background goroutines did not end within a minute of their lab")
		return false
	}
}

func newLabWith(t *testing.T, c labConfig) *lab {
	name, withOOB := c.name, c.oob
	if name == "" {
		name = "sim-mac"
	}
	var clock agent.Clock = labClock()
	if c.clock != nil {
		clock = c.clock
	}
	testKnobs.Do(func() {
		aliveWindow = 1500 * time.Millisecond
		panicGrace = 2 * time.Second
		quietGrace = 3 * time.Second
		quickReboot = 3 * time.Second
		stageBackoff = []time.Duration{50 * time.Millisecond, 50 * time.Millisecond}
	})
	ctx, cancel := context.WithCancel(context.Background())
	l := &lab{t: t, cancel: cancel, name: name, ctx: ctx, logs: &logBuf{}}
	sim := agent.NewSim(t.TempDir())
	sim.RebootDelay = 300 * time.Millisecond
	sim.Model = c.model
	if sc, ok := clock.(*agent.ScaledClock); ok {
		sim.Clock = sc
	}
	l.sim = sim
	l.oob = newFakeMini(t)
	var logw io.Writer = l.logs
	if os.Getenv("MACLAB_TEST_LOG") != "" {
		logw = io.MultiWriter(l.logs, os.Stderr)
	}
	logger := log.New(logw, "labd: ", log.Ltime|log.Lmicroseconds)
	cfg := Config{DataDir: t.TempDir(), Interval: 200 * time.Millisecond,
		BootTimeout: 4 * time.Second, OfflineAfter: time.Hour, Clock: clock,
		RebootGrace: 2 * time.Second, LabClockSkew: time.Second, WatchdogIdleReset: 2 * time.Second}
	if sc, ok := clock.(*agent.ScaledClock); ok {
		// A Mac comes back over real HTTP: give it the same wall time as ever.
		// The same goes for its silences: a busy runner under -race holds up
		// its check-ins for hundreds of milliseconds, which would be seconds
		// of quietGrace on this clock, and a command on it would count lost.
		cfg.BootTimeout = sc.Scaled(cfg.BootTimeout)
		if !c.silent {
			cfg.QuietGrace = sc.Scaled(quietGrace)
		}
	}
	if withOOB {
		cfg.OOB, cfg.SightEvery = l.oob.client, 200*time.Millisecond
	}
	// labd's address is known before it starts, for its public URL.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if c.tls != nil || c.prefix != "" {
		scheme := map[bool]string{true: "https", false: "http"}[c.tls != nil]
		if cfg.PublicURL, err = ParsePublicURL(scheme + "://" + ln.Addr().String() + c.prefix); err != nil {
			t.Fatal(err)
		}
	}
	cfg.MachineIDKey = testMachineIDKey()
	if c.reports {
		cfg.OMT, cfg.OMTPublish = true, true
		sim.OMTReport = func(kernel string) []byte { return labReport(t, name, kernel, l.reportChange) }
	}
	if c.config != nil {
		c.config(&cfg)
	}
	s, err := newWith(harnessMaintainer, harnessToken, ctx, cfg, logger)
	if err != nil {
		cancel()
		if s != nil {
			waitServer(t, s)
		}
		t.Fatal(err)
	}
	var hs *httptest.Server
	t.Cleanup(func() {
		cancel()
		if hs != nil {
			hs.Close()
		}
		// Wait for every job run and background loop to finish before the
		// data dir is removed and before any later test runs.
		waitServer(t, s)
	})
	l.s = s
	testBuilder(t, s)
	s.OnNotify(func(n Notification) { l.mu.Lock(); l.notes = append(l.notes, n); l.mu.Unlock() })
	handler := s.Handler()
	if c.wrap != nil {
		handler = c.wrap(handler)
	}
	handler = l.network(handler)
	hs = &httptest.Server{Listener: ln, Config: &http.Server{Handler: handler}}
	policy := labhttp.Policy{}
	if c.tls != nil {
		hs.TLS = c.tls.Leaf("127.0.0.1").ServerTLS()
		hs.StartTLS()
		policy.CAPEM = c.tls.PEM
		l.hc, _ = policy.Client(time.Minute)
	} else {
		hs.Start()
	}
	l.url = hs.URL + c.prefix

	// Enroll the simulated Mac exactly as lab-agent setup would: its owner
	// accepts the terms, and the token is used up by its activation.
	var tok string
	var signInProof *api.SignInProof
	if c.lender != 0 {
		if err := s.store.know(c.lender, "vera", clock.Now()); err != nil {
			t.Fatal(err)
		}
		if err := s.store.setMark(c.lender, "leave_to_lend", true); err != nil {
			t.Fatal(err)
		}
		tok = "enr_test_lent_" + name
		pubRaw, privKey, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		pubKey := sshsig.PublicKey(pubRaw)
		machineID, err := s.macSignIns.MachineIDOf(pubKey)
		if err != nil {
			t.Fatal(err)
		}
		challenge := randHex(32)
		exp := clock.Now().Add(time.Hour)
		grant := &lendGrant{
			Challenge: challenge,
			PubKey:    pubKey,
			MachineID: machineID,
			AccountID: c.lender,
			Handle:    "vera",
			Expires:   exp,
		}
		req := api.EnrollTokenRequest{Name: name, Model: api.ModelLaptop, Volunteer: true, VolunteerID: c.lender}
		if _, _, err := s.store.addJoinCommandAndGrant(hashSecret(tok), req, c.lender, asker{}, clock.Now, time.Time{}, exp, grant); err != nil {
			t.Fatal(err)
		}
		sig := sshsig.Sign(privKey, api.SignInNamespace, []byte(challenge))
		signInProof = &api.SignInProof{PublicKey: pubKey, Signature: string(sig)}
	} else if c.volunteer {
		tok = "enr_test_vol_" + name
		req := api.EnrollTokenRequest{Name: name, Model: api.ModelLaptop, Volunteer: true, VolunteerName: "Ada Lovelace", Contact: "ada@example.org"}
		signInProof = seedVolunteerTokenAndProof(t, s, tok, req, 0, "")
	} else {
		tok, _ = s.store.addTokenForTest(name)
	}
	terms, err := agent.FetchTerms(ctx, l.url, tok, policy)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := agent.EnrollWith(ctx, l.url, tok, sim.Facts(), policy, agent.Activation{Key: agent.NewActivationKey(), TermsSHA256: terms.SHA256, SignIn: signInProof})
	if err != nil {
		t.Fatal(err)
	}
	l.secret = resp.Secret
	no := false
	l.agent = &agent.Config{Server: l.url, DeviceID: resp.DeviceID, Name: resp.Name, Secret: resp.Secret, WorkDir: t.TempDir(), Clock: clock,
		ServerCA: string(policy.CAPEM), AllowPlainHTTP: &no}
	if c.agent != nil {
		c.agent(l.agent)
	}
	a := agent.New(l.agent, sim, logger)
	actx, stop := context.WithCancel(ctx)
	l.stopAgent = stop
	ran := make(chan struct{})
	go func() { defer close(ran); a.Run(actx) }()
	// Registered after the agent's work dir, so it runs before that is
	// removed: the Mac's lab-agent and its commands no longer write in it.
	t.Cleanup(func() {
		stop()
		select {
		case <-ran:
		case <-time.After(time.Minute):
			t.Errorf("the simulated Mac's lab-agent did not stop within a minute of its lab")
		}
	})
	if withOOB {
		l.oob.plug(portRight, sim, name, productM1Pro)
		l.sight()
		if _, ok := s.cables.of(name); !ok && !c.volunteer {
			t.Fatalf("%s was not sighted on the right port", name)
		}
	}
	return l
}

func (st *store) addTokenForTest(name string) (string, error) {
	tok := "enr_test_" + name
	return tok, st.addToken(hashSecret(tok), api.EnrollTokenRequest{Name: name, Model: api.ModelLaptop}, time.Now().Add(time.Hour))
}

// addVolunteerTokenForTest is the token a Volunteer's Mac enrolls with: a
// Volunteer's enrollment token, as `lab enroll --volunteer` makes.
func (st *store) addVolunteerTokenForTest(name string) (string, error) {
	tok := "enr_test_" + name
	return tok, st.addToken(hashSecret(tok), api.EnrollTokenRequest{Name: name, Model: api.ModelLaptop,
		Volunteer: true, VolunteerName: "Ada Lovelace", Contact: "ada@example.org"}, time.Now().Add(time.Hour))
}

// volunteer runs a Volunteer command on the simulated Mac, as
// `sudo lab-agent <args>` would, and returns what it printed.
func (l *lab) volunteer(args ...string) (string, error) {
	var out bytes.Buffer
	err := agent.Volunteer(l.ctx, l.agent, l.sim, args, &out)
	return out.String(), err
}

func (l *lab) artifact(content string) string {
	l.t.Helper()
	sha, err := putArtifactForTest(l.s, content)
	if err != nil {
		l.t.Fatal(err)
	}
	return sha
}

func putArtifactForTest(s *Server, content string) (string, error) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/artifacts", strings.NewReader(content))
	s.hPutArtifact(rec, req)
	var sha string
	body := rec.Body.String()
	if i := strings.Index(body, `"sha256":"`); i >= 0 {
		sha = body[i+10 : i+74]
	}
	return sha, nil
}

func (l *lab) run(spec api.JobSpec) *api.Job {
	l.t.Helper()
	spec.Device = l.name
	j, _, err := l.s.Submit(spec)
	if err != nil {
		l.t.Fatal(err)
	}
	return l.wait(j.ID, 60*time.Second)
}

func (l *lab) wait(id string, d time.Duration) *api.Job {
	l.t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		j, err := l.s.store.job(id)
		if err == nil && j.State == api.JobDone {
			return j
		}
		time.Sleep(50 * time.Millisecond)
	}
	j, _ := l.s.store.job(id)
	l.t.Fatalf("job %s did not finish: state %s events %v", id, j.State, j.Events)
	return nil
}

func (l *lab) baseline() {
	l.t.Helper()
	l.waitDevice(func(d api.Device) bool { return d.BootID != "" })
	j := l.run(api.JobSpec{Baseline: true})
	if j.Outcome != api.OutcomePass {
		l.t.Fatalf("baseline: %s: %s\n%v", j.Outcome, j.Summary, j.Events)
	}
	l.waitDevice(func(d api.Device) bool { return d.State == api.StateReady })
}

func (l *lab) waitDevice(cond func(api.Device) bool) api.Device {
	l.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		d := l.s.dev(l.name).snapshot()
		if cond(d) {
			return d
		}
		time.Sleep(50 * time.Millisecond)
	}
	d := l.s.dev(l.name).snapshot()
	l.t.Fatalf("device condition not met: state=%s reason=%s kernel=%s", d.State, d.StateReason, d.Kernel)
	return d
}

func (l *lab) expect(j *api.Job, outcome string) {
	l.t.Helper()
	if j.Outcome != outcome {
		var ev []string
		for _, e := range j.Events {
			ev = append(ev, e.Msg)
		}
		l.t.Fatalf("outcome %s (%s), want %s\nevents:\n  %s", j.Outcome, j.Summary, outcome, strings.Join(ev, "\n  "))
	}
}

func TestBaselineAndGoodKernel(t *testing.T) {
	l := newLab(t, true)
	if _, _, err := l.s.Submit(api.JobSpec{Device: "sim-mac", Kernel: l.artifact("krel=x")}); err == nil {
		t.Fatal("job accepted before baseline")
	}
	l.baseline()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-rc1 behavior=ok"), Tests: []api.TestSpec{{Name: "gui-smoke", Builtin: "gui-smoke"}}})
	l.expect(j, api.OutcomePass)
	if !j.Result.Booted || j.Result.BootKernel != "7.2-rc1" || len(j.Result.Tests) != 2 {
		t.Fatalf("result: %+v", j.Result)
	}
	if len(j.Result.NewErrorLines) != 1 || !strings.Contains(j.Result.NewErrorLines[0], "regression") {
		t.Fatalf("baseline diff: %v", j.Result.NewErrorLines)
	}
	d := l.waitDevice(func(d api.Device) bool { return d.State == api.StateReady })
	if d.Kernel != agent.SimKnownGood || d.Health.JobTag != "" {
		t.Fatalf("not restored: kernel %s tag %q", d.Kernel, d.Health.JobTag)
	}
}

// Preflight warnings (a volatile journal) cost evidence, not the Mac: jobs
// still run. Problems hold them back. The Mac reports both, as lab-agent
// does, with the facts a job's cleanup has it send: a copy written into
// labd's record would be put back by that check-in.
func TestPreflightWarningsDontBlockJobs(t *testing.T) {
	l := newLab(t, true)
	warning := []string{"the journal is not kept across reboots (no /var/log/journal)"}
	problem := []string{"the disk is encrypted (/ is on dm-crypt)"}
	l.sim.SetPreflight(nil, warning)
	l.baseline()
	l.waitDevice(func(d api.Device) bool { return slices.Equal(d.Facts.Warnings, warning) && d.Facts.PreflightOK })
	id := l.submitJob(api.JobSpec{Kernel: l.artifact("krel=7.2-rc1 behavior=ok")})
	l.waitJob(id, func(j *api.Job) bool { return j.State != api.JobQueued })
	l.sim.SetPreflight(problem, nil)
	l.expect(l.wait(id, 60*time.Second), api.OutcomePass)
	l.waitDevice(func(d api.Device) bool {
		return d.State == api.StateReady && slices.Equal(d.Facts.Problems, problem) && !d.Facts.PreflightOK
	})
	if _, code, err := l.s.Submit(api.JobSpec{Device: l.name, Kernel: l.artifact("krel=7.2-rc2 behavior=ok")}); code != 409 || err == nil || !strings.Contains(err.Error(), "fails preflight") {
		t.Fatalf("a preflight problem: %d %v", code, err)
	}
}

// A test kernel that panics at boot falls back to the Known-good kernel by
// itself, with no Hard reset. The lab reads no console, so the panic's own
// line is known only if the lost boot left it behind.
func TestPanicAtBootFallsBack(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-bad behavior=panic")})
	l.expect(j, api.OutcomeBootFailed)
	if resets, _ := l.oob.resetsSent(); !j.Result.FellBack || resets != 0 {
		t.Fatalf("fellback=%v resets=%d", j.Result.FellBack, resets)
	}
	if !strings.Contains(j.Summary, "no kernel error was captured") || strings.Contains(j.Summary, "serial") {
		t.Fatalf("summary: %s", j.Summary)
	}
	l.waitDevice(func(d api.Device) bool { return d.State == api.StateReady })
}

func TestHangRecoveredByHardReset(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-hang behavior=hang")})
	l.expect(j, api.OutcomeHung)
	if resets, rids := l.oob.resetsSent(); resets != 1 || rids[0] != portRight {
		t.Fatalf("resets sent to RIDs %v, want one to the right port; recovery %v", rids, j.Result.Recovery)
	}
	if !strings.Contains(strings.Join(j.Result.Recovery, "|"), "hard reset 1 via the right port") {
		t.Fatalf("recovery: %v", j.Result.Recovery)
	}
	l.waitDevice(func(d api.Device) bool { return d.State == api.StateReady && d.Kernel == agent.SimKnownGood })
}

// The serial boot-stall check is off: a boot that says nothing is waited
// for until its boot timeout and the Mac's own deadline have passed, then
// Hard reset.
func TestASilentHangIsHardResetOnlyAfterItsBootTimeout(t *testing.T) {
	wallClock(t)
	l := newLab(t, true)
	l.baseline()
	start := time.Now()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-silent behavior=silent"), BootTimeoutSec: 5})
	l.expect(j, api.OutcomeHung)
	steps := strings.Join(j.Result.Recovery, "|")
	if time.Since(start) < 5*time.Second || strings.Contains(steps, "serial") || !strings.Contains(steps, "did not check in within 5s") {
		t.Fatalf("after %s, recovery: %v", time.Since(start).Round(time.Second), j.Result.Recovery)
	}
	if resets, _ := l.oob.resetsSent(); resets != 1 {
		t.Fatalf("%d Hard resets, want 1; recovery %v", resets, j.Result.Recovery)
	}
}

func TestNoOOBAsksHumanThenResumes(t *testing.T) {
	l := newLab(t, false)
	l.baseline()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-hang behavior=hang")})
	l.expect(j, api.OutcomeHung)
	d := l.waitDevice(func(d api.Device) bool { return d.State == api.StateNeedsHands })
	if d.Action == nil || !strings.Contains(d.Action.Text(), "Hold the power button") {
		t.Fatalf("action: %+v", d.Action)
	}
	l.mu.Lock()
	var urgent int
	for _, n := range l.notes {
		if n.Priority == "urgent" {
			urgent++
		}
	}
	l.mu.Unlock()
	if urgent != 1 {
		t.Fatalf("urgent notifications: %d", urgent)
	}

	// A job queued now waits for the human.
	next, _, err := l.s.Submit(api.JobSpec{Device: "sim-mac", Kernel: l.artifact("krel=7.2-ok behavior=ok")})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if j, _ := l.s.store.job(next.ID); j.State != api.JobQueued {
		t.Fatalf("job started while the Mac needed hands: %s", j.State)
	}
	l.sim.PowerCycle() // the human
	l.expect(l.wait(next.ID, 60*time.Second), api.OutcomePass)
}

func TestCrashDuringTest(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-oops behavior=crash-in-test")})
	l.expect(j, api.OutcomePanicked)
	if !strings.Contains(j.Summary, "during test boot-health: kernel crashed") {
		t.Fatalf("summary: %s", j.Summary)
	}
	l.waitDevice(func(d api.Device) bool { return d.State == api.StateReady && d.Kernel == agent.SimKnownGood })
}

// A reboot during a test that left no kernel error is not called a panic; how
// soon the Mac was back says which it looks like.
func TestRebootDuringTestWithNoKernelError(t *testing.T) {
	l := newLab(t, false)
	l.baseline()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-reset behavior=reboot-in-test")})
	l.expect(j, api.OutcomeCrashedOrHung)
	if !strings.Contains(j.Summary, "crashed or hung during test boot-health: back ") || !strings.Contains(j.Summary, "quick, like a kernel panic") {
		t.Fatalf("summary: %s", j.Summary)
	}
	l.waitDevice(func(d api.Device) bool { return d.State == api.StateReady && d.Kernel == agent.SimKnownGood })
}

// A test kernel that goes down just after it reaches labd fails the job:
// its tests go to the boot labd judged, and never run on the known-good
// boot that replaced it, which would pass them.
func TestRebootRightAfterBootIsNotAPassOnTheKnownGoodKernel(t *testing.T) {
	l := newLab(t, false)
	l.baseline()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-fragile behavior=crash-after-boot")})
	l.expect(j, api.OutcomeCrashedOrHung)
	if !strings.Contains(j.Summary, "crashed or hung during test boot-health") {
		t.Fatalf("summary: %s", j.Summary)
	}
	l.waitDevice(func(d api.Device) bool { return d.State == api.StateReady && d.Kernel == agent.SimKnownGood })
}

// So does one that goes down after its last test, before labd collects its
// logs: they are not collected from the known-good boot, nor judged a pass.
func TestRebootAfterTheTestsIsNotAPassOnTheKnownGoodKernel(t *testing.T) {
	l := newLab(t, false)
	l.baseline()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-fragile behavior=crash-after-tests")})
	l.expect(j, api.OutcomeCrashedOrHung)
	if !strings.Contains(j.Summary, "crashed or hung after its tests") {
		t.Fatalf("summary: %s", j.Summary)
	}
	l.waitDevice(func(d api.Device) bool { return d.State == api.StateReady && d.Kernel == agent.SimKnownGood })
}

func TestHangDuringTestResetByWatchdog(t *testing.T) {
	l := newLab(t, false)
	l.baseline()
	l.sim.HangFor = 5 * time.Second // past quietGrace and quickReboot
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-stuck behavior=hang-in-test")})
	l.expect(j, api.OutcomeCrashedOrHung)
	if !strings.Contains(j.Summary, "slow, like a watchdog reset after a hang") || len(j.Result.Recovery) != 0 {
		t.Fatalf("summary: %s; recovery %v", j.Summary, j.Result.Recovery)
	}
	l.waitDevice(func(d api.Device) bool { return d.State == api.StateReady && d.Kernel == agent.SimKnownGood })
}

func TestCrashTestSelfRecovers(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	j := l.run(api.JobSpec{Crash: "panic"})
	l.expect(j, api.OutcomePass)
	if !strings.Contains(j.Summary, "recovered by itself") {
		t.Fatalf("summary: %s", j.Summary)
	}
}

func TestFailingTest(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ok behavior=ok"), Tests: []api.TestSpec{{Name: "will-fail", Builtin: "x"}}})
	l.expect(j, api.OutcomeTestsFailed)
}

func (l *lab) get(method, path string) (*http.Response, string) {
	l.t.Helper()
	return l.as(harnessToken, method, path, nil)
}

func TestLiveStreamScreenAndLogs(t *testing.T) {
	l := newLab(t, true)
	l.baseline()

	// The stream carries job, device and screen events while a job runs.
	req, _ := http.NewRequest("GET", l.url+"/api/stream", nil)
	req.Header.Set("Authorization", "Bearer "+harnessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	kinds := make(chan string, 1000)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if k, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				kinds <- k
			}
		}
	}()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-live behavior=ok")})
	l.expect(j, api.OutcomePass)
	seen := map[string]bool{}
	for len(kinds) > 0 {
		seen[<-kinds] = true
	}
	for _, k := range []string{"job", "device", "screen"} {
		if !seen[k] {
			t.Errorf("stream never sent a %q event (saw %v)", k, seen)
		}
	}
	// Jobs capture the screen after boot and after tests.
	var shots int
	for _, f := range j.Result.Logs {
		if strings.HasPrefix(f, "screen/") {
			shots++
		}
	}
	if shots != 2 {
		t.Errorf("job screenshots: %v", j.Result.Logs)
	}

	// Capture now, then fetch the latest image.
	if r, body := l.get("POST", "/api/devices/sim-mac/screenshot"); r.StatusCode != 200 {
		t.Fatalf("screenshot: %s %s", r.Status, body)
	}
	r, body := l.get("GET", "/api/devices/sim-mac/screen")
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/jpeg" || len(body) < 1000 {
		t.Fatalf("screen: %s %s %d bytes", r.Status, r.Header.Get("Content-Type"), len(body))
	}
	if r, body := l.get("GET", "/api/devices/sim-mac/logs?source=kernel&lines=10"); r.StatusCode != 200 || !strings.Contains(body, "sim kernel") {
		t.Fatalf("logs: %s %q", r.Status, body)
	}
}

func TestScreenAtRestoredOnStart(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	quiet := log.New(io.Discard, "", 0)
	s, err := newWith(harnessMaintainer, "a", ctx, Config{DataDir: dir}, quiet)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		waitServer(t, s)
	})
	d := api.Device{ID: "d1", Name: "mac", State: api.StateReady}
	s.store.saveDevice(&d, "h")
	os.MkdirAll(s.screenDir("mac"), 0o755)
	os.WriteFile(filepath.Join(s.screenDir("mac"), "1790753481823.jpg"), []byte("x"), 0o644)
	s2, err := newWith(harnessMaintainer, "a", ctx, Config{DataDir: dir}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		waitServer(t, s2)
	})
	if got := s2.view(s2.dev("mac")).ScreenAt; got.UnixMilli() != 1790753481823 {
		t.Fatalf("screen_at %v", got)
	}
}

// fakeBuilder plays lab-builder: it takes builds and "builds" a sim kernel.
func (l *lab) fakeBuilder(ctx context.Context, builds *int) {
	post := func(path string, body io.Reader, out any) int {
		req, _ := http.NewRequestWithContext(ctx, "POST", l.url+path, body)
		req.Header.Set("Authorization", "Bearer bld")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0
		}
		defer resp.Body.Close()
		if out != nil {
			json.NewDecoder(resp.Body).Decode(out)
		}
		return resp.StatusCode
	}
	for ctx.Err() == nil {
		var a api.BuildAssignment
		if post("/api/builder/poll", nil, &a) != 200 {
			continue
		}
		*builds++
		lines := `{"lines":["==> fetch","@@stage fetch","@@stage build","@@progress 50 100","CC some/file.o warning: x","@@progress 100 100"]}`
		post("/api/builder/builds/"+a.Build.ID+"/progress", strings.NewReader(lines), nil)
		var up struct{ SHA256 string }
		post("/api/builder/artifacts?build="+a.Build.ID, strings.NewReader("krel=7.2-src"+a.LabVer+" behavior=ok"), &up)
		var headers struct{ SHA256 string }
		post("/api/builder/artifacts?build="+a.Build.ID, strings.NewReader("simulated module build inputs"), &headers)
		files := []api.BuildFile{{Name: "kernel.tar.zst", SHA256: up.SHA256}, {Name: "module-build.tar.zst", SHA256: headers.SHA256}}
		done, _ := json.Marshal(api.BuildResult{Release: "7.2-src" + a.LabVer, Artifact: up.SHA256, Files: files, Seconds: 1})
		post("/api/builder/builds/"+a.Build.ID+"/done", bytes.NewReader(done), nil)
	}
}

// gitRepo makes a repository on this machine and returns the public GitHub
// address the tests' git finds it under (see testGitRoot).
func gitRepo(t *testing.T) string {
	if err := os.MkdirAll(testGitRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(testGitRoot, "r")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		os.RemoveAll(dir)
		os.Remove(testGitRoot)
	})
	run := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=816217+joshuaswarren@users.noreply.github.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=816217+joshuaswarren@users.noreply.github.com")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(dir, "Makefile"), []byte("all:\n"), 0o644)
	run("add", ".")
	run("commit", "-q", "-m", "x")
	return testGitHub + filepath.Base(dir) + "#main"
}

func TestSourceBuildJobAndReuse(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	builds := 0
	go l.fakeBuilder(ctx, &builds)

	src := gitRepo(t)
	j := l.run(api.JobSpec{Source: src})
	l.expect(j, api.OutcomePass)
	if !strings.HasPrefix(j.Result.BootKernel, "7.2-src-lab") || j.Spec.Build == "" {
		t.Fatalf("booted %q build %q", j.Result.BootKernel, j.Spec.Build)
	}
	var hasLog bool
	for _, f := range j.Result.Logs {
		hasLog = hasLog || f == "build.log"
	}
	b, err := l.s.getBuild(j.Spec.Build)
	if err != nil || !hasLog || b.State != api.BuildDone || b.LogLines != 2 || b.Progress != 1 {
		t.Fatalf("build %+v log=%v err=%v", b, hasLog, err)
	}
	if r, body := l.get("GET", "/api/builds/"+b.ID+"/log"); r.StatusCode != 200 || !strings.Contains(body, "warning: x") || strings.Contains(body, "@@") {
		t.Fatalf("log: %s %q", r.Status, body)
	}

	// Same source again: no second build.
	j2 := l.run(api.JobSpec{Source: src})
	l.expect(j2, api.OutcomePass)
	if builds != 1 || j2.Spec.Build != b.ID {
		t.Fatalf("builds=%d reused=%s want %s", builds, j2.Spec.Build, b.ID)
	}
	var reused bool
	for _, e := range j2.Events {
		reused = reused || strings.HasPrefix(e.Msg, "reusing ")
	}
	if !reused {
		t.Fatal("second job did not say it reused the build")
	}
}

func TestBuildFailureFailsJob(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	j := l.run(api.JobSpec{Source: testGitHub + "nonexistent#main"})
	l.expect(j, api.OutcomeBuildFailed)

	// A build that starts and fails still links the job to its build and log.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			req, _ := http.NewRequestWithContext(ctx, "POST", l.url+"/api/builder/poll", nil)
			req.Header.Set("Authorization", "Bearer bld")
			resp, err := http.DefaultClient.Do(req)
			if err != nil || resp.StatusCode != 200 {
				continue
			}
			var a api.BuildAssignment
			json.NewDecoder(resp.Body).Decode(&a)
			resp.Body.Close()
			done, _ := json.Marshal(api.BuildResult{Error: "compile error"})
			r2, _ := http.NewRequest("POST", l.url+"/api/builder/builds/"+a.Build.ID+"/done", bytes.NewReader(done))
			r2.Header.Set("Authorization", "Bearer bld")
			http.DefaultClient.Do(r2)
		}
	}()
	j = l.run(api.JobSpec{Source: gitRepo(t)})
	l.expect(j, api.OutcomeBuildFailed)
	if j.Spec.Build == "" {
		t.Fatal("failed build job has no spec.build")
	}
}

func TestPackageBuild(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	recipe := l.artifact("PKGBUILD tarball")
	b, err := l.s.EnsureBuild(ctx, api.BuildRequest{Recipe: recipe, RecipeDir: "/r/linux-aurora", Pkgrel: "11.14"})
	if err != nil || b.Kind != api.BuildPackage || b.State != api.BuildQueued {
		t.Fatalf("queue: %+v %v", b, err)
	}
	if _, err := l.s.EnsureBuild(ctx, api.BuildRequest{Recipe: recipe, Pkgrel: "eleven"}); err == nil {
		t.Fatal("a bad pkgrel was accepted")
	}

	poll := func(kinds string, wait time.Duration) (api.BuildAssignment, int) {
		pctx, done := context.WithTimeout(ctx, wait)
		defer done()
		req, _ := http.NewRequestWithContext(pctx, "POST", l.url+"/api/builder/poll?kinds="+kinds, nil)
		req.Header.Set("Authorization", "Bearer bld")
		var a api.BuildAssignment
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return a, 0
		}
		defer resp.Body.Close()
		json.NewDecoder(resp.Body).Decode(&a)
		return a, resp.StatusCode
	}
	// A builder that only knows kernel builds must not get it.
	if a, code := poll("", 1500*time.Millisecond); code == 200 {
		t.Fatalf("kernel-only builder got %+v", a.Build)
	}
	a, code := poll("kernel,package", 5*time.Second)
	if code != 200 || a.Build.ID != b.ID || a.Build.Pkgrel != "11.14" || a.LabVer != "" {
		t.Fatalf("package builder got %d %+v labver %q", code, a.Build, a.LabVer)
	}
	upload := func(content string) string {
		req, _ := http.NewRequest("POST", l.url+"/api/builder/artifacts?build="+b.ID, strings.NewReader(content))
		req.Header.Set("Authorization", "Bearer bld")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var up struct{ SHA256 string }
		json.NewDecoder(resp.Body).Decode(&up)
		return up.SHA256
	}
	kpkg := upload("krel=7.1.12-2-11.14-sep-ARCH behavior=ok")
	hpkg := upload("headers")
	files := []api.BuildFile{{Name: "linux-aurora-7.1.12.aurora2-11.14-aarch64.pkg.tar.zst", SHA256: kpkg, Size: 41},
		{Name: "linux-aurora-headers-7.1.12.aurora2-11.14-aarch64.pkg.tar.zst", SHA256: hpkg, Size: 7}}
	done, _ := json.Marshal(api.BuildResult{Release: "7.1.12-2-11.14-sep-ARCH", Artifact: kpkg, Files: files, Seconds: 900})
	req, _ := http.NewRequest("POST", l.url+"/api/builder/builds/"+b.ID+"/done", bytes.NewReader(done))
	req.Header.Set("Authorization", "Bearer bld")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 204 {
		t.Fatalf("done: %v %v", resp, err)
	}
	b, _ = l.s.getBuild(b.ID)
	if b.State != api.BuildDone || len(b.Files) != 2 || b.Artifact != kpkg {
		t.Fatalf("finished build %+v", b)
	}
	if r, body := l.get("GET", "/api/builds/"+b.ID+"/files/"+files[1].Name); r.StatusCode != 200 || body != "headers" ||
		!strings.Contains(r.Header.Get("Content-Disposition"), files[1].Name) || r.Header.Get("Cache-Control") != "private" {
		t.Fatalf("file: %s %q, Cache-Control %q", r.Status, body, r.Header.Get("Cache-Control"))
	}
	if r, _ := l.get("GET", "/api/builds/"+b.ID+"/files/..%2Fetc%2Fpasswd"); r.StatusCode != 404 {
		t.Fatalf("unknown file: %s", r.Status)
	}
	// The recipe it was built from is served as uploaded, and the artifact GC
	// keeps it even when it is old and the store is over budget.
	if r, body := l.get("GET", "/api/builds/"+b.ID+"/files/"+api.RecipeFile); r.StatusCode != 200 || body != "PKGBUILD tarball" {
		t.Fatalf("recipe: %s %q", r.Status, body)
	}
	month := time.Now().Add(-30 * 24 * time.Hour)
	os.Chtimes(l.s.artifactPath(recipe), month, month)
	l.s.gcArtifactsWithBudget(1)
	if _, err := os.Stat(l.s.artifactPath(recipe)); err != nil {
		t.Fatalf("the artifact GC removed the recipe: %v", err)
	}
	// The same recipe and pkgrel again is the same build.
	if again, err := l.s.EnsureBuild(ctx, api.BuildRequest{Recipe: recipe, Pkgrel: "11.14"}); err != nil || again.ID != b.ID {
		t.Fatalf("not reused: %+v %v", again, err)
	}
	// And the kernel package boots once like any kernel artifact.
	j := l.run(api.JobSpec{Kernel: b.Artifact})
	l.expect(j, api.OutcomePass)
	if j.Result.BootKernel != "7.1.12-2-11.14-sep-ARCH" {
		t.Fatalf("booted %q", j.Result.BootKernel)
	}
}

func TestSuspendDuringTestIsNotACrash(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	l.sim.SuspendFor = 6 * time.Second // well past quietGrace: only the announcement keeps it waiting
	// The test carries on after the resume, as one that checks the Mac after
	// waking does, until labd has seen it back: a result that came with the
	// wake would end the wait before labd saw a check-in.
	l.sim.TestFiles = func(test, kernel string) map[string][]byte {
		for end := time.Now().Add(10 * time.Second); test == "suspend-then-resume" && time.Now().Before(end) &&
			!strings.Contains(l.logs.String(), "back on the same boot"); {
			time.Sleep(10 * time.Millisecond)
		}
		return nil
	}
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ok behavior=ok"),
		Tests: []api.TestSpec{{Name: "suspend-then-resume", Builtin: "x"}, {Name: "after-resume", Builtin: "x"}}})
	l.expect(j, api.OutcomePass)
	var slept, back bool
	for _, e := range j.Events {
		slept = slept || strings.Contains(e.Msg, "went to sleep")
		back = back || strings.Contains(e.Msg, "back on the same boot")
	}
	if !slept || !back || len(j.Result.Recovery) != 0 || len(j.Result.Tests) != 3 {
		t.Fatalf("slept=%v back=%v recovery=%v tests=%+v", slept, back, j.Result.Recovery, j.Result.Tests)
	}
}

// labd waits longer for a GUI test, as long as the agent's watchdog lets
// one run (the desktop session can take that long to appear): a GUI test may
// outlast another test's wait.
func TestGUITestWait(t *testing.T) {
	wallClock(t)
	l := newLabWith(t, labConfig{oob: true, config: func(c *Config) { c.TestGrace, c.GUIGrace = time.Second, 3*time.Second }})
	l.baseline()
	l.sim.TestFiles = func(test, kernel string) map[string][]byte {
		if strings.HasPrefix(test, "slow-") {
			time.Sleep(2500 * time.Millisecond)
		}
		return nil
	}
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-gui behavior=ok"), Tests: []api.TestSpec{
		{Name: "slow-gui", Builtin: "x", GUI: true, TimeoutSec: 1},
		{Name: "slow-plain", Builtin: "x", TimeoutSec: 1},
	}})
	got := map[string]api.TestResult{}
	for _, tr := range j.Result.Tests {
		got[tr.Name] = tr
	}
	if tr := got["slow-gui"]; !tr.Passed {
		t.Errorf("GUI test taking 2.5 s with labd waiting 1+1+3 s: %+v", tr)
	}
	if tr := got["slow-plain"]; tr.Passed || !strings.Contains(tr.Error, "no result after 2s") {
		t.Errorf("plain test taking 2.5 s with labd waiting 1+1 s: %+v", tr)
	}
}

func TestShortQuietSpellDuringTest(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	l.sim.SuspendFor = 2 * time.Second // past aliveWindow, within quietGrace, never announced
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ok behavior=ok"), Tests: []api.TestSpec{{Name: "quiet-suspend-wifi-drop", Builtin: "x"}}})
	l.expect(j, api.OutcomePass)
	if len(j.Result.Recovery) != 0 {
		t.Fatalf("recovery %v", j.Result.Recovery)
	}
}

// suspend-devices tells labd, before it suspends, how long the Mac may be off
// the network. labd waits that out on that boot, past quietGrace, and the
// job passes with no recovery. The spell was for that boot only.
func TestAnnouncedQuietSpellDuringTest(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	l.sim.SuspendFor, l.sim.QuietFor = 5*time.Second, 8*time.Second // past quietGrace, inside what it announced
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ok behavior=ok"),
		Tests: []api.TestSpec{{Name: "suspend-devices", Builtin: "suspend-devices"}, {Name: "after-resume", Builtin: "x"}}})
	l.expect(j, api.OutcomePass)
	var back bool
	for _, e := range j.Events {
		back = back || strings.Contains(e.Msg, "back on the same boot after")
	}
	if !back || len(j.Result.Recovery) != 0 || len(j.Result.Tests) != 3 {
		t.Fatalf("back=%v recovery=%v tests=%+v events %v", back, j.Result.Recovery, j.Result.Tests, j.Events)
	}
	v := l.s.dev(l.name)
	v.mu.Lock()
	quiet := v.quietLocked(time.Now())
	v.mu.Unlock()
	if quiet {
		t.Error("the known-good boot after the job is within the test boot's quiet spell")
	}
}

// A Mac silent on the same boot is lost after quietGrace, unless it said it
// may be off the network for longer on that boot (up to maxQuiet): then once
// that spell is over.
func TestQuietSpellWindow(t *testing.T) {
	v := newDev(&Server{log: log.New(io.Discard, "", 0)}, api.Device{Name: "m1air", BootID: "b1"}, "")
	now := time.Now()
	v.d.LastSeen = now.Add(-quietGrace - time.Second)
	lost := func(want bool, at time.Duration, when string) {
		t.Helper()
		v.mu.Lock()
		defer v.mu.Unlock()
		if got := v.lostLocked(now.Add(at)); got != want {
			t.Errorf("%s: lost %v, want %v", when, got, want)
		}
	}
	lost(true, 0, "silent past quietGrace")
	v.report(api.Report{Quiet: &api.Quiet{BootID: "b0", Seconds: 600}})
	lost(true, 0, "a spell announced for another boot")
	v.report(api.Report{Quiet: &api.Quiet{BootID: "b1", Seconds: 600}})
	lost(false, 0, "within the spell")
	lost(false, 9*time.Minute, "9 minutes into a 10-minute spell")
	lost(true, 11*time.Minute, "after the spell")
	v.report(api.Report{Quiet: &api.Quiet{BootID: "b1", Seconds: 86400}})
	lost(false, maxQuiet-time.Minute, "a day's spell, a minute inside maxQuiet")
	lost(true, maxQuiet+time.Minute, "a day's spell, past maxQuiet")
	v.d.BootID = "b2"
	lost(true, 0, "on the next boot")

	// Back on the network, the agent ends the spell, on its own boot only,
	// and labd has just heard from it: from then on quietGrace counts.
	v.d.BootID = "b1"
	v.report(api.Report{Quiet: &api.Quiet{BootID: "b1", Seconds: 600}})
	v.report(api.Report{Quiet: &api.Quiet{BootID: "b0", Seconds: 0}})
	lost(false, 9*time.Minute, "9 minutes into a spell, after another boot's ended")
	v.report(api.Report{Quiet: &api.Quiet{BootID: "b1", Seconds: 0}})
	lost(false, 0, "just back on the network")
	lost(true, quietGrace+time.Second, "silent past quietGrace once back, inside the spell it ended")
}

// suspend-devices tells labd once the Mac is back on the network, ending the
// spell it announced, so a hang in the next test is caught after quietGrace,
// not once the spell would have ended.
func TestQuietSpellEndsWhenTheMacIsBack(t *testing.T) {
	l := newLabWith(t, labConfig{silent: true})
	l.baseline()
	// The spell outlasts the hang, which ends in a reset that labd would
	// otherwise see first.
	l.sim.SuspendFor, l.sim.QuietFor, l.sim.HangFor = time.Second, 30*time.Second, 12*time.Second
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ok behavior=ok"),
		Tests: []api.TestSpec{{Name: "suspend-devices", Builtin: "suspend-devices"}, {Name: "hang-after-resume", Builtin: "x"}}})
	l.expect(j, api.OutcomeCrashedOrHung)
	var started, lost time.Time
	for _, e := range j.Events {
		switch {
		case e.Msg == "test hang-after-resume: running":
			started = e.Time
		case strings.HasPrefix(e.Msg, "lost the Mac during test hang-after-resume"):
			lost = e.Time
		}
	}
	if started.IsZero() || lost.IsZero() {
		t.Fatalf("events %v", j.Events)
	}
	// quietGrace (3 s here) of silence, and a tick or two
	if took := lost.Sub(started); took > quietGrace+3*time.Second {
		t.Fatalf("lost the Mac %s into the hung test: labd waited out the spell after the Mac was back", took)
	}
	v := l.s.dev(l.name)
	v.mu.Lock()
	quiet := v.quietLocked(time.Now())
	v.mu.Unlock()
	if quiet {
		t.Error("the known-good boot after the job is within a quiet spell")
	}
}

// A test boot's watchdog deadline comes from the job's boot timeout: half
// of it, leaving the other half for the reset and the fallback boot, and at
// least 120 s.
func TestTestBootWatchdogDeadline(t *testing.T) {
	l := newLab(t, false)
	l.baseline()
	for _, c := range []struct {
		boot int
		want string
	}{
		{0, "watchdog.open_timeout=120"}, // labd's 4 s in these tests
		{600, "watchdog.open_timeout=300"},
	} {
		j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ok behavior=ok"), BootTimeoutSec: c.boot})
		l.expect(j, api.OutcomePass)
		if !strings.Contains(j.Result.BootCmdline+" ", " "+c.want+" ") {
			t.Errorf("boot timeout %ds: cmdline %q, want %s", c.boot, j.Result.BootCmdline, c.want)
		}
	}
}

// A skipped test isn't a pass: the job fails, and labd says it was skipped.
func TestSkippedTestVerdict(t *testing.T) {
	tr := api.TestResult{Name: "suspend-devices", Skipped: true, ExitCode: -1, Error: "the kernel has no pm_test devices mode (CONFIG_PM_DEBUG): no /sys/power/pm_test"}
	if v := testVerdict(tr); v != "skipped (not a pass): "+tr.Error {
		t.Errorf("verdict %q", v)
	}
}

// A test that really suspends an Apple Silicon Mac needs a person to wake it;
// suspend-devices (pm_test) and other Macs don't.
func TestRealSleepNote(t *testing.T) {
	air := api.Device{Name: "m1air", Facts: api.Facts{DTModel: "Apple MacBook Air (M1, 2020)"}}
	for _, c := range []struct {
		d         api.Device
		hardReset bool // a Hard reset can reach the Mac
		t         api.TestSpec
		want      string
	}{
		{air, false, api.TestSpec{Name: "suspend-lid", Script: "abc"}, "test suspend-lid puts m1air to sleep, and it can't wake itself (Apple Silicon's RTC has no wakealarm): someone must press a key on it"},
		{air, true, api.TestSpec{Name: "suspend-lid", Script: "abc"}, "; a Hard reset would end the test"},
		{air, true, api.TestSpec{Name: "suspend-devices", Builtin: "suspend-devices"}, ""},
		{air, false, api.TestSpec{Name: "gui-smoke", Builtin: "gui-smoke"}, ""},
		{api.Device{Name: "sim", Facts: api.Facts{DTModel: "Simulated Mac"}}, true, api.TestSpec{Name: "suspend-lid"}, ""},
	} {
		n := realSleepNote(c.d, c.t, c.hardReset)
		if (c.want == "") != (n == "") || !strings.Contains(n, c.want) || !c.hardReset && strings.Contains(n, "Hard reset") {
			t.Errorf("%s on %s (Hard reset %v): %q, want %q", c.t.Name, c.d.Name, c.hardReset, n, c.want)
		}
	}
}

func TestOmarchyMTest(t *testing.T) {
	l := newLabWith(t, labConfig{oob: true, config: func(c *Config) { c.OMT = true }})
	l.waitDevice(func(d api.Device) bool { return d.Facts.AgentVersion != "" })

	// The baseline runs it on the known-good kernel and keeps it as the
	// reference. What the lab then publishes is publish_run_test.go's.
	l.baseline()
	jobs, _ := l.s.store.jobs("sim-mac", 1, false)
	base := jobs[0]
	if o := base.Result.OMT; o == nil || !o.KnownGood || o.Pass != 5 || o.Fail != 0 || o.Skip != 1 || o.Published != "" || o.Reference != "became the reference" {
		t.Fatalf("baseline omt %+v", base.Result.OMT)
	}

	// A good lab kernel: same results, nothing regressed, not published.
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ok behavior=ok")})
	l.expect(j, api.OutcomePass)
	if o := j.Result.OMT; o == nil || o.KnownGood || len(o.Regressions) != 0 || len(o.LabBoot) != 1 || o.Published != "" || !strings.Contains(o.ComparedTo, base.ID) {
		t.Fatalf("good kernel omt %+v", j.Result.OMT)
	}

	// A lab kernel that breaks Wi-Fi fails the job and names the check.
	j = l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-bad behavior=omt-regress")})
	l.expect(j, api.OutcomeTestsFailed)
	if o := j.Result.OMT; o == nil || len(o.Regressions) != 1 || o.Regressions[0].ID != "wifi.connected" {
		t.Fatalf("regressed omt %+v", j.Result.OMT)
	}
	// A kernel without the fingerprint driver, which the job says to expect, passes;
	// the same kernel with a different node unbound would still fail.
	j2 := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-tb behavior=omt-no-fingerprint"), OMTAllow: []string{"hardware.drivers:apple,mesa-fingerprint"}})
	l.expect(j2, api.OutcomePass)
	if o := j2.Result.OMT; len(o.Allowed) != 1 || len(o.Regressions) != 0 {
		t.Fatalf("allowed omt %+v", o)
	}
	j2 = l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-tb2 behavior=omt-no-fingerprint"), OMTAllow: []string{"hardware.drivers:apple,other"}})
	l.expect(j2, api.OutcomeTestsFailed)

	// And it can't be published: it would be filed under the packaged kernel.
	if r, body := l.get("POST", "/api/jobs/"+j.ID+"/publish"); r.StatusCode != 409 || !strings.Contains(body, "only a Known-good run is published") {
		t.Fatalf("publish of a test-kernel run: %s %s", r.Status, body)
	}

	// A known-good run whose job fails keeps the old reference; a clean one replaces it.
	ref, _ := os.ReadFile(l.s.omtBaselinePath("sim-mac"))
	j = l.run(api.JobSpec{Tests: []api.TestSpec{{Name: "check-that-will-fail", Builtin: "x"}}})
	l.expect(j, api.OutcomeTestsFailed)
	if now, _ := os.ReadFile(l.s.omtBaselinePath("sim-mac")); !bytes.Equal(ref, now) || !strings.HasPrefix(j.Result.OMT.Reference, "kept") {
		t.Fatalf("a failed known-good job replaced the reference (%s)", j.Result.OMT.Reference)
	}
	j = l.run(api.JobSpec{})
	l.expect(j, api.OutcomePass)
	if now, _ := os.ReadFile(l.s.omtBaselinePath("sim-mac")); !strings.Contains(string(now), j.ID) || j.Result.OMT.Reference != "became the reference" {
		t.Fatalf("a clean known-good job did not become the reference (%s)", j.Result.OMT.Reference)
	}
}

// omtDriversReport is cut down from two real MacBook Air (M1) reports, where
// hardware.drivers fails on every kernel: the known-good kernel leaves the SEP
// unclaimed, and a lab kernel that lost the Neural Engine's driver leaves that
// instead. Both leave the fingerprint reader unclaimed.
func omtDriversReport(kernel string, nodes ...string) []byte {
	unclaimed := map[string][2]string{ // compatible -> inventory entry, evidence line
		"apple,mesa-fingerprint": {`{"compatible":"apple,mesa-fingerprint","count":1,"outcome":"unknown-hardware"}`,
			"unclaimed: apple,mesa-fingerprint (1 node): unknown hardware"},
		"apple,sep": {`{"compatible":"apple,sep","count":1,"outcome":"not-in-asahi","feature":"sep","layer":"asahi"}`,
			"unclaimed: apple,sep (1 node): not yet supported by Asahi (Secure enclave (SEP))"},
		"apple,t8103-ane": {`{"compatible":"apple,t8103-ane","count":1,"outcome":"not-in-asahi","feature":"neural-engine","layer":"asahi"}`,
			"unclaimed: apple,t8103-ane (1 node): not yet supported by Asahi (Neural engine)"},
	}
	var inv, ev []string
	for _, n := range nodes {
		inv, ev = append(inv, unclaimed[n][0]), append(ev, strconv.Quote(unclaimed[n][1]))
	}
	return fmt.Appendf(nil, `{"schema_version":1,"tool":{"name":"omarchy-m-test","version":"0.1.13"},"catalogue_version":14,
"machine":{"model":"Apple MacBook Air (M1, 2020)","soc":"t8103","kernel":%q},"inventory":{"unclaimed":[%s]},
"checks":[{"id":"system.identity","kind":"automatic","status":"pass","evidence":["chip: M1 (t8103)"],"classification":{"outcome":"works"}},
{"id":"hardware.drivers","kind":"automatic","status":"fail","evidence":["279 hardware nodes: %d unclaimed",%s],"classification":{"outcome":"not-in-aurora"}}]}`,
		kernel, strings.Join(inv, ","), len(nodes), strings.Join(ev, ","))
}

func TestOmarchyMTestDriverNodes(t *testing.T) {
	l := newLabWith(t, labConfig{oob: true, config: func(c *Config) { c.OMT = true }})
	l.sim.OMTReport = func(kernel string) []byte {
		if strings.HasPrefix(kernel, "7.2-ane") {
			return omtDriversReport(kernel, "apple,mesa-fingerprint", "apple,t8103-ane")
		}
		return omtDriversReport(kernel, "apple,mesa-fingerprint", "apple,sep")
	}
	l.waitDevice(func(d api.Device) bool { return d.Facts.AgentVersion != "" })
	l.baseline()
	var ref omtBaseline
	if b, _ := os.ReadFile(l.s.omtBaselinePath("sim-mac")); json.Unmarshal(b, &ref) != nil || strings.Join(ref.Unclaimed, " ") != "apple,mesa-fingerprint apple,sep" ||
		!reflect.DeepEqual(ref.UnclaimedNodes, map[string]int{"apple,mesa-fingerprint": 1, "apple,sep": 1}) {
		t.Fatalf("reference %+v", ref)
	}

	// The same nodes unclaimed: nothing changed, though the check fails on both.
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ok behavior=ok")})
	l.expect(j, api.OutcomePass)
	if o := j.Result.OMT; len(o.Regressions) != 0 || len(o.Fixed) != 0 {
		t.Fatalf("same nodes omt %+v", o)
	}

	// The Neural Engine lost its driver: hardware.drivers fails on both kernels,
	// but the node regressed, and the SEP gained one.
	j = l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ane behavior=ok")})
	l.expect(j, api.OutcomeTestsFailed)
	o := j.Result.OMT
	if len(o.Regressions) != 1 || o.Regressions[0].ID != "hardware.drivers:apple,t8103-ane" || o.Regressions[0].Outcome != "not-in-asahi" ||
		!strings.Contains(o.Regressions[0].Evidence, "Neural engine") || len(o.Fixed) != 1 || o.Fixed[0].ID != "hardware.drivers:apple,sep" {
		t.Fatalf("lost driver omt %+v", o)
	}
	named := false
	for _, e := range j.Events {
		named = named || strings.Contains(e.Msg, "hardware.drivers:apple,t8103-ane regressed, hardware.drivers:apple,sep fixed")
	}
	if !named || !strings.Contains(j.Result.Tests[len(j.Result.Tests)-1].Error, "hardware.drivers:apple,t8103-ane") {
		t.Fatalf("the events don't name the node: %+v %+v", j.Events, j.Result.Tests)
	}

	// --omt-allow names the node to expect; another node's name doesn't cover it.
	j = l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ane2 behavior=ok"), OMTAllow: []string{"hardware.drivers:apple,t8103-ane"}})
	l.expect(j, api.OutcomePass)
	if o := j.Result.OMT; len(o.Allowed) != 1 || len(o.Regressions) != 0 {
		t.Fatalf("allowed omt %+v", o)
	}
	j = l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ane3 behavior=ok"), OMTAllow: []string{"hardware.drivers:apple,other"}})
	l.expect(j, api.OutcomeTestsFailed)

	// A reference recorded before the lab kept its unclaimed nodes compares as before.
	ref.Unclaimed, ref.UnclaimedNodes = nil, nil
	b, _ := json.Marshal(ref)
	os.WriteFile(l.s.omtBaselinePath("sim-mac"), b, 0o644)
	j = l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ane4 behavior=ok")})
	l.expect(j, api.OutcomePass)
}

func TestCmdlineBaseAndStrip(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ok behavior=ok"), CmdlineBase: "default", Cmdline: "extra=1", VerboseBoot: true})
	l.expect(j, api.OutcomePass)
	c := j.Result.BootCmdline
	if !strings.HasPrefix(withoutLabBootAdditions(c), "root=UUID=sim rw loglevel=7 panic=10") || strings.Contains(c, "quiet") || !strings.Contains(c, "extra=1") || !strings.Contains(c, "maclab.job="+j.ID) {
		t.Fatalf("booted with %q", c)
	}
	var shown bool
	for _, e := range j.Events {
		shown = shown || strings.HasPrefix(e.Msg, "cmdline: root=UUID=sim rw")
	}
	if !shown {
		t.Fatal("the job does not show the staged cmdline")
	}
	// A strip that would leave no root= fails the stage, not the boot.
	j = l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ok2 behavior=ok"), CmdlineStrip: []string{"root"}})
	l.expect(j, api.OutcomeStageFailed)
	if _, code, err := l.s.Submit(api.JobSpec{Device: "sim-mac", Baseline: true, CmdlineBase: "default"}); err == nil || code != 400 {
		t.Fatalf("baseline with a cmdline base: %d %v", code, err)
	}
	if _, code, err := l.s.Submit(api.JobSpec{Device: "sim-mac", CmdlineStrip: []string{"[bad"}}); err == nil || code != 400 {
		t.Fatalf("bad glob: %d %v", code, err)
	}
}

// stageEvents lists a job's failed staging attempts.
func stageEvents(j *api.Job) []string {
	var out []string
	for _, e := range j.Events {
		if strings.HasPrefix(e.Msg, "staging attempt ") {
			out = append(out, e.Msg)
		}
	}
	return out
}

// A staging that fails once, as a dropped download would, is tried again
// after the half-staged leftovers are cleaned up, and the job passes.
func TestStageRetryTransient(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	l.sim.FailStage(func(n int) error {
		if n == 1 {
			return errors.New("fetch artifact: unexpected EOF")
		}
		return nil
	})
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-flaky behavior=ok")})
	l.expect(j, api.OutcomePass)
	if ev := stageEvents(j); len(ev) != 1 || ev[0] != "staging attempt 1 of 3 failed: fetch artifact: unexpected EOF" {
		t.Fatalf("staging events: %q", ev)
	}
}

// The same error twice in a row (numbers aside) looks permanent: no third attempt.
func TestStageRetrySameErrorStops(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	l.sim.FailStage(func(n int) error { return fmt.Errorf("ESP has %d MB free, needs 120 MB", 20-n) })
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-full behavior=ok")})
	l.expect(j, api.OutcomeStageFailed)
	if ev := stageEvents(j); len(ev) != 2 || !strings.HasPrefix(ev[1], "staging attempt 2 of 3 failed: ESP has 18 MB free") {
		t.Fatalf("staging events: %q", ev)
	}
	want := "couldn't stage: ESP has 18 MB free, needs 120 MB (the same error twice: looks permanent, not retrying). Retry with `lab retry " + j.ID + "`"
	if j.Summary != want {
		t.Fatalf("summary %q, want %q", j.Summary, want)
	}
	l.waitDevice(func(d api.Device) bool { return d.State == api.StateReady })
}

// Three different errors use up the attempts.
func TestStageRetryGivesUp(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	errs := []string{"connection reset by peer", "the ESP lock is held", "unexpected EOF"}
	l.sim.FailStage(func(n int) error { return errors.New(errs[min(n, 3)-1]) })
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-unlucky behavior=ok")})
	l.expect(j, api.OutcomeStageFailed)
	if ev := stageEvents(j); len(ev) != 3 || ev[2] != "staging attempt 3 of 3 failed: unexpected EOF" {
		t.Fatalf("staging events: %q", ev)
	}
	if want := "couldn't stage: unexpected EOF (3 attempts failed). Retry with `lab retry " + j.ID + "`"; j.Summary != want {
		t.Fatalf("summary %q, want %q", j.Summary, want)
	}
}

// An attempt that may still be running isn't tried again: one labd stopped
// waiting for, or one whose Mac went quiet on the same boot. A cleanup and a
// second attempt would race it over the same files.
func TestStageNoRetryWhileItMayRun(t *testing.T) {
	for _, c := range []struct {
		name    string
		timeout time.Duration                         // labd's wait for an attempt, if shorter
		first   func(l *lab, release <-chan struct{}) // the first attempt, still staging
		want    string
	}{
		{"labd stops waiting", time.Second, func(l *lab, release <-chan struct{}) { <-release },
			"staging failed: no result after 1s (not tried again: the Mac may still be staging it)"},
		{"the Mac goes quiet", 0, func(l *lab, release <-chan struct{}) { l.sim.Quiet(5 * time.Second) },
			"staging failed: " + errDeviceLost.Error() + " (not tried again: the Mac may still be staging it)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newLabWith(t, labConfig{oob: true, silent: true, config: func(cfg *Config) {
				if c.timeout > 0 {
					cfg.StageTimeout = c.timeout
				}
			}})
			l.baseline()
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			var tries atomic.Int32
			l.sim.FailStage(func(n int) error {
				tries.Store(int32(n))
				if n == 1 {
					c.first(l, release)
				}
				return nil
			})
			j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-slow behavior=ok")})
			l.expect(j, api.OutcomeStageFailed)
			// (a Mac still quiet fails the restore's cleanup too, which the summary adds)
			if want := c.want + ". Retry with `lab retry " + j.ID + "`"; !strings.HasPrefix(j.Summary, want) {
				t.Fatalf("summary %q, want %q", j.Summary, want)
			}
			if ev := stageEvents(j); len(ev) != 0 || tries.Load() != 1 {
				t.Fatalf("%d staging attempts, events %q", tries.Load(), ev)
			}
		})
	}
}

// A Mac that rebooted under a staging attempt ended it: it is cleaned up and
// tried again.
func TestStageRetryAfterReboot(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	gone := make(chan struct{})
	t.Cleanup(func() { close(gone) })
	l.sim.FailStage(func(n int) error {
		if n == 1 {
			l.sim.PowerCycle()
			<-gone // the attempt died with its boot
		}
		return nil
	})
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-reboot behavior=ok")})
	l.expect(j, api.OutcomePass)
	if ev := stageEvents(j); len(ev) != 1 || ev[0] != "staging attempt 1 of 3 failed: "+errDeviceLost.Error() {
		t.Fatalf("staging events: %q", ev)
	}
}

// Retrying a finished job queues a new one with the same spec.
func TestRetryJob(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	l.sim.FailStage(func(int) error { return errors.New("bad package") })
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-retry behavior=ok"), Cmdline: "extra=1", CmdlineStrip: []string{"quiet"},
		Tests: []api.TestSpec{{Name: "gui-smoke", Builtin: "gui-smoke"}}, Holder: "first"})
	l.expect(j, api.OutcomeStageFailed)
	l.sim.FailStage(nil)

	resp, body := l.post("/api/jobs/"+j.ID+"/retry?holder=second", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("retry: %d %s", resp.StatusCode, body)
	}
	var n api.Job
	json.Unmarshal([]byte(body), &n)
	want := j.Spec
	want.Holder = "second"
	if n.ID == j.ID || !reflect.DeepEqual(n.Spec, want) || n.Events[0].Msg != "queued: a retry of job "+j.ID || n.RetryOf != j.ID {
		t.Fatalf("retry of %s: %s %+v %v", j.ID, n.ID, n.Spec, n.Events)
	}
	l.expect(l.wait(n.ID, 60*time.Second), api.OutcomePass)
	if resp, _ := l.post("/api/jobs/nope/retry", nil); resp.StatusCode != 404 {
		t.Fatalf("retry of no job: %d", resp.StatusCode)
	}

	// An unfinished job can't be retried yet.
	q, _, err := l.s.Submit(api.JobSpec{Device: l.name})
	if err != nil {
		t.Fatal(err)
	}
	if resp, body := l.post("/api/jobs/"+q.ID+"/retry", nil); resp.StatusCode != 409 {
		t.Fatalf("retry of a queued job: %d %s", resp.StatusCode, body)
	}
	l.wait(q.ID, 60*time.Second)

	// A source job's retry boots the kernel the first one built, without the
	// config it was built with: that may be gone by then.
	art := l.artifact("krel=7.2-built behavior=ok")
	gc := strings.Repeat("c", 64) // a config artifact collected since
	src := &api.Job{ID: "jsrc", Spec: api.JobSpec{Device: l.name, Source: "https://github.com/o/r/tree/b", Kernel: art, Build: "b1", Config: gc},
		State: api.JobDone, Outcome: api.OutcomeStageFailed}
	if err := l.s.store.saveJob(src); err != nil {
		t.Fatal(err)
	}
	r, _, err := l.s.Retry(src.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Spec.Kernel != art || r.Spec.Build != "b1" || r.Spec.Source != src.Spec.Source {
		t.Fatalf("source retry spec: %+v", r.Spec)
	}
	l.expect(l.wait(r.ID, 60*time.Second), api.OutcomePass)

	// Once its kernel is collected too, it would build again, which needs the config.
	src.ID, src.Spec.Kernel = "jsrc2", strings.Repeat("d", 64)
	if err := l.s.store.saveJob(src); err != nil {
		t.Fatal(err)
	}
	l.s.saveBuild(&api.Build{ID: "b1", Key: "k1", Source: api.Source{Repo: "https://github.com/o/r", Ref: "b", SHA: strings.Repeat("e", 40)},
		ConfigSHA: gc, State: api.BuildDone, Created: time.Now()})
	if _, code, err := l.s.Retry(src.ID, ""); code != 409 || err == nil || !strings.Contains(err.Error(), "built with config "+gc[:8]+", which has been collected since") {
		t.Fatalf("retry needing a collected config: %d %v", code, err)
	}
}

// A retry whose first kernel was collected builds the commit the first build
// recorded, not wherever the branch it was given points now. With no
// commit recorded it is refused.
func TestRetryPinsCommit(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	builds := 0
	go l.fakeBuilder(ctx, &builds)

	src := gitRepo(t) // https://github.com/labtest/<dir>#main
	j := l.run(api.JobSpec{Source: src})
	l.expect(j, api.OutcomePass)
	first, err := l.s.getBuild(j.Spec.Build)
	if err != nil || first.Source.SHA == "" {
		t.Fatalf("build %+v %v", first, err)
	}
	// main moves on, and the kernel the first job booted is collected
	dir := filepath.Join(testGitRoot, strings.TrimSuffix(strings.TrimPrefix(src, testGitHub), "#main"))
	commit := exec.Command("git", "-c", "user.name=t", "-c", "user.email=816217+joshuaswarren@users.noreply.github.com", "commit", "-q", "--allow-empty", "-m", "moved on")
	commit.Dir = dir
	if out, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v %s", err, out)
	}
	if now, _ := resolve(ctx, mustParse(t, src)); now.SHA == first.Source.SHA {
		t.Fatal("main did not move")
	}
	if err := os.Remove(l.s.artifactPath(j.Spec.Kernel)); err != nil {
		t.Fatal(err)
	}

	// and the Mac's config moves on too, as it does with a new known-good kernel
	moved := l.artifact("CONFIG_MOVED_ON=y\n")
	if err := l.s.store.setConfig(l.name, agent.SimKnownGood, moved); err != nil {
		t.Fatal(err)
	}
	if now, _ := l.s.deviceConfig(ctx, l.name); now != moved || now == first.ConfigSHA {
		t.Fatalf("the Mac's config is %s, want %s", now, moved)
	}

	r, _, err := l.s.Retry(j.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimSuffix(src, "#main") + "#" + first.Source.SHA; r.Spec.Source != want || r.Spec.Kernel != "" || r.Spec.Build != "" || r.Spec.Config != first.ConfigSHA || r.RetryOf != j.ID {
		t.Fatalf("retry %+v, want source %s and config %s", r, want, first.ConfigSHA)
	}
	if len(r.Events) != 2 || !strings.Contains(r.Events[1].Msg, "builds with the config build "+first.ID+" used") {
		t.Fatalf("retry events %v", r.Events)
	}
	r = l.wait(r.ID, 60*time.Second)
	l.expect(r, api.OutcomePass)
	again, err := l.s.getBuild(r.Spec.Build)
	if err != nil || again.ID == first.ID || again.Source.SHA != first.Source.SHA || again.ConfigSHA != first.ConfigSHA || builds != 2 {
		t.Fatalf("the retry built %+v (%d builds), want commit %s with config %s", again, builds, first.Source.SHA, first.ConfigSHA)
	}

	// With the config the first build used collected too, the same kernel
	// can't be built again: refused, not built from the Mac's config now.
	if err := os.Remove(l.s.artifactPath(r.Spec.Kernel)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(l.s.artifactPath(first.ConfigSHA)); err != nil {
		t.Fatal(err)
	}
	if _, code, err := l.s.Retry(r.ID, ""); code != 409 || err == nil || !strings.Contains(err.Error(), "built with config "+first.ConfigSHA[:8]+", which has been collected since") {
		t.Fatalf("retry with its config collected: %d %v", code, err)
	}

	// No commit to pin: refused, not rebuilt from the moving branch.
	for _, c := range []struct{ id, build string }{{"jnobuild", ""}, {"jgone", "b-collected"}} {
		old := &api.Job{ID: c.id, Spec: api.JobSpec{Device: l.name, Source: src, Build: c.build}, State: api.JobDone, Outcome: api.OutcomeBuildFailed}
		if err := l.s.store.saveJob(old); err != nil {
			t.Fatal(err)
		}
		if _, code, err := l.s.Retry(c.id, ""); code != 409 || err == nil || !strings.Contains(err.Error(), "lab run "+l.name+" --kernel "+src) {
			t.Fatalf("retry of %s: %d %v", c.id, code, err)
		}
	}
}

func mustParse(t *testing.T, source string) api.Source {
	t.Helper()
	s, err := parseSource(source)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Without a serial console a test boot keeps the base's quiet and splash,
// unless the job asks for a verbose boot.
func TestQuietTestBoots(t *testing.T) {
	l := newLab(t, false)
	l.baseline()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-quiet behavior=ok"), CmdlineBase: "default"})
	l.expect(j, api.OutcomePass)
	if c := j.Result.BootCmdline; !strings.HasPrefix(withoutLabBootAdditions(c), "root=UUID=sim rw quiet splash panic=10") || strings.Contains(c, "loglevel=7") {
		t.Fatalf("quiet boot: %q", c)
	}
	j = l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-verbose behavior=ok"), CmdlineBase: "default", VerboseBoot: true})
	l.expect(j, api.OutcomePass)
	if c := j.Result.BootCmdline; !strings.HasPrefix(withoutLabBootAdditions(c), "root=UUID=sim rw loglevel=7 panic=10") || strings.Contains(c, "quiet") {
		t.Fatalf("verbose boot: %q", c)
	}
}

func TestBuildWithUploadedConfig(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	builds := 0
	go l.fakeBuilder(ctx, &builds)
	cfg := l.artifact("CONFIG_ARM64=y\nCONFIG_APPLE_T6030_DISPLAY_GATE=y\n")
	src := gitRepo(t)
	b, err := l.s.EnsureBuild(ctx, api.BuildRequest{Source: src, Config: cfg, ConfigName: "unified.config"})
	if err != nil || b.ConfigSHA != cfg || b.ConfigName != "unified.config" || b.Device != "" {
		t.Fatalf("build %+v %v", b, err)
	}
	// A job built from the same source and config reuses that build, whatever Mac it runs on.
	j := l.run(api.JobSpec{Source: src, Config: cfg})
	l.expect(j, api.OutcomePass)
	if j.Spec.Build != b.ID || builds != 1 {
		t.Fatalf("job used build %s (want %s), %d builds", j.Spec.Build, b.ID, builds)
	}
	// The Mac's own config is a different build.
	if b2, _ := l.s.EnsureBuild(ctx, api.BuildRequest{Source: src, Device: "sim-mac"}); b2.Key == b.Key {
		t.Fatal("device config and uploaded config share a build key")
	}
	if _, code, err := l.s.Submit(api.JobSpec{Device: "sim-mac", Config: cfg}); err == nil || code != 400 {
		t.Fatalf("config without a source: %d %v", code, err)
	}
}

// A builder's claim on a build lives in labd's memory, so a labd restart
// fails a running build: an accepted risk, by name.
func TestALabdRestartFailsARunningBuild(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	quiet := log.New(io.Discard, "", 0)
	s1, err := newWith(harnessMaintainer, "a", ctx, Config{DataDir: dir}, quiet)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		waitServer(t, s1)
	})
	testBuilder(t, s1)
	now := time.Now()
	b := &api.Build{ID: "b1004-000000-abcd", Key: "k", Source: api.Source{Repo: "https://github.com/x/y", SHA: strings.Repeat("a", 40)},
		ConfigSHA: "c", State: api.BuildRunning, Builder: testBuilderName, Stage: "build", Created: now, Updated: now}
	s1.saveBuild(b)
	s2, err := newWith(harnessMaintainer, "a", ctx, Config{DataDir: dir}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		waitServer(t, s2)
	})
	got, _ := s2.getBuild(b.ID)
	if got.State != api.BuildFailed || !strings.Contains(got.Error, "labd restarted") {
		t.Fatalf("after restart: %s %s", got.State, got.Error)
	}
	// What the builder still sends for it is refused.
	hs := httptest.NewServer(s2.Handler())
	defer hs.Close()
	done, _ := json.Marshal(api.BuildResult{Release: "7.2-x", Seconds: 1})
	req, _ := http.NewRequest("POST", hs.URL+"/api/builder/builds/"+b.ID+"/done", bytes.NewReader(done))
	req.Header.Set("Authorization", "Bearer bld")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 403 {
		t.Fatalf("done after the restart: %v %v", resp, err)
	}
}

func TestCancelWhileBootingRestoresKnownGood(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	l.sim.RebootDelay = 2 * time.Second // long enough to cancel mid-reboot
	j, _, err := l.s.Submit(api.JobSpec{Device: "sim-mac", Kernel: l.artifact("krel=7.2-slow behavior=ok")})
	if err != nil {
		t.Fatal(err)
	}
	// Cancel the moment the one-shot is armed, while the Mac reboots into the test kernel.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := l.s.store.job(j.ID)
		if cur.State == api.JobBooting {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if r, body := l.get("POST", "/api/jobs/"+j.ID+"/cancel"); r.StatusCode != 200 {
		t.Fatalf("cancel: %s %s", r.Status, body)
	}
	j = l.wait(j.ID, 60*time.Second)
	if j.Outcome != api.OutcomeCanceled {
		t.Fatalf("outcome %s: %s", j.Outcome, j.Summary)
	}
	if d := l.s.dev("sim-mac").snapshot(); d.Kernel != agent.SimKnownGood || d.Health.JobTag != "" {
		t.Fatalf("after the cancel the Mac runs %s (lab entry %q); events %v", d.Kernel, d.Health.JobTag, j.Events)
	}
	// The next job stages the same kernel without tripping over it.
	l.sim.RebootDelay = 300 * time.Millisecond
	l.expect(l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-slow behavior=ok")}), api.OutcomePass)
}

// cancelWhen cancels job id once one of its events contains msg.
func (l *lab) cancelWhen(id, msg string) {
	l.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := l.s.store.job(id)
		if slices.ContainsFunc(cur.Events, func(e api.JobEvent) bool { return strings.Contains(e.Msg, msg) }) {
			if r, body := l.get("POST", "/api/jobs/"+id+"/cancel"); r.StatusCode != 200 {
				l.t.Fatalf("cancel: %s %s", r.Status, body)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	cur, _ := l.s.store.job(id)
	l.t.Fatalf("job %s never logged %q: %s %s, events %v", id, msg, cur.Outcome, cur.Summary, cur.Events)
}

// A cancel after the kernel failed keeps the failure as the outcome, so lab
// gate counts it and a retry's pass reads as flaky, not clean. Tests the
// cancel cut short are the cancel's, not the kernel's.
// A cancel while labd waits for a Lab boot it lost, with no kernel error
// seen, is the cancel's: the Mac may only have lost its network.
func TestCancelWhileWaitingForALostMacIsNotTheKernels(t *testing.T) {
	l := newLabWith(t, labConfig{silent: true})
	l.baseline()
	l.sim.HangFor = 20 * time.Second // silent long enough to cancel meanwhile
	j, _, err := l.s.Submit(api.JobSpec{Device: l.name, Kernel: l.artifact("krel=7.2-quiet behavior=hang-in-test")})
	if err != nil {
		t.Fatal(err)
	}
	l.cancelWhen(j.ID, "waiting for it to come back")
	j = l.wait(j.ID, 60*time.Second)
	l.expect(j, api.OutcomeCanceled)
	l.waitDevice(func(d api.Device) bool { return d.State == api.StateReady && d.Kernel == agent.SimKnownGood })
}

// A Lab boot that is off the network past quietGrace during its test, and
// then back on the same boot, lost its network, not its kernel.
func TestNetworkBackOnTheSameBootIsLostContact(t *testing.T) {
	// labd waits for the lost test's budget too: keep it seconds long
	l := newLabWith(t, labConfig{silent: true, config: func(c *Config) { c.TestGrace = 2 * time.Second }})
	l.baseline()
	l.sim.SuspendFor = 8 * time.Second // past quietGrace (3s), unannounced
	j, _, err := l.s.Submit(api.JobSpec{Device: l.name, Kernel: l.artifact("krel=7.2-ok behavior=ok"), Tests: []api.TestSpec{{Name: "quiet-suspend-wifi", Builtin: "x", TimeoutSec: 10}}})
	if err != nil {
		t.Fatal(err)
	}
	j = l.wait(j.ID, 2*time.Minute) // lostDuringTest waits at least a minute for a new boot first
	l.expect(j, api.OutcomeLostContact)
	if !strings.Contains(j.Summary, "came back on the same boot") {
		t.Fatalf("summary: %s", j.Summary)
	}
}

// A Mac heard again on the same boot after labd lost it came back, even if a
// check-in gap falls on the wait's end: labd judges by what it heard, not by
// one look at that moment.
func TestNetworkBackOnTheSameBootIsLostContactThoughSilentAtTheDeadline(t *testing.T) {
	l := newLabWith(t, labConfig{silent: true, config: func(c *Config) { c.TestGrace = 2 * time.Second }})
	l.baseline()
	l.sim.SuspendFor = 8 * time.Second
	id := l.submitJob(api.JobSpec{Kernel: l.artifact("krel=7.2-ok behavior=ok"), Tests: []api.TestSpec{{Name: "quiet-suspend-wifi", Builtin: "x", TimeoutSec: 10}}})
	var lost time.Time
	l.waitJob(id, func(j *api.Job) bool {
		for _, e := range j.Events {
			if strings.HasPrefix(e.Msg, "lost the Mac") {
				lost = e.Time
				return true
			}
		}
		return false
	})
	boot := l.s.dev(l.name).snapshot().BootID
	l.waitDevice(func(d api.Device) bool { return d.BootID == boot && d.LastSeen.After(lost) })
	l.sim.Sleep()
	for end := time.Now().Add(2 * time.Minute); !ladderBegun(l.s.dev(l.name).snapshot()); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("labd never began recovering the Mac")
		}
	}
	l.sim.Wake()
	j := l.wait(id, 2*time.Minute)
	l.expect(j, api.OutcomeLostContact)
	if !strings.Contains(j.Summary, "came back on the same boot") {
		t.Fatalf("summary: %s", j.Summary)
	}
}

func TestCancelKeepsKernelFailure(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	k := l.artifact("krel=7.2-oops behavior=crash-in-test")
	// collecting the crashed boot's logs takes long enough to cancel meanwhile
	l.sim.CollectHook = func(boot, outDir string) error {
		if boot != "0" { // the crashed boot, which the lost-boot collection names by its ID
			time.Sleep(2 * time.Second)
		}
		return nil
	}
	j, _, err := l.s.Submit(api.JobSpec{Device: l.name, Kernel: k})
	if err != nil {
		t.Fatal(err)
	}
	l.cancelWhen(j.ID, "back after")
	j = l.wait(j.ID, 60*time.Second)
	l.expect(j, api.OutcomePanicked)
	if !strings.Contains(j.Summary, "kernel crashed") || !strings.Contains(j.Summary, "then the job was canceled") {
		t.Fatalf("summary: %s", j.Summary)
	}
	l.waitDevice(func(d api.Device) bool { return d.State == api.StateReady && d.Kernel == agent.SimKnownGood })

	// A test that failed by itself before the cancel stands; one the cancel
	// cut short doesn't.
	l.sim.TestFiles = func(test, kernel string) map[string][]byte {
		if strings.HasPrefix(test, "slow-") {
			time.Sleep(3 * time.Second)
		}
		return nil
	}
	ok := l.artifact("krel=7.2-ok behavior=ok")
	j2, _, err := l.s.Submit(api.JobSpec{Device: l.name, Kernel: ok, Tests: []api.TestSpec{{Name: "will-fail", Builtin: "x"}, {Name: "slow-check", Builtin: "x"}}})
	if err != nil {
		t.Fatal(err)
	}
	l.cancelWhen(j2.ID, "test slow-check: running")
	j2 = l.wait(j2.ID, 60*time.Second)
	l.expect(j2, api.OutcomeTestsFailed)
	if !strings.Contains(j2.Summary, "then the job was canceled") || j2.Result.Tests[2].Error != "the job was canceled during this test" {
		t.Fatalf("summary %s, tests %+v", j2.Summary, j2.Result.Tests)
	}
	j3, _, err := l.s.Submit(api.JobSpec{Device: l.name, Kernel: ok, Tests: []api.TestSpec{{Name: "slow-check", Builtin: "x"}}})
	if err != nil {
		t.Fatal(err)
	}
	l.cancelWhen(j3.ID, "test slow-check: running")
	j3 = l.wait(j3.ID, 60*time.Second)
	l.expect(j3, api.OutcomeCanceled)

	// lab gate counts the kept failure against the kernel. (The sim has no
	// chip family: make its jobs an M1's.)
	m1 := gateDev(l.name, "t8103")
	for _, j := range []*api.Job{j, j2, j3} {
		j.DeviceAtSubmit.Family = "m1"
	}
	for _, c := range []struct {
		job  *api.Job
		kern string
	}{{j, k}, {j2, ok}} {
		r := rollUp(api.GateKernel{SHA256: c.kern}, []api.Device{m1}, []*api.Job{c.job}, []string{"m1"}, gateOpts{})
		if r.Result != api.GateFail || len(r.Families[0].Runs) != 1 || r.Families[0].Runs[0].Result != api.GateFail {
			t.Fatalf("gate on %s: %s", c.job.ID, r.Summary)
		}
	}
	if r := rollUp(api.GateKernel{SHA256: ok}, []api.Device{m1}, []*api.Job{j3}, []string{"m1"}, gateOpts{}); gateResults(r)["m1"] != api.GateUntested {
		t.Fatalf("gate on the canceled %s: %s", j3.ID, r.Summary)
	}
}

// omarchy-m-test under another name in the job still runs as the builtin,
// and its report is read from where that test's files went.
func TestOmarchyMTestRenamed(t *testing.T) {
	l := newLabWith(t, labConfig{oob: true, config: func(c *Config) { c.OMT = true }})
	l.waitDevice(func(d api.Device) bool { return d.Facts.AgentVersion != "" })
	l.baseline()
	j := l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-ok behavior=ok"), Tests: []api.TestSpec{{Name: "omt", Builtin: omtTest}}})
	l.expect(j, api.OutcomePass)
	if o := j.Result.OMT; o == nil || o.Report != "test-omt/omt-report.json" || o.BaselineJob == "" || len(j.Result.Tests) != 2 {
		t.Fatalf("omt %+v, tests %+v", j.Result.OMT, j.Result.Tests)
	}
	j = l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-bad behavior=omt-regress"), Tests: []api.TestSpec{{Name: "omt", Builtin: omtTest}}})
	l.expect(j, api.OutcomeTestsFailed)
	if o := j.Result.OMT; o == nil || len(o.Regressions) != 1 || o.Regressions[0].ID != "wifi.connected" {
		t.Fatalf("regressed omt %+v", j.Result.OMT)
	}
}

func TestBaselinePublishesWhenKnownGoodChanges(t *testing.T) {
	l := publishingLab(t, labConfig{oob: true})
	l.baseline()
	// The Mac's kernel was upgraded outside the lab; the next baseline re-records it.
	v := l.s.dev("sim-mac")
	v.mu.Lock()
	v.d.KnownGood = "7.1.12-old"
	v.mu.Unlock()
	j := l.run(api.JobSpec{Baseline: true})
	l.expect(j, api.OutcomePass)
	if o := j.Result.OMT; o == nil || o.ReportID == "" || l.s.reportState(j) != api.ReportPublished {
		t.Fatalf("baseline after a kernel change was not published: %+v", j.Result.OMT)
	}
}

func TestResetRespectsLease(t *testing.T) {
	l := newLab(t, true)
	l.baseline()
	connor := l.addMaintainer(harnessToken, "connor")
	if r, body := l.as(connor.Token, "POST", "/api/devices/sim-mac/lease", api.LeaseRequest{Holder: "connor (homework)"}); r.StatusCode != 200 {
		t.Fatalf("lease: %s %s", r.Status, body)
	}
	// Naming the holder's label is not holding the Lease.
	if r, body := l.get("POST", "/api/devices/sim-mac/reset?by="+url.QueryEscape("connor (homework)")); r.StatusCode != 409 || !strings.Contains(body, "connor (homework)") {
		t.Fatalf("reset by a non-holder: %s %s", r.Status, body)
	}
	if r, _ := l.as(connor.Token, "POST", "/api/devices/sim-mac/reset", nil); r.StatusCode != 200 {
		t.Fatalf("reset by the holder: %s", r.Status)
	}
}

// wallClock runs the test's labs on the wall clock: the test times what
// labd does against its own sleeps and deadlines.
func wallClock(t *testing.T) { t.Setenv("LAB_TEST_CLOCK_SCALE", "1") }
