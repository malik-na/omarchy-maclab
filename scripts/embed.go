// Package scripts embeds repository scripts shipped inside the lab CLI.
package scripts

import _ "embed"

// LabOnlyAutounlock is scripts/lab-only-autounlock, embedded so `lab autounlock`
// can run it without a repository checkout.
//
//go:embed lab-only-autounlock
var LabOnlyAutounlock []byte
