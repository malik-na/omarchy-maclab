package server

import (
	"testing"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/window"
)

func TestRebootWarningIsOwedOnlyToAVolunteerNotAskingForTheJob(t *testing.T) {
	const warning = 5 * time.Minute
	volunteer := api.Enrollment{Kind: api.KindVolunteer, VolunteerID: 7}
	for _, tc := range []struct {
		name string
		enr  api.Enrollment
		job  api.Job
		want time.Duration
	}{
		{"a Maintainer's job on a Volunteer's Mac", volunteer, api.Job{AccountID: 8}, warning},
		{"a job labd queued, with no account", volunteer, api.Job{}, warning},
		{"the Volunteer's own job", volunteer, api.Job{AccountID: 7}, 0},
		{"the Volunteer's own job after a rename", volunteer, api.Job{AccountID: 7, Maintainer: "old-handle"}, 0},
		{"a job whose handle matches the Volunteer's name but not its account", api.Enrollment{Kind: api.KindVolunteer, VolunteerID: 7, VolunteerName: "ada"}, api.Job{AccountID: 8, Maintainer: "ada"}, warning},
		{"a Mac enrolled before the lab kept people, with no account on the job", api.Enrollment{Kind: api.KindVolunteer}, api.Job{}, warning},
		{"a Volunteer who turned the warning off, another's job", api.Enrollment{Kind: api.KindVolunteer, VolunteerID: 7, RebootWarningOff: true}, api.Job{AccountID: 8}, 0},
		{"a Volunteer who turned the warning off, a queued job", api.Enrollment{Kind: api.KindVolunteer, RebootWarningOff: true}, api.Job{}, 0},
		{"a Lab-owned Mac", api.Enrollment{Kind: api.KindLabOwned}, api.Job{AccountID: 8}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{}
			s.cfg.SetRebootWarning(warning)
			r := &jobRun{s: s, j: &tc.job, v: &dev{d: api.Device{Enrollment: tc.enr}}}
			if got := r.rebootWarning(); got != tc.want {
				t.Fatalf("rebootWarning = %v, want %v", got, tc.want)
			}
			s.cfg.SetRebootWarning(0)
			if got := r.rebootWarning(); got != 0 {
				t.Fatalf("rebootWarning = %v with labd's --reboot-warning 0, want 0", got)
			}
		})
	}
}

func TestExpectedLengthCountsTheRebootWarningOnlyWhenOwed(t *testing.T) {
	s := &Server{}
	s.cfg.SetRebootWarning(5 * time.Minute)
	enr := api.Enrollment{Kind: api.KindVolunteer, VolunteerID: 7}
	length := func(j api.Job) time.Duration {
		return (&jobRun{s: s, j: &j, v: &dev{d: api.Device{Enrollment: enr}}}).expectedLength()
	}
	if got, want := length(api.Job{AccountID: 8})-length(api.Job{AccountID: 7}), 5*time.Minute; got != want {
		t.Fatalf("a job someone else asked for is expected %v longer than the Volunteer's own, want %v", got, want)
	}
}

func TestNoRebootWarningNorWaitOnAMacWhoseVolunteerTurnedItOff(t *testing.T) {
	l, _, base := rwLab(t, rwConfig(), true)
	l.mustVolunteer("notify", "--reboot-warning", "off")
	l.waitDevice(func(d api.Device) bool { return d.RebootWarningOff })
	start := time.Now()
	l.expect(l.run(api.JobSpec{Kernel: l.artifact("krel=7.2-warning-off behavior=ok")}), api.OutcomePass)
	if d := time.Since(start); d > 2*time.Minute {
		t.Fatalf("a job took %v on a Mac whose Volunteer turned the reboot warning off", d)
	}
	if ns := l.sim.Notices(); len(ns) != base {
		t.Fatalf("a desktop notice was shown with the reboot warning off: %q", ns[base:])
	}
}

func TestNoRebootWarningNorWaitForAVolunteersOwnJob(t *testing.T) {
	const veraID = int64(42)
	l, _, base := rwLab(t, rwConfig(), true)
	if err := l.s.store.know(veraID, "vera", l.s.now()); err != nil {
		t.Fatal(err)
	}
	if err := l.s.store.setMark(veraID, "maintainer", true); err != nil {
		t.Fatal(err)
	}
	v := l.s.dev(l.name)
	v.mu.Lock()
	v.d.VolunteerID = veraID
	v.mu.Unlock()
	start := time.Now()
	j, code, err := l.s.submit(Person{AccountID: veraID, Handle: "vera", Maintainer: true}, api.JobSpec{
		Device: l.name,
		Kernel: l.artifact("krel=7.2-own-job behavior=ok"),
	}, "")
	if err != nil || code != 200 {
		t.Fatalf("submit own job: %d %v", code, err)
	}
	l.expect(l.jobAPI(j.ID, 60*time.Second), api.OutcomePass)
	if d := time.Since(start); d > 2*time.Minute {
		t.Fatalf("a Volunteer's own job took %v on their own Mac", d)
	}
	if ns := l.sim.Notices(); len(ns) != base {
		t.Fatalf("a desktop notice was shown for the Volunteer's own job: %q", ns[base:])
	}
}

func TestWaitingJobsWindowCheckFollowsTheRebootWarningTurnedBackOn(t *testing.T) {
	s := &Server{}
	s.cfg.SetRebootWarning(5 * time.Minute)
	v := &dev{s: s, d: api.Device{Enrollment: api.Enrollment{Kind: api.KindVolunteer, VolunteerID: 7, RebootWarningOff: true}}}
	r := &jobRun{s: s, j: &api.Job{AccountID: 8}, v: v}
	hold := func() string {
		v.mu.Lock()
		defer v.mu.Unlock()
		return v.windowHoldLocked(r.expectedLengthLocked())
	}

	v.mu.Lock()
	withoutWarning := r.expectedLengthLocked()
	v.d.Window = &window.Settings{OpenUntil: s.now().Add(withoutWarning + time.Minute)}
	v.mu.Unlock()
	if why := hold(); why != "" {
		t.Fatalf("with the warning off, a job that fits the window is held: %q", why)
	}

	v.mu.Lock()
	v.d.RebootWarningOff = false
	v.mu.Unlock()
	if why := hold(); why == "" {
		t.Fatal("the warning turned back on adds 5 minutes the window cannot hold, and the job is not held")
	}
}
