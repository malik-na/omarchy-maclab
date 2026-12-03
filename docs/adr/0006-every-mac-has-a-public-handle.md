---
status: accepted
---

# Every lab Mac has a public GitHub handle, and the lab's one command is `lab`

A report named nobody to the public: handles on reports and Mac sign-ins were for Maintainers, and a run was a Verified run or a Community run and no more. Nobody outside could tell whose Mac stood behind a run, or why a Lab-owned Mac's runs had turned into Community runs. We decided that every lab Mac has a Mac handle, a GitHub handle pinned to the account id and shown as the account's handle now, and that it is public, with its state: validated (signed in from the Mac as an M team member, so its runs are Verified runs), not on M team, not validated (assigned by a Maintainer, not signed in from the Mac's current Machine key, the one it used last) and retired (the Mac was Retired; the handle stays, greyed). A Mac with none says "no handle". It shows on Reports, a report's page, the Mac's page, `lab status`, `lab device`, the matrix's and Macs' tooltips, `/api/v1` and the CC0 exports, the bare handle. Who a Mac was signed in as when a report came stays stamped on the report and is shown to nobody; past verdicts are never stamped again.

The handles live in reports.db, which renders the public pages without labd.db. A Mac there is one device under an opaque device key, never its name, with every Machine key it has had: a reinstalled Mac stays one Mac, and the matrix counts Macs, not keys or person and board. labd writes there when a Maintainer assigns a handle, a Mac signs in or out, the M team changes, a person is Blocked or Forgotten and a Mac is Retired.

The privacy page goes, with its address: what it said is the terms, the spec and this record. The terms do not change, since a change asks every Volunteer again, and the report scrubber stays.

## Decided, not built yet

- `lab sign-in <mac>`: a GitHub sign-in on the caller's own computer, then a challenge labd sends the Mac's lab-agent, which signs it with the Machine key of the Mac's desktop user. No token reaches the Mac. A Lab-owned Mac by any Maintainer at any time, a Volunteer's Mac by its Volunteer alone; the Mac's handle unless `--replace`. The GitHub account must be the caller's own, the account of their Lab token, so that an address passed to someone else signs nothing in (spec, "Data and identity").
- `lab test`, the test suite under the lab's one command, on Linux and macOS with one report format. `omarchy-m-test` goes over two Lab releases with no shim: the first ships `lab test` and the lab's jobs call it, the second, once every agent has the first, removes `omarchy-m-test`. A Machine key stays where it is; a new one is kept under `~/.local/state/lab/`. Built on Linux in Release A: `lab` for Linux on arm64 carries the Python engine (its scrubber needs regular expressions Go's lacks) and unpacks it for itself, off `PATH`, and schema v1 takes `tool.name` `lab`. Release B and the macOS suite are still to come.
- The command keeps the name `lab`: "maclab" is Chris Kearney's project.

## Considered options

- **Keep handles for Maintainers.** Rejected: the public could not tell a Verified run's Mac from another, and the M team's own Macs were anonymous on their own lab.
- **A handle column on reports.** Rejected: a stamp is what was true at upload, and a handle that follows renames, Blocks and forgettings would have to rewrite past rows.
- **Count machines by person and board, as the old site did.** Rejected for a Mac the lab knows: two Macs of one board signed in by one Maintainer counted as one. Runs of a key no Mac holds are still counted the old site's way.
- **Keep the privacy page.** Rejected by the owner: it repeated what the terms and the spec say. A forgetting is asked for on the person's own page; the lab names no mail address.

## Consequences

- A Block or a forgetting takes the person's handle off every Mac; the edge can still serve a kept page with it until the owner purges the cache.
- A Maintainer's `--replace` signs the Mac out: its runs are Community runs until the new handle signs in from the Mac.
- A Volunteer's handle is public on their Mac, with no notice and no grace period.
- The old site's parity tests compare only the fields the old site had.
