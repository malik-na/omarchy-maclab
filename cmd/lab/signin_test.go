package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
)

// lab sign-in <mac> prints the address and opens it, waits for labd to say
// how it ended, and prints that; a refusal is the error.
func TestSignInOpensTheAddressAndWaitsForTheAnswer(t *testing.T) {
	var opened []string
	old := openBrowser
	openBrowser = func(address string) { opened = append(opened, address) }
	t.Cleanup(func() { openBrowser = old })
	var asked []string
	waits := 0
	c := labAt(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.RequestURI())
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/devices/m2-max/sign-in":
			b, _ := io.ReadAll(r.Body)
			var req api.MacSignInRequest
			json.Unmarshal(b, &req)
			id := "t1"
			if req.Replace {
				id = "t2"
			}
			json.NewEncoder(w).Encode(api.MacSignIn{ID: id, URL: "https://lab.example/sign-in/mac/" + id, Expires: time.Now().Add(10 * time.Minute), State: api.MacSignInWaiting})
		case r.URL.Path == "/api/devices/m2-max/sign-in/t1":
			waits++
			if waits < 2 {
				json.NewEncoder(w).Encode(api.MacSignIn{ID: "t1", State: api.MacSignInWaiting})
				return
			}
			json.NewEncoder(w).Encode(api.MacSignIn{ID: "t1", State: api.MacSignInDone, Message: "m2-max is signed in as @ravi. Its runs are published as Verified runs."})
		case r.URL.Path == "/api/devices/m2-max/sign-in/t2":
			json.NewEncoder(w).Encode(api.MacSignIn{ID: "t2", State: api.MacSignInRefused, Message: "m2-max did not answer within 20s: it may be off, asleep or out of reach. Nothing was changed."})
		case r.URL.Path == "/api/devices/vol-air/sign-in":
			http.Error(w, "vol-air is a Volunteer's Mac: only its Volunteer signs it in.", http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	})
	out, err := printed(t, c, "sign-in", "m2-max")
	if err != nil || !strings.Contains(out, "https://lab.example/sign-in/mac/t1") || !strings.HasSuffix(out, "m2-max is signed in as @ravi. Its runs are published as Verified runs.\n") {
		t.Fatalf("lab sign-in m2-max: %q %v", out, err)
	}
	if len(opened) != 1 || opened[0] != "https://lab.example/sign-in/mac/t1" {
		t.Errorf("opened %q", opened)
	}
	if _, err := printed(t, c, "sign-in", "m2-max", "--replace"); err == nil || !strings.Contains(err.Error(), "did not answer within 20s") {
		t.Errorf("a sign-in refused: %v", err)
	}
	if _, err := printed(t, c, "sign-in", "vol-air"); err == nil || err.Error() != "vol-air is a Volunteer's Mac: only its Volunteer signs it in." {
		t.Errorf("a sign-in labd refuses: %v", err)
	}
	if _, err := printed(t, c, "sign-in"); err == nil || !strings.Contains(err.Error(), "lab sign-in <mac> [--replace]") {
		t.Errorf("lab sign-in with no Mac: %v", err)
	}
	if got := strings.Join(asked[:3], ", "); !strings.HasPrefix(got, "POST /api/devices/m2-max/sign-in, GET /api/devices/m2-max/sign-in/t1?wait=") {
		t.Errorf("asked: %s", got)
	}
	if !strings.Contains(usage, "lab sign-in <mac> [--replace]") {
		t.Error("lab's help does not name sign-in")
	}
}
