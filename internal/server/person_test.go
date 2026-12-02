package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/omacom/omarchy-maclab/internal/api"
)

// testPeer is who the tests' labd finds behind an address: a person by their
// login, or a machine by its tags, which is nobody.
type testPeer struct {
	Login string
	Node  string
	Tags  []string
}

// personAt is a Config.Person that knows people by the address they call
// from, as who says.
func personAt(who func(ctx context.Context, ip string) (*testPeer, error)) func(*http.Request) string {
	return func(r *http.Request) string {
		ap, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			return ""
		}
		p, err := who(r.Context(), ap.Addr().Unmap().String())
		if err != nil || p == nil || len(p.Tags) > 0 {
			return ""
		}
		return p.Login
	}
}

func TestRoles(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	peers := map[string]*testPeer{
		"100.64.0.1":         {Login: "Admin@github", Node: "laptop"},
		"100.64.0.2":         {Login: "visitor@github", Node: "phone"},
		"100.64.0.3":         {Login: "tagged-devices", Node: "maclab-m1air", Tags: []string{"tag:maclab"}},
		"fd7a:115c:a1e0::10": {Login: "visitor@github", Node: "phone"},
	}
	whois := func(ctx context.Context, ip string) (*testPeer, error) {
		if p := peers[ip]; p != nil {
			return p, nil
		}
		return nil, fmt.Errorf("no match for IP")
	}
	s, err := newWith("ada", "lab_adm_secret", ctx, Config{DataDir: t.TempDir(),
		Person: personAt(whois), MachineIDKey: testMachineIDKey()}, log.New(io.Discard, "", 0))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		waitServer(t, s)
	})
	h := s.Handler()
	try := func(method, path, remote, token string) int {
		r := httptest.NewRequest(method, labdAt+path, strings.NewReader("{}"))
		r.RemoteAddr = remote
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	const (
		admin   = "100.64.0.1:40000"
		viewer  = "100.64.0.2:40000"
		tagged  = "100.64.0.3:40000"
		unknown = "100.64.0.9:40000"
		past    = 404 // through auth, then no such Mac
	)
	cases := []struct {
		name, method, path, remote, token string
		want                              int
	}{
		{"admin lists Macs", "GET", "/api/devices", admin, "lab_adm_secret", 200},
		{"admin submits a job", "POST", "/api/jobs", admin, "lab_adm_secret", past},
		{"viewer lists Macs", "GET", "/api/devices", viewer, "", 200},
		{"viewer over IPv6", "GET", "/api/jobs", "[fd7a:115c:a1e0::10]:1", "", 200},
		{"a person may not read builds", "GET", "/api/builds", viewer, "", 403},
		{"viewer submits a job", "POST", "/api/jobs", viewer, "", 403},
		{"viewer enrolls a Mac", "POST", "/api/enroll-tokens", viewer, "", 403},
		{"viewer resets a Mac", "POST", "/api/devices/m/reset", viewer, "", 403},
		{"viewer runs a command", "POST", "/api/devices/m/exec", viewer, "", 403},
		{"viewer takes a screenshot", "POST", "/api/devices/m/screenshot", viewer, "", 403},
		{"viewer opens the console", "GET", "/api/devices/m/console", viewer, "", 403},
		{"viewer reads the serial log", "GET", "/api/devices/m/serial", viewer, "", 403},
		{"viewer releases a lease", "DELETE", "/api/devices/m/lease", viewer, "", 403},
		{"viewer with the token", "POST", "/api/jobs", viewer, "lab_adm_secret", past},
		{"tagged device gets nothing", "GET", "/api/devices", tagged, "", 401},
		{"tagged device can't change", "POST", "/api/jobs", tagged, "", 401},
		{"an address labd knows nobody at", "GET", "/api/devices", unknown, "", 401},
		{"another address nobody is at", "GET", "/api/devices", "192.168.7.3:5000", "", 401},
		{"trusted network still admin", "POST", "/api/jobs", "10.1.1.42:1", "lab_adm_secret", past},
		{"token from anywhere", "POST", "/api/jobs", "192.168.7.3:5000", "lab_adm_secret", past},
		{"agents keep device secrets", "POST", "/api/agent/checkin", admin, "", 401},
		{"a person may not read a release", "GET", "/api/installed/aurora-1", viewer, "", 403},
		{"nor reach the frozen stores", "GET", "/api/installed/..%2F..%2F..%2Fetc", viewer, "", 403},
		{"nor can an admin", "GET", "/api/installed/..%2F..%2F..%2Fetc", admin, "lab_adm_secret", 404},
	}
	for _, c := range cases {
		if got := try(c.method, c.path, c.remote, c.token); got != c.want {
			t.Errorf("%s: %s %s got %d, want %d", c.name, c.method, c.path, got, c.want)
		}
	}
	auth := func(remote string, token ...string) (out struct {
		TokenRequired bool `json:"token_required"`
		Role, Login   string
	}) {
		r := httptest.NewRequest("GET", labdAt+"/api/auth", nil)
		r.RemoteAddr = remote
		for _, tok := range token {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	if a := auth(viewer); a.TokenRequired || a.Role != "viewer" || a.Login != "visitor@github" {
		t.Errorf("viewer's /api/auth: %+v", a)
	}
	if a := auth(viewer, "lab_adm_secret"); a.Role != "admin" {
		t.Errorf("viewer's /api/auth with the token: %+v", a)
	}
	if a := auth(viewer, "nope"); a.Role != "viewer" {
		t.Errorf("viewer's /api/auth with a wrong token: %+v", a)
	}
	if a := auth(admin, "lab_adm_secret"); a.TokenRequired || a.Role != "admin" {
		t.Errorf("admin's /api/auth: %+v", a)
	}
	if a := auth("192.168.7.3:5000"); !a.TokenRequired || a.Role != "" {
		t.Errorf("outsider's /api/auth: %+v", a)
	}
	if a := auth(tagged); !a.TokenRequired || a.Role != "" {
		t.Errorf("tagged device's /api/auth: %+v", a)
	}

	// The viewer volunteered Mac m, so their stream carries its events.
	vol := "enr_volunteered_m"
	proof := seedVolunteerTokenAndProof(t, s, vol, api.EnrollTokenRequest{Name: "m", Model: api.ModelLaptop, Volunteer: true, VolunteeredBy: "visitor@github", VolunteerName: "visitor@github", Contact: "visitor@github"}, 0, "")
	r := httptest.NewRequest("POST", labdAt+"/api/agent/enroll", strings.NewReader(enrollJSONWithProof(vol, proof)))
	r.RemoteAddr = viewer
	w := httptest.NewRecorder()
	if h.ServeHTTP(w, r); w.Code != 200 {
		t.Fatalf("enroll m: %d %s", w.Code, w.Body)
	}

	// The live stream leaves serial lines out for viewers, even of their own
	// Mac: they carry the console, which only Maintainers may see.
	stream := func(remote string, token ...string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.RemoteAddr = remote
			for _, tok := range token {
				r.Header.Set("Authorization", "Bearer "+tok)
			}
			h.ServeHTTP(w, r)
		}))
		defer srv.Close()
		res, err := http.Get(srv.URL + "/api/stream")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		rd := bufio.NewReader(res.Body)
		if l, err := rd.ReadString('\n'); err != nil || !strings.HasPrefix(l, ": maclab stream") {
			t.Fatalf("stream for %s opened with %q, %v", remote, l, err)
		}
		s.hub.publish("serial", "m", map[string]any{"device": "m", "line": "root@m:~# cat secret"})
		s.hub.publish("job", "m", map[string]any{"device": "m", "id": "end"})
		var got strings.Builder
		for !strings.Contains(got.String(), `"end"`) {
			l, err := rd.ReadString('\n')
			if err != nil {
				t.Fatalf("stream for %s: %v after %q", remote, err, got.String())
			}
			got.WriteString(l)
		}
		return got.String()
	}
	if got := stream(viewer); strings.Contains(got, "event: serial") || strings.Contains(got, "secret") {
		t.Errorf("a viewer's stream carried a serial line:\n%s", got)
	}
	if got := stream(admin, "lab_adm_secret"); !strings.Contains(got, "event: serial") {
		t.Errorf("an admin's stream lost the serial line:\n%s", got)
	}
}

// A device view carries nothing of a controller an old record names: its
// token was a secret, and the lab resets through a port it learns itself.
func TestDeviceViewCarriesNoControllerOfTheMacsOwn(t *testing.T) {
	v := &dev{s: &Server{cables: newCables(nil)}, d: api.Device{Name: "m", OOB: &api.OOBConfig{URL: "http://oobd:7780", Token: "secret"}}}
	view := v.viewLocked()
	if b, _ := json.Marshal(view); view.OOB != nil || strings.Contains(string(b), "secret") || strings.Contains(string(b), "oobd:7780") {
		t.Fatalf("view: %s", b)
	}
	if view.Tier == 2 || view.Cable == nil || view.Cable.State != api.CableNone {
		t.Fatalf("a record that names a controller of its own got a Hard reset: tier %d, cable %+v", view.Tier, view.Cable)
	}
	if v.d.OOB.Token != "secret" {
		t.Fatal("the view changed labd's own record")
	}
}
