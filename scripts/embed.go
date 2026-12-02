// Package scripts carries lab-only-autounlock into lab, so lab lend can offer
// it on a Volunteer's Mac, which has no checkout of this repository.
package scripts

import _ "embed"

// LabOnlyAutounlock is lab-only-autounlock (docs/encrypted-macs.md).
//
//go:embed lab-only-autounlock
var LabOnlyAutounlock []byte
