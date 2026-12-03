# Mac handles, 2026-11-29

ADR 0006, its first part: every lab Mac has a public handle, and the privacy page is gone. What the release that carries it must show on the real lab, through the Lab address, before this note says pass. Written before that release; nothing below has been run on the lab yet.

1. `lab status` lists every Mac with a HANDLE: the Lab-owned Macs that were signed in at the old site validated, under the account that signed them in; any other Lab-owned Mac under the lab's first Admin, not validated; each Volunteer's Mac under its Volunteer.
2. `lab device m2-max --handle @<a Maintainer>` refuses while the Mac is signed in from the Mac as another account, and names that account; with `--replace` it gives the handle, not validated, and "Agents" gets one line. The People record has the line.
3. Signed out, `/reports`, a report's page and `/api/v1/reports.json` show the Mac's handle with its state; `reports.csv` ends each row with the bare handle and its state.
4. A matrix square's tooltip names the Macs behind it by handle, each once.
5. `/privacy` answers 404 with no redirect, the footer links `/terms` alone, and `/terms` is the same text, its sha256 unchanged.

Result: waits for the release
