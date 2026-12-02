package scripts

import (
	"bytes"
	"os"
	"testing"
)

// lab lend runs this copy on a Volunteer's Mac, which has no checkout.
func TestLabOnlyAutounlockIsTheScriptInThisFolder(t *testing.T) {
	b, err := os.ReadFile("lab-only-autounlock")
	if err != nil {
		t.Fatal(err)
	}
	if len(LabOnlyAutounlock) == 0 || !bytes.Equal(LabOnlyAutounlock, b) {
		t.Fatal("LabOnlyAutounlock is not scripts/lab-only-autounlock")
	}
}
