package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/omacom/omarchy-maclab/internal/agent"
	"github.com/omacom/omarchy-maclab/internal/agent/tests/bench"
	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/detect"
	"github.com/omacom/omarchy-maclab/internal/installed"
	"github.com/omacom/omarchy-maclab/internal/mesa"
	"github.com/omacom/omarchy-maclab/internal/window"
)

type jobRun struct {
	s       *Server
	v       *dev
	j       *api.Job
	boot    time.Duration
	started time.Time
	// testStarted and testLimit are the running test's start and labd's
	// timeout for it, for how long lab-agent's watchdog feeds it.
	testStarted time.Time
	testLimit   time.Duration
	serial0     int64
	// cutScript: the job was canceled during an uploaded script, which
	// lab-agent puts back what it changed of the boot after, before the
	// restore reboot it holds until then.
	cutScript bool

	bootID   string // the test kernel's boot, once it is up
	bootedAt time.Time

	armedBoot string    // the boot that was running when this job armed its one-shot and rebooted
	armedAt   time.Time // when it did

	mesaManifest            string
	ir                      *installedRun // installed-kernel jobs only
	skipRestore             bool          // confirmed unchanged refusal: skip finalizer restore/cleanup
	candidateCleanupPending bool          // candidate staged and not yet cleaned up after cancel/reboot
	candidateBootLoader     bool          // candidate swapped the boot loader
	bootLoaderRestoreFailed bool          // restoring/cleaning up a candidate failed; cancel must not hide it
	preCleanupFailed        bool          // pre-job or between-stage-attempt CmdCleanup{All: true} failed; keep dirty for idle cleanup retry

	omtRef           []byte // a known-good run's omarchy-m-test reference, written only if the job passes
	dmesgBaseline    []byte // a baseline's dmesg-errors.txt, written only if the baseline passes
	hasDmesgBaseline bool

	// rerecorded is the running kernel a baseline recorded as the agent's
	// known-good, because the one before was no longer installed
	rerecorded string
	// booted is the kernel the job's boot came up on
	booted string

	failedOwn  int  // tests that failed by themselves, not cut short by a cancel
	noAppleWDT bool // the test kernel was built without apple_wdt

	volunteerTold bool // a Volunteer was told this job is starting, so they are told when it is done

	cancel *jobCancel // a person's cancel, nil for a run no Mac's loop started
}

func (r *jobRun) ev(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	r.s.log.Printf("job %s (%s): %s", r.j.ID, r.j.Spec.Device, msg)
	r.s.updateJob(r.j, func(j *api.Job) { j.Events = append(j.Events, api.JobEvent{Time: r.s.now(), Msg: msg}) })
}

func (r *jobRun) state(st api.JobState) {
	r.s.updateJob(r.j, func(j *api.Job) { j.State = st })
}

// deviceLoop runs one device's jobs in order and tidies up after incidents.
func (s *Server) deviceLoop(v *dev) {
	tick := s.clock().NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-v.gone:
			return
		case <-v.stop:
			return
		case id := <-v.queue:
			j, err := s.store.job(id)
			if err != nil || j.State == api.JobDone {
				continue
			}
			// Its cancel is set before it is read again: cancelJob either
			// finds the cancel or has marked the job done by that read.
			ctx, cancel := context.WithCancel(s.ctx)
			c := &jobCancel{}
			s.mu.Lock()
			s.cancels[id] = func() { c.ask(s, v, id); cancel() }
			s.mu.Unlock()
			if j, err = s.store.job(id); err == nil && j.State != api.JobDone {
				c.hold(j)
				s.runJobAsked(ctx, v, j, c)
				jobMu.Lock()
				delete(jobEnded, j)
				jobMu.Unlock()
			}
			cancel()
			s.mu.Lock()
			delete(s.cancels, id)
			delete(s.cancelWhy, id)
			s.mu.Unlock()
		case <-tick.C():
			v.unpark()
			v.mu.Lock()
			// A Mac waiting for its Volunteer to accept changed terms takes
			// nothing from the lab, this clean-up as root included.
			// Nor while lab agent-update holds it, whose restart could cut
			// it; and one under way keeps lab agent-update off (cleaning).
			// One whose result labd stopped waiting for may still run there:
			// it holds cleaning until the agent says it ended (heartbeat).
			need := !v.waitingForOmarchyLocked() && !v.cleanupAway && (v.dirty || v.d.PendingCandidateJob != "") && !v.termsWait && v.updating == nil && v.aliveLocked() && (v.d.State == api.StateReady || v.d.State == api.StateNew)
			candJob := ""
			if need {
				candJob = v.d.PendingCandidateJob
			}
			if !v.cleanupAway {
				v.cleaning, v.cleanupCmd = need, ""
			}
			wait := cmp.Or(v.cleanupWait, 2*time.Minute)
			v.mu.Unlock()
			if need {
				var candErr, genErr, lastErr error
				candInFlight := false
				if candJob != "" {
					if d := v.snapshot(); d.Health.JobTag == "" && d.BootID != "" {
						var cres api.CandidateCleanupResult
						candErr = v.callNoteOn(s.ctx, d.BootID, api.CmdCandidateCleanup, candJob, api.CandidateCleanupArgs{}, wait, &cres, nil)
						lastErr = candErr
						if candErr == nil {
							for _, note := range cres.Notes {
								s.log.Printf("%s: candidate cleanup %s: %s", d.Name, candJob, note)
							}
							v.mu.Lock()
							if v.d.PendingCandidateJob == candJob {
								v.d.PendingCandidateJob = ""
								v.saveLocked()
							}
							v.cleanupCmd = ""
							v.mu.Unlock()
						} else {
							var candSaid agentError
							v.mu.Lock()
							candInFlight = !errors.As(candErr, &candSaid) && v.cleanupCmd != ""
							if !candInFlight {
								v.cleanupCmd = ""
							}
							v.mu.Unlock()
						}
					} else {
						candErr = errors.New("still on candidate boot")
					}
				}
				if !candInFlight {
					genErr = v.call(s.ctx, api.CmdCleanup, "", api.CleanupArgs{All: true}, wait, nil)
					lastErr = genErr
				}
				var said agentError
				v.mu.Lock()
				if lastErr == nil || errors.As(lastErr, &said) || v.cleanupCmd == "" {
					v.cleaning, v.cleanupCmd = false, ""
				} else {
					v.cleanupAway = true
				}
				clean := candErr == nil && genErr == nil && v.d.PendingCandidateJob == ""
				if clean {
					v.dirty = false
					if v.fleetAgent && v.liveLeaseLocked() != nil {
						v.publishLocked() // Fleet can now offer the one-shot restart.
					}
				}
				name := v.d.Name
				v.mu.Unlock()
				if clean {
					s.log.Printf("%s: removed leftover lab kernels", name)
				}
			}
		}
	}
}

// jobCancel is a cancel asked of the job a Mac's loop has taken. It is
// stored before cancelJob answers, on the copy of the job its run saves, so
// no later save of the run writes it away; and the run honours it where a
// stop would otherwise keep the job for the next labd.
type jobCancel struct {
	mu    sync.Mutex
	asked bool
	j     *api.Job // the run's copy, once it has one
}

// ask records the cancel, whatever the job's state: one already given its
// Mac may still be queued in the store, and a labd that ends before its next
// save must not run it again.
func (c *jobCancel) ask(s *Server, v *dev, id string) {
	c.mu.Lock()
	c.asked = true
	j := c.j
	c.mu.Unlock()
	mark := func(j *api.Job) {
		if j.State != api.JobDone {
			j.Canceled = true
		}
	}
	if j != nil {
		// The run's copy was read before: a Leave or another cancel may have
		// ended the job in the store since, and the copy must not reopen it.
		s.updateJobUnlessDone(j, mark)
	} else {
		s.updateJobByID(id, mark) // hold, which comes after, finds it asked
	}
}

// hold gives c the run's copy of the job, a cancel stored before included.
func (c *jobCancel) hold(j *api.Job) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.asked && j.State != api.JobDone {
		j.Canceled = true
	}
	c.asked = c.asked || j.Canceled
	c.j = j
}

func (c *jobCancel) wasAsked() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.asked
}

func (s *Server) runJob(ctx context.Context, v *dev, j *api.Job) { s.runJobAsked(ctx, v, j, nil) }

func (s *Server) runJobAsked(ctx context.Context, v *dev, j *api.Job, c *jobCancel) {
	r := &jobRun{s: s, v: v, j: j, boot: s.cfg.BootTimeout, cancel: c}
	if r.cancel.wasAsked() {
		// canceled before labd stopped, and the job kept then
		r.finish(api.OutcomeCanceled, "canceled before it started")
		return
	}
	// A job runs only on the enrollment it was submitted for: never on a Mac
	// that took the name later, nor, when labd didn't record which, on any.
	v.mu.Lock()
	enrollment := v.d.ID
	v.mu.Unlock()
	if j.DeviceID != enrollment {
		why := "it was submitted for an earlier enrollment of " + j.Spec.Device
		if j.DeviceID == "" {
			why = "it was queued before labd recorded which enrollment of a Mac a job is for"
		}
		r.finish(api.OutcomeCanceled, "not run: "+why+"; submit it again")
		return
	}
	if _, err := s.validatePayload(j.Spec, v.snapshot()); err != nil {
		r.finish(api.OutcomeInfra, "payload admission failed before device commands: "+err.Error())
		return
	}
	if err := validateRequiredWatchdog(j.Spec.Tests, v.snapshot()); err != nil {
		r.finish(api.OutcomeInfra, "stored job refused before device commands: "+err.Error())
		return
	}
	if why := r.withoutItsLease(); why != "" {
		r.finish(api.OutcomeCanceled, "not run: "+why)
		return
	}
	if r.park() {
		return
	}
	if err := s.beginJobRecoveryMode(ctx, v, j); err != nil {
		if r.kept() {
			return
		}
		// The Mac left the lab, or was forgotten, as the job started: its
		// row is gone and the job has no Mac to run on.
		if errors.Is(err, errForgotten) {
			r.finish(api.OutcomeCanceled, "not run: "+j.Spec.Device+" left the lab before the job started")
			return
		}
		if ctx.Err() != nil {
			r.finish(api.OutcomeCanceled, "canceled before device commands")
			return
		}
		r.finish(api.OutcomeInfra, "recovery mode admission failed before device commands: "+err.Error())
		return
	}
	if j.Spec.BootTimeoutSec > 0 {
		r.boot = time.Duration(j.Spec.BootTimeoutSec) * time.Second
	}

	if j.Spec.Mesa != nil {
		if _, err := s.validateMesa(j.Spec, v.snapshot()); err != nil {
			r.finish(api.OutcomeInfra, "stored Mesa job refused before device commands: "+err.Error())
			return
		}
		s.updateJob(j, func(j *api.Job) {
			j.Result.Mesa = &api.MesaResult{Mode: api.MesaStaged, Semantics: mesa.Semantics, Packages: append([]api.MesaPackage{}, j.Spec.Mesa.Packages...), Verdict: "INCOMPLETE"}
		})
	}

	// A source is built (or an identical earlier build reused) before the
	// Mac is needed, and not while jobs are drained: its preparation reads
	// the Mac's config, and the restart that follows would end the build.
	if j.Spec.Source != "" && j.Spec.Kernel == "" {
		for s.drained() {
			r.state(api.JobQueued)
			r.ev("%s", jobsDrained)
			err := v.waitFor(ctx, 0, func() bool { return !s.drained() })
			if r.kept() {
				return
			}
			if gone := v.goneReason(); gone != "" {
				r.finish(api.OutcomeCanceled, "canceled: "+gone)
				return
			}
			if err != nil {
				r.finish(api.OutcomeCanceled, "canceled while waiting for the drain to end")
				return
			}
		}
		if outcome, summary := r.build(ctx); outcome != "" {
			// Resolving the source, the Mac's config and the build all end
			// when labd stops: whatever they say then, the job was never sent.
			if r.kept() {
				return
			}
			if ctx.Err() != nil && outcome != api.OutcomeCanceled {
				outcome, summary = api.OutcomeCanceled, "canceled while preparing: "+summary
			}
			if why := v.leaving(); why != "" {
				outcome, summary = api.OutcomeCanceled, "canceled: "+why
			}
			r.finish(outcome, summary)
			return
		}
	}

	// Queued jobs wait for the Mac, including for a human to power cycle it,
	// and on a Volunteer's Mac for its Availability window, but not for one
	// that left the lab. A person's job waits for no Lease: the start rule is
	// asked at each turn, and one it refuses is ended (withoutItsLease). A
	// lease someone takes meanwhile sets the lab's own job aside instead (see
	// park). While jobs are drained, or a Hard reset is on its way, none is
	// sent.
	needs := needsFull(j.Spec)
	holdLocked := func() string {
		if v.d.State == api.StateLeft {
			return ""
		}
		if why := v.leaseHoldsBackLocked(ownerOf(j)); why != "" {
			return why
		}
		if !v.aliveLocked() || (v.d.State != api.StateReady && v.d.State != api.StateNew) {
			return fmt.Sprintf("waiting for %s to be ready (%s)", j.Spec.Device, v.d.State)
		}
		if v.waitingForOmarchyLocked() {
			return "waiting for Omarchy to check in"
		}
		if v.resetting {
			// it would cut the job's power
			return fmt.Sprintf("waiting: a Hard reset of %s is on its way", v.d.Name)
		}
		if v.proving {
			// its reset would cut the job
			return fmt.Sprintf("waiting: a Proving reset of %s is under way", v.d.Name)
		}
		if v.promoting {
			return fmt.Sprintf("waiting: a Promotion of %s is under way", v.d.Name)
		}
		if v.updating != nil {
			return fmt.Sprintf("waiting: %s's %s", v.d.Name, agentBeingUpdated)
		}
		if needs != "" && v.d.Limited && v.d.AccessLevel == api.AccessFull {
			// lab-agent, which knows nothing of the site, would run it.
			return fmt.Sprintf("%s is limited to Access level Qualification by its Volunteer, which allows no %s, until they remove the limit", v.d.Name, needs)
		}
		// The length is read each time: a check-in can turn the Volunteer's
		// Reboot warning on or off while the job waits.
		if why := v.windowHoldLocked(r.expectedLengthLocked()); why != "" {
			return why
		}
		if s.drained() {
			return jobsDrained
		}
		return ""
	}
	// wait returns true once nothing holds the job back, or false once it has ended.
	said := ""
	wait := func() bool {
		for {
			if why := r.withoutItsLease(); why != "" {
				r.finish(api.OutcomeCanceled, "not run: "+why)
				return false
			}
			if r.park() {
				return false
			}
			v.mu.Lock()
			why, live := holdLocked(), v.liveLeaseLocked()
			v.mu.Unlock()
			if why == "" {
				break
			}
			r.state(api.JobQueued) // a job built from source waits as queued, too
			if why != said {
				r.ev("%s", why)
				said = why
			}
			// A Lease taken or ended meanwhile has the start rule asked again.
			err := v.waitFor(ctx, 0, func() bool { return holdLocked() != why || v.liveLeaseLocked() != live })
			if r.kept() {
				return false
			}
			if v.leaving() != "" {
				break
			}
			if gone := v.goneReason(); gone != "" {
				r.finish(api.OutcomeCanceled, "canceled: "+gone)
				return false
			}
			if err != nil {
				r.finish(api.OutcomeCanceled, "canceled while waiting for the device")
				return false
			}
		}
		if why := v.leaving(); why != "" {
			r.finish(api.OutcomeCanceled, "canceled: "+why)
			return false
		}

		if _, err := s.validatePayload(j.Spec, v.snapshot()); err != nil {
			r.finish(api.OutcomeInfra, "payload admission failed before device commands: "+err.Error())
			return false
		}
		if err := validateRequiredWatchdog(j.Spec.Tests, v.snapshot()); err != nil {
			r.finish(api.OutcomeInfra, "job refused before device commands: "+err.Error())
			return false
		}
		if j.Spec.Mesa != nil {
			if _, err := s.validateMesa(j.Spec, v.snapshot()); err != nil {
				r.finish(api.OutcomeInfra, "Mesa admission changed before device commands: "+err.Error())
				return false
			}
		}
		if why := r.withoutItsLease(); why != "" {
			r.finish(api.OutcomeCanceled, "not run: "+why)
			return false
		}
		return true
	}
	// A job that starts under its person's own Lease runs under it: the
	// Lease lasts until the job ends, and labd never queues the job again.
	under := false
	for sent := false; !sent; {
		if !wait() {
			return
		}
		v.mu.Lock()
		hook := v.beforeSend
		v.mu.Unlock()
		if hook != nil {
			hook()
		}
		// What the wait found is asked again in the step that gives the job
		// the Mac: a Pause, a Limit, a Lease, a drain or a Hard reset that
		// came since sends it back to waiting, and a Lease of its person's
		// that ended since ends it.
		who := s.actorOfJob(j)
		v.mu.Lock()
		lost := s.mayLocked(who, v, toStartJob(j))
		if lost == nil && holdLocked() == "" && s.sendJob() {
			if l := v.liveLeaseLocked(); l != nil && leaseCovers(l, ownerOf(j)) {
				held := *l
				held.Job = j.ID
				v.d.Lease, under = &held, true
			}
			v.d.ActiveJob = j.ID
			v.setStateLocked(api.StateBusy, "job "+j.ID)
			sent = true
		}
		v.mu.Unlock()
		if lost != nil {
			r.finish(api.OutcomeCanceled, "not run: "+lost.Error())
			return
		}
	}
	// Staging in the store before the Mac's first command: a labd that ends
	// from here on does not queue the job again.
	s.updateJob(j, func(j *api.Job) { j.State, j.UnderLease = api.JobStaging, j.UnderLease || under })
	r.started = s.now()
	r.tellVolunteerJobStarting()
	if r.serialEnabled() {
		r.serial0 = s.serialOffset(v.d.Name)
	}
	defer func() {
		if r.serialEnabled() {
			s.copySerial(v.d.Name, r.serial0, j.ID)
		}
		// The Lease a Compare took ends before the Mac is free: nobody sees
		// it ready under that Lease. Its job is still the Mac's, so the end
		// cancels nothing of it.
		if c := j.Spec.Compare; c != nil && c.LeaseTaken {
			if err := s.releaseLease(v, s.submitter(j), compareHolder, false, ""); err != nil {
				s.log.Printf("job %s: the Lease it took: %v", j.ID, err)
			}
		}
		if p := j.Spec.Performance; p != nil && p.LeaseTaken {
			if err := s.releaseLease(v, s.submitter(j), perfHolder, false, ""); err != nil {
				s.log.Printf("job %s: the Lease it took: %v", j.ID, err)
			}
		}
		// The job stops counting for a drain in the step that frees the
		// Mac, as it started counting in the one that gave it the Mac.
		v.mu.Lock()
		s.endJob()
		v.d.ActiveJob, v.siteCut = "", siteCut{}
		if v.d.State == api.StateBusy || v.d.State == api.StateRecovering {
			v.setStateLocked(v.idleStateLocked(), "")
		}
		v.sendOwedDoneLocked()
		v.saveLocked()
		freed := v.afterFree
		v.mu.Unlock()
		if freed != nil {
			freed()
		}
		s.lapse(v) // a Lease extended for this job ends with it
		s.perfKick()
	}()

	// A Mac still on a lab entry (an earlier job's restore failed or was cut
	// short) goes back to its known-good kernel before this job cleans up any
	// pending candidate or stages anything.
	taggedAtStart := false
	if tag := v.snapshot().Health.JobTag; tag != "" {
		taggedAtStart = true
		r.ev("%s is still on lab entry %s; restoring its known-good kernel first", j.Spec.Device, tag)
		if _, err := r.rebootToKnownGood(ctx); err != nil {
			r.finish(api.OutcomeInfra, "could not restore the known-good kernel before the job: "+err.Error())
			return
		}
	}
	v.mu.Lock()
	priorCandJob := v.d.PendingCandidateJob
	v.mu.Unlock()
	if priorCandJob != "" {
		d := v.snapshot()
		if d.Health.JobTag != "" || d.BootID == "" {
			r.finish(api.OutcomeInfra, "prior candidate "+priorCandJob+" is still pending cleanup and the Mac is not on its known-good boot")
			return
		}
		var cres api.CandidateCleanupResult
		if err := v.callNoteOn(ctx, d.BootID, api.CmdCandidateCleanup, priorCandJob, api.CandidateCleanupArgs{}, 5*time.Minute, &cres, nil); err == nil {
			for _, note := range cres.Notes {
				r.ev("removing prior candidate %s: %s", priorCandJob, note)
			}
			v.mu.Lock()
			if v.d.PendingCandidateJob == priorCandJob {
				v.d.PendingCandidateJob = ""
				v.saveLocked()
			}
			v.mu.Unlock()
		} else {
			r.ev("removing prior candidate %s: %v", priorCandJob, err)
			r.finish(api.OutcomeInfra, "could not clean up prior candidate "+priorCandJob+" before the job: "+err.Error())
			return
		}
	}
	// Remove whatever earlier jobs left staged, every time: the agent's preflight
	// counts staged test kernels as free space, and labd's dirty flag doesn't
	// survive a restart. Cleanup is cheap when there's nothing to do.
	if err := v.call(ctx, api.CmdCleanup, "", api.CleanupArgs{All: true}, 2*time.Minute, nil); err == nil {
		v.mu.Lock()
		if v.d.PendingCandidateJob == "" {
			v.dirty = false
		}
		v.mu.Unlock()
	} else if taggedAtStart {
		r.finish(api.OutcomeInfra, "could not restore the known-good kernel before the job: cleanup: "+err.Error())
		return
	} else {
		r.ev("cleanup before the job failed: %v", err)
		r.preCleanupFailed = true
		v.mu.Lock()
		v.dirty = true
		v.mu.Unlock()
	}

	outcome, summary := r.execute(ctx)
	if ctx.Err() != nil && outcome != api.OutcomeCanceled {
		outcome, summary = r.canceledAfter(outcome, summary)
	}
	// What the Mac's Volunteer took away on the site stops the job as a
	// closing window does: incomplete, restored, and queued again.
	if cut := v.siteCutOf(j.ID); cut != "" && outcome == api.OutcomeCanceled {
		outcome, summary = api.OutcomeIncomplete, "stopped: "+cut
	}
	left := v.leaving()
	if left != "" {
		// Canceled whatever was seen: the agent stopping reads as the Mac
		// going down, which the job can't tell from the kernel's doing.
		outcome, summary = api.OutcomeCanceled, "canceled: "+left
	}
	// A Mac that left the lab mid-job leaves nothing to restore, and the job
	// is not a failure: it is cut short, as when a window closes.
	gone := v.goneReason()
	if gone != "" {
		outcome, summary = api.OutcomeIncomplete, "the Mac left the lab: "+gone
	}

	// Always put the Mac back on its known-good kernel, even after a cancel,
	// unless it is leaving the lab: its agent is stopping, so a restore would
	// only time out and walk the recovery ladder.
	// On a Mac with no hard reset, restore may wait out the agent's watchdog.
	rctx, cancel := s.withTimeout(s.ctx, 3*r.boot+5*time.Minute+r.watchdogAllowance())
	defer cancel()
	switch {
	case gone != "":
		// nothing to put back: lab-agent returned the Mac to its own system as it left
	case left != "":
		r.ev("not restoring the known-good kernel: %s", left)
		summary += "; not restored: lab-agent uninstall clears the lab's one-shot and staged kernels"
	case r.skipRestore:
		// candidate_stage was refused without mutating the Mac; do not send generic cleanup
	case v.snapshot().State != api.StateNeedsHands:
		restoreErr := r.restore(rctx)
		if restoreErr != nil {
			r.ev("restore: %v", restoreErr)
			if outcome == api.OutcomePass || r.candidateBootLoader {
				outcome = api.OutcomeInfra
			}
			summary += "; restore failed: " + restoreErr.Error()
		}
		if r.candidateCleanupPending {
			if d := v.snapshot(); d.Health.JobTag == "" && d.BootID != "" && d.State != api.StateNeedsHands {
				var cres api.CandidateCleanupResult
				if err := v.callNoteOn(rctx, d.BootID, api.CmdCandidateCleanup, j.ID, api.CandidateCleanupArgs{}, 5*time.Minute, &cres, nil); err != nil {
					r.ev("removing the candidate: %v", err)
					if outcome == api.OutcomePass || r.candidateBootLoader {
						outcome = api.OutcomeInfra
					}
					if !r.bootLoaderRestoreFailed {
						if r.candidateBootLoader {
							summary += "; restoring the boot loader failed: " + err.Error()
						} else {
							summary += "; removing the candidate failed: " + err.Error()
						}
					}
				} else {
					for _, note := range cres.Notes {
						r.ev("removing the candidate: %s", note)
					}
					r.candidateCleanupPending = false
					r.candidateBootLoader = false
					v.mu.Lock()
					if v.d.PendingCandidateJob == j.ID {
						v.d.PendingCandidateJob = ""
						v.saveLocked()
					}
					if restoreErr == nil && v.d.PendingCandidateJob == "" && !r.preCleanupFailed {
						v.dirty = false
					}
					v.mu.Unlock()
				}
			}
			if r.candidateCleanupPending {
				v.mu.Lock()
				v.dirty = true
				v.d.PendingCandidateJob = j.ID
				v.saveLocked()
				v.mu.Unlock()
			}
		}
	default:
		if r.candidateCleanupPending {
			v.mu.Lock()
			v.dirty = true
			v.d.PendingCandidateJob = j.ID
			v.saveLocked()
			v.mu.Unlock()
		}
		d := v.snapshot()
		who := "needs a human power cycle"
		if d.IsVolunteer() {
			// Maintainers can't; the Volunteer was asked on the Mac's own topic.
			who = "is waiting for its Volunteer to reset it"
		}
		summary += ". " + d.Name + " " + who + "; the lab cleans up the staged kernel when it is back"
	}
	var retiredDuringFinalize bool
	outcome, summary, retiredDuringFinalize = r.finalizeBaseline(outcome, summary)
	if retiredDuringFinalize && gone == "" {
		gone = cmp.Or(v.goneReason(), "the Mac left the lab")
	}
	becameReference := r.omtRef != nil && r.promoteOMT(outcome)
	r.publishRun(becameReference)
	if r.noAppleWDT {
		summary += "; " + noAppleWDTNote
	}
	at := s.now()
	if r.ir != nil {
		// the evidence copy carries the final record, and can still fail the job
		outcome, summary = r.ir.seal(outcome, summary, at)
	}
	// For an incomplete job, queue the replacement before finishAt marks this
	// attempt JobDone so queueFirstBaseline's unfinished scan always observes
	// either this job or its replacement.
	r.markLeasedOver()
	if outcome == api.OutcomeIncomplete && gone == "" {
		r.retry()
	}
	// Record FirstBaseline before marking the job done so queueFirstBaseline's
	// unfinished-job scan followed by a needsFirstBaselineLocked() check can
	// never miss both the job and its recorded outcome.
	if j.Spec.Baseline && gone == "" {
		s.firstBaselineEnded(v, j.ID, outcome)
	}
	r.finishAt(outcome, summary, at)
}

// jobsDrained is why a job is not sent while jobs are drained.
const jobsDrained = "jobs are drained for a Deploy or a Maintenance run: it is sent once that is over"

// windowCut is the outcome of a job the Mac's Availability window closing
// (its end, or the Volunteer's Pause) cut short, what: incomplete, not failed.
// lab-agent stopped it by itself.
func windowCut(what string) (string, string) {
	return api.OutcomeIncomplete, "the Mac's Availability window closed " + what
}

// markLeasedOver says the job ran under a Lease when one was taken over it
// while it ran: its holder, not labd, decides whether it runs again.
func (r *jobRun) markLeasedOver() {
	r.v.mu.Lock()
	over := r.v.leasedOver == r.j.ID
	if over {
		r.v.leasedOver = ""
	}
	r.v.mu.Unlock()
	if over && !r.j.UnderLease {
		r.s.updateJob(r.j, func(j *api.Job) { j.UnderLease = true })
	}
}

// retry queues an incomplete job again as a new job; like any job on a
// Volunteer's Mac, it waits for a window it fits in. labd's own omarchy-m-test
// refreshes aren't retried: the next one is due anyway.
func (r *jobRun) retry() {
	if r.j.Spec.MacOS != nil {
		r.ev("not retried: the Mac's macOS run is queued again at its next slot")
		return
	}
	if r.j.Spec.Holder == omtHolder {
		return
	}
	if r.j.Spec.Performance != nil && !r.j.UnderLease {
		// what it did not measure is still missing, and queued again at the
		// Mac's next slot
		r.ev("not retried: the lab queues what is missing at the Mac's next slot")
		return
	}
	if r.j.UnderLease {
		// Its holder decides what runs under a Lease, and without one the
		// job could not run again anyway.
		r.ev("not retried: it ran under a Lease")
		return
	}
	spec := r.j.Spec
	if spec.Source != "" && spec.Kernel != "" {
		// the kernel is built: the retry boots it again
		spec.Source, spec.Config = "", ""
	}
	j, _, err := r.s.submit(r.s.actorOfJob(r.j), spec, r.j.ID)
	if err != nil {
		r.ev("not retried: %v", err)
		return
	}
	r.v.firstBaselineMoved(r.j.ID, j.ID)
	r.ev("retried in a later window as job %s", j.ID)
}

// canceledAfter is the outcome of a job canceled while it ran, given what
// execute made of it. A kernel failure seen before the cancel (a panic, a
// reboot or hang during a test, a test that failed by itself) is the
// kernel's whatever came next: it stays the outcome, with the cancel in the
// summary, so lab gate counts it and a retry's pass doesn't read as clean.
// Anything else, tests the cancel cut short among it, is the cancel's.
func (r *jobRun) canceledAfter(outcome, summary string) (string, string) {
	if r.bootLoaderRestoreFailed {
		r.ev("canceled, but candidate cleanup/boot-loader restore failed (%s): that stays the outcome", outcome)
		return outcome, summary
	}
	kernel := gateResult(outcome) == api.GateFail
	if outcome == api.OutcomeTestsFailed && r.failedOwn == 0 {
		kernel = false // only tests the cancel cut short failed
	}
	if kernel {
		r.ev("canceled after the kernel failed (%s): that stays the outcome", outcome)
		return outcome, summary + "; then the job was canceled"
	}
	return api.OutcomeCanceled, "canceled: " + summary
}

func (r *jobRun) finish(outcome, summary string) { r.finishAt(outcome, summary, r.s.now()) }

// stopping is whether labd is stopping. A job not yet sent to its Mac is
// then left as it is in the store, for the next labd to queue again.
func (s *Server) stopping() bool { return s.ctx.Err() != nil }

// kept is whether the job, not yet sent to its Mac, is left unfinished in
// the store for the next labd to queue again, as it is when labd stops:
// the stop cut short its preparation or its wait, not the job.
// A cancel asked before is honoured instead: the job ends canceled.
func (r *jobRun) kept() bool { return r.s.stopping() && !r.cancel.wasAsked() }

func (r *jobRun) finishAt(outcome, summary string, at time.Time) {
	// The Mac's authority over the job ends before anyone can see the job
	// done: no more fetching its artifacts or adding its files.
	if r.v != nil {
		r.v.endJobLocked(r.j.ID)
		r.s.forgetCoreCounts(r.v)
	}
	if why := r.s.canceledWhy(r.j.ID); why != "" && outcome == api.OutcomeCanceled {
		summary += " (" + why + ")"
	}
	r.s.updateJob(r.j, func(j *api.Job) {
		j.State, j.Outcome, j.Summary = api.JobDone, outcome, summary
		if j.Result.Mesa != nil && outcome != api.OutcomePass {
			j.Result.Mesa.Verdict = "FAIL"
			if outcome == api.OutcomeCanceled {
				j.Result.Mesa.Verdict = "INCOMPLETE"
			}
		}
		j.Events = append(j.Events, api.JobEvent{Time: at, Msg: "done: " + outcome + ": " + summary})
	})
	// A pre-command OutcomeInfra failure finishes without calling firstBaselineEnded,
	// and an OutcomeIncomplete whose retry() was refused leaves FirstBaseline.Job
	// pointing at this finished job with no outcome. Release it (with an infra
	// retry cap) so a later clean check-in can retry instead of stranding arrival.
	if r.v != nil && r.j.Spec.Baseline {
		r.s.releaseFirstBaselineOnFinish(r.v, r.j.ID, outcome)
	}
	r.s.log.Printf("job %s done: %s: %s", r.j.ID, outcome, summary)
	if r.v != nil {
		r.s.configuration(r.v)
	}
	r.tellVolunteerJobDone(outcome)
	if outcome != api.OutcomePass && outcome != api.OutcomeCanceled && outcome != api.OutcomeIncomplete {
		r.s.notify(Notification{Device: r.j.Spec.Device, Title: fmt.Sprintf("job %s on %s: %s", r.j.ID, r.j.Spec.Device, outcome), Body: summary, Priority: "low"})
	}
}

func (r *jobRun) execute(ctx context.Context) (string, string) {
	v, j := r.v, r.j
	if j.Spec.MacOS != nil {
		return r.macOSRun(ctx)
	}
	if j.Spec.Compare != nil {
		return r.compare(ctx)
	}
	if j.Spec.Performance != nil {
		return r.performance(ctx)
	}

	if j.Spec.InstalledManifest != "" {
		ir, err := r.newInstalled()
		if err != nil {
			return api.OutcomeInfra, "installed job: " + err.Error()
		}
		r.ir = ir
		r.ev("installed %s: manifest %s, installer entry %s", ir.c.release, short(ir.c.manSHA), short(ir.c.entrySHA))
		// identity-before runs on whatever boot is current; it is not one of the job's tests
		r.state(api.JobTesting)
		tr := r.runTest(ctx, ir.test(installed.PhaseBefore))
		reason := ir.identity(installed.PhaseBefore, &tr)
		ir.res.Before = &tr
		r.s.updateJob(j, func(j *api.Job) { j.Result.Installed = &ir.res })
		if reason != "" {
			return api.OutcomeTestsFailed, "installed state does not match the frozen expectation before boot: " + reason
		}
	}

	if j.Spec.Baseline {
		if o, why := r.rerecordKnownGood(ctx); o != "" {
			return o, why
		}
	}

	r.state(api.JobStaging)
	what := "current kernel"
	if j.Spec.Kernel != "" {
		what = "kernel " + short(j.Spec.Kernel)
	}
	if r.ir != nil {
		what = "installed " + r.ir.c.man.Kernel.Release + " through the installer's entry"
	}
	r.ev("staging %s", what)
	d := v.snapshot()
	args := api.StageArgs{Artifact: j.Spec.Kernel, Cmdline: j.Spec.Cmdline, Serial: r.serialEnabled(),
		CmdlineBase: j.Spec.CmdlineBase, CmdlineStrip: j.Spec.CmdlineStrip, Verbose: j.Spec.VerboseBoot,
		BootTimeoutSec: int(r.boot / time.Second)}
	if r.ir != nil {
		args = api.StageArgs{Serial: r.serialEnabled(), Installed: r.ir.stageArgs()}
	}
	args.WatchdogOpenTimeoutSec = int(r.s.cfg.WatchdogOpenTimeout / time.Second)
	sr, outcome, why := r.stage(ctx, args)
	if outcome != "" {
		return outcome, why
	}
	v.mu.Lock()
	v.dirty = true
	v.mu.Unlock()
	r.ev("staged %s as boot entry %s", sr.KernelRelease, sr.Entry)
	if sr.Cmdline != "" {
		r.ev("cmdline: %s", sr.Cmdline)
	}
	if sr.NoAppleWDT {
		r.noAppleWDT = true
		r.ev("warning: %s", noAppleWDTNote)
	}

	r.state(api.JobBooting)
	oldBoot := v.snapshot().BootID
	t0 := r.s.now()
	r.armedBoot, r.armedAt = oldBoot, t0
	arm := api.BootOnceArgs{Entry: sr.Entry, BootTimeoutSec: int(r.boot / time.Second), JobSec: int(r.labBootJob() / time.Second)}
	if j.Spec.Crash == "" {
		arm.Tests = r.tests()
	}
	armTimeout := 2 * time.Minute
	if w := r.rebootWarning(); w > 0 {
		arm.RebootWarningSec = int(w / time.Second)
		armTimeout += w
	}
	if err := v.call(ctx, api.CmdBootOnce, j.ID, arm, armTimeout, nil); errors.Is(err, errWindowClosed) {
		r.armedBoot = "" // nothing was armed: there is no reboot for restore to wait for
		return windowCut("before the Lab boot (" + err.Error() + ")")
	} else if errors.Is(err, errAccessLevel) {
		r.armedBoot = ""
		return accessCut("before the Lab boot (" + err.Error() + ")")
	} else if err != nil {
		// No reboot is coming for restore to wait for: lab-agent says the arm
		// failed, and cancels the one-shot when it does; or labd gave up on it
		// (a timeout, a lost Mac), and answers its result, if it comes, as
		// forgotten, which has lab-agent cancel the one-shot instead of
		// rebooting. A cancel can race the result labd took, so after one,
		// restore still waits.
		if ctx.Err() == nil {
			r.armedBoot = ""
		}
		return api.OutcomeInfra, "arming the one-shot boot failed: " + err.Error()
	}
	if arm.RebootWarningSec > 0 {
		// the boot's clocks start once armed, not when the Volunteer's warning did
		t0 = r.s.now()
		r.armedAt = t0
	}
	r.ev("one-shot armed, rebooting into %s", sr.Entry)
	// A Mac that is going down stops talking within seconds. Only one still
	// checking in well after the reboot request never went down at all.
	steps, ok, neverLeft, err := v.waitBack(ctx, oldBoot, t0, t0.Add(r.s.cfg.RebootGrace), r.boot, r.selfRecovery())
	r.addRecovery(steps)
	if err != nil {
		return api.OutcomeCanceled, "canceled while booting"
	}
	// The arm was acked, but the Mac stayed up on the boot it armed:
	// lab-agent's re-arm before the reboot, or the reboot itself, failed.
	// The test kernel never ran, so that is the lab's failure, not its;
	// unless the ladder's reboot ran it after all (a one-shot left armed)
	// and a kernel failed since.
	const neverRebooted = "the Mac never rebooted into the test kernel after its one-shot was armed: lab-agent's re-arm before the reboot, or the reboot itself, failed"
	// A fatal line from the boot the Mac stayed up on is not the test kernel's.
	armEvents := v.eventsSinceBoot(t0, oldBoot)
	never := neverLeft && !kernelFailed(armEvents)
	if !ok {
		if never {
			return api.OutcomeInfra, neverRebooted
		}
		o, cause := r.classify(armEvents, steps)
		return o, cause
	}
	d = v.snapshot()
	if d.Health.JobTag != j.ID && never {
		return api.OutcomeInfra, neverRebooted
	}
	if d.Health.JobTag != j.ID {
		o, cause := r.classify(armEvents, steps)
		r.s.updateJob(j, func(j *api.Job) { j.Result.FellBack = true })
		r.ev("came back on %s instead of the test entry: %s", d.Kernel, cause)
		if lost := r.collectLost(ctx); lost.Deadline == api.DeadlineWindowClosed {
			return windowCut("during the Lab boot of " + sr.KernelRelease + ", which went back to " + d.Kernel + " before it reached labd")
		} else if lost.Deadline == api.DeadlineAccessLowered {
			return accessCut("during the Lab boot of " + sr.KernelRelease + ", which went back to " + d.Kernel + " before it reached labd")
		} else if lost.Deadline != "" {
			return api.OutcomeLostContact, fmt.Sprintf("%s booted but never reached labd; its %s deadline rebooted the Mac to %s",
				sr.KernelRelease, lost.Deadline, d.Kernel)
		}
		if j.Spec.Baseline {
			return api.OutcomeInfra, "the one-shot did not select the lab entry (check the lab's hook in custom.cfg, the lines under \"# maclab: one-shot hook\"): " + cause
		}
		if o == api.OutcomeBootFailed {
			cause = "test kernel did not come up; the Mac fell back to " + d.Kernel + ". " + cause
		}
		return o, cause
	}
	r.bootID, r.bootedAt = d.BootID, r.s.now()
	r.booted = d.Kernel
	secs := r.s.since(t0).Seconds()
	r.s.updateJob(j, func(j *api.Job) {
		j.Result.Booted, j.Result.BootKernel, j.Result.BootSeconds, j.Result.BootCmdline = true, d.Kernel, secs, d.Cmdline
	})
	r.ev("booted %s in %.0fs", d.Kernel, secs)
	r.capture("after-boot")

	if j.Spec.Crash != "" {
		return r.crashTest(ctx)
	}

	if j.Spec.Mesa != nil {
		var mr api.MesaStageResult
		args := api.MesaStageArgs{Spec: *j.Spec.Mesa, BootID: r.bootID, Kernel: d.Kernel, CmdlineSHA256: mesa.Sum([]byte(d.Cmdline + "\n"))}
		if err := v.call(ctx, api.CmdMesaStage, j.ID, args, 4*time.Minute, &mr); err != nil {
			return api.OutcomeStageFailed, "staged Mesa: " + err.Error()
		}
		if !reSHA.MatchString(mr.ManifestSHA256) {
			return api.OutcomeInfra, "Mesa stage returned no manifest pin"
		}
		r.mesaManifest = mr.ManifestSHA256
		r.ev("staged Mesa packages in job-owned prefix; installed desktop unchanged")
	}
	r.state(api.JobTesting)
	failed := 0
	tests := r.tests()
	for _, t := range tests {
		if _, err := r.s.validatePayload(api.JobSpec{Tests: []api.TestSpec{t}}, v.snapshot()); err != nil {
			return api.OutcomeInfra, "payload admission failed before test: " + err.Error()
		}
		if err := validateRequiredWatchdog([]api.TestSpec{t}, v.snapshot()); err != nil {
			return api.OutcomeInfra, "test refused before execution: " + err.Error()
		}
		if n := realSleepNote(v.snapshot(), t, v.noHardReset() == ""); n != "" {
			r.ev("warning: %s", n)
		}
		r.ev("test %s: running", t.Name)
		var tr api.TestResult
		// On the Lab boot labd judged, which may have gone down since: a test
		// that runs on the boot after it would pass the known-good kernel.
		r.testStarted, r.testLimit = r.s.now(), r.testTimeout(t)
		err := v.callNoteOn(ctx, r.bootID, api.CmdRunTest, j.ID, t, r.testTimeout(t), &tr, func(n string) { r.ev("%s", n) })
		if errors.Is(err, errDeviceLost) {
			return r.lostDuringTest(ctx, t.Name)
		}
		if errors.Is(err, errWindowClosed) {
			return windowCut("before test " + t.Name + " (" + err.Error() + ")")
		}
		if errors.Is(err, errAccessLevel) {
			return accessCut("during test " + t.Name + " (" + err.Error() + ")")
		}
		cut := err != nil && ctx.Err() != nil // by a cancel
		if err != nil {
			tr = api.TestResult{Name: t.Name, ExitCode: -1, Error: err.Error()}
		}
		if cut {
			tr.Error = "the job was canceled during this test"
			if t.GuardsBoot() {
				tr.Boot, r.cutScript = r.putBackCut(ctx, v, t.Name)
			}
		}
		if t.Builtin == omtTest && err == nil {
			r.omtResult(t.Name, &tr)
		}
		if r.ir != nil && err == nil {
			switch t.Name {
			case installed.TestName(installed.PhaseBooted):
				r.ir.identity(installed.PhaseBooted, &tr)
			case installed.TestName(installed.PhaseAfter):
				r.ir.identity(installed.PhaseAfter, &tr)
			}
			r.s.updateJob(j, func(j *api.Job) { j.Result.Installed = &r.ir.res })
		}
		if t.Builtin == "mesa-provider" {
			if why := r.acceptMesa(&tr); why != "" {
				tr.Passed = false
				tr.Error = why
				tr.ExitCode = -1
			}
			r.s.updateJob(j, func(j *api.Job) {
				if tr.Mesa != nil {
					j.Result.Mesa = tr.Mesa
				}
			})
		}
		if !tr.Passed {
			failed++
			if !cut {
				r.failedOwn++
			}
		}
		r.s.updateJob(j, func(j *api.Job) { j.Result.Tests = append(j.Result.Tests, tr) })
		r.ev("test %s: %s", t.Name, testVerdict(tr))
		if tr.Boot != "" {
			r.ev("test %s: %s", t.Name, tr.Boot)
		}
		if j.Spec.Mesa != nil && t.Builtin == "boot-health" && !tr.Passed {
			r.ev("boot-health did not pass; remaining Mesa GPU suites/tests were not run")
			break
		}
	}
	nTests := len(tests)
	r.capture("after-tests")
	r.state(api.JobCollecting)
	// From the Lab boot labd judged: the boot after it would read as the test
	// kernel's logs and health, and pass it. Losing it here, to a new boot or
	// to silence, is losing it as during a test.
	files, collectErr := r.collectIntoOn(ctx, r.bootID, "0", "")
	if errors.Is(collectErr, errDeviceLost) || v.snapshot().BootID != r.bootID {
		return r.lostDuringTest(ctx, "")
	}
	if b, err := os.ReadFile(filepath.Join(r.s.jobDir(j.ID), "boot0", "systemd-analyze.txt")); err == nil {
		if first, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n"); first != "" {
			r.ev("systemd-analyze: %s", first)
		}
	}
	var newLines []string
	var dmesgFatal []string
	var logsErr error
	if r.ir != nil {
		// an installed job is judged on its kernel log: without it, it can't pass
		if kern, warn, err := kernelLogs(r.s.jobDir(j.ID), "boot0", files, collectErr); err != nil {
			logsErr = err
			r.ir.fail("kernel log: %v", err)
		} else {
			dc := r.ir.dmesg(warn)
			newLines = dc.NewLines
			for _, h := range dc.FatalHits {
				dmesgFatal = append(dmesgFatal, h.Kind+": "+h.Line)
			}
			// the warning filter goes by priority; a fatal event logged lower
			// must still fail the job, so the full kernel log is checked too
			for _, h := range installed.FatalHits(string(kern)) {
				r.ir.res.KernelLogFatal = append(r.ir.res.KernelLogFatal, h.Kind+": "+h.Line)
				dmesgFatal = append(dmesgFatal, "kernel.txt "+h.Kind+": "+h.Line)
			}
		}
		r.s.updateJob(j, func(j *api.Job) { j.Result.Installed = &r.ir.res })
	}
	for _, f := range files {
		if strings.HasSuffix(f, "/dmesg-errors.txt") && r.ir == nil {
			if j.Spec.Baseline {
				if _, warn, err := kernelLogs(r.s.jobDir(j.ID), path.Dir(f), files, collectErr); err != nil {
					r.ev("kernel error baseline not updated: %v", err)
				} else {
					r.dmesgBaseline, r.hasDmesgBaseline = warn, true
				}
			} else if got, err := os.ReadFile(filepath.Join(r.s.jobDir(j.ID), f)); err == nil {
				if base, err := os.ReadFile(r.s.baselinePath(d.Name)); err == nil {
					newLines = detect.NewLines(string(base), string(got))
				}
			}
		}
	}
	events := v.eventsSince(r.started)
	var fatal []api.KernelEvent
	for _, e := range events {
		if e.BootID == r.bootID && detect.Fatal(e.Kind) {
			fatal = append(fatal, e)
		}
	}
	r.s.updateJob(j, func(j *api.Job) {
		j.Result.NewErrorLines = newLines
		j.Result.KernelEvents = events
	})
	health := v.snapshot().Health

	switch {
	case logsErr != nil:
		return api.OutcomeInfra, fmt.Sprintf("booted %s, but its kernel log is missing, so the installed run can't be judged: %v", d.Kernel, logsErr)
	case failed > 0:
		return api.OutcomeTestsFailed, fmt.Sprintf("booted %s; %d of %d tests failed", d.Kernel, failed, nTests)
	case len(dmesgFatal) > 0:
		return api.OutcomeUnhealthy, fmt.Sprintf("booted %s but its kernel errors include %s", d.Kernel, dmesgFatal[0])
	case len(fatal) > 0:
		return api.OutcomeUnhealthy, fmt.Sprintf("booted %s but the kernel logged %s: %s", d.Kernel, fatal[0].Kind, fatal[0].Line)
	case health.SystemState != "running" && health.SystemState != "degraded":
		return api.OutcomeUnhealthy, fmt.Sprintf("booted %s but systemd is %q", d.Kernel, health.SystemState)
	}
	sum := fmt.Sprintf("booted %s in %.0fs, %d tests passed", d.Kernel, secs, nTests)
	if r.ir != nil {
		sum += fmt.Sprintf(", identity %s/%s/%s, omt %s, kernel errors %s", r.ir.res.Verdicts[installed.PhaseBefore],
			r.ir.res.Verdicts[installed.PhaseBooted], r.ir.res.Verdicts[installed.PhaseAfter], r.ir.res.OMT, r.ir.res.Dmesg)
	}
	if len(newLines) > 0 {
		sum += fmt.Sprintf(", %d new kernel warning/error lines vs baseline", len(newLines))
	}
	return api.OutcomePass, sum
}

// stageBackoff is the pause before each further staging attempt.
var stageBackoff = []time.Duration{30 * time.Second, 2 * time.Minute}

// stage stages the job's kernel, or says why it couldn't. A failure may be a
// passing lab problem (a dropped download, a held ESP lock, leftovers filling
// the ESP), so it tries again after a pause, once the agent has removed what
// the failed attempt left half staged. That needs the attempt to be over: the
// agent answered with an error, or the Mac rebooted under it. After labd's
// timeout, or with the Mac quiet on the same boot, the agent may still be
// staging, and a cleanup and a second attempt would race it over the job's
// files, modules and boot entry; the job fails instead. The same error twice
// in a row looks permanent (a broken package, a refused cmdline) and ends it
// early.
func (r *jobRun) stage(ctx context.Context, args api.StageArgs) (sr api.StageResult, outcome, why string) {
	attempts := len(stageBackoff) + 1
	how := fmt.Sprintf(". Retry with `lab retry %s`", r.j.ID)
	last := ""
	for n := 1; ; n++ {
		sr = api.StageResult{}
		boot := r.v.snapshot().BootID
		err := r.v.call(ctx, api.CmdStage, r.j.ID, args, r.s.cfg.StageTimeout, &sr)
		if err == nil {
			return sr, "", ""
		}
		if ctx.Err() != nil {
			return sr, api.OutcomeStageFailed, "staging failed: " + err.Error()
		}
		if errors.Is(err, errWindowClosed) {
			outcome, why := windowCut("while staging (" + err.Error() + ")")
			return sr, outcome, why
		}
		if errors.Is(err, errDeviceLost) && r.v.windowClosed() {
			// Out of reach as its window closed: lab-agent stops staging by itself.
			outcome, why := windowCut("while staging, with the Mac out of reach")
			return sr, outcome, why
		}
		reason := strings.TrimPrefix(err.Error(), api.CmdStage+": ")
		if !errors.Is(err, errAgentRefused) && r.v.snapshot().BootID == boot {
			return sr, api.OutcomeStageFailed, "staging failed: " + reason + " (not tried again: the Mac may still be staging it)" + how
		}
		r.ev("staging attempt %d of %d failed: %s", n, attempts, reason)
		if errText(reason) == last {
			return sr, api.OutcomeStageFailed, "couldn't stage: " + reason + " (the same error twice: looks permanent, not retrying)" + how
		}
		if n == attempts {
			return sr, api.OutcomeStageFailed, fmt.Sprintf("couldn't stage: %s (%d attempts failed)%s", reason, attempts, how)
		}
		last = errText(reason)
		// what the failed attempt or earlier leftovers left behind may be what is in the way
		if err := r.v.call(ctx, api.CmdCleanup, r.j.ID, api.CleanupArgs{All: true}, 2*time.Minute, nil); err != nil {
			r.ev("cleanup after the failed attempt: %v", err)
			r.preCleanupFailed = true
			r.v.mu.Lock()
			r.v.dirty = true
			r.v.mu.Unlock()
		}
		r.ev("staging again in %s", stageBackoff[n-1])
		select {
		case <-ctx.Done():
			return sr, api.OutcomeStageFailed, "canceled between staging attempts"
		case <-r.v.s.clock().After(stageBackoff[n-1]):
		}
	}
}

var reDigits = regexp.MustCompile(`[0-9]+`)

// errText is an error's text with case, spacing and numbers (byte counts,
// free space, temporary names) evened out, to tell one error from another.
func errText(msg string) string {
	return reDigits.ReplaceAllString(strings.ToLower(strings.Join(strings.Fields(msg), " ")), "#")
}

// tests are the tests a job runs on its Lab boot.
func (r *jobRun) tests() []api.TestSpec {
	if c := r.j.Spec.Compare; c != nil {
		return compareTests(api.SideB, c, false)
	}
	if p := r.j.Spec.Performance; p != nil {
		return perfTests(p, 0)
	}
	tests := testsFor(r.j.Spec)
	if r.ir != nil {
		tests = append(append([]api.TestSpec{r.ir.test(installed.PhaseBooted)}, tests...), r.ir.test(installed.PhaseAfter))
	}
	return tests
}

// testTimeout is how long labd gives a test: its own timeout and TestGrace,
// and a GUI test guiWait more.
func (r *jobRun) testTimeout(t api.TestSpec) time.Duration {
	timeout := time.Duration(t.TimeoutSec)*time.Second + r.s.cfg.TestGrace
	if t.TimeoutSec == 0 {
		timeout = 7 * time.Minute
		if d, ok := bench.Timeout(t.Builtin); ok {
			timeout = d + r.s.cfg.TestGrace
		}
	}
	if t.GuardsBoot() {
		timeout += api.BootSave + api.BootPutBack
	}
	return timeout + r.s.guiWait(t)
}

// putBackCut has lab-agent stop the canceled script and put back what it
// changed of the boot, and is what the put-back said. A lab-agent from before
// the command leaves it to the restore reboot: still is then true.
func (r *jobRun) putBackCut(ctx context.Context, v *dev, test string) (said string, still bool) {
	r.ev("test %s: lab-agent stops the script and puts back what it changed of the boot", test)
	var res api.BootPutBackResult
	err := v.callNoteOn(context.WithoutCancel(ctx), r.bootID, api.CmdBootPutBack, r.j.ID, nil, api.BootPutBack+time.Minute, &res, nil)
	if err != nil {
		r.ev("test %s: no word from lab-agent on putting back the boot: %v", test, err)
		return "", true
	}
	return res.Boot, false
}

// labBootJob is how long the job can take from arming its Lab boot: the
// boot (with the time labd gives it to come back by itself), every test's
// timeout, collecting its logs. The Lab boot's hard ceiling is that far off;
// on a Volunteer's Mac lab-agent caps it at the Availability window's end.
func (r *jobRun) labBootJob() time.Duration {
	d := r.boot + r.noContactWait() + 5*time.Minute
	for _, t := range r.tests() {
		d += r.testTimeout(t)
	}
	if c := r.j.Spec.Compare; c != nil && c.Hands {
		d += compareHandsLimit
	}
	return d
}

// rebootWarning is how long the job's Mac warns its Volunteer before the job's
// first reboot, and the job waits: labd's --reboot-warning on a Volunteer's
// Mac, less when none is owed. None is owed to the Volunteer's own job, which
// they asked for (the job's account is the Mac's Volunteer's; names are not
// compared), or on a Mac whose Volunteer turned the warning off with
// `notify --reboot-warning off`.
func (r *jobRun) rebootWarning() time.Duration {
	r.v.mu.Lock()
	defer r.v.mu.Unlock()
	return r.rebootWarningLocked()
}

// rebootWarningLocked is rebootWarning for a caller that holds r.v.mu.
func (r *jobRun) rebootWarningLocked() time.Duration {
	d := &r.v.d
	switch {
	case !d.IsVolunteer(), d.RebootWarningOff:
		return 0
	case d.VolunteerID != 0 && r.j.AccountID == d.VolunteerID:
		return 0
	}
	return r.s.cfg.RebootWarning
}

// expectedLength is how long the job is expected to hold the Mac, which on a
// Volunteer's Mac must fit in what's left of the Availability window: its
// staging, its Lab boot and, before an Installed run has its tests, its
// identity checks before, booted and after, and on a Volunteer's Mac the
// Reboot warning's wait.
func (r *jobRun) expectedLength() time.Duration {
	r.v.mu.Lock()
	defer r.v.mu.Unlock()
	return r.expectedLengthLocked()
}

// expectedLengthLocked is expectedLength for a caller that holds r.v.mu.
func (r *jobRun) expectedLengthLocked() time.Duration {
	if r.j.Spec.MacOS != nil {
		return r.s.macosDeadline(api.TierExtended) + 2*r.boot + r.s.cfg.RebootGrace
	}
	d := r.s.cfg.StageTimeout + r.labBootJob()
	if c := r.j.Spec.Compare; c != nil {
		d *= 2
		if c.MacOS {
			d += r.s.macosDeadline(c.Tier)
		}
	}
	d += r.rebootWarningLocked()
	if r.j.Spec.InstalledManifest != "" && r.ir == nil {
		const identityChecks = 3
		d += identityChecks * r.testTimeout(api.TestSpec{})
	}
	return d
}

// noContactWait is how long past its boot timeout labd gives a Lab boot that
// never reached it: until lab-agent's no-contact deadline, on a clock that
// may run that margin behind, has rebooted it; at least twice the boot
// timeout. The boot timeout itself is left for the known-good boot after.
func (r *jobRun) noContactWait() time.Duration {
	return max(2*r.boot, agent.NoContactDeadline(r.boot)+r.s.cfg.LabClockSkew)
}

// selfRecovery is how long past its boot timeout labd waits for a Lab boot to
// come back by itself before the recovery ladder. A Lab-owned Mac's OOB hard
// resets are the next rung. A Volunteer's Mac is asked for nothing until its
// Lab boot's hard ceiling (the job's end, or the Availability window's end if
// that comes first) plus one boot timeout have passed with no check-in: only
// then can it not have recovered by itself.
func (r *jobRun) selfRecovery() time.Duration {
	r.v.mu.Lock()
	defer r.v.mu.Unlock()
	if !r.v.d.IsVolunteer() {
		return r.noContactWait()
	}
	ceiling := r.labBootJob()
	if r.v.d.Window != nil {
		if st := window.Evaluate(*r.v.d.Window, r.s.now()); st.Open {
			ceiling = min(ceiling, st.End.Sub(r.s.now()))
		}
	}
	return max(ceiling, r.noContactWait())
}

const noAppleWDTNote = "the test kernel was built without apple_wdt: the watchdog U-Boot leaves running resets it about 60 s into every boot, healthy or not"

// runTest runs one test outside the job's test list (identity-before).
func (r *jobRun) runTest(ctx context.Context, t api.TestSpec) api.TestResult {
	r.ev("test %s: running", t.Name)
	var tr api.TestResult
	if err := r.v.callNote(ctx, api.CmdRunTest, r.j.ID, t, time.Duration(t.TimeoutSec)*time.Second+2*time.Minute, &tr, func(n string) { r.ev("%s", n) }); err != nil {
		tr = api.TestResult{Name: t.Name, ExitCode: -1, Error: err.Error()}
	}
	r.ev("test %s: %s", t.Name, testVerdict(tr))
	return tr
}

// guiWait is the extra time labd waits for test t: cfg.GUIGrace for a GUI
// test. The agent may wait up to 2 minutes for the desktop session, which a
// short timeout doesn't cut short, so its watchdog gives a GUI test that much
// more; waiting as long means a GUI test hung past its timeout on a test boot
// is reset while labd still waits for it, and the job blames it.
func (s *Server) guiWait(t api.TestSpec) time.Duration {
	if t.GUI {
		return s.cfg.GUIGrace
	}
	return 0
}

func (r *jobRun) currentOMT() *api.OMTResult {
	j, err := r.s.store.job(r.j.ID)
	if err != nil {
		return nil
	}
	return j.Result.OMT
}

func testVerdict(t api.TestResult) string {
	switch {
	case t.Passed:
		return fmt.Sprintf("pass (%.0fs)", t.Seconds)
	case t.Skipped:
		return "skipped (not a pass): " + t.Error
	case t.TimedOut:
		return "timed out"
	case t.Error != "":
		return "error: " + t.Error
	}
	return fmt.Sprintf("fail (exit %d)", t.ExitCode)
}

// realSleepNote warns that a suspend-* test needs a person on an Apple
// Silicon Mac: its RTC has no wakealarm, so neither the Mac nor the lab can
// wake it, and a Hard reset, where one can reach the Mac, only ends the boot.
// The builtin suspend-devices resumes by itself (pm_test).
func realSleepNote(d api.Device, t api.TestSpec, hardReset bool) string {
	if !strings.HasPrefix(t.Name, "suspend-") || t.Builtin == "suspend-devices" || !strings.HasPrefix(d.Facts.DTModel, "Apple ") {
		return ""
	}
	n := fmt.Sprintf("test %s puts %s to sleep, and it can't wake itself (Apple Silicon's RTC has no wakealarm): someone must press a key on it", t.Name, d.Name)
	if hardReset {
		n += "; a Hard reset would end the test"
	}
	return n
}

func testsFor(spec api.JobSpec) []api.TestSpec {
	tests := append([]api.TestSpec{}, spec.Tests...)
	if spec.Mesa != nil {
		timeout := 120
		if spec.Mesa.OfficialGPU {
			timeout = 2100
		}
		health := api.TestSpec{Name: "boot-health", Builtin: "boot-health", TimeoutSec: 180}
		rest := make([]api.TestSpec, 0, len(tests))
		found := false
		for _, test := range tests {
			if test.Builtin == "boot-health" {
				if !found {
					health = test
					found = true
					continue
				}
			}
			rest = append(rest, test)
		}
		// Explicit caller-selected boot-health settings are preserved, but it
		// always precedes mandatory GL/Vulkan and any future official suite.
		return append([]api.TestSpec{health, {Name: "mesa-provider", Builtin: "mesa-provider", TimeoutSec: timeout}}, rest...)
	}
	for _, test := range tests {
		if test.Builtin == "boot-health" {
			return tests
		}
	}
	return append([]api.TestSpec{{Name: "boot-health", Builtin: "boot-health", TimeoutSec: 180}}, tests...)
}

func (r *jobRun) addRecovery(steps []string) {
	if len(steps) == 0 {
		return
	}
	r.s.updateJob(r.j, func(j *api.Job) { j.Result.Recovery = append(j.Result.Recovery, steps...) })
	for _, s := range steps {
		r.ev("recovery: %s", s)
	}
}

// lostSelfRecovery is how much longer than timeout labd lets a Lab boot it
// lost come back by itself before the recovery ladder. With a hard reset,
// none: that is the next rung. Without one the next rung is a person, so labd
// waits until lab-agent's watchdog has reset the boot (idleReset after the
// last sign of labd) and a boot timeout more for the known-good boot: a
// person is asked only for a Mac that can't come back by itself (GLOSSARY.md,
// Needs hands).
//
// A Mac labd still hears gets none either: its watchdog is fed, and the
// ladder's soft reboot is what it needs. A test still running feeds the
// watchdog until its budget, not the idle one, is spent (testEnd: labd's
// own timeout for it, which is longer).
func lostSelfRecovery(hasOOB, alive bool, lastSeen, testEnd, now time.Time, boot, timeout, idleReset time.Duration) time.Duration {
	if hasOOB || alive {
		return 0
	}
	reset := lastSeen.Add(idleReset)
	if testEnd.After(reset) {
		reset = testEnd
	}
	return max(0, reset.Sub(now)+boot-timeout)
}

// watchdogRecovery is lostSelfRecovery for this job's Mac now, after timeout.
func (r *jobRun) watchdogRecovery(timeout time.Duration) time.Duration {
	r.v.mu.Lock()
	hasOOB, alive, lastSeen := r.v.noHardResetLocked() == "", r.v.aliveLocked(), r.v.d.LastSeen
	r.v.mu.Unlock()
	return lostSelfRecovery(hasOOB, alive, lastSeen, r.testStarted.Add(r.testLimit), r.s.now(), r.boot, timeout, r.s.cfg.WatchdogIdleReset)
}

// watchdogAllowance is the longest watchdogRecovery can add to a wait on this
// job's Mac: none with a hard reset.
func (r *jobRun) watchdogAllowance() time.Duration {
	r.v.mu.Lock()
	hasOOB := r.v.noHardResetLocked() == ""
	r.v.mu.Unlock()
	if hasOOB {
		return 0
	}
	return r.s.cfg.WatchdogIdleReset + r.boot
}

// kernelFailed is whether a fatal kernel event is among events.
func kernelFailed(events []api.KernelEvent) bool {
	for _, e := range events {
		if detect.Fatal(e.Kind) {
			return true
		}
	}
	return false
}

// classify names what went wrong from the kernel events.
func (r *jobRun) classify(events []api.KernelEvent, steps []string) (string, string) {
	r.s.updateJob(r.j, func(j *api.Job) { j.Result.KernelEvents = events })
	var worst *api.KernelEvent
	for i := range events {
		if worst == nil || detect.Severity(events[i].Kind) > detect.Severity(worst.Kind) {
			worst = &events[i]
		}
	}
	if worst != nil && detect.Fatal(worst.Kind) {
		switch worst.Kind {
		case detect.SoftLockup, detect.HardLockup, detect.RCUStall, detect.HungTask:
			return api.OutcomeHung, fmt.Sprintf("kernel hung (%s): %s", worst.Kind, worst.Line)
		}
		return api.OutcomePanicked, fmt.Sprintf("kernel crashed (%s): %s", worst.Kind, worst.Line)
	}
	if r.networkOnly() {
		d := r.v.snapshot()
		if d.State == api.StateNeedsHands || !r.v.alive() {
			return api.OutcomeUnknown, "network-only: no return was observed; serial diagnosis and hard reset were disabled"
		}
	}
	for _, s := range steps {
		if strings.HasPrefix(s, "detected: ") {
			return api.OutcomeHung, "stopped responding with no kernel error captured (" + strings.TrimPrefix(s, "detected: ") + ")"
		}
	}
	return api.OutcomeBootFailed, "no kernel error was captured; see prevboot/journal.txt"
}

// quickReboot splits a reboot during a test that left no kernel error by how
// long the Mac was silent: from the last check-in labd heard on the test boot
// to the first one on the next boot. Within it reads as a crash, beyond it as
// a watchdog reset after a hang. It is an inference, not a diagnosis. On an M1
// MacBook Air without serial, a sysrq crash (panic=10) was back ~67s after its
// test started (10s to reboot, ~55s to boot). The hardware watchdog waits 60s
// before it resets: a stopped lab-agent was back after ~114s, and a test stuck
// in the kernel, reset once its time budget ran out, after ~233s.
var quickReboot = 90 * time.Second

func (r *jobRun) lostDuringTest(ctx context.Context, test string) (string, string) {
	during := "during test " + test
	if test == "" {
		during = "after its tests"
	}
	r.ev("lost the Mac %s; waiting for it to come back", during)
	lost := r.s.now()
	// A hang has already had quietGrace of silence to show itself.
	timeout := max(r.boot-r.s.quietGrace(), time.Minute)
	// Heard again on the same boot after the silence it was lost to: back.
	lastHeard := r.v.heardAt()
	steps, ok, neverLeft, err := r.v.waitBack(ctx, r.bootID, r.bootedAt, lastHeard, timeout, r.watchdogRecovery(timeout))
	r.addRecovery(steps)
	// Only this boot's events: an earlier boot's are not the test kernel's.
	events := r.v.eventsOnBoot(r.bootedAt.Add(-time.Second), r.bootID)
	failed := kernelFailed(events)
	if err != nil && !failed {
		// Canceled before the Mac came back, with nothing to say its kernel
		// failed: a Lab boot that lost its network looks just the same.
		return api.OutcomeCanceled, "canceled while waiting for the Mac, lost " + during
	}
	if ok && neverLeft && !failed {
		// Still up on the same boot, and checking in again: it lost its
		// network for a while, and its kernel never went down.
		return api.OutcomeLostContact, "labd lost the Mac " + during + ", but it came back on the same boot: its network went, not its kernel"
	}
	o, cause := r.classify(events, steps)
	if o == api.OutcomeBootFailed {
		// Nothing says panic: only how long it took to come back hints at what happened.
		o, cause = api.OutcomeCrashedOrHung, "the Mac rebooted with no kernel error captured"
		if gap, back := r.v.silentFor(r.bootID); back {
			cause = fmt.Sprintf("back %.0f s after it went silent: ", gap.Seconds())
			if gap <= quickReboot {
				cause += "quick, like a kernel panic (panic=10 reboots in seconds)"
			} else {
				cause += "slow, like a watchdog reset after a hang (a crash usually comes back in about a minute)"
			}
		}
	}
	if test != "" {
		r.s.updateJob(r.j, func(j *api.Job) {
			j.Result.Tests = append(j.Result.Tests, api.TestResult{Name: test, ExitCode: -1, Error: "the kernel went down during this test"})
		})
	}
	if err == nil && ok {
		r.ev("back after %.0fs", r.s.since(lost).Seconds())
		switch lostBoot := r.collectLost(ctx); lostBoot.Deadline {
		case "":
		case api.DeadlineWindowClosed:
			return windowCut(during + ": lab-agent rebooted the Mac to " + r.v.snapshot().Kernel)
		case api.DeadlineAccessLowered:
			return accessCut(during + ": lab-agent rebooted the Mac to " + r.v.snapshot().Kernel)
		case api.DeadlineLostLabd:
			// A kernel error seen before the network went is still the kernel's.
			if !failed {
				o, cause = api.OutcomeLostContact, "labd lost the Lab boot, and lab-agent's watchdog rebooted it for that"
			}
		default:
			o, cause = api.OutcomeLostContact, fmt.Sprintf("labd lost the Lab boot and its %s deadline rebooted it", lostBoot.Deadline)
		}
	}
	if o == api.OutcomeCrashedOrHung {
		return o, fmt.Sprintf("crashed or hung %s: %s", during, cause)
	}
	return o, fmt.Sprintf("%s: %s", during, cause)
}

func (r *jobRun) crashTest(ctx context.Context) (string, string) {
	r.state(api.JobTesting)
	old := r.bootID
	t0 := r.s.now()
	r.ev("triggering a deliberate kernel %s", r.j.Spec.Crash)
	r.v.send(api.CmdCrash, r.j.ID, api.CrashArgs{Mode: r.j.Spec.Crash})
	steps, ok, _, err := r.v.waitBack(ctx, old, t0, t0.Add(r.s.cfg.RebootGrace), r.boot, 0)
	r.addRecovery(steps)
	if err != nil {
		return api.OutcomeCanceled, "canceled during crash test"
	}
	if !ok {
		return api.OutcomeHung, "the Mac did not recover from a deliberate panic"
	}
	r.collectLost(ctx)
	d := r.v.snapshot()
	took := r.s.since(t0).Seconds()
	if len(steps) == 0 {
		return api.OutcomePass, fmt.Sprintf("recovered by itself in %.0fs (panic reboot + one-shot fallback to %s)", took, d.Kernel)
	}
	return api.OutcomePass, fmt.Sprintf("recovered in %.0fs, but only via the recovery ladder (%s); check kernel.panic", took, strings.Join(steps, "; "))
}

// collectLost brings back what is left of the Lab boot the Mac came back
// from: its journal by boot ID and any pstore/ramoops records.
func (r *jobRun) collectLost(ctx context.Context) api.LostBoot {
	var lost api.LostBoot
	if err := r.v.call(ctx, api.CmdCollectLost, r.j.ID, nil, 5*time.Minute, &lost); err != nil {
		r.ev("collect the lost boot's logs: %v", err)
		return lost
	}
	r.s.updateJob(r.j, func(j *api.Job) { j.Result.Logs = append(j.Result.Logs, lost.Files...) })
	switch {
	case lost.BootID == "":
		r.ev("the lost boot left no journal")
	case lost.Deadline != "":
		r.ev("lost boot %s never reached labd; the %s deadline rebooted it", lost.BootID, lost.Deadline)
	default:
		r.ev("collected the lost boot %s", lost.BootID)
	}
	return lost
}

// collectTimeout is how long labd gives a Mac to collect a boot's logs.
const collectTimeout = 5 * time.Minute

// collectInto collects a boot's logs into the job's dir: "" is lab-agent's
// own choice (boot0, or prevboot for "-1").
func (r *jobRun) collectInto(ctx context.Context, boot, dir string) ([]string, error) {
	return r.collectIntoOn(ctx, "", boot, dir)
}

// collectIntoOn is collectInto from the Mac's boot on ("" is the one it is on
// now); if it has left that boot, the logs are not collected.
func (r *jobRun) collectIntoOn(ctx context.Context, on, boot, dir string) ([]string, error) {
	var files []string
	if err := r.v.callNoteOn(ctx, on, api.CmdCollect, r.j.ID, api.CollectArgs{Boot: boot, Dir: dir}, collectTimeout, &files, nil); err != nil {
		r.ev("collect logs (boot %s): %v", boot, err)
		return nil, err
	}
	r.s.updateJob(r.j, func(j *api.Job) { j.Result.Logs = append(j.Result.Logs, files...) })
	return files, nil
}

// finalizeBaseline verifies that a passing baseline actually booted the Mac's
// current kernel and, while serialized with retirement under lockName, records
// its Known-good kernel and kernel error baseline without recreating state for
// a retired Mac. If the Mac retired before finalization, it returns
// OutcomeIncomplete so the job is not recorded or announced as a pass.
func (r *jobRun) finalizeBaseline(outcome, summary string) (string, string, bool) {
	if !r.j.Spec.Baseline || outcome != api.OutcomePass {
		return outcome, summary, false
	}
	s, v, j := r.s, r.v, r.j
	unlockName := s.lockName(j.Spec.Device)
	defer unlockName()
	if s.dev(j.Spec.Device) != v {
		return api.OutcomeIncomplete, "incomplete: " + cmp.Or(v.goneReason(), "the Mac left the lab"), true
	}
	var recordedKernel string
	v.mu.Lock()
	if v.forgotten || v.d.State == api.StateLeft {
		why := cmp.Or(v.goneWhy, "the Mac left the lab")
		v.mu.Unlock()
		return api.OutcomeIncomplete, "incomplete: " + why, true
	}
	k := v.d.Kernel
	switch {
	case r.rerecorded != "" && k != r.rerecorded:
		// restore's plain reboot boots the default entry: a kernel picked by
		// hand from the menu can't be the one the Mac returns to
		outcome = api.OutcomeInfra
		summary += fmt.Sprintf("; but a plain reboot came back on %s, not %s, so %s is not the Mac's default entry. Make it the default and run lab baseline again", k, r.rerecorded, r.rerecorded)
	case r.booted != "" && k != r.booted:
		// a baseline vouches for the kernel it booted: recording another one
		// (or making this run its reference) certifies a kernel it never tested
		outcome = api.OutcomeInfra
		if r.rerecorded != "" {
			summary += fmt.Sprintf("; but this run booted and tested %s instead of %s: not recorded as known-good, and no omarchy-m-test reference set", r.booted, k)
		} else {
			summary += fmt.Sprintf("; but this run booted and tested %s, and the Mac is on %s: not recorded as known-good, and no omarchy-m-test reference set. Check the Mac's default entry and run lab baseline again", r.booted, k)
		}
	default:
		v.d.KnownGood = k
		v.saveLocked()
		recordedKernel = k
	}
	v.mu.Unlock()
	if recordedKernel != "" {
		if r.hasDmesgBaseline {
			// atomic, so a read-only reference (promotions before 0.7.3) is replaced too
			if err := writeFileAtomic(s.baselinePath(j.Spec.Device), r.dmesgBaseline); err != nil {
				r.ev("kernel error baseline not updated: %v", err)
			}
		}
		summary += fmt.Sprintf(". %s is in the pool (known-good kernel %s)", j.Spec.Device, recordedKernel)
	}
	return outcome, summary, false
}

// rerecordKnownGood is a baseline on a Mac whose known-good kernel is no longer
// installed or is not the one running, or labd has none, as after a distro kernel update (which
// can leave the old kernel's image behind): it records the running kernel as
// the agent's known-good first, since that is the kernel the baseline stages.
// labd's known-good is cleared until the baseline passes, so a failed baseline
// leaves the Mac out of the pool rather than on a kernel nothing vouched for.
// It returns an outcome only on failure.
func (r *jobRun) rerecordKnownGood(ctx context.Context) (string, string) {
	d := r.v.snapshot()
	stale := ""
	for _, p := range d.Facts.Problems {
		if api.StaleKnownGood(p) {
			stale = p
		}
	}
	if stale == "" && d.KnownGood != d.Kernel {
		// labd's record is also empty after a baseline that did not pass, while
		// the agent still holds whatever that baseline recorded
		stale = "known-good kernel " + cmp.Or(d.KnownGood, "(none recorded)") + " is not the running kernel"
	}
	if stale == "" {
		return "", ""
	}
	r.ev("%s: recording the running kernel %s as %s's known-good", stale, d.Kernel, d.Name)
	if err := r.v.call(ctx, api.CmdRecordKnownGood, r.j.ID, api.RecordKnownGoodArgs{Kernel: d.Kernel}, r.s.recordKnownGoodWait(), nil); err != nil {
		if ctx.Err() != nil {
			return api.OutcomeCanceled, "canceled while recording the known-good kernel"
		}
		return api.OutcomeInfra, fmt.Sprintf("%s, and recording the running kernel %s in its place failed: %v. A kernel update the Mac has not booted yet needs a reboot first", stale, d.Kernel, err)
	}
	r.rerecorded = d.Kernel
	r.v.mu.Lock()
	r.v.d.KnownGood = ""
	r.v.saveLocked()
	r.v.mu.Unlock()
	return "", ""
}

// rebootToKnownGood waits out any armed reboot and reboots the Mac back onto
// its known-good kernel without running generic cleanup yet.
func (r *jobRun) rebootToKnownGood(ctx context.Context) (api.Device, error) {
	v := r.v
	r.state(api.JobRestoring)
	// A job canceled while the Mac reboots into its test kernel must let that
	// boot finish: deciding now would see the old boot, skip the reboot to the
	// known-good kernel, and leave the Mac on the test kernel.
	if r.armedBoot != "" {
		v.mu.Lock()
		pending := v.d.BootID == r.armedBoot || !v.aliveLocked()
		v.mu.Unlock()
		if pending {
			r.ev("waiting for %s to finish rebooting before restoring", r.j.Spec.Device)
			steps, _, _, err := v.waitBack(ctx, r.armedBoot, r.armedAt, r.armedAt.Add(r.s.cfg.RebootGrace), r.boot, r.selfRecovery())
			r.addRecovery(steps)
			if err != nil {
				return api.Device{}, err
			}
		}
	}
	d := v.snapshot()
	if d.Health.JobTag != "" {
		r.ev("rebooting back to the known-good kernel")
		// lab-agent holds the reboot of a canceled script until it has put
		// back what the script changed: wait that much longer for the Mac,
		// while a Mac still heard on the old boot is still putting it back.
		wait := r.boot
		if r.cutScript {
			wait += api.BootPutBack
			r.ev("lab-agent reboots once it has put back what the canceled script changed of the boot")
		}
		t0 := r.s.now()
		// The reboot is for the boot just seen on a lab entry, never the one
		// after it: the Mac may come up on its known-good system between that
		// look and this send (a reboot asked for earlier, by a cancel), and a
		// reboot sent to whichever boot is current would then take that one
		// down, and the clean-up sent to it next.
		v.sendForBoot(caller{}, d.BootID, api.CmdReboot, r.j.ID, nil)
		// A Lab boot that can't hear the reboot (no network) is reset by
		// lab-agent's watchdog: give it that before asking for hands.
		steps, ok, _, err := v.waitBack(ctx, d.BootID, t0, t0.Add(r.s.cfg.RebootGrace), wait, r.watchdogRecovery(r.boot))
		r.addRecovery(steps)
		if err != nil {
			return api.Device{}, err
		}
		if !ok {
			return api.Device{}, errors.New("did not come back after rebooting to the known-good kernel")
		}
		d = v.snapshot()
		if d.Health.JobTag != "" {
			v.setState(api.StateNew, "one-shot boot did not clear")
			return api.Device{}, fmt.Errorf("the one-shot did not clear: a normal reboot came back on lab entry %s. The bootloader did not clear the one-shot (GRUB's ESP env file, or Limine's LoaderEntryOneShot); the Mac is out of the pool until this is fixed", d.Health.JobTag)
		}
		r.ev("back on %s", d.Kernel)
	}
	v.mu.Lock()
	kg := v.d.KnownGood
	v.mu.Unlock()
	if kg != "" && d.Kernel != kg {
		r.ev("warning: running %s, but the known-good kernel is %s", d.Kernel, kg)
	}
	return d, nil
}

// restore gets the Mac back onto its known-good kernel and removes the staged one.
func (r *jobRun) restore(ctx context.Context) error {
	v := r.v
	if _, err := r.rebootToKnownGood(ctx); err != nil {
		return err
	}
	if err := v.call(ctx, api.CmdCleanup, r.j.ID, api.CleanupArgs{}, 2*time.Minute, nil); err != nil {
		return fmt.Errorf("cleanup: %w", err)
	}
	v.mu.Lock()
	if v.d.PendingCandidateJob == "" && !r.preCleanupFailed {
		v.dirty = false
	}
	v.mu.Unlock()
	return nil
}

// build resolves the job's source and waits for its kernel. It returns an
// outcome only on failure.
func (r *jobRun) build(ctx context.Context) (string, string) {
	r.state(api.JobBuilding)
	var b *api.Build
	var err error
	if id := r.j.Spec.Build; id != "" {
		// queued again at the start: the build it recorded says what it builds
		r.ev("resuming from build %s", id)
		if b, err = r.s.getBuild(id); err == nil {
			b, err = r.s.againFrom(b)
		}
	} else {
		r.ev("resolving %s", r.j.Spec.Source)
		b, err = r.s.EnsureBuild(ctx, api.BuildRequest{Source: r.j.Spec.Source, Device: r.j.Spec.Device, Config: r.j.Spec.Config,
			AskedBy: orStr(r.j.Maintainer, "labd"), AskedByID: r.j.AccountID})
	}
	if err != nil {
		return api.OutcomeBuildFailed, err.Error()
	}
	r.s.updateJob(r.j, func(j *api.Job) { j.Spec.Build = b.ID })
	src := b.Source
	ref := src.Ref
	if ref == "" {
		ref = "HEAD"
	}
	if b.State == api.BuildDone {
		r.ev("reusing %s: already built from %s@%s %s (build %s)", b.Release, shortRepo(src.Repo), ref, src.SHA[:12], b.ID)
	} else {
		whose := r.j.Spec.Device + "'s config"
		if b.ConfigName != "" || r.j.Spec.Config != "" {
			whose = "config " + orStr(b.ConfigName, short(r.j.Spec.Config))
		}
		r.ev("building %s@%s %s with %s (build %s)", shortRepo(src.Repo), ref, src.SHA[:12], whose, b.ID)
		r.s.builds.mu.Lock()
		builders := 0
		for _, t := range r.s.builds.builders {
			if r.s.since(t) < time.Minute {
				builders++
			}
		}
		r.s.builds.mu.Unlock()
		if builders == 0 {
			r.ev("no builder host is connected; the build waits until one is")
		}
	}
	lastStage := ""
	b, err = r.s.waitBuild(ctx, b.ID, func(b *api.Build) {
		if b.State == api.BuildRunning && b.Stage != "" && b.Stage != lastStage && b.Stage != "done" {
			lastStage = b.Stage
			r.ev("build: %s", b.Stage)
		}
	})
	if err != nil {
		return api.OutcomeCanceled, "canceled while building"
	}
	if log, err := os.ReadFile(filepath.Join(r.s.buildDir(b.ID), "build.log")); err == nil {
		os.MkdirAll(r.s.jobDir(r.j.ID), 0o755)
		os.WriteFile(filepath.Join(r.s.jobDir(r.j.ID), "build.log"), log, 0o644)
		r.s.updateJob(r.j, func(j *api.Job) { j.Result.Logs = append(j.Result.Logs, "build.log") })
	}
	if b.State != api.BuildDone {
		tail := strings.Join(r.s.buildLogTail(b.ID, 4), " | ")
		return api.OutcomeBuildFailed, fmt.Sprintf("build %s %s: %s. %s", b.ID, b.State, b.Error, tail)
	}
	r.s.updateJob(r.j, func(j *api.Job) { j.Spec.Kernel = b.Artifact })
	r.ev("kernel %s ready (%d MB, built in %s)", b.Release, b.Size>>20, time.Duration(b.Seconds)*time.Second)
	return "", ""
}
