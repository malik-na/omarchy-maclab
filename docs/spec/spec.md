# Omarchy Mac Lab: locked architecture and migration spec

Locked 2026-11-14 (Brisbane). Written from the 32 resolved tickets of the map beside this file (`map.md`, `issues/`). Every statement is a ticket's Answer or a dated note on it, given in its final state, except the decisions S1 to S15 (section 19), which the owner made on 2026-11-14 to settle what the tickets left open. The ticket named in brackets after a decision holds the reasoning. Terms are those of `GLOSSARY.md` at the repository root; "M team member" means a member of the Omarchy M team.

Building the merged codebase and running the Cutover are a separate effort.

ADR 0007 moved the pages and browser sign-in to the web. Section 19 records the changes to the locked spec.

## Contents

1. Open conflicts
2. Purpose and scope
3. People and access
4. Macs: joining, Leases and Qualification
5. The server: processes, data, sign-in, screens
6. The Front door and the Alias
7. Out-of-band control
8. The Builder and builds
9. Publishing, Releases and verdicts
10. CLIs
11. Repository and release pipeline
12. Hardening
13. Operations
14. Terms and privacy
15. Fleet move
16. Cutover
17. Not verified, and tests owed
18. Out of scope
19. Where a later ticket changed an earlier one
20. Where each ticket landed
21. Package sets and Compare
22. Performance

## 1. Open conflicts

One, opened on 2026-11-28 (below). Eight points were found while this spec was written and reviewed; the owner settled all eight on 2026-11-14 (Brisbane). Seven more came from drafting the build plan (`build-plan.md`) and were settled the same day. Together they are decisions S1 to S15: listed in section 19, stated in place in the sections they belong to, and carried as a dated note on each ticket they touch.

- **Signing the macOS runner's package** (opened 2026-11-28, Brisbane; section 22, "Setting up macOS"). Gatekeeper trusts a package signed with a Developer ID Installer certificate and notarized by Apple. That certificate and the notary credentials are secrets the release workflow does not hold, and section 11 allows it one (`RELEASE_SIGNING_KEY`). Either they join it in the `release` environment, under the same reviewer and tag rules, or the package is signed and notarized outside GitHub when the owner approves a release. The owner decides.

## 2. Purpose and scope

- Omarchy Mac Lab tests Omarchy on real Apple Silicon Macs and publishes what it finds. It is one platform that replaces maclab and omarchy-m-testing: one repository, one server binary, one origin. (map, "Settled while charting")
- **Stack.** labd runs as a native Go binary under launchd on macOS and keeps its data in SQLite in WAL mode. The web runs beside it under its own account. `cloudflared` routes requests by host and path (section 6).
- **The web.** One production build serves the Lab address and the Docs address. labd serves the API, the install lines and the report-deletion pages. A deletion link works with the web stopped. Those pages carry their styles with them and the form carries the link's secret. Neither page needs a browser session.
- **What is rewritten.** Only the site (Rails to Go), with unified data, sign-in and interface. maclab's agent, recovery ladder and ESP code carry over. (map)
- **Hard fork.** MIT, history kept, depending on nothing from Chris Kearney, who is unreachable. No remote, schedule or review follows his repository; a single commit from it, or from the forks of Naeem Malik, Scott Jones or Joshua Warren, can be copied in by hand. ("Fork mechanics and upstream policy")
- **Chris's deployment** at `maclab.chonkbase.net` keeps running and is outside this effort. Nothing is read from or written to it on anyone's behalf. The lab starts from the `omarchy-gpu` labd's data and the old site's reports. (map; "Moving the fleet")
- **Where it runs.** The Mac mini at home (`Mac17,16`, M5 Pro 18 cores, 64 GB, 1 TB, macOS 27.2.1): dedicated, headless, always on, on macOS. It takes over `oobd` and `lab-builder` from the M4 Pro, which keeps no role and is never a test target. (map; "Mac mini bring-up"; "Out-of-band wiring")
- **Where it answers.** `lab.omarchy-mac.org`, the Lab address, for public results and lab control. Also `docs.omarchy-mac.org`, the Docs address, where the lab's knowledge base for contributors is read: nothing is signed in, enrolled or uploaded there, and it is not a second Lab address. No inbound port at home; the home address is never published. (map; "The front door"; ADR 0007)
- **Names.** The product is Omarchy Mac Lab. `omarchy-maclab` is only the repository. "maclab" alone means Chris's project. Every message a command or a Notice shows says "Omarchy Mac Lab". ("Fork mechanics and upstream policy"; "Operations leftovers")
- **Reliability.** Best effort, no uptime promise: a status page served by the lab, the house battery in place of a UPS, backups in the house with the databases also off-site, auto-restart, and alerts to the owner's Signal group "Agents". ("Operations bar")
- **Automation.** Everything is code and scripts in the repository. The owner does every step that needs a password, an account, a purchase, a cable or a message; any purchase is confirmed with item and total first. (map; "Cutover and shutting the old site down")
- **Size of the port.** About 3,500 lines of Ruby and 1,063 of ERB over 3 tables: 19 public routes, 9 API and export endpoints, 11 admin routes. Its acceptance corpus, reused unchanged: the report schema, catalogue v18, the macOS reference, `candidate_sets.yml`, 5 golden, 1 benchmark and 2 signed reports, 3 signed sign-in documents, 11 production reports with expected builds, the installer tests and `release/smoke.sh`; 224 Rails test cases are translated. ("Site parity inventory")

## 3. People and access

### Kinds of people

A Person is one GitHub account, kept by its numeric account id; the handle is a label that follows renames. Maintainer is a role; a Volunteer is whoever lends their own Mac, so one person can be both. ("People and access"; "Data and identity")

| | Signed in, no role | External volunteer | M team member | Maintainer | Admin |
|---|---|---|---|---|---|
| Lends own Macs | sends a Request to lend | up to 5, the person approved once | up to 5 | no cap | no cap |
| Sees | public site | own Macs only | whole fleet | whole fleet | whole fleet |
| Leases a Mac and uses it | no | no | yes | yes | yes |
| Runs are Verified runs | no | no | yes | yes | yes |
| Runs Qualification and records its first verdict | no | no | yes | yes | yes |
| Baselines, Promotion, changing or revoking a verdict, enrolling and removing Macs, builders, Hide and Show, People | no | no | no | yes | yes |
| Adds and removes Maintainers | no | no | no | no | yes |
| Overrides a Volunteer's Mac's Availability window if required | no | no | no | no | yes |

("People and access", as changed by "Leases for the M team"; "Volunteering a Mac")

- **Admin.** A Maintainer who may also add and remove Maintainers and override a Volunteer's Mac's Availability window if required. Admins are named in the server's configuration by account id, on no screen. The owner is the only one at the start. ("People and access"; "Data and identity")
- **Maintainer.** Every Maintainer belongs to the Omarchy M team. A Maintainer's own Mac is a Volunteer's Mac like anyone's. The old site's admin powers (hide, show, delete reports; sign a Mac out; open-issue links) are Maintainer actions; there is no separate site admin. ("People and access")
- **M team member.** Rights attach to the mark, not to lending: a member with no Mac enrolled sees and leases the same. ("People and access")
- **External volunteer.** Sees only their own Macs, with their jobs, logs and screens. ("People and access")
- **The team record.** A Maintainer marks each person as M team on People. The mark is tied to the account id; marking a handle looks it up on GitHub at once and pins the id, so nothing waits for a first sign-in. The Signal group stays the definition; nothing syncs with it and the lab stores no phone number or Signal id. ("People and access"; "Data and identity")
- **Tester is retired** as a role. `runs=tester` stays as an alias. ("People and access")
- **Leaving the M team.** Earlier runs stay Verified runs, later ones are Community runs, Leases end at once. The person's Macs stay enrolled with no new approval: they become an External volunteer and keep leave to lend, under the cap of 5 (above it they keep what they have and add none). Lending no Mac, they return to "no role". ("People and access"; "The remaining screens")
- **What others see of a person.** Every lab Mac's GitHub handle, its Mac handle, is public, with its state: on Reports, a report's page, the Mac's page, `lab status`, `lab device`, the matrix's and Macs' tooltips, `/api/v1` and the CC0 exports (ADR 0006). Who a Mac was signed in as when a report came, stamped on the report, is shown to nobody. M team members also see handles on the fleet (whose Mac, who holds which Lease). ("Data and identity", as changed by ADR 0006)
- **Mac handles.** A Mac handle is pinned to the account id and shown as the account's handle now, read again on a sign-in, an assignment or `lab device <mac> --refresh`; nothing asks GitHub otherwise. A Lab-owned Mac starts with the lab's first Admin's handle, a Volunteer's Mac with its Volunteer's, and a Mac the lab knows only by a Mac sign-in with that sign-in's. A Maintainer assigns another with `lab device <mac> --handle @x` or on the Mac's page, audited in the People record and told to "Agents" in one line; a Blocked account, or one that asked to be forgotten, is refused. Its four states, each an icon with its words: validated (signed in from the Mac as an M team member: its runs are Verified runs), not on M team (signed in from the Mac as someone off the M team), not validated (assigned, and not signed in from the Mac's current Machine key, the one it used last), retired (the Mac was Retired: the handle stays, greyed); a Mac with none shows "no handle". A sign-in from the Mac as another account takes the handle's place, audited; `lab sign-in` takes it only with `--replace`. Only `--replace` overwrites a handle the Mac signed in as: every key of the Mac signed in as another account is signed out, and the new handle is not validated. A change of the M team shows at once; a Block or a forgetting takes the handle off every Mac. ("Data and identity", as changed by ADR 0006)

### Access to a Mac, in three rules

1. A Maintainer may do everything on a Mac they lease; Admin may also act on a free Mac.
2. An M team member may do the same on a Mac they lease, except what stays with Maintainers: baselines, Promotion, revoking a verdict, ending someone else's Lease, and managing Macs, people and builders.
3. On a Volunteer's Mac the Access level limits what runs, for everyone, and `lab-agent` enforces it.

A Maintainer needs no Lease to cancel a job, end someone else's Lease, end an enrollment or forget a Mac, press Done, read what is finished, ask the Builder for a build, ask for a Hard reset of a Mac in Needs hands that nobody holds, or run the first baseline of a Lab-owned Mac that has none. A Volunteer needs none for their own Mac. The lab's own work is no person's and needs none either: the first baseline of a Volunteer's Mac, scheduled Performance runs, macOS runs, the Known-good refresh, the Agent rollout, the recovery ladder, the reset of an idle Mac and the Builder. ("Leases for the M team"; "Hardening inside the lab"; ADR 0008)

### Blocked, cuts and Forgotten

- **Blocked.** A Maintainer shuts an account out, with an optional reason; only an Admin blocks a Maintainer; an Admin cannot be Blocked, nobody blocks themselves, and only a person the lab knows can be Blocked. It ends sign-in, browser sessions, Lab tokens, Leases, Mac sign-ins, enrollments, the M team mark, the Maintainer role and leave to lend. Reports stay unless Hidden. The person meets one sentence, on the site, in `lab` and in `omarchy-m-test --sign-in`: "This GitHub account is blocked from Omarchy Mac Lab." Their Macs' reports still upload, as Community runs. ("Data and identity"; "The remaining screens")
- **Unblock.** One click by any Maintainer. It gives back sign-in and nothing else. While Blocked, the M team mark, Maintainer and Invite are refused for the person. ("The remaining screens")
- **Three cuts for a Lab token suspected stolen**, smallest first: revoke one token (its person or any Maintainer; it stops on the next request and its open streams end); "End all access" (every browser session, Lab token and Lease of the person ends, the Leases as when a Maintainer ends them; the person stays and signs in again; Mac sign-ins untouched; used by the person, or by a Maintainer for them, an Admin for a Maintainer); Blocked. "Sign out everywhere" is browsers only. For the whole lab the owner stops the tunnel. Afterwards every Mac the Exec record shows the thief touched is treated as read: a Lab-owned Mac is reinstalled and Joins again; a Volunteer is told. ("Hardening inside the lab")
- **Forgotten.** A person asks on their own page; a Maintainer (an Admin for a Maintainer) carries it out with one button within 30 days; it cannot be undone. What happens to each thing is in section 14. ("Terms and privacy")

### What the owner is told

"Agents" gets one line for each change of who someone is (M team mark, Maintainer, Blocked or unblocked, a Request to lend answered, an Invite), each new Lab token (who, its name, its expiry) and each cut a Maintainer makes (another person's token revoked, "End all access"). These lines carry the handle; the line for a forgetting carries none, only who carried it out and when. ("Hardening inside the lab"; "Terms and privacy")

## 4. Macs: joining, Leases and Qualification

### Kinds of Mac

- A **Lab-owned Mac** has no Volunteer; Maintainers keep it. At the start: the M1 Pro (`m1-pro`, unencrypted) and the M2 Max (`m2-max`, LUKS with `lab-only-autounlock`). ("Moving the fleet"; "Out-of-band wiring")
- A **Volunteer's Mac** belongs to exactly one person, by account id, and is a Test machine: a Mac with nothing on it, in Omarchy or in macOS, that its Volunteer cannot afford to lose or to have read. Software cannot check that; the explicit confirmation and terms acceptance on `/lend/confirm` covers it. A Mac its owner uses daily is not welcome. ("Data and identity"; "Terms and privacy")
- A Mac is in one lab at a time. ("Moving the fleet")

### Volunteering: the flow

It starts with one command from the home page or "Lend a Mac": `curl -fsSL https://lab.omarchy-mac.org/install/lab | bash`. `./volunteer` is retired; nothing looks for the lab, and every line a person is told to run names the Lab address and nothing else. ("Volunteering a Mac"; "Serving maclab.omarchy.org")

1. **Install and choose.** On an Apple Silicon Mac running Omarchy that is not already in this lab, the installer shows a menu: lend this Mac (Test machines only, default), run `lab test`, lend and test, or exit. `lab lend` can also be run directly at any time, at the Mac or over SSH, with no Lab token.
2. **Pre-checks first.** `lab lend` runs unprivileged pre-checks before touching GitHub or `sudo` (Apple Silicon, Omarchy, not already in this lab, not on a lab kernel, LUKS passphrase check, required tools). A daily Mac waiting for a passphrase stops in under a second.
3. **Sign in and confirm.** `lab lend` opens a short-lived session (10 minutes) with the Mac's detected board and Machine key, prints `<Lab address>/lend/confirm`, an 8-character code and a terminal QR code (never auto-launching a browser), and waits. Opening `/lend/confirm` signs the person in with GitHub if needed (the GitHub token never touches the Mac).
   - **Leave to lend**, needed once per person: an M team member or a Maintainer has it; a person with an Invite has it; anyone else sees the Request to lend form inline on the same page (model pre-filled) and the terminal exits cleanly without `sudo`.
   - **Confirm.** With leave to lend and under cap, the page shows the detected model, an editable Mac name, the Test machine rule and terms, and an explicit button to accept terms and lend the Mac (or Cancel). If the Machine key is currently signed in as another handle, the page asks to confirm replacing it.
4. **On the Mac.** On approval, `labd` hands the waiting terminal a one-time 10-minute enrollment token. `lab lend` downloads `lab-agent`, verifies its signature against the compiled-in release key, and runs `sudo lab-agent setup` (reading the token from stdin). If the Mac is in another lab, setup asks once, notifies that lab best-effort (refusing to yank a Lab-owned Mac), removes the old setup, and enrolls here. Enrollment and Mac sign-in complete atomically so the Mac handle arrives signed in.
   Setup's last question offers to set up the Mac's macOS too (section 22, "Setting up macOS"), except under `lab lend --and-test`, where `lab test` runs first and `lab lend` offers `sudo lab-agent setup-macos` afterwards so a pairing reboot never interrupts testing.
5. **Arrival.** The Mac is at Qualification with publishing off and its Availability window open (`always`). Setup prints a one-line note pointing to My Macs to change the Availability window. The lab queues its first baseline itself. With "Lend and test" (`lab lend --and-test`), `lab-agent` holds off its first check-in until `lab test` finishes.
6. **Afterwards.** My Macs shows the Mac, its records and its jobs. Leaving is one click or one command.

**Request to lend.** Can be sent on "Lend a Mac" (`/lend`, which is publicly readable signed out) or inline during `lab lend` on `/lend/confirm`. The form takes the Mac's model from the site's list (or the Mac's detected board if not yet catalogued), an optional note and an optional contact (free text, Maintainers only). One per person; it waits until answered or withdrawn. The lab sends the person nothing: "Lend a Mac" shows waiting (date, Withdraw), approved (the single install command) or declined (date, the Maintainer's optional one-line reason, "Ask again", which works at once). Approval is of the person: it stands when their last Mac leaves; Blocked takes it back. ("Volunteering a Mac")

**Invite.** A Maintainer names a GitHub handle on People; the lab pins the account id at once; that person has leave to lend from their first sign-in. Nobody enrolls a Mac in another person's name. Lab-owned Macs keep the Maintainer's own enroll path (`lab enroll`), with the Join command shape and pre-checks. ("Volunteering a Mac"; "CLI changes")

**The Join command (Lab-owned Macs) and `lab lend` tokens.**

- For Lab-owned Macs, `lab enroll` produces one short line, `curl -fsSL https://lab.omarchy-mac.org/join | LAB_JOIN=enr_… bash`: the enrollment token travels in the environment of the person's own shell, readable only by them and root, never in an argument or a URL; then only in a header and on stdin; the agent downloaded with the token; then `lab-agent setup`, which asks its questions on the terminal. The agent the Mac installs carries its own signature by the release key, checked against the key pinned in `/join` (or compiled into `lab` for `lab lend`). The `/join` script holds no secret, is served to anyone and is never cached, and a download of it cut short runs nothing. ("Volunteering a Mac"; "Hardening inside the lab")
- For Volunteer Macs, `lab lend` mints a one-time 10-minute enrollment token only after browser confirmation on `/lend/confirm`, bound to the session's challenge and Machine key; no Lab token and no device flow ever touch the Mac. One unused token per person; a new one cancels the old.
- One Mac, once: the first Mac to use it binds it and may run the command again if setup was interrupted; any other Mac is refused.
- Setup tests the token before anything changes, fails once without retrying and names the case: expired or used; too many refused attempts from this network (wait 15 minutes); challenged at the edge. Blocked, cap reached and name taken are refused at enrollment with the reason.

("Volunteering a Mac")

**The cap.** Every enrolled Mac a person is Volunteer of counts toward 5; an unused Join command counts as one; Macs that left do not. A Maintainer can raise one person's cap on People. Maintainers have none. ("Volunteering a Mac")

**Naming.** Edited on `/lend/confirm` before approving. The suggestion is the Mac's model alone, numbered on a clash. Lowercase letters, digits and dashes, up to 31, unique in the lab. The page says who sees it: Maintainers, the M team, the Lab group and the notice service; never the public site. No rename; a Mac that leaves frees its name. ("Volunteering a Mac", as changed by "Terms and privacy")

**Pre-checks**, all before the terms, before the token is used and before anything changes:

| Check | On failure |
|---|---|
| An Apple Silicon Mac on Linux, and the system is Omarchy | Stop |
| Run as yourself, with sudo | Stop |
| Already in this lab | Stop: names the Mac, points to My Macs |
| In another lab | Names it and asks once; on yes the Mac notifies it best-effort (proceeding locally with a warning if unreachable), removes the old setup, and enrolls. Lab-owned there: stop, ask that lab's Maintainer |
| Running a lab kernel | Stop |
| The disk waits for a passphrase | Stop, naming two ways out: reinstall without encryption, or `lab-only-autounlock` for a lab-only install (whoever holds the Mac can then read that disk) |
| The bootloader cannot restart unattended, tools missing, under 300 MB | Stop, naming each |
| The system cannot be snapshotted | Warn: no Installed runs on this Mac |
| A laptop on battery | Warn: jobs start only on AC power |

A failed pre-check or a declined terms prompt is never reported to the lab. ("Volunteering a Mac"; "Moving the fleet")

**What the person is told**, on "Lend a Mac" and `/lend/confirm`:

| | The lab may |
|---|---|
| **Qualification** (every Mac starts here) | Restart the Mac into test kernels, the M team's own included, and back; run its own tests; collect hardware facts, logs and test output; see the screen and the live journal while a job or a Lease holds the Mac. Who: Maintainers, and M team members holding a Lease |
| **Full** (the Volunteer chooses it, on the Mac) | Also a root shell, their own scripts, staged Mesa |
| **Never** | A Hard reset. Anything outside the Availability window or on battery. Publishing its reports unless the Volunteer turns that on |

Installing a Release and rolling back is not offered on a Volunteer's Mac until Rollback exists. ("Volunteering a Mac", as changed by "Publishing, Releases and verdicts" and "Terms and privacy")

**Arriving.** A Volunteer's Mac arrives at Qualification with publishing off and its Availability window open (`always`); setup prints a one-line note pointing to My Macs to change the Availability window. Joining from another lab resets to Qualification and publishing off; a window it already had is kept. The first baseline is queued by the lab itself, no Maintainer step; a failed one is shown and posted, and a Maintainer looks. My Macs shows "no window yet", "first check pending (restarts twice)", "ready". ("Volunteering a Mac")

**Controls: the Mac sets the ceiling, save the weekly schedule.** Only the Mac gives Open now, raising to Full and turning publishing on: `sudo lab-agent …` at the Mac; My Macs shows each command. A Volunteer sets their Mac's weekly schedule either at the Mac (`sudo lab-agent window …`) or on My Macs, signed in or with their Lab token (add a window, `always` included, or remove one). Other Maintainers and M team members cannot change it, but an Admin may override a Volunteer's Mac's Availability window if required (on the Mac's page or `POST /api/devices/{name}/window` with their Lab token: setting or replacing the weekly schedule, `always` included, or clearing a Pause). labd keeps a change made on the site and hands it to the Mac at its next check-in; the Mac enforces its window itself, labd down or not, and My Macs shows the change pending until the Mac holds it. The last change wins — an Admin override replaces what was set until the Volunteer changes it again, Pauses, or Leaves — and each change is in the Mac's record (naming the Admin on an override) and posted to the Lab group; an Admin override is also posted to "Agents". The trade-off: a stolen session or Lab token of that Volunteer, or of an Admin, can widen the Mac's window, which before took the Mac itself. Otherwise the site only takes away, and undoes only what it took: Pause (until a time or Resume), Limit to Qualification (until "Remove limit"), Leave. Pause and Limit stop a running job as a closing window does and end a Lease. Two controls on the site give: the weekly schedule (and an Admin's override of it) and accepting changed terms. Lab-owned Macs have no window. ("Volunteering a Mac"; "Terms and privacy")

**The weekly schedule** is days and hours in the Mac's local time, `mon-fri 19:00-07:00`; `00:00-24:00` is a whole day, and `always` (every day, every hour) leaves no gap at midnight. ("Volunteering a Mac")

**Leaving.** By the Volunteer from My Macs (asks twice) or `sudo lab-agent leave`; by a Maintainer; by the Volunteer being Blocked or Forgotten. On the Mac: any job stops, the Mac returns to its own system, and the lab's boot entries, staged kernels, units, settings files and device secret are removed; the `lab-agent` program, the Audit log and the Volunteer's own window and Access level stay, with the one command that removes them named. In the lab: the record is Retired at once, its name is free and it stops counting toward the cap; screenshots, serial log and baselines are deleted; jobs, results, the Audit log copy and the Mac's record stay for Maintainers. A Mac not reaching the lab when ended from the site finishes leaving when it next does. ("Volunteering a Mac")

**Records and the Lab group.** Every event of this flow is recorded and posted to the Lab group, one line each, as it happens; a failed send never blocks the event. Requests to lend, Invites, a raised cap and Join commands go in the People record; a Mac's Join, first baseline, window changes, Pause, Open now, Resume, Access level and publishing changes go in the Mac's record; a Mac leaving goes in both. A line about a Mac names the Mac only. A line about a request, an Invite or a Join command names the Maintainer who acted, never the person asking. Refused enrollment tokens are logged, not posted. A window opening or closing on schedule is not an event. No limit on lines: a person who floods the group is Blocked. The Mac's record is read by its Volunteer on My Macs and by Maintainers and the M team on the Mac's page; the People record is for Maintainers. ("Volunteering a Mac")

### A Volunteer's Mac and the lab's own software

- `lab-agent` always comes from the lab server, and the lab puts it on every enrolled Mac by itself, a Volunteer's as well as a Lab-owned one: the Agent rollout (owner, 2026-11-27; the terms do not change). A Mac whose lab-agent is older than the first that returns to itself when a new one does not run well (0.11.0) is updated once by hand, as nothing would bring it back: a Lab-owned Mac by Admin's `lab agent-update`, a Volunteer's by its Volunteer's `sudo lab-agent update` at the Mac, which My Macs then shows them. Until a Mac has the lab-agent a feature needs, labd's "needs agent X or later" refusals apply. No fleet-wide minimum agent. ("Repository layout and release pipeline"; "CLI changes"; "Terms and privacy")
- A Volunteer's Mac never gets a Hard reset: it recovers by network means and its own watchdog, then its Volunteer is asked. ("Out-of-band wiring")
- Before each job the lab installs the latest `lab`, which carries the test suite, on the Mac from the lab's install line for lab, checking its signature, and runs `lab test` (in Preview that line serves the Release candidate: decision S4). A lab-agent from before `lab test` installs `omarchy-m-test` from the test tool's own install line, which serves it until Release B. ("Cutover and shutting the old site down"; "Terms and privacy")

### The Lease

`lab-agent` (the running agent) does not change for Leases; everything is labd, `lab` and the interface. ("Leases for the M team"; "CLI changes")

- **Whose.** A person's: the account id on the server, the handle in the field the agent already has, the free-text holder label kept inside it.
- **Which Macs.** Any Lab-owned Mac and any Volunteer's Mac inside its Availability window, at either Access level; only a Mac that has passed its baseline and has not left. Not a Mac running a job until the job ends, save for the person whose job it is, whose Lease keeps the Mac once it ends; a Lease holder still renews.
- **How long.** 4 hours by default for everyone. A Maintainer may ask for up to 24 hours; the M team may not. On a Volunteer's Mac it is cut to the window's end.
- **Renewal.** At any time; the end becomes 4 hours from now. No count limit and no idle rule.
- **One per Configuration** for the M team, counted per person; a second is refused, naming the one held. Maintainers are warned and may go on.
- **The Configuration** is worked out by labd: the board from check-in; for a board with one Configuration, from a table in the repository; otherwise both core counts from the kernel log of the Mac's latest job on its Known-good kernel: the CPUs from `smp`, the GPU cores from the asahi driver's `Active cores` line or, on M3, the aurora driver's `active / slots` line. A count a later log lacks keeps the one an earlier log gave. A GPU count no Known-good log has comes from the log of any kernel the Mac booted: its active cores are the chip's, while a test kernel's command line can bring up fewer CPUs. It never replaces a GPU count labd already keeps. Nobody sets it by hand. Macs of one board whose counts are unknown count as the same Configuration until the lab reads them.
- **What it fences.** Jobs (`lab run`, Mesa jobs, crash tests, retries and the boot flow), `lab exec`, Hard reset and Proving reset, Promotion, `lab sign-in` of a Lab-owned Mac, the live screen and the journal, Installed runs, freeze-entry and recovery mode. Each needs the person's own Lease, a Maintainer's too; a refusal says how to take one (`lab lease <mac>`). An M team member cancels only their own jobs. Under another person's Lease a Maintainer may still cancel a job or end the Lease.
- **Jobs.** The Lease is asked when a job is taken and again when it starts. A job that reaches its start without its person's Lease (it ended, or another person took the Mac meanwhile) is cancelled with words that say to take a Lease and submit the job again; none waits. A Compare and a Performance rerun take the Lease themselves when the Mac is free and give it back when they end.
- **Admin.** Admin may also act on a free Mac without a Lease: run a command or a job, reset, promote, sign a Lab-owned Mac in, and watch. Never under another person's Lease; a Volunteer's Access level and Availability window bind Admin too, and what is never done on a Volunteer's Mac (resets, Installed runs, Promotion) still is not. Agent update by a person is Admin's alone, on a Mac free of any Lease. Each act without a Lease is one line to the Lab group, naming the Admin by handle, the Mac and the act, and a line in labd's log; watching is one line when the watch begins and none again for that Admin and Mac within the hour. A `lab exec` without a Lease is marked so in the Exec record. Nothing is posted for an act under Admin's own Lease, nor for a refusal.
- **No baseline, no Lease.** A Mac with no recorded Known-good kernel takes no new Lease. Any Maintainer may run a plain baseline on a free Lab-owned Mac whose recorded Known-good kernel is empty without a Lease (recorded in labd's log and posted to the Lab group with their handle, as Admin's unleased acts are); that covers both initial enrollment and a Lab-owned Mac whose later baseline after a kernel update cleared `KnownGood` and failed, once its Lease is over. Retries while `KnownGood` is empty work the same way, and for Maintainers only one unleased job may be in flight on the Mac at a time. Nothing else opens up on such a Mac, and a baseline while a Known-good kernel is still recorded needs the person's own Lease. A Volunteer's Mac gets its own from the lab.
- **Others wait.** A leased Mac refuses everyone but its holder, Admin included, naming the holder and the end time, and labd's scheduled refresh skips it. A Maintainer who needs the Mac ends the Lease, which is recorded.
- **Hard reset.** A Lease holder may Hard reset the Lab-owned Mac they hold, and Admin a free one. A Maintainer may also ask for a Hard reset of a Mac in Needs hands that nobody holds; in any other state they take a Lease first, which a Mac that is offline or in Needs hands still gives. ("Out-of-band wiring")

("Leases for the M team", as changed by "Hardening inside the lab" and "CLI changes")

| How a Lease ends | Running job | Holder's queued jobs and exec |
|---|---|---|
| Released by the holder | finishes | none left to run; sessions cut |
| Runs out with a job running | the Lease is extended until that job ends, no further; the record says "extended" | canceled and cut at the original end |
| Runs out, nothing running | | canceled and cut |
| Ended by a Maintainer | canceled as `lab cancel` does; the Mac returns to its Known-good kernel | canceled and cut |
| Holder leaves the M team, is Blocked, is Forgotten, or "End all access" is used | same as ended by a Maintainer | canceled and cut |
| Window ends, Pause, Limit, or the Volunteer lowers the Access level | stopped by `lab-agent` as today | queued jobs canceled at their start, saying to take a Lease and submit again |

A job that ran under a Lease is never retried by labd itself. The lab's own jobs queued before the Lease run when it ends. ("Leases for the M team"; "Hardening inside the lab"; "Terms and privacy")

**Reading.** The M team reads every job, result and collected file on the fleet. Live views (screen, journal) only under one's own Lease, a Maintainer's too, and Admin's also on a free Mac. The Audit log is for Maintainers and the Mac's Volunteer. ("Leases for the M team")

**Records.** labd keeps, for every Mac, each Lease taken, renewed, extended, released, expired and ended, with who and why, shown beside the Audit log and on the person's record. The Volunteer sees on My Macs who holds the Lease (handle, kind) and until when. ("Leases for the M team")

**The Lab group** (Signal group "Omarchy Mac Lab"): one line for each Lease taken (handle, Mac, until when), released or expired, or ended by a Maintainer or by the holder leaving the team or being Blocked (who and why). Renewals and extensions are not posted. A Volunteer's Mac is named by its Mac name only. Once a day at 08:00 Brisbane: one summary of each Mac with its Configuration and state (free, leased by whom until when, running a job, outside its window, Paused, not seen), the count of Requests to lend waiting, and a link to Macs. Members: M team members who want it, added by the owner by hand, plus the lab's sender (the owner's own number when the sender is linked to it); no External volunteers. The lab only sends, reads nothing from the group and stores no phone number. A failed send never blocks a Lease. ("Leases for the M team"; "Volunteering a Mac")

### Qualification of a Release

- An M team member may freeze a Release's manifest and a Mac's entry and run Installed runs, each under their own Lease on that Mac, one per Configuration. ("Leases for the M team")
- Until Rollback exists on real Macs the lab refuses an Installed run on a Volunteer's Mac, through `lab`, the site and a direct request. Qualification runs on Lab-owned Macs only, and no Install operation runs anywhere. ("Publishing, Releases and verdicts"; "Hardening inside the lab")
- Baselines and Promotion stay with Maintainers. ("Leases for the M team")
- The verdict and the Releases page are in section 9.

## 5. The server: processes, data, sign-in, screens

### The mini

- Reached as your account over SSH on the LAN (Ethernet, its address reserved on the router) and on the tailnet. `sudo` asks for a password. Wi-Fi is off. ("Mac mini bring-up"; "Operations bar")
- **FileVault stays on.** After an unplanned restart the lab is Dark until the owner Unlocks it. Planned restarts use `fdesetup authrestart` and need no Unlock. ("Operations bar")
- **No login session; everything is a LaunchDaemon.** ("Operations bar")

| Runs as | Processes |
|---|---|
| the unprivileged `lab` account | labd, Litestream, the backup job, the Dead-man switch's ping, `cloudflared` |
| root | the Out-of-band controller (`oobd`), the Builder (`lab-builder`), `tailscaled`, one LaunchDaemon that starts `container` before the Builder polls, and the auto-deploy, which Deploys each newer Lab release (it asks GitHub every five minutes without signing in: 12 of the 60 questions an hour GitHub allows the house's address; never during a Deploy or a Maintenance run), and never a version that is held (section 11, "Reaching people, Macs and the mini") |
| the web's own account, which cannot read the lab's data or secrets | the lab's web |

("Operations bar"; "`container` without a login session"; ADR 0007)

- The lab's Signal sender is `signal-cli` on the mini; its secrets, like every secret the port brings, are files of the `lab` account. It is either a linked device of the owner's own number (`scripts/mini/signal link`, the owner's choice) or a number of its own (`scripts/mini/signal register`). Linked, the mini holds keys that read the owner's Signal, and every line comes from the owner's own number. `link` shows the `sgnl://` link only as a QR code, drawn by the lab's own binary (`labd qr`, from the Deployed build, the link on its input); the link is never on the terminal as text, an argument, a file or a log. ("Operations bar"; "Hardening inside the lab")
- **`container`.** A root LaunchDaemon runs `launchctl asuser <uid> sudo -n -u <user> container system start --enable-kernel-install` at boot, which puts the API server in `user/<uid>` with nobody logged in. `lab-builder` never starts the service. Health checks and restarts go through the same wrapper or over SSH. The same LaunchDaemon checks the server every minute and starts it again through that wrapper; "Agents" gets a line on each change (decision S11). Proved with your account; another account needs the same check once. ("`container` without a login session")
- **Tailscale.** The open-source `tailscaled` system daemon replaces the Standalone app; the mini rejoins as a new node tagged `tag:lab`. SSH stays OpenSSH with keys after Unlock; Screen Sharing stays on, from the LAN and the tailnet. ("Operations bar")
- **Tools on the mini.** Any tool with a Homebrew formula comes from Homebrew (7.0.13 at `/opt/homebrew`): `cloudflared`, `tailscaled`, Litestream, restic, and `signal-cli` with its Java. Their versions follow Homebrew and are checked in the Maintenance run; this replaces "No Homebrew" and the pin by version and checksum for those tools (decision S10). No daemon runs from `/opt/homebrew`, which the admin account can write: set-up and each Maintenance run copy the Homebrew tools the lab uses into a root-owned folder and every daemon runs from there; the previous copy is kept, so a bad upgrade has a way back (decision S14). A tool Homebrew ships as a wrapper script on a Java tree, as `signal-cli` once was, is copied with its whole Java beside it and the wrapper's paths pointed at the two copies; anything else in a copy that names `/opt/homebrew` is refused. `container` (Apple's package) stays pinned by version and checksum in the repository and installed by script; the lab's own reset tool comes in the server bundle. The owner can be at the mini's own screen for the first set-up if required, so the Command Line Tools prompt, the reason "Operations bar" gave for the ban, is no obstacle then. In normal running no script of the lab's on the mini may need `python3`, `git` or `cc`. The mini compiles none of the lab's own software. ("Operations bar"; "Repository layout and release pipeline")
- **Node** (ADR 0007; on the mini from the plan's step 2.2, and not before). The web runs on a Node that comes in the Lab release, pinned by version and SHA-256: an exception to decision S10, for Node has a Homebrew formula and is never installed from it. Nothing of the web is built on the mini, and no script of the lab's on the mini may need Node.
- **Kept names.** Everything an enrolled Mac or a stored record carries keeps its `maclab` name: the `MACLAB_*` variables (38 at the fork; `MACLAB_BUILDER_TOKEN` goes, section 12), `/var/lib/maclab`, `/etc/maclab`, `~/.config/maclab`, `~/.local/share/maclab`, the systemd units, `com.maclab.oobd`, the kernel command-line keys, the 17 schema ids, the ESP names. No binary is renamed, but for one: `lab test` replaces `omarchy-m-test` over two Lab releases, with no shim. Release A ships `lab test` and the lab-agent whose jobs run it, while `/install` still serves `omarchy-m-test` for the lab-agents not yet on A; Release B, once every agent is on A, removes `omarchy-m-test`. Its state folder, its Machine key, its report and sign-in namespaces and the builtin test's name in jobs keep their `omarchy-m-test` spelling. ("Fork mechanics and upstream policy"; ADR 0006)

### labd's listeners

- A Unix socket only the `lab` account can open, used by `cloudflared`: the only place forwarded headers and `CF-Connecting-IP` are believed.
- A loopback port for callers on the mini (the Builder, the Out-of-band controller's client side, break-glass) that believes none.
- labd and `oobd` listen on the mini only, never the LAN or the tailnet.
- **Today** labd takes any Unix connection for the tunnel's. **From the plan's step 1.4** (`docs/plans/lab-web.md`) it names each listener and keeps to each one's rules, and has one more (ADR 0007):
  - **The web's socket**: a second Unix socket, which only labd's account and the web's can open, where the web calls labd. It is the only place a Web pass is accepted ("Credentials", below). There the caller's address is the one the web passes on from the tunnel, in one header of its own, and labd believes no other forwarded header; a request there is one for the Lab address over HTTPS, as on the tunnel's socket.
  - On the tunnel's socket and on the loopback port that header and a Web pass count for nothing.
  - The web, once it runs, listens on the mini only too, each process of it on a Unix socket of its own that `cloudflared` dials. The web calls labd; labd never calls the web.

("The front door"; "Out-of-band wiring"; ADR 0007)

### The docs pages

From the plan's step 1.5 (`docs/plans/lab-web.md`) labd fetches the docs pages, `docs/site/` of this repository, when a change merges into main, with no Lab release: GitHub's webhook calls `POST /api/docs/hook` through the tunnel. Before anything else labd checks the delivery's HMAC-SHA256 signature under the webhook's secret, a file only labd's account reads, then the exact repository and `refs/heads/main`, then that its delivery id was never taken before (kept 7 days in `labd.db`); with no secret it refuses every delivery. It answers at once and fetches the commit's tarball in the background, one fetch at a time, and publishes only forward: just before the swap GitHub's compare must say the commit is ahead of the one published. Extraction is bounded: only `docs/site/` is written, of regular files and folders, with no link and no `..` anywhere in the tarball, at most 20 MB and 2,000 files, or the tarball is refused whole. A delivery taken and not yet fetched when labd stops is fetched at its next start. Each set goes to `/var/lab-web/docs/<commit>/`, which labd writes and the web's group reads, and the link `current` is swapped to it in one step; the last 5 are kept. While that folder is not there labd says so in its log and fetches nothing. `lab docs sync` does the same for main as it is now, for an Admin. (ADR 0007)

### Stores

- Two SQLite files in one process, WAL, `fullfsync`, a read pool and numbered migrations; no atomic commit across the two. In the port: the old site's row lock becomes a write transaction or upsert, timestamps are integer microseconds, ids are `AUTOINCREMENT`; its four JSON queries run unchanged. ("SQLite consolidation and replication")
- `labd.db` holds people, roles and marks, Blocked, leave to lend, Lab tokens and everything maclab keeps there. labd empties `browser_sessions` on every start because the previous release can refill it during a rollback. It keeps the table for that release and never reads it.
- `reports.db`: reports, Mac sign-ins and Mac handles, each with account id and handle. A Mac handle's Mac goes by an opaque device key, never its name, with every Machine key the Mac has had. It renders the public site without `labd.db` and holds no credential.
- `auth.db`, the web's own store, which labd never reads: the GitHub id and handle of each person who signed in through the web, and their browser sessions. It holds no e-mail address (Better Auth needs one, and is given a placeholder made from the id), no GitHub token, no browser name and no address. Who a person is lives there and what they may do in `labd.db`, joined by the GitHub id: the numeric one, read from the provider's account record and never from a field a person can change. It is not backed up: it holds nothing a sign-in does not make again.

("Data and identity"; ADR 0007)

### Credentials

None can be turned into another, with one exception once the web runs: it turns a person's session into Web passes, one for each call it makes for them. ("Data and identity"; ADR 0007)

| Credential | Held by | Made by | What it does | Ends |
|---|---|---|---|---|
| Browser session | a person's browser | GitHub sign-in through the web, which tells labd of it first | tells the web who the person is; reaches labd only as the Web passes the web makes from it | 30 days unused, sign-out, "Sign out everywhere", "End all access", Blocked, Forgotten |
| Web pass (labd accepts it from the plan's step 1.7) | the web, never a browser | the web, signed with its own key, for each call it makes to labd for a signed-in person | tells labd which person, which of their sessions and which one request the call is for; labd accepts it on the web's socket only, and decides itself what the person may do. The web's own pass names no person and is good only for the web's own calls ("Web pass", below) | after one use, or in under a minute |
| Lab token | `lab`, `lab mcp`, a person's agents | the person, on their own page | acts as the person, with their roles at that moment | left unused past its period, revoked by the person or a Maintainer, "End all access", Blocked, Forgotten |
| Mac sign-in | a Mac's Machine key | `lab sign-in <mac>` on the person's own computer (approval in the web by the signed-in person, then a challenge the Mac's lab-agent signs), or `lab test --sign-in` on the Mac (GitHub device flow; `omarchy-m-test --sign-in` until it goes) | uploads that Mac's reports as the person; decides Verified | sign-out on the Mac, the person on their own page, a Maintainer, Blocked, Forgotten |
| Enrollment | a Mac's `lab-agent` (device secret) | a one-time enrollment token | the Mac's own routes | Leaving |
| A named builder's token | the mini's Builder, in a file only root reads | a Maintainer | the Builder's routes, for its running build only | removal of the builder |
| The Out-of-band controller's token | the controller, in a root-only file; labd, in a file only the `lab` account reads (decision S1) | a Maintainer | Hard resets | as in maclab |

("Data and identity", as changed by "The remaining screens", "Hardening inside the lab", "Terms and privacy" and ADR 0007)

- **Browser session.** What a person signed in from a browser holds. Roles are read on every request, so a change takes effect at once and cuts open streams, and the lab keeps no address and no browser name for a session.
  - Better Auth, in the web and pinned to a version, runs the GitHub sign-in and keeps the session: it says who a person is, and labd alone says what they may do. Of its routes only what sign-in needs is open, and its own rate limit stays on, counted by the browser's address. Before it makes a session the web tells labd of the sign-in; labd makes or updates the person and refuses a Blocked one. The web's store keeps only a hash of a session's token and the cookie carries the token signed with a secret the store does not hold besides, so a row copied from the store signs nobody in. For that to hold, Better Auth's bearer plugin is never turned on. A session ends after 30 days unused. Better Auth's cookie cache stays off, so that an ended session stops at its next request. Every write from a browser to the web is checked by origin in the web (`Origin`, or `Sec-Fetch-Site` when there is none).
  - **labd cuts the web's sessions without keeping them.** Per person it keeps the time before which no session counts, set by a Block, "End all access", "Sign out everywhere" and a forgetting, and it refuses a pass whose session began before that time: so a cut holds at once, even with the web stopped. The web asks labd for the cuts, twice a minute and when it starts, deletes the sessions, and after a forgetting the person's whole record in its store, and tells labd it has; nothing calls into the web. A cut carries its time and reaches only what is older: the sessions begun before it and, for a forgetting, a record made before it. labd's answer to a sign-in carries any cut the web has not yet applied, and the web applies it before it makes the new session. So a person who returns after a forgetting is a new person (section 14), and no late cut touches their new record or session. A session a person ends themselves the web tells labd of first, then deletes; labd refuses a pass that names it and ends its streams.
- **Web pass** (ADR 0007). With each call it makes to labd for a signed-in person the web sends a Web pass: a JWT signed with the web's own Ed25519 key, good for under a minute and for one use, naming the person's GitHub id, their session and when it began, and the one request it is for. A browser never holds one. labd accepts it only on the web's socket ("labd's listeners"), and checks it before anything else: that it is signed by a key of the web's whose public half labd holds, with exactly its algorithm and type; that every claim holds (its issuer and audience, made after labd started, not expired, not used before, this request's method and path); and that the person is known to the lab and not Blocked, and the session began after the person's record did and after their last cut. Then labd maps the GitHub id to a Person, and applies roles and Leases as for any caller; the web holds no rule of who may see or do what. A call of the web's with no pass is a signed-out visitor's. For its own calls the web has a pass of its own, which names no person: labd accepts it only for telling labd of a sign-in or of a session that ended, and for asking for cuts. Whoever controls the web can sign a pass for anyone, Admin included: so the web runs as its own account, its key is readable by that account alone, nothing calls into the web, and labd logs the session behind every act.
- **Lab token.** Replaces maclab's Maintainer tokens; any signed-in person may make one; it does only what the person may do. Up to 10 per person, each with a name, made, expires and last used (time and address). Shown once, stored as a hash. Its period is chosen at creation: 30 days, 90 days (default) or 1 year unused, or never; every use pushes the date out. An expired token stays listed and its person can Renew it: the same secret works again. No device flow for `lab`, and no GitHub sign-in but for one command, `lab sign-in <mac>` (below; ADR 0006).
- **Break-glass.** A command run on the server itself mints a Lab token for a named person. No standing admin token on disk; `admin.token` is retired. The owner alone reaches it: SSH to the mini over the tailnet, then `lab` against the loopback listener.
- **`lab sign-in <mac> [--replace]`.** A Mac signed in from the person's own computer, with no token on the Mac and nothing typed at it. `lab` asks labd with the person's Lab token (a browser session starts none, and the token revoked, or its person's role changed, before the end ends it); labd gives an address, good once and for 10 minutes, which `lab` opens in the person's browser. The web shows the signed-in person the Mac and the GitHub account. Approval needs that person's Web pass and consumes the address. The person approving must be the Lab token's own. labd then sends the Mac's `lab-agent` a challenge as a command of no job, as a screenshot is: 32 random bytes in hex, which `lab-agent` (root) signs, under the SSHSIG namespace `omarchy-mac-lab-sign-in`, with the Machine key of the Mac's desktop user, `~/.local/state/omarchy-m-test/machine-key` or else `~/.local/state/lab/machine-key` (the state folder `lab-agent` runs `omarchy-m-test` with, so the key that signs the Mac's lab reports), read through no symbolic link and only as a regular file that user owns. labd checks the signature, ties the key to the Mac as a collected report does, and signs it in as a sign-in from the Mac does: the same Mac sign-in, Mac handle, People record line, and one line for "Agents". Who may: a Lab-owned Mac a Maintainer under their own Lease, or Admin on a free Mac, whatever the Availability window; a Volunteer's Mac its Volunteer alone, whose Mac's `lab-agent` signs only when labd says its Volunteer asked, and writes it in its Audit log. Blocked people and people who asked to be forgotten are refused. The Mac's handle stays its account's: an account other than the handle's is refused unless `--replace`, which makes it the handle, audited. A Mac offline, or one that does not answer within 20 seconds, changes nothing, and `lab` says so. `lab test --sign-in` at the Mac stays, for a Mac no lab-agent runs on, and `omarchy-m-test --sign-in` keeps working until `omarchy-m-test` goes. (ADR 0006)
- **Mac sign-in and enrollment stay separate.** The person signed in on a Mac need not be its Volunteer. A Mac holds every Machine key it has had: each report the lab collects of a job's run ties its key to the Mac, so a reinstalled Mac stays one Mac, and the matrix counts Macs, not keys. A report signed by a key another enrolled Mac holds is not published. A key a Retired Mac held, or a Mac known only by its sign-in, proves the Mac that brings it is that Mac: every key of the old one comes with it. (ADR 0006)
- **Names in records.** Jobs, Leases and each Mac's Audit log record the handle at the time, with the account id on the server. A rename does not rewrite the past.

("Data and identity"; "The remaining screens"; "The front door"; "Hardening inside the lab"; ADR 0007)

### GitHub

- The web signs browsers in with the existing GitHub OAuth app at `/auth/callback/github`. It requests identity only, with no scope. `lab test --sign-in` uses GitHub's device flow.
- A second app for development, the import rehearsal and Preview.
- labd uses GitHub to look up and refresh handles and check Macs' sign-ins. Removing obsolete OAuth callback registrations is a separate owner step.

("Data and identity"; "Cutover and shutting the old site down"; ADR 0007)

### Verified runs

- One rule: a run is a Verified run when its Mac's Machine key is signed in as an M team member at upload, whoever uploads it. The verdict, account id and handle are stamped on the report then and never recomputed.
- A Mac's handle says where it stands (Mac handles, section 3): validated is a Mac whose runs are Verified runs. Lab-owned Macs are signed in by a Maintainer with `lab sign-in <mac>`; if that Maintainer leaves the team the Mac's handle is not on M team, and another signs the Mac in again.
- A Mac signed in by someone outside the M team stays signed in; its runs are Community runs.
- Wire names stay (`/api/v1/tester_bindings`, `/api/v1/tester_requests`, the `tester` key, `tester.json`, `runs=tester`).

("Data and identity"; "CLI changes")

### What is carried from the old world

- **From Railway, all three tables whole.** `reports` (hidden ones included) with numeric `id`, `public_id`, `deletion_token_digest`, `schema_version`, `body` as text, timestamps, `hidden_at`, `machine_id`, `tester_login`. `tester_bindings` become Mac sign-ins with timestamps to the microsecond. `testers` (32 handles) become people with no mark; handles that never signed in are looked up on GitHub at import.
- **Imported reports keep the verification the old site shows on the day**, stamped once.
- **The machine-id key is reproduced**: PBKDF2-HMAC-SHA256 over the old site's `SECRET_KEY_BASE`, salt `report machine id from key`, 1,000 iterations, 64 bytes. The server keeps those 64 bytes as a permanent secret and never sees `SECRET_KEY_BASE`.
- **From `omarchy-gpu`, the whole data directory** with ids unchanged (2 Lab-owned records, 253 jobs, 90 builds, 3.9 GB), upgraded in place; everything done under its admin token is attributed to the owner. Its two Mac records are Retired at import.
- **Old links.** `/reports/<public_id>` and `/reports/<public_id>/deletion?token=<token>` work with only the host changed. From the switch to the web the deletion address is the one browser page labd keeps: its token is the credential and labd's own origin check guards its form, with no session involved, so deleting a report never depends on the web. Its form posts to `/reports/<public_id>` today. From the plan's step 1.1 it posts to the deletion address itself, the one the tunnel's routes leave to labd (section 6, "The tunnel"), and labd takes the old post as well until the switch. From the switch every other report address is the web's, and an old link to a report still opens it. (ADR 0007)
- **The import** is a re-runnable script that fills an empty `reports.db`. It is accepted only when: one known machine id is recomputed from one of the owner's Macs' public key; row counts of the three tables match the dump, hidden reports included; a deletion link issued by the old site deletes its report on the lab.
- **The dump** is taken by the import command itself, which ships in the server bundle: it reads Railway's Postgres, its address typed by the owner at a prompt, and writes the three tables to a file on the mini; the import then reads that file. No `psql`, `pg_dump` or `python3` on the mini (decision S9). Railway's certificate is checked (`verify-ca`) against a CA file the owner gives at a second prompt; beyond loopback nothing is read without it. The rehearsal import first shows the certificate chain Railway's Postgres presents, with each SHA-256 fingerprint, and keeps its last certificate as that file, so the owner looks at it before the day.

("Data and identity"; "Moving the fleet")

### The interface

**Navigation.** The web uses a dark interface with Geist and Geist Mono. Its navigation follows `/api/me`. Each section opens its first available destination. Search includes the pages and records the person may see. Docs opens the Docs address.

| Section | Destinations, subject to the person's rights |
|---|---|
| Fleet | Fleet, My Macs, Boot |
| Jobs | Jobs and each job |
| Results | Results, Models, Features, Gaps, Aurora, Reports, Data and, for Maintainers, Compares |
| Performance | Performance and each Configuration |
| Builds & Releases | Builds, Package sets, Candidates and Releases |
| People & Access | People, My account and Lend a Mac |
| Status | Status and Terms |

Results, Performance, Candidates, Lend a Mac, Status and Terms are public. A person who lends a Mac sees their own Macs. The M team sees the fleet. Only Maintainers see People, Builds and Package sets. An Admin can also make or remove a Maintainer and override a Volunteer's Availability window.

**Actions that take something away** ask twice in place: the first click turns the button into a sentence stating the effect, the second does it. Every action writes a record line with the actor and the time. ("Interface shell and People screen")

**People** (Maintainers). Top to bottom: requests (Requests to lend, and requests to be Forgotten), each with its actions; the table of people with filter chips by kind (Blocked among them), one row per person: handle, kind, their Macs, Leases held, Macs signed in for Verified runs, last seen; a sign-in by someone not on the M team shows as "not counted", a handle marked before its first sign-in as "not signed in yet"; a field to mark a handle as M team or to Invite it before it signs in; the record of who did what. A row opens in place: Role; Their Macs (End enrollments), the cap control; Leases held (End Lease); Signed in for Verified runs (Sign out); Lab tokens (name, last used, Revoke); "End all access"; Block or Unblock; Forget; that person's record lines. ("Interface shell and People screen"; "Volunteering a Mac"; "The remaining screens"; "Hardening inside the lab"; "Terms and privacy")

**A person's own page.** You (handle, kind, what it allows); Lab tokens ("n of 10", Make, Revoke, Renew); Browsers (a count, "Sign out everywhere", "End all access"); Macs signed in as you (Sign out on each); "Ask to be forgotten". ("The remaining screens"; "Hardening inside the lab"; "Terms and privacy")

**Macs.** The fleet grouped by Chip: one row per M generation that has a Mac, oldest first, with a slot for each of its Chips (M2, M2 Pro, M2 Max, M2 Ultra), but an Ultra only once the lab has one; then a row for each other Chip that has one ("Neo (A18 Pro)"); then "Board unknown". A slot for a Chip the catalogue lists and the lab lacks says "No Mac yet", with "Lend one" for who may lend; a Chip Apple never made is an empty slot. Each Mac is a card with a picture of the Mac, its screen in its state's colour, and who holds its Lease; each Mac's Configuration; each Lab-owned Mac as sighted, not sighted or no cable; an agent older than the lab's, with its version. A card's ⋯ menu holds Lease, Renew, Release on Macs at either Access level, Hard reset and "Cancel its job" for who may, and links to the Mac's page; an action the viewer cannot take now is shown greyed with why, so a Mac that takes no Lease says why. A Mac running someone else's job offers no Lease, here or on its page, until the job ends; its Lease holder still renews and releases. Filters All, Mine, Leased by me: Mine shows My Macs' cards, Leased by me the grouping of the Macs the viewer leases. Enroll a Mac (Maintainers, Lab-owned Macs) is reached from here. ("Interface shell and People screen"; "Leases for the M team"; "Out-of-band wiring"; "CLI changes")

**Fleet globe.** Opening the Lab root as a signed-in member with Fleet access leads to `/fleet?view=map`. Home still offers installation instructions and direct links keep their destinations. Both maps open on @maralcbr’s largest visible group of placed Macs when present. The location picker offers cities and regions already visible on the map alongside catalogue search. The M team can switch between the table, 3D globe and 2D world map while keeping its filters. Both maps show the same places, local time and daylight. A moving line connects the location of a leased Mac to its borrower when both have shared different locations. Local Leases stay on the outer ring. Select a line or Mac icon to see the model, reported usable memory, connection state, visible job and remaining Lease time. The same permissions apply to taking a Lease here as in the table. Health colors each Mac once by its primary state, and selecting a state filters both the map and directory. Time Machine replays the last 24 hours, 7 days or 30 days using the current enrollments and currently shared pins. It retains up to 30 days of observed state intervals, separately from the table’s 24-hour chart, and reads joins and Leases from the existing records. The map labels gaps in health data “No reading”. Historical views offer no Lease or placement changes. The 2D map works without WebGL. A pin groups Macs by city or US state and lists their hosts. Imported host estimates from a Mac handle and locations from a public profile are labeled separately. Saving through the editor replaces an estimate. The directory also includes unplaced Macs. A Volunteer chooses a nearby city or US state and whether to show their GitHub avatar on My Macs. Both choices start off for each enrollment. A Maintainer can set a city on a Lab-owned Mac and optionally identify themselves as its host. Editing another Maintainer's placement clears the previous host. The web fetches shared portraits by GitHub account number. For a Lab-owned Mac without a shared host the map labels its public Mac handle and shows the corresponding GitHub portrait. This attribution never sets a location or a Lease destination. Each person without a shared or available photo gets a consistent, locally drawn avatar. An M team member can set a personal pin even if they host no Macs. Hosted Macs sit on the inner ring. Active Leases appear on the holder’s outer ring with a pulsing border that stays steady under reduced motion. A Mac that the same person hosts and leases appears once on their outer ring and still counts toward their hosted total. A Lease never moves a Mac. Lease holders and report handles do not establish hosting. Leaving clears sharing. The lab stores a catalogue ID for the location and keeps these choices out of public pages, reports and event data.

**macOS in Fleet.** The signed macOS runner includes a separate LaunchDaemon for [opt-in presence and OS switching](../plans/fleet-macos-presence.md). A check-in once a minute while awake lets both maps show macOS for three minutes without marking the Mac ready for Omarchy jobs. Both maps show the restart destination until check-in. A fresh report from either OS replaces the previous OS immediately. A sleeping Mac stays protected from automatic resets until Omarchy checks in or the runner opts out or is revoked. A restart requires local switch consent, Omarchy as the persistent default on a Lab-owned Mac, and the requesting Maintainer's own current Lease, even for Admin. The agent selects macOS once. The runner returns to Omarchy by a normal restart. Neither direction starts a benchmark.

**Live activity and Mission Control.** Both Fleet maps show a running job’s phase on its Mac. Open the Mac to follow a visible job. New results ripple green for a pass or red for a failure. Changing between 3D and 2D moves the map, routes and pins together and preserves the selected host, health filters and replay time. Mission Control opens a full-screen live map with an optional moving camera, quiet by default. Choose an event to focus its Mac, pause the camera to stay there or turn on event sounds for arrivals and results. Reduced motion disables automatic drift. The activity feed follows the Fleet filters and shows up to ten completed jobs per current enrollment alongside visible work in progress and arrivals. Fleet-wide totals count each active Mac once, each visible running job and each passing test in visible completed jobs created in the last 24 hours. Time Machine suppresses live events.

**A Mac's page**: Overview (facts, its Lease and Lease buttons, its jobs, "Boot a kernel", and for an Admin on a Volunteer's Mac, an Availability window override); Live (Screen, Logs, and for a Lab-owned Mac Hard reset, asking twice); Records (the Lease record, the Mac's record, the Audit log for Maintainers and the Mac's Volunteer, and the Exec record for Maintainers, the person who ran the command and the Mac's Volunteer). An M team member sees Live only under their own Lease. A Volunteer on their own Mac's page sees Overview, Live (view only) and Records. There is no serial console panel and no console record. ("The remaining screens", as changed by "Hardening inside the lab"; "Out-of-band wiring")

**My Macs.** Above the cards: "Lend another Mac, n of 5", and a banner with Accept when the terms have changed. One card per Mac: name, Configuration and state in plain words (for a Mac that Needs hands: the steps, the reason and the last log line; who ended an enrollment; who asked for a job and how it ended); Availability window, Access level, publishing, Eligible or not; its ntfy topic, whether job notices are on, and a refused topic; its jobs, the Audit log, the Mac's record and the Exec record; its lab-published reports, each with Delete; who holds a Lease and until when; Pause, Limit and Leave as buttons; the commands for what only the Mac can give, `sudo lab-agent update` among them while the Mac's lab-agent cannot yet take the Agent rollout; its lab-agent, and when the lab last updated it and how that ended. The link in a Notice opens that Mac here, and the page shows the Mac's state without one. An M team member or a Maintainer sees the same cards under "Mine" on Macs. ("Volunteering a Mac"; "Publishing, Releases and verdicts"; "Hardening inside the lab"; "Terms and privacy")

**Other pages.** "Boot a kernel" is a page reached from Jobs and from a Mac's page. A job shows its report's state (not published, published, hidden, deleted) and, for an Installed run, its Release. Builds shows who asked. Reports carries Hide, Show and Delete for Maintainers, hidden reports, who uploaded each and how each arrived. `/status` shows the server, the tunnel, the Builder, the Out-of-band controller, backup age, the last Restore drill and the last restart. ("The remaining screens"; "Publishing, Releases and verdicts"; "Interface shell and People screen"; "Operations bar")

**Signed-out pages.** After sign-in the person returns only to a path on the Lab address. There is no browser upload form; reports come only from `lab test` (and `omarchy-m-test`, until it goes). The old site's browser gate (406 to older browsers) is not carried over. ("The remaining screens"; "Hardening inside the lab")

- The web renders each page on request with a fresh nonce for its Content Security Policy. The session cookie belongs to the Lab address alone. The Docs address has no sign-in.

**The port's fixed points.** Upload is an 11-step pipeline with fixed order and status codes; signatures are SSHSIG ed25519 over canonical JSON; the client address is `CF-Connecting-IP`. The deletion pages use a hash for their inline styles.

## 6. The Front door and the Alias

### One path

- The public site, browsers, `lab`, agents, uploads and downloads all cross `lab.omarchy-mac.org` through one Cloudflare tunnel on the Free plan. No second path for Macs or large files, no Pro, no Argo, no Cloudflare Access. The lab's own sign-in is the only gate. ("The front door"; "Tunnel spike"; "Paths around the proxy")
- The limits it works inside: the edge cuts a response after 125 s without a body byte (headers do not count) and refuses a request body over 100 MB. ("Cloudflare Tunnel limits"; "Tunnel spike")
- Direction: agents, `lab`, browsers and the Builder dial labd; labd dials the Out-of-band controller, which never crosses the tunnel. ("Lab traffic inventory")
- **Two origins behind the one tunnel** (ADR 0007; ADR 0005's one tunnel stands). `cloudflared` sends each request to labd or to the web, by hostname and path ("The tunnel"). The Docs address is the only address added: it crosses the same tunnel, goes to the web whole, and takes no sign-in. Macs, the Builder, `lab` and MCP reach labd and never pass through the web. The pages a browser opens are the web's, all but the report-deletion ones, and it is the web that calls labd for them, on the web's socket (section 5, "labd's listeners"). With the web stopped, labd's API, the Macs, `lab`, MCP, the exports and report-deletion links keep working.

### Held responses

- No silent response through the tunnel. A held response sends a Keepalive at once and then every 30 s; the event stream keeps its 15 s, also where the web relays it to a browser (ADR 0007).
- Through the tunnel `lab exec` and `freeze-entry` always answer as a stream (`application/x-ndjson`, the result as the last line, errors in the body). The silent form is kept only for callers on the mini.
- Job waits are capped by the server at 50 s a call. A followed build log is polled from an offset.
- A cut `lab exec` is not repeated: `lab` never re-sends and says "connection lost; the command may still be running". Long work goes in a job.

("The front door")

### Uploads and downloads

- Uploads go in numbered parts of 32 MiB; anything smaller is one request. Resume asks the server which parts it holds; each part is retried up to 8 times; a SHA-256 closes the upload; unfinished uploads are deleted after 24 h. How many parts go at once (1 or 4) is set by a measurement: 4 only if at least 20% faster. It is settled at 4 from the owner's home measurement of 2026-11-19 (Brisbane): a 1 GiB `lab upload` through the Lab address took 137.2 Mbit/s with 1 part and 170.5 Mbit/s with 4 at a time, 24% faster (`settle parts`). The measurement from outside the house that was to set it went with the Front door's test 5, dropped by the owner on 2026-11-19 (Brisbane).
- labd refuses any single body over 90 MB, and a client never sends a body without `Content-Length`. An agent's job file over 90 MB is refused.
- Downloads come from the mini, through the tunnel, resumable, never cached at the edge. No object storage. They move to R2 when downloads fill the home uplink, or Cloudflare sends a large-file notice. (A third trigger, the outside-the-house test measuring under 50 Mbit/s, went with the Front door's test 5, dropped by the owner on 2026-11-19 (Brisbane).)

("The front door")

### What labd does itself

- The caller's address is `CF-Connecting-IP`, believed only on the tunnel's socket. On the web's socket, once labd has one (section 5, "labd's listeners"), it is the address the web passes on from that header, so that a browser is logged, limited and counted under its own address, not the web's (ADR 0007).
- Every request is logged with address, person or Mac, and ray id. The caller log is kept 30 days, then deleted. The secret in a report's deletion link never appears in it.
- Refused credentials are logged and counted: past 10 in 10 minutes from one address, further bad ones get 429 for 15 minutes and one alert goes to "Agents". A valid credential always passes. Refused enrollment tokens count with the rest.
- The old site's limits carry over on the real address: uploads 30 an hour per address and 10 per Machine key, Mac sign-in 10, status 60.
- labd answers 425 to any early-data request under `/api/*`.
- labd never answers 502 or 504: the edge puts its own page in place of labd's line. A Mac's own refusal (`lab agent-update` refused, a failed identity check) is 409 with labd's line; labd not reaching a Mac, GitHub or the Out-of-band controller is 503.

("The front door"; "Terms and privacy"; "Hardening inside the lab"; "Volunteering a Mac")

### Edge settings

All set, and checked on every run, by the zone script, which fails if one drifts. ("The front door")

- **Off**: Bot Fight Mode, AI-bot blocking, AI Labyrinth, Rocket Loader, email obfuscation, Always Online, automatic HTTPS rewrites, Cloudflare Fonts, the analytics script injection.
- **On**: Always Use HTTPS, HTTP/3, TLS 1.3, 0-RTT, Early Hints, Smart Tiered Cache, Speed Brain.
- **Browser Cache TTL**: Respect Existing Headers, so a browser keeps to the server's `max-age`; the default four hours would override it.
- **One skip rule on `/api/*` and `/join`**: no Browser Integrity Check, no managed rules.
- **One rate rule**, a flood cap: 300 requests in 10 s per address, whole site.
- Clients name themselves in `User-Agent` and report an edge challenge as a plain error.
- HTTP/3 is switched off for the hostname if Chrome is seen to stall large downloads over it.

### Cache

- The server states a policy on every response; the default is `no-store`.
- The web renders its pages on request. No page is cached at the edge or served stale. Fingerprinted assets can be cached for a year.
- The web relays labd's answers with `private, no-store`. The edge bypasses API requests except for public exports. The install lines are public for five minutes.
- Exports for visitors with no session: cached at the edge, fresh for 60 s, then served stale while the edge refreshes, for up to a day, and stale on error for a day (`stale-if-error`). Browsers always revalidate. The edge's cache is purged at the lab's opening (section 16, step 25), and by the owner after a Block or a forgetting (`scripts/cloud/purge-cache.sh --apply`), so that no kept export shows the person's handle as a Mac's; nothing else is purged.
- Only the listed exports and the two install scripts are made cacheable, and only without a session cookie or a Lab token. Static files keep their own policy. Anything rendered for a session says `private, no-store`.
- Under `/api/` the edge bypasses everything except those exports. Artifacts send `Cache-Control: private` themselves.
- A request with a Lab token (`Authorization`): one rule, the last, bypasses cache on every path.
- Never a "cache everything" rule or a forced edge lifetime.
- Left to the build: the exact header pair; the edge lifetime goes in the CDN-only header.

("The front door"; "Operations leftovers"; "Terms and privacy"; "Tunnel spike"; ADR 0007)

### The tunnel

- One tunnel, used for nothing else. Its routes are a config file in the repository; a name the file does not list gets 404. The credential is on the mini, readable by `lab` only.
- **The routes** (ADR 0007). `cloudflared` routes by hostname and path, never by method.
  - on the Lab address, `/api/*`, `/join`, `/install`, `/install/*`, `/healthz` and the report-deletion address (`/reports/<public_id>/deletion`) go to labd's socket, and every other path, sign-in included, goes to the web's;
  - every path of the Docs address goes to the web's socket;
  - every path of the Alias goes to labd's socket, as today ("The Alias").
- `cloudflared` matches a path rule anywhere in the path, so every path rule is anchored at both ends.
- `cloudflared` speaks HTTP/1.1 to the Unix socket. labd's idle timeout (2 min) stays above `cloudflared`'s pool timeout (90 s).
- The tunnel's transport is chosen by measurement: 1 GB up and down under QUIC and under HTTP/2, with `cloudflared`'s CPU; the faster is set, and within 10% QUIC stays. If QUIC wins, the mini's UDP buffer limit is raised in its set-up script.

("The front door"; "Serving maclab.omarchy.org"; ADR 0007)

### Performance targets

Recorded in the acceptance run, measured without a script in the page. ("The front door")

1. Public matrix export (`/api/v1/matrix.json`): edge HIT, first byte under 100 ms at the visitor's Cloudflare site.
2. Any page rendered by the server: under 100 ms at the 95th percentile.
3. Transfers through the tunnel: at least 80% of the slower end's link speed.
4. `cloudflared` under one core at full rate.

The original run measured target 1 on a signed-out page. From step 5.2 the same check uses the matrix export. ADR 0007 sets no target for the web's pages.

### The accounts

- Whoever holds the Cloudflare account can point the hostname elsewhere. The Cloudflare and Porkbun accounts use a security key or an authenticator; DNSSEC is on; a "tunnel created or deleted" alert goes to the owner beside the tunnel-health alert. ("The front door")
- `omarchy-mac.org` is registered at Porkbun (order 12534484, expires 2027-11-13, auto-renew on; the account needs credit or a card before then) and is an active Cloudflare zone on Free (`68381e2decfb093d789b6547503729cc`, nameservers `garret.ns.cloudflare.com` and `holly.ns.cloudflare.com`). ("Register the domain and stand up the zone")
- At step 31 of the Cutover the Porkbun `full` key is swapped for one without `purchase`, limited to this domain, and the dead `CLOUDFLARE_KEY` line is dropped (decision S6). The scripts and `lab.env` move into the repository. The scripts read Porkbun's two keys from a file only the owner reads (`--porkbun-keys FILE`, by default `~/.config/omarchy-mac-lab/porkbun.keys`), as they read the Cloudflare token, and refuse one others can read; never from the environment or the Keychain. ("Register the domain and stand up the zone")
- The standing Cloudflare API token leaves the M4 Pro's Keychain at step 31 and stays in Bitwarden for emergencies; routine changes use a short-lived token (decision S2). The token that stays has no expiry: an accepted exception to "Register the domain and stand up the zone", which asked for one (decision S8). ("Operations bar"; "The front door")

### While Dark

- No second way in. When Cloudflare, the tunnel or the home link is gone, the lab is Dark for everyone, Maintainers included. Macs keep retrying and report when it returns. ("The front door")
- Visitors get Cloudflare's stock error page. No Worker, no hosted status page. ("Operations leftovers"; ADR 0007)
- Testing a Mac does not need the lab: a test runs in full on any Mac, Joined or not; only the upload waits. ("Operations leftovers")

### The Alias

- The lab has one Lab address for good. `maclab.omarchy.org` is an Alias: a person who opens it lands on the same page at the Lab address. The lab neither moves nor answers on both names, and never prints the Alias.
- **Route.** A Cloudflare for SaaS custom hostname on `omarchy-mac.org` with the tunnel as fallback origin; the other side adds one DNS-only CNAME. US$0; enabling it needs payment details on the Cloudflare account, which the owner enters.
- **labd, on the Alias.** A page request, `/install` included, gets a 308 to the same path and query at the Lab address. Anything under `/api/*` is refused with a plain line naming the Lab address. No cookie is set, no credential read, no sign-in started. The host check accepts exactly two names. Every link labd builds names the Lab address.
- **The edge.** The flood cap covers both names. The skip rule and the cache rules stay written for the Lab address. Forwards are never cached. No redirect rule at the edge.
- **The zone script** creates the fallback origin and the custom hostname and fails if either drifts. The lab alerts "Agents" once when the Alias stops being active.
- **The ask.** The owner asks Emir, who configures DNS on `omarchy.org`, after Confirmed, with the rehearsal green; the draft is in the ticket. On yes the custom hostname is created that day. Silent: one reminder after 14 days, then dropped. Declined: dropped; a redirect in their own zone is accepted. A record removed later is not chased.
- Serving the lab in place under that name is closed, reopened only at the request of `omarchy.org`'s side.

("Serving maclab.omarchy.org"; "Mapping to maclab.omarchy.org")

## 7. Out-of-band control

- **Ports.** The mini's three rear USB-C ports are three reset lines for Lab-owned Macs (left RID 1, middle RID 0, right RID 2, facing the back). Any Lab-owned Mac goes on any port; no port is written in a Mac's record. A port with a display or power on it instead, connected on CC alone with no product id, is no Mac: the controller and the port check report it so and leave it alone. One port is addressed at a time and a Mac on another port is not disturbed; a Hard reset brings a Mac back in about 36 s. ("Out-of-band wiring"; "macvdmtool port selection on the mini")
- **Tool.** The lab's own fork, `omacom/macvdmtool`, based on the variant whose `--rid` is required and strictly parsed (`GravityLinux/macvdmtool` `d57c485`). Pinned by commit and checksum, built off the mini, installed by script.
- **A bad RID is refused twice**: by the tool, and by the controller, which accepts only the RIDs in its own list for this host (0, 1, 2).
- **Out-of-band controllers.** The mini's controller, `mini`, runs as one root LaunchDaemon on loopback for its three ports. Each Mac lab controller runs the same program for its own ports. Each controller runs the reset tool once at a time across all its ports, including probes. A Sighting names a controller's port.
- **A turn for a reset.** For a Hard reset or Proving reset, labd first asks the controller for a turn on that port. This request alone can never reset a Mac. A turn reserves the tool for one send on that port and expires five seconds after the controller grants it. labd checks that the reset is still allowed before sending the second request. If the wait ends first, nothing is sent and there is no watch for a restart. Once labd commits the turn, it waits through the controller's last port check and the reset. If the send goes unanswered, the lab watches the Mac as after a reset. Retirement calls off a wait and waits for a committed call to finish.
- **Sighting.** While a Mac's Linux is up with a Thunderbolt link, the mini reads the Mac's name on that port; when it belongs to exactly one Lab-owned Mac's record, the lab remembers the Mac, the port, the partner's product id, the plug count and the Mac's boot id. A placeholder name a Mac's link shows before its hostname is set, early in boot or hung there (`unknown_xd_device`, the kernel's `(none)`, systemd's `localhost` or `archlinux`), is no Mac's name: it neither places, moves nor ends a Sighting, and a Proving reset takes it as a port that shows none. A Hard reset goes out only if the port is still connected with the same product id, and with the same plug count or one the Mac's own restart moved. A Mac's port counts plugs at every restart (the M2 Max's went from 21 to 25 across a job's two reboots), so a higher count keeps the Sighting while the Mac comes back on a new boot, which takes the new count, or is not heard again, as when it hangs after a restart; it ends the Sighting once the Mac is heard again on the boot it had, a cable pulled while it stayed up. While the Mac is still heard on that boot no Hard reset goes out. Anything else drops the Sighting and the reset is refused with the reason. Accepted: two Macs of one model swapped while one of them is silent are not told apart. Any conflict drops the Sightings involved. labd keeps its Sightings in its data: after labd restarts, at a Deploy or with the mini, each one holds while its port is still connected with the same product id, and the rules above go on from the port as it is then (the mini's own restart starts its plug counts again); the log says which were kept and which not. Accepted: cables swapped while labd is down between two Macs of one model are not told apart. The controller reports what it sees; labd holds the Sightings; the controller compares port state once more while it holds the turn, just before the reset.
- **Proving reset.** A Mac that shows no name is placed by a Maintainer naming the port; it counts only if that Mac returns and every other Mac keeps its boot id.
- **Who.** A Hard reset: a Lease holder on the Lab-owned Mac they hold, Admin on a free one, a Maintainer on a Mac in Needs hands that nobody holds, and the recovery ladder. A Proving reset: Maintainers only, under their own Lease, and Admin on a free Mac.
- **With no Sighting** the ladder skips the Hard-reset rung: the Mac's own watchdog, then Needs hands, with the reason shown. Jobs still run on such a Mac; the lab asks for a Sighting instead: `lab status` names in one line every Lab-owned Mac that is not sighted on a cable that could be its own, with the Proving reset that places it, and `lab enroll` says to cable the Mac and prove its port if it is not sighted once it joins (issue 89).
- **Encrypted Macs: no remote unlock.** A Lab-owned Mac must start unattended: unencrypted, or LUKS with `lab-only-autounlock`. The owner enables it on the M2 Max, typing the passphrase, before it Joins. Accepted: whoever holds the M2 Max can read its Omarchy disk.
- **A Mac no controller can reach** (no cable to the mini or to a Mac lab controller) gets no Hard reset: its watchdog, then Needs hands, which means the owner at the machine.
- **While Dark** nothing can Hard reset a Mac. After the Unlock the lab runs recovery on whatever did not return and posts the result to "Agents" with the back-after-restart message. With the controller unhealthy: a reset is refused with the reason, the Mac is shown as having no Hard reset, jobs still run, and "Agents" is told.
- **Serial console: out.** Hard reset is the only out-of-band function. `lab shell` over serial, the serial boot-stall check and serial-assisted exec are off. The server refuses the three console routes, the browser terminal and exec's serial path with one plain line. If a console returns, it returns with the Lease check and one record per session: who, which Mac, opened, closed, and what the Mac printed; raw keystrokes are never kept.
- **Cables.** Every rear port gets a Thunderbolt-capable cable.
- Every Maintenance run ends with a status check on each connected port, with no reset.

("Out-of-band wiring"; "Hardening inside the lab"; "CLI changes")

## 8. The Builder and builds

- **One Builder**: one `lab-builder` on the mini, for kernels and packages, one build at a time. The Proxmox worker has no part in the lab. ("Operations leftovers")
- **Limits on a build**: 10 of the mini's 18 cores and 16 of its 64 GB. If the Builder's gate test fails, cores go 10, then 8, then 6. No priorities and no pausing of builds. ("Operations leftovers")
- **Sizes**: the kernel cache volume 40 GB, the package volume 120 GB, the artifact store 20 GB. ("Operations leftovers")
- **Its token.** No shared builder token is made or accepted. The mini's Builder holds one named builder's token in a file only root reads. `lab builder add|remove|list` stays. ("Hardening inside the lab"; "CLI changes")
- **What an artifact fetch must prove**: that the builder holds a running build whose input is that artifact. Uploads and results are tied to that build likewise. ("Hardening inside the lab")
- **Sources.** Public only; no GitHub token on the Builder. labd accepts only `https://github.com/<owner>/<repo>`; another host is added in the server's configuration. An address carrying credentials is refused. For a refused source labd contacts nothing. ("Hardening inside the lab")
- **A build and the mini.** Every build reaches the internet and nothing else: not the mini's services, the home network or the tailnet. That this holds is proved by the first of the two tests below, which gates M team builds, not Ready. ("Hardening inside the lab")
- **Who builds.** Maintainers. An M team member's build is refused until two tests pass: from inside a build the internet answers and the mini's services, a home-network address and a tailnet address do not; an M team member's build cannot read another build's source and leaves nothing a later build reads. When they open: an M team member may ask for a build only for a job on a Mac they lease, one queued or running per member, Maintainers' builds first, on a cache no other build reads or inherits, deleted when the build ends (it may start from a copy of the Maintainers' cache). ("Hardening inside the lab"; "Leases for the M team")
- An M team member may upload artifacts only for a job on a Mac they lease. Every build records who asked. ("Leases for the M team")
- Maintainers' builds share the kept cache. Nothing built on the lab's Builder is shipped to anyone; if that ever changes, the shared cache needs the isolation above first. ("Hardening inside the lab")
- Kernels, packages and the Builder's VM images are never built on GitHub. `builder/Containerfile` and `builder/pkg/Containerfile` are the Builder's VMs. ("Repository layout and release pipeline")

## 9. Publishing, Releases and verdicts

`lab-agent` does not change for any of this. ("Publishing, Releases and verdicts")

### Publishing a lab run

- **One way in.** A lab run's report passes the same checks as any upload (schema, signature, check ids, evidence), handed over inside the application. That path is reachable only from inside labd by a lab job's own run; an upload from outside claiming to be the lab's is counted and treated as anyone's.
- **One signature**: the Mac's Machine key. The lab adds none.
- **Limits.** The lab's own publishing is not counted against the per-address limit; 10 an hour per Mac stays.
- **What can be published.** Only a Known-good run on a packaged kernel. Installed runs and test-kernel runs never are.
- **By itself** the lab publishes only a Known-good run that became the Mac's Reference: each baseline, and a refresh once a week.
- **By hand**: any other Known-good run, by a Maintainer or by an M team member for their own job (`lab publish`, `run --publish`).
- **Verified or Community** is decided by the Mac's sign-in at upload. A lab run on an External volunteer's Mac is a Community run, unless an M team member signed that Mac in, when it is a Verified run like any other (decision S7).
- **The same report twice is refused.** The lab keeps a digest of each report it stores and answers a repeat with "Already uploaded" and the report's link, never its deletion link, for the test tool and for the lab's own publishing. The digest of a deleted report stays.
- **How it arrived** is recorded on each report: by the Mac's own tool, or by the lab, with which job and who asked. Maintainers see it on Reports. The public report page gains one line, "run by the lab", beside "unattended". No aggregate treats it differently.

("Publishing, Releases and verdicts", as changed by "CLI changes"; "Hardening inside the lab")

### The Volunteer's switch, hiding and deleting

- The switch gates one thing: the lab publishing that Mac's reports, checked at the moment of publishing. Off, the test still runs and Maintainers and the M team still read the result. Turning it off leaves Published reports up. The Volunteer's own uploads are untouched by it. `lab-agent publish on` still lists the deletion links.
- A report is Published, Hidden or deleted. Hide and Show: Maintainers. Delete for good: a Maintainer, the Mac's Volunteer (from My Macs), or anyone holding the deletion link; an M team member asks a Maintainer.
- The deletion link opens a confirmation and deletes only when that is sent; the page is `no-store` and sends no referrer.
- The job then says who deleted its report and when; the lab never publishes that job again by itself. Public pages say nothing.
- A Hidden or deleted report, or a changed verdict line, may stay visible in a cached export for up to a day.

("Publishing, Releases and verdicts"; "Hardening inside the lab"; "Operations leftovers")

### Releases and the verdict

- A Release is listed from the moment its manifest is frozen: name, who froze it, when, its packages, its Macs. Its Macs are fixed at that moment.
- **Four states**: no verdict, qualified, not qualified, revoked.
- The first verdict is any M team member's, who need not have run the Installed runs. Everything after is a Maintainer's: change, revoke, record again after a revoke.
- A note is required every time.
- **One refusal**: "qualified" with no passed Installed run of that Release. Everything else is a warning in the sentence the person confirms. No quorum.
- History is kept: every verdict stays with who, when and the note. Nothing changes by itself; an Installed run that fails later adds a warning.
- `freeze-entry` is not an exec: it reads the Mac through the lab's read-only identity check under the caller's own Lease; labd checks role, Lease and Availability window; who froze the entry, and when, is recorded. It is refused on a Volunteer's Mac for as long as Installed runs are.

("Publishing, Releases and verdicts"; "Leases for the M team"; "Hardening inside the lab")

### Promotion

- It does not wait for the verdict: it needs that Mac's own passed Installed run of that Release. When the Release is not qualified or revoked the confirm sentence says so.
- A Volunteer's Mac is never promoted: the server refuses it through every way in.
- Revoking undoes nothing: Macs already promoted stay promoted, marked "promoted from a revoked Release".

("Publishing, Releases and verdicts"; "Hardening inside the lab")

### What a visitor sees

- Anyone can open Candidates under Builds & Releases. The list links to each set at `/candidates/<set>`. The set shows its own assessment (Passing, Failing with failure and regression counts, or Waiting), the results by model and the runs behind them. A cell opens its report under `/results/reports/<id>`. Runs matched by package are identified separately. Each run says Verified or Community.
- A Release and a Candidate set stay distinct. A link requires an exact match of the packages and versions named by a Verified run of the set. One matching package alone is insufficient.
- A matching set shows the lab's verdict and date separately from the assessment. It exposes no approver, note or Mac. A Release without a matching set can appear publicly only by kernel version and verdict state on Performance (section 22).
- The Releases page and Promotion are private. Only the M team and Maintainers can open Releases.

("Publishing, Releases and verdicts")

### The Releases page

- Open to M team members and Maintainers.
- The list: one row per Release, newest first: name; who froze it and when; the state badge with its date; coverage; how many Macs are promoted from it; the matching Candidate set, linked.
- One Release opened in place: what it is (kernel and packages with versions, and who approved its manifest, by handle); its Macs (Mac, Configuration, latest Installed run linked to its job, number of runs, promoted or not) under "n of m Configurations have a passed run"; the verdict history.
- M team member: Record verdict, only while there is none. Maintainer: also Change, Revoke, and Promote on each Mac row with a passed run. All ask twice.
- The page starts nothing: freezing a Release and starting an Installed run stay in `lab`. The kernel gate is not shown.

("Publishing, Releases and verdicts")

## 10. CLIs

One table each; the full rows with their wording are in "CLI changes".

### Two labs

- Our `lab` serves Omarchy Mac Lab only. A person in both labs keeps maclab's own build for Chris's, under a name they choose. Our installer never replaces a `lab` that is not ours.
- A `lab` that does not name itself is refused on every call: "This `lab` was not built for Omarchy Mac Lab", with the install line.
- The lab keeps one minimum `lab` release, raised only when a Lab release's notes say so; an older `lab` is refused in one line with the install line. A `lab` newer than the lab is never refused.
- No minimum `omarchy-m-test` or `lab test` version: a report is refused only for an old report schema or checks the lab does not know. No fleet-wide minimum `lab-agent`.

("CLI changes")

### `omarchy-m-test`

It stays Python, inside the repository, and keeps its name until `lab test` has replaced it: Release A ships `lab test` beside it, and Release B removes it (section 5, "Kept names"). ("CLI changes"; map; ADR 0006)

| | What |
|---|---|
| added | `--upload REPORT`: sends a report a run saved earlier, as it is; Verified or Community is decided by the Mac's sign-in at upload |
| changed | default host, the releases it reads and the install line name the Lab address (release 0.2.0); `--site` stays |
| changed | `--sign-in`, `--status`, `--sign-out` and the once-per-Mac offer speak of Verified runs and Community runs; "Tester" leaves every line a person reads; a Blocked person gets the Blocked sentence |
| changed | upload: while Dark, "Omarchy Mac Lab cannot be reached right now. Your report is saved at `<path>`." and "Upload it later: omarchy-m-test --upload `<path>`"; never prints an error page; "Already uploaded"; names itself in `User-Agent`; refused in Preview with a line pointing at the old site; refused at the Alias naming the Lab address |
| changed | update notice reads this repository's latest Lab release, never a Release candidate |
| kept | the name, `--site`, the wire names, `tester.json`, the state folder |
| added (Release A) | `lab test` takes its place, with no shim: `lab` for Linux on arm64 carries this engine and unpacks it under `~/.local/share/lab/engine`, not on `PATH`; it runs it with every option as it was, calling itself `lab test`, its reports saying `tool.name` `lab` in report schema v1, which takes both names. The lab's jobs run `lab test`, while `/install` still serves `omarchy-m-test` for the lab-agents before A. The Machine key stays where it is: `~/.local/state/omarchy-m-test/machine-key` where the Mac has it, else `~/.local/state/lab/machine-key` (ADR 0006) |
| decided, not built yet | Release B, once every agent is on A, removes `omarchy-m-test`: its code, tarball, install line, docs and pins |

A first sign-in makes the lab know the person; it gives no browser session, no Lab token and no leave to lend. ("CLI changes")

### `lab`

- **Login.** One login, in its own file `maclab/omarchy-mac-lab.json` under the person's config directory; it never reads or writes `maclab/client.json`. `lab login <url>` prompts for the Lab token, which is never an argument. Every Maintainer token stops at Cutover, so everyone logs in once.
- **Which lab.** Always the saved login. `MACLAB_URL` and `MACLAB_TOKEN` together override it for one call; `MACLAB_URL` alone, naming another address, is refused.

| Command | | What |
|---|---|---|
| `version` | added | its release and the lab's |
| `installed list` | added | every Release with its verdict |
| `installed verdict --release R qualified\|not-qualified --note "…"` | added | records the verdict; run again by a Maintainer, it changes |
| `installed verdict --release R --revoke --note "…"` | added | revokes it, Maintainers only |
| `reset <mac> --prove left\|middle\|right` | added | a Proving reset, Maintainers only |
| `controller add <name> --url URL --fingerprint F --token-file F`, `controller list`, `controller remove <name>` | added | the Out-of-band controllers: a Mac lab controller added or removed, Maintainers only; no MCP tool, as it carries a token |
| `test [options]` | added | the test suite on the Mac under test, under Omarchy (section 10, `omarchy-m-test`): no login; every option of the suite's, `--sign-in` signing in a Mac no lab-agent runs on; on macOS it says where it runs. No MCP tool |
| `lend [--server URL] [--and-test]` | added | lends the current Apple Silicon Test machine under Omarchy: unprivileged pre-checks, browser sign-in and terms confirmation at `/lend/confirm` (or inline Request to lend), verified `lab-agent` download and `sudo lab-agent setup`, and atomic Mac sign-in; with `--and-test`, runs `lab test` afterwards while holding off the first check-in. No login, no MCP tool |
| `autounlock status\|enable\|disable [--yes]` | added | runs the embedded `scripts/lab-only-autounlock` under `sudo` on a lab-only encrypted Omarchy Mac so it can reboot unattended (whoever holds the Mac can read its disk while enabled). No login, no MCP tool |
| `sign-in <mac> [--replace]` | added | signs a Mac in for Verified runs from the person's own computer: GitHub in their browser, then the Mac's lab-agent signs labd's challenge with its desktop user's Machine key. A Lab-owned Mac a Maintainer under their own Lease, or Admin on a free Mac; a Volunteer's Mac its Volunteer; no MCP tool |
| `agent-update <mac>` | added | updates a Mac's agent now, while it is idle and nobody holds a Lease on it, Admin only; the Agent rollout's gates still hold, only its waiting is skipped |
| `macos enroll <mac>` | added | the one-time line that enrolls the Mac's macOS runner where it cannot be set up from Omarchy, Maintainers only; a Volunteer has it on My Macs (Performance) |
| `macos at-mac <mac>` | added | a person at an Attended Mac whose macOS run waits for one, as on its page and My Macs: labd boots macOS; the Mac's Volunteer, a Maintainer, or the M team at a Lab-owned Mac (Performance) |
| `set create <name> --pkg NAME=repo:V\|file:SHA[@V]\|build:ID …` | added | makes a Package set, Maintainers only ("Package sets and Compare") |
| `set capture <name> --from <mac>` | added | a Package set of the stack a Mac last reported, Maintainers only |
| `set list`, `set show <name>` | added | the Package sets; one set with each file's sha256 |
| `compare <mac> --before <set\|current> --after <set> [--macos] [--tier default\|extended] [--hands] [--no-wait]` | added | a Compare of two sides on one Mac, Maintainers only ("Package sets and Compare") |
| `compare done <job>`, `compare publish <job>`, `compare show <job>` | added | a person at the Mac is done; publish the report; print it |
| `bench mirror` | added | downloads every Benchmark set's files, checks each sha256 and stores them in the artifact store; Maintainers only (Performance) |
| `perf rerun <mac> <release>` | added | runs a Performance run again, its result replacing the last; a Maintainer or the Mac's Lease holder (Performance) |
| `docs sync` | added | publishes the docs pages of main now, as the docs hook does when a change merges (section 5, "The docs pages"); Admins only, no MCP tool |
| every command | changed | names itself in `User-Agent`; meets the minimum release; says "Omarchy Mac Lab"; while Dark says it cannot be reached and that no reset is possible until it returns; never prints an error page |
| `login` | changed | as above; the Blocked sentence; an expired token gets a line naming the person's own page; at the Alias it fails plainly and stores nothing |
| `exec` | changed | answered as a stream; never sent again after a cut; no serial path; needs the caller's own Lease, save Admin's on a free Mac, marked so in the Exec record; kept in the Exec record, its text for 12 months, and the help says never to put a secret in one |
| `installed freeze-entry` | changed | not an exec; needs the caller's own Lease; refused outside the Availability window and on a Volunteer's Mac while Installed runs are |
| `wait`, `build-log -f`, `upload` | changed | calls of at most 50 s; polling from an offset; numbered 32 MiB parts |
| `lease`, `release`, `cancel` | changed | 4 hours by default; refusals name the Configuration held, an unknown Configuration, or the holder and end time |
| `status`, `oob` | changed | a Lease's end and why it ended; sighted, not sighted or no cable; an agent older than the lab's; `status` names the Lab-owned Macs that are not sighted, with the Proving reset; `status` and `login` add one line when the lab runs a newer release |
| `job`, `jobs` | changed | a report's state in one of four words |
| `publish`, `run --publish` | changed | open to an M team member for their own job; only a Known-good run |
| `installed status --release R` | changed | also the Release's Macs, runs and verdict history |
| `installed promote`, `run --installed` | changed | both refused on a Volunteer's Mac |
| `build`, `package` | changed | a source off the list or carrying credentials is refused; an M team member's build is refused until M team builds open |
| `enroll` | changed | Lab-owned Macs only; its token lasts 1 hour; `--volunteer`, `--contact`, `--login` go |
| `remove` | changed | ends any Mac and Retires its record at once |
| `device` | changed | `--label` and `--model` only |
| `reset` | changed | refused for a Mac the lab cannot place |
| `mcp` | changed | tools follow the commands one for one |
| `shell`, `console`, `serial`, `recovery-mode` | retired | "The serial console is not part of Omarchy Mac Lab." |
| `forget` | retired | |
| `maintainer add\|remove\|list` | retired | Maintainer is a mark on People |

Unchanged: `baseline`, `crashtest`, `run`, `logs`, `retry`, `gate`, `exclude`, `builds`, `build-get`, `pack`, `audit`, `installed freeze-manifest`, `builder add|remove|list`, `boot-test`. On the site only: People, Requests to lend, Invites, Block, "End all access", revoking another person's token, Pause, Limit, making and renewing a Lab token, Hide, Show and Delete of a report. ("CLI changes"; "Hardening inside the lab")

### `lab-agent`

| Command | | What |
|---|---|---|
| `boot-macos-once` | added | boots macOS for one boot for a queued macOS run (Performance) |
| `setup-macos` | added | `sudo lab-agent setup-macos`, at the Mac in Omarchy: sets up the Mac's macOS side through the ESP and boots macOS once for it; what `setup` offers at its end (Performance) |
| the `bench` builtins | changed | run a Benchmark set's Quick and Full lists (Performance) |
| `performance on\|off` | added | at the Mac: a Volunteer lets Performance runs use the Mac's Availability window, or stops them (Performance) |
| `guard` | added | run by systemd from the previous lab-agent, before each start of `lab-agent.service` and every minute: returns the Mac to it when a new lab-agent does not run well (Agent rollout); never typed |
| `update` | added | `sudo lab-agent update`, at the Mac, takes the agent from the lab server; a bad signature, or an agent older than the one installed, is refused; the Agent rollout does the same by itself |
| `setup` | changed | pre-checks first; finds and leaves another lab; arrives at Qualification with publishing off; asks nothing of the window and points to My Macs for it; offers `setup-macos` last; shows the terms (`--accept-terms <sha256>` keeps its meaning); the Tailscale flags go |
| `move` | changed | only for a change of the Lab address |
| `leave` | changed | its message loses the Tailscale line |
| `status` | changed | says when changed terms are waiting on My Macs |
| `version`, each check-in | changed | its own number, which the lab compares, and the Lab release it came from |
| a script test | changed | before an uploaded script runs, saves every file under `/boot` and the ESP (but the lab's own staged entries) and the installed packages' versions; after it, a package the script upgraded, downgraded or removed is put back from pacman's cache and every saved file is put back as it was, before the job's restore reboot, so the reboot returns to the Mac's Known-good system; a link is put back as a link and nothing is written through one; saving has its own 5 minutes and putting back 10, beyond the script's timeout, in lab-agent's watchdog and labd's wait; on a cancel, labd has lab-agent stop the script and waits for the put-back before the restore reboot, and a reboot or cleanup asked while a script runs does the same; the job says what the script changed and what could not be put back (a package no longer in the cache), canceled or not. A package the script added stays (issue 89) |
| the built-in test | changed | installs `lab` from the lab's install line for lab, its signature checked against the agent's pinned key, never over a `lab` that is not Omarchy Mac Lab's, and runs `lab test`; its name in jobs stays `omarchy-m-test` |
| `./volunteer` | retired | |
| `setup --token` | kept | a named risk |

Unchanged: the running agent, and `window`, `pause`, `open`, `notify`, `access`, `publish on|off`, `log`, `jobs`, `uninstall`, `preflight`, `known-good`, `sim`. ("CLI changes"; "Terms and privacy")

## 11. Repository and release pipeline

### The repository

- `omacom/omarchy-maclab`: a fresh public repository with maclab's history (`chriskearney/maclab` `main` as it stands on the day of import) and omarchy-m-testing's 255 commits, authors kept; not a GitHub fork. Order: maclab's history, the module path rename (`github.com/iconidentify/maclab` to `github.com/omacom/omarchy-maclab`, one commit), then omarchy-m-testing's history. Created as the first step of the build. ("Fork mechanics and upstream policy")
- Accepted: the owner is a member of `omacom`, not one of its owners; they can administer, transfer or delete the repository. ("Fork mechanics and upstream policy")
- **Licence.** MIT. One `LICENSE` keeping `Copyright (c) 2026 Chris Kearney` and adding `Copyright (c) 2026 Marcelo Alcantara and contributors`; `THIRD_PARTY_NOTICES.md` extended; one README line saying the code began as maclab. ("Fork mechanics and upstream policy")
- **Who develops.** The owner is admin. Write access only for Maintainers; everyone else by pull request from a fork. `main` is protected: a pull request, green CI and the Codex review. The repository's Issues is the only tracker. ("Fork mechanics and upstream policy")
- **The owner's copy** is a nightly mirror of the repository and of the newest 10 Lab releases' files on the backup guest on `pve2`, alerting when it fails. ("Repository layout and release pipeline")

| Path | Holds |
|---|---|
| `cmd/`, `internal/`, `builder/`, `specs/`, `tools/` | as maclab has them |
| `cli/`, `schema/`, `catalogue/`, `installer/`, `release/` | as omarchy-m-testing has them |
| `web/` | the lab's web (ADR 0007), a Next.js app: every page of the Lab address and of the Docs address. Its skeleton is there, one page in the design's theme (the plan's step 2.1); the plan's step 2.2 ships it and the pages follow |
| `api/openapi.yaml` | the contract between labd and the web: every route the web calls, held to labd by a Go test, the web's types generated from it |
| `docs/site/` | the Docs address's pages, as HTML article bodies. Not yet: the plan's Phase 4 |
| `internal/reports/` | the ported site's rules: upload, signatures, aggregation, `reports.db` |
| `deploy/` | what is installed on the mini: LaunchDaemon files, the tunnel's route file, the pin for `container` (the Homebrew tools carry none: decision S10) |
| `scripts/` | `mini/` (set-up, Deploy, Maintenance run, backup, Restore drill), `cloud/`, `cutover/`, `boot-test/`, `workflow/` |
| `docs/` | `adr/`, `acceptance/`, `spec/`, the guides, `history/` |
| `GLOSSARY.md` | replaces maclab's `CONTEXT.md` |

- Docker goes: `Dockerfile`, `.dockerignore`, `image.yml`, `publish.yml`, `deploy/k8s/` and `deploy/labd.service` are deleted; the smoke checks are rewritten against the plain `labd` binary.
- Three workflows: tests, release, the scheduled catalogue-drift check.
- Node is for the web alone (ADR 0007): its build chain lives in `web/`, with pnpm's workspace file and frozen lockfile at the repository's root, and nothing else in the repository is built or run with Node.

("Repository layout and release pipeline"; ADR 0007)

### A Lab release

- **One tag, one GitHub Release**, every file with a `.sig`: `omarchy-m-test.tar.gz` and `VERSION`; `lab` for macOS arm64, Linux arm64 and Linux x86-64, the one for Linux arm64 carrying `omarchy-m-test.tar.gz` byte for byte, the engine of `lab test`; one server bundle for the mini (`labd` with its import command, `oobd`, `lab-builder`, the `--rid` reset tool, the `lab-agent` handed to Macs, and the `builder/`, `deploy/` and `scripts/mini/` files); `lab-macos-runner.pkg` (section 22). `lab-agent` is also signed by itself and carries the pinned release key. The terms of section 14 ship with it.
- **The server bundle** carries one production build of the web, its production dependencies, its Unix socket server and the runtime pinned by version and SHA-256. A macOS runner starts the shipped web and reads its pages and assets. Deploy unloads the previous release's preview job and removes its LaunchDaemon file. A rollback restores the selected release's jobs and flags from its own files.
- **One number**: the tag, stamped into `omarchy-m-test`, `lab` and `labd`. `lab-agent` keeps its own number and also reports the Lab release it came from.
- **The trigger** is a tag the owner pushes on `main`; only the owner creates `v*` tags. `vX.Y.Z-rc.N` is a Release candidate, never "latest". `vX.Y.Z` builds, then waits for the owner's approval, which signs and publishes it as latest.
- **Release notes**: the generated list plus fixed lines when they apply: "No way back.", "Needs lab-agent X or later.", "Needs lab X or later.", "Pins changed: needs a Maintenance run."
- **Runners.** All jobs in `omacom` run on Namespace (a trusted CI provider, with GitHub-hosted fallbacks when workflows run inside external forks). In `release.yml`, the `macos` job (with pinned Xcode 16.4) and `web` job run on `namespace-profile-macos-15-4x7` to build the `--rid` reset tool, the web bundle, and the macOS benchmark programs a Benchmark set names (owner, 2026-11-22: CoreMark, STREAM, clpeak, fio, `ane-bench`, `smc-power`, `mlx-bench`; section 22) and to start the shipped web; the `build` and `publish` jobs run on Ubuntu 24.04 arm64 (`namespace-profile-arm64-linux-apple-2x4`) to build the CLI tarball, cross-compile every Go binary, build Omarchy's CoreMark, STREAM, clpeak and fio, and sign/publish the release. Tests and catalogue drift use Namespace Linux amd64 (`namespace-profile-linux-amd64-4x16`, isolating external fork PRs on `namespace-profile-untrusted-amd64-4x16`), arm64 Linux (`namespace-profile-arm64-linux-apple-2x4`, isolating external fork PRs on `namespace-profile-untrusted-arm64-apple-12x32`), and macOS 26 (`namespace-profile-macos-26-4x7`). No personal or lab self-hosted runner, ever.
- **One secret on GitHub**: `RELEASE_SIGNING_KEY`, in an environment `release` with the owner as required reviewer and `v*` tags only. The key is the old site's, moved, not rotated; a copy is in Bitwarden. No lab secret goes to GitHub.
- **Replacing the key**: a new key; a pull request changing the pins; the mini's pin by hand over SSH; a Lab release; a Deploy. It has to reach the Macs' agents as well. No standby key.

("Repository layout and release pipeline"; "Hardening inside the lab"; "CLI changes"; "Terms and privacy"; "Cutover and shutting the old site down"; ADR 0007)

### Reaching people, Macs and the mini

- `lab`: `curl -fsSL https://lab.omarchy-mac.org/install/lab | bash`: the latest Lab release for the machine, checked against the pinned release key, into `~/.local/bin/lab`, no root; running it again updates.
- While the lab is in Preview both install lines serve the Release candidate the mini runs; from the lab's opening, the latest Lab release (decision S4).
- `/install` (the test tool's install line) is served by the lab.
- `lab-agent`: from the lab server only. Every install of an agent checks its signature and refuses an older one.
- **The Agent rollout** (owner, 2026-11-27). labd hands each Deploy's lab-agent to every enrolled Mac by itself, Lab-owned and Volunteers' alike, by its exact bytes (its sha256), never by its number:
  - **Trial.** First to one idle Lab-owned Mac of each chip family. labd promotes that lab-agent once two Macs of different families have run it well for an hour: checked in from a fresh start of it, answered a command, and kept checking in. With no such Macs to try it on, it waits.
  - **Everyone.** A promoted lab-agent goes to every Mac whose lab-agent differs, each when it is idle: no job, Lease, Performance claim, Hard reset or clean-up, and nothing queued; a Volunteer's Mac also on AC, not Paused, not leaving and inside its Availability window with 20 minutes of it left. A Mac that has waited a day takes it before its next Performance run, for a day at most. A Mac that comes back after weeks takes the promoted one at its next check-in.
  - **On the Mac.** lab-agent downloads the new one, checks its signature and stages it without replacing itself, and switches only once labd has its answer. It keeps itself as the previous lab-agent. A guard, run by that previous lab-agent at each start of lab-agent and every minute, returns the Mac to it when the new one has not run well within 10 minutes or keeps failing to start: with no network and no reboot. labd lets the Mac go only once a lab-agent, new or previous, has checked in from its new start.
  - **When it goes wrong.** A Mac that returned to its previous lab-agent, or a trial Mac whose new lab-agent started again more than three times in one boot, stops that lab-agent's rollout: labd tells "Agents" once, naming the Lab release and the chip family, never a Mac of a Volunteer, and tries it no more. The next Deploy's lab-agent starts its own trial.
  - **What people see.** The Mac's record and My Macs say which lab-agent the lab put on the Mac, when, and whether it stayed; a Volunteer with job notices on is sent a Notice of it.
  - `lab agent-update <mac>` does it now, past the waiting, never past the trial; `sudo lab-agent update` at the Mac stays. labd keeps answering the lab-agents still out there: a Lab release adds to labd's API before a lab-agent uses the addition.
- **Deploy.** One command the owner runs on the mini over SSH, naming an exact version (a Release candidate allowed, never "latest"): download the bundle and `.sig` with `curl` and check it against the release key pinned on the mini; unpack beside the running build; announce in "Agents" and drain jobs; snapshot both databases; switch builds and start the mini's Out-of-band controller before labd, then restart the web and the Builder; verify labd locally and through the Front door, the Builder and the Out-of-band controller; report in "Agents". The first Deploy, in Preview before the name answers, is verified on labd locally only (decision S3). Stopped (SIGTERM, as launchd stops it), labd takes no new request, lets those under way end, then waits for its background work, 15 s in all, under launchd's 20 s `ExitTimeOut`; long waits (a job wait, the Builder's poll) answer at once; whatever is still going then is cut, named in labd's log, and dropped, and labd exits 2 s later whatever holds it.
- **The way back** is a Deploy of the previous version, automatic when verification fails. The mini keeps the last three builds. A Lab release only adds to a database; one that cannot says "No way back.", and going back from it restores the snapshot and loses what arrived since. The owner goes back to an earlier version among those builds with `deploy --rollback`, through the same steps and with nothing downloaded.
- **A held version** is one the mini does not take by itself. A release whose verification failed is held, and so is the version the owner went back from: the auto-deploy and the Maintenance run pass it by, saying why, and take a newer release as usual. Going back to an earlier version that fails its verification holds nothing: the version that ran runs again. The owner lists the holds and clears one with one command each; a Deploy by hand of a held version goes on. A build from before versions were held reads none: the owner goes back to one only with the auto-deploy stopped, and the hold lasts while it stays stopped.
- `container` and macOS change only in a Maintenance run, which installs what the deployed Lab release pins; the Homebrew tools are checked and brought up to date in the same run (decision S10). A Deploy touches none of them.
- **The web in a Deploy** (ADR 0007; the plan's step 2.2). The web first reaches the mini in three steps, because the Deploy that runs is the one already installed: a Deploy that knows the web and starts nothing; the mini's set-up, run again, which makes what the web needs there (its account and folders, its key, its secrets); then the Deploy that starts the web. From then on, when a Lab release carries the web and the mini is set up for it, a Deploy takes labd and the web as one: both switch together, the web's health is checked, and a failure takes both back and holds that version (the next point). On a mini not set up for the web a Deploy says so and deploys labd as today. Nothing of the web is fetched at a Deploy but the bundle it comes in, and nothing of it is built on the mini. Once the web runs, the Dead-man switch and the mini's check (`scripts/mini/check`) watch it as they watch labd.
- **A version gone back from is held.** Whether the owner asked for the way back or a failed check did, a Deploy holds the version it went back from, and the auto-deploy does not take a held version until the owner clears the hold: the two points above, which came with the Deploy that can go back to a named earlier Lab release (`docs/plans/lab-web.md`, step 5.3; it is built before the Deploy that knows the web, step 2.2). Step 2.2 carries the same hold to labd and the web going back together, and it is what keeps the way back from the switch to the web in place (section 2).
- **Docs pages** reach the mini without a signed Lab release (ADR 0007; labd's hook from the plan's step 1.5, the pages from Phase 4). On a merge to `main`, GitHub's signed webhook makes labd fetch that commit's `docs/site/` from GitHub and swap it in for the web to read. labd takes the hook only with GitHub's HMAC, for this repository's `main`, and once for each delivery; it publishes only forward, a commit that still has the published one as its ancestor; and it takes only `docs/site/`, regular files alone, within a fixed size and number of files. A pull request that touches only `docs/site/` runs only the docs checks, and its merge makes no Lab release. Those checks of the hook, the web's sanitiser on every render and its Content Security Policy bound what a bad page can do: it can say something wrong, never run code.

("Repository layout and release pipeline"; "Hardening inside the lab"; ADR 0007)

## 12. Hardening

No second gate on exec or on People, and no Cloudflare Access. What the lab adds instead: ("Hardening inside the lab"; "The front door")

- **`lab exec`: Lease first, for everyone but Admin on a free Mac**, so every root shell is announced in the Lab group by handle and Mac; Admin's without a Lease is one Lab group line of its own and marked so in the Exec record.
- **The Exec record**: every `lab exec` on every Mac, Volunteers' Macs at Full included: the person and their handle then, the Mac, when, the command's text, its exit code and how long it ran; a refused attempt too; no output. Kept 12 months, then deleted. Shown to Maintainers, the person who ran it and the Mac's Volunteer.
- **The console is off** (section 7). **`freeze-entry` is not an exec** (section 9). **The Builder** is as in section 8.
- **Secrets: one rule.** No secret on a command line or in a service definition. Each is read from a file only its own account can read, or from a prompt or standard input. `--token`, `MACLAB_BUILDER_TOKEN` and `OOBD_TOKEN` go; the notice topic moves into labd's configuration; the LaunchDaemon files in `deploy/` name files that hold tokens.
- **Notices.** labd checks a Volunteer's own topic when the Mac reports it and each time it sends: `https` only, a public address, judged on the address it actually connects to, no redirect followed. A refused topic is shown on My Macs and the Notice is dropped.
- **The browser.** The web checks the origin of browser writes. labd checks the origin of report deletion, including `Sec-Fetch-Site` for a null origin. After sign-in a person returns only to a path on the Lab address.
- **The lab's own software.** A new `lab-agent` is trusted by signature, checked on the Mac against the key pinned in the agent already running.
- **The macOS runner.** `<Lab address>/macos.pkg`: the current release's package, served to anyone, holding no secret and never cached. Gatekeeper checks its Developer ID and notarization when it is opened, and the package checks the runner's signature by the release key before it installs anything (section 22). No `curl | sudo sh` in macOS (2026-11-28, call: a host that serves both a script and the key it checks with can change both).
- **The Lab-owned Macs' network.** They sit on a network of their own that reaches the internet and nothing in the house, if the owner's router can do it.
- **Each Lab token shows its last use**, when and from which address.

### Accepted risks, by name

From "Hardening inside the lab":

1. A Lab token is all it takes; no second factor on exec or People.
2. A token in use never expires, and a renewed one keeps its secret.
3. `MACLAB_TOKEN` sits in a person's environment.
4. `lab-agent setup --token` puts an enrollment secret on a command line when the Join command is not used.
5. An exec command's text is visible on the Mac while it runs and kept 12 months.
6. Exec output is not kept.
7. A job with a script or an own kernel is root too, with a job record and no Exec record.
8. Maintainers' builds share one cache.
9. A build runs untrusted code in a VM on the mini; escape from the VM is not assessed.
10. A labd restart fails a running build.
11. `lab exec` on a Lab-owned Mac is root on a machine in the owner's home network, if the separate network cannot be done.
12. Whoever holds a report's deletion link can delete that report.
13. A Maintainer is trusted fully; a stolen Lab token of an Admin can add Maintainers or override a Volunteer's Mac's Availability window, seen in "Agents" and the Mac's record.
14. Stopping the whole lab means stopping the tunnel, which only the owner can do.
15. After a theft, a Volunteer's Mac at Full that was touched cannot be cleaned by the lab.
16. Whoever holds the owner's GitHub account or an `omacom` owner's can sign a Lab release, `lab-agent` included.
17. Nothing on a Mac refuses an Installed run; only the server does.

From section 22 (2026-11-28, call):

18. Whoever can write a Mac's ESP during the hour a macOS setup is open can put their own runner key in place of the real one. Reading the ESP is not enough.

From other tickets: the Free plan's large-file clause has no stated threshold; when Cloudflare is Dark, so is the lab ("The front door"). A standing Cloudflare API token with no expiry sits in Bitwarden (decision S8). The Homebrew tools' versions follow Homebrew, so the gate tests do not bind tool versions and a rebuilt mini gets newer ones (decision S14). Root on one Lab-owned Mac renaming it to another's hostname can draw the other's resets while the other is not sighted ("Out-of-band wiring"). One person can fill the Lab group with request lines until Blocked ("Volunteering a Mac"). The Alias exists at the will of `omarchy.org`'s side and is Dark whenever the lab is ("Serving maclab.omarchy.org"). The accepted costs of "Terms and privacy" are in section 14.

## 13. Operations

The bar: the lab comes back from anything planned by itself, and from anything unplanned as soon as the owner Unlocks it; nothing on the mini is readable by whoever carries it away. ("Operations bar")

### Unlock and restarts

- **Unlock: the owner only, by hand.** At the keyboard, or by SSH from the home LAN with the account password. From outside the house: over the tailnet to `omarchy-gpu`, then from it to the mini; `omarchy-gpu` stays on and on the tailnet for that until another home host takes it over. The password is stored on no machine. If the owner cannot be reached, the lab stays Dark.
- The host key before Unlock is the usual one. Only an Unlock over SSH leaves the mini with no login session.
- **Power.** No UPS: the house battery (Sigenergy) stands in, and the lab does not read it. A hard power loss restarts the mini (`autorestart`), which waits for Unlock. `sleep 0`.
- **Updates.** Nothing that restarts installs by itself: automatic macOS and Security Response installs are off; only XProtect and configuration data stay automatic.
- **Maintenance run.** Started by the owner, monthly; security fixes within a week of release; a major macOS only after `container`, the reset tool and `tailscaled` are confirmed on it. It announces in "Agents", drains jobs, updates (the Homebrew tools among them, copied afresh into their root-owned folder with the previous copy kept: decisions S10 and S14), restarts with `fdesetup authrestart`, verifies every service, includes a Deploy when a newer Lab release exists and is not held, ends with the port status check, and reports. A weekly digest lists what is pending.

("Operations bar"; "`container` without a login session"; "Operations leftovers"; "Repository layout and release pipeline"; "Out-of-band wiring")

### Backups

- **What is backed up.** Litestream replicates both databases continuously, about a second behind. Nightly, restic (encrypted, deduplicated) takes the data directory, carrying a `VACUUM INTO` copy of each database and excluding the live database files.
- **In the house.** A small guest on `pve2` receives restic through `rest-server` in append-only mode (pruning runs on the guest) and Litestream over SFTP. The Proxmox Backup Server on `pve2` backs that guest up.
- **Off-site, the databases only.** The nightly `VACUUM INTO` snapshots of `labd.db` and `reports.db`, restic-encrypted, also go to a bucket in Cloudflare R2's free tier.
- **Retention.** On the house guest, restic keeps 7 daily snapshots; off-site in R2 (databases only), restic keeps 7 daily, 4 weekly, 6 monthly; Litestream reaches back 30 days. No copy of the lab's data is kept longer than 6 months, the Proxmox Backup Server's copies of the guest and the R2 snapshots included.
- **Keys.** The mini holds its own restic key, which can be revoked alone. The owner's restic key, the mini's account password, the guest's keys and the R2, Cloudflare and Porkbun credentials, the standing Cloudflare API token among them (decision S2), live in Bitwarden, plus one printed sheet kept in the house. The machine-id key sits with the server's secrets and in the off-machine copy.
- **Restore drill.** Monthly, scripted, on the mini: both databases and one artifact restored to a scratch directory, with integrity and freshness checks, compared with live, alert on failure. Quarterly: a full restore on another machine, once with Litestream and once from the restic snapshots alone. Order in a real loss: files, then databases, then the server, then Litestream. Nightly and pre-Deploy copies of labd.db omit Fleet sharing choices. Before starting the server on a manual restore, including a Litestream replica, source `scripts/mini/lib.sh` and run `clear_snapshot_pins` as the lab account on the offline copy of labd.db. Stop the restore if this fails. Hosts and team members opt in again after recovery.
- A restore from a backup older than a forgetting brings that person back; no list of forgettings is kept.

("Operations bar"; "SQLite consolidation and replication"; "Terms and privacy"; "Data and identity")

### Noticing and telling

- **Dead-man switch.** Every minute the mini fetches its own public URL through Cloudflare and, only on success, pings a check at healthchecks.io. Its alert goes to the owner directly (Signal to the owner's number, and email), not to "Agents". The nightly backup and the monthly drill each ping a check of their own.
- **Second signal**: Cloudflare's tunnel-health alert by email.
- **Alerts to "Agents"**, operations events only, from the lab's Signal sender (`signal-cli` on the mini): a linked device of the owner's own number, or a number of its own that is a member of the group. Linked, lines come from the owner's own number, so his own phone takes them as sent by him, with no notification, unless they are sent with notify_self (signal-cli's `notifySelf`). Sent on change and on recovery, never repeated: back after a restart (with how long it was Dark); a service restarting repeatedly; the tunnel disconnected for over 5 minutes; Litestream failing; a backup older than 36 hours; a failed Restore drill; disk under 15 %; the Builder or the Out-of-band controller unhealthy; `container`'s server found stopped and started again (decision S11); the refused-credential limiter; the Alias no longer active; a Lab-owned Mac starting to Need hands, and its end (a Volunteer's Mac is its Volunteer's Notice); the people lines of section 3; each Deploy and Maintenance run. A weekly digest (pending updates, backup and drill dates) also proves the Signal path works.
- **Status page** at `/status`, served by the lab.

("Operations bar"; "The front door"; "Serving maclab.omarchy.org"; "Hardening inside the lab"; "Repository layout and release pipeline")

### Notices

- The notice server is ntfy.sh, on its free tier. The lab stores no phone number or email.
- A Notice carries the Mac's name, fixed wording and a link to My Macs; its title is "Omarchy Mac Lab". Never a person's handle, the Mac's label, a log line, a kernel or a source. It never asks for a password or for a command to be run.
- Seven fixed wordings: a restart is needed, with the physical steps; the Mac's enrollment was ended; a job is starting or is done, with its id and longest duration; "The lab's terms changed. This Mac is waiting for you: open My Macs."; "An update is waiting for this Mac. Open My Macs." (a lab-agent too old to take the Agent rollout); "The lab updated its own software on this Mac. Open My Macs." (the Agent rollout changed its lab-agent, sent only with job notices on); and, for an Attended Mac whose macOS run is due (section 22), "The lab would like this Mac's macOS result. It waits a day for someone at the Mac: if that is you, open My Macs and say you are at it." (call, 2026-11-22).
- The Mac's own ntfy topic is shown as a QR code at Join; a Volunteer may set a topic of their own (`lab-agent notify --topic`), which must be a public `https` address. No Notice about Leases.
- What ntfy.sh holds about a Mac: for 12 hours, under the Mac's topic, its name and that one of the fixed things happened. Its logs hold topic names and the addresses of sender and subscribers. The text is readable by ntfy.sh and passes through Google's and Apple's push services. A topic's name is its only secret: whoever has it can read those 12 hours and can publish to it.
- ntfy.sh's 250 messages a day: no cap, queue or retry in the lab. A Notice ntfy.sh refuses is logged and dropped; My Macs shows the Mac's state regardless.

("Operations leftovers"; "Terms and privacy"; "Volunteering a Mac"; "Leases for the M team")

### Changes to make on the mini

1. Create the `lab` account; write the LaunchDaemons of section 5.
2. Remove the Tailscale Standalone app; install `tailscaled`; rejoin tagged `tag:lab`; remove the old node.
3. Turn Wi-Fi off; reserve the mini's address on the router.
4. `sshd`: `PasswordAuthentication no` and `KbdInteractiveAuthentication no` after Unlock.
5. Software Update: `AutomaticallyInstallMacOSUpdates` and `CriticalUpdateInstall` off; `ConfigDataInstall` on.
6. Power: keep `autorestart 1` and `sleep 0`.
7. Install the Homebrew tools, copy them into the root-owned folder the daemons run from, and install the pinned `container`, by script; set `fullfsync`.
8. On `pve2`: the backup guest (`rest-server --append-only`, an SFTP account for Litestream), a PBS job for it, a prune job, the nightly repository mirror.

To sign up for or buy, by the owner: a number for the lab's Signal sender, unless it is linked to the owner's own number; a healthchecks.io account; one R2 bucket with a bucket-scoped token; a Bitwarden account; `tag:lab` and an auth key on Tailscale; payment details on Cloudflare for the Alias. No UPS.

("Operations bar"; "Repository layout and release pipeline"; "Serving maclab.omarchy.org")

## 14. Terms and privacy

All from "Terms and privacy" unless another ticket is named.

### Decisions

1. **Test machines only.** A Volunteer lends only a Test machine. It is what the terms' one line says and the first thing on "Lend a Mac".
2. **Posture.** Plain promises: what is kept, for how long, and being Forgotten within 30 days. No law is named, no legal basis claimed, no EU or UK representative appointed.
3. **Who is named.** The lab as a volunteer project run by its Maintainers, its server in Brisbane, Australia, kept by `@maralcbr`. No street address.
4. **Where the terms live.** One public page, `/terms`, linked from the footer of every page, showing its date; there is no privacy page (ADR 0006). The terms are also shown on "Lend a Mac", on `/lend/confirm`, and in the terminal at Join for Lab-owned Macs. They are a text file in the repository and ship with a Lab release; the server serves them and hands the terms to the Join command and `/lend/confirm`. The terms are one line (owner, 2026-11-17). Their version is the sha256 of the shipped text plus its date; earlier versions are the repository's history. A change of terms reaches the lab by a Deploy. ("Repository layout and release pipeline")
5. **No cookie or consent notice.** A signed-out page sets no cookie and runs no analytics.
6. **Acceptance.** Confirming the checkbox on `/lend/confirm` (for Volunteer Macs via `lab lend`) or typing `yes` at Join (for Lab-owned Macs) is the one acceptance, recorded with the person, the Mac, the time and the sha256 of the text, kept as long as the Mac's record. ("Volunteering a Mac")
7. **A change of terms asks every enrolled Volunteer again.** From the moment new terms take effect, each Mac whose Volunteer has not accepted them takes nothing from the lab, as when Paused: no job, no Lease. No deadline, never an automatic Leave. The Volunteer accepts on My Macs, signed in, once for all their Macs; that is recorded as the first acceptance was. They are told on My Macs and by one Notice. `lab` says so in one line when a job or a Lease is refused for that reason.
8. **A Notice never asks for a password or a command.**
9. **The suggested name for a Mac is its model alone.**
10. **How long.**

    | What | Kept |
    |---|---|
    | The caller log (each request's address) | 30 days, then deleted |
    | The Exec record | 12 months |
    | Backups | 6 months |
    | A Lab token's last-use address | until the next use or until the token is revoked |
    | Everything else: the person's record, the People record, Lease, job and build records, the Mac's record, collected files, verdict history, reports | as long as the lab runs, or until the person is Forgotten or the report deleted |

    No separate period for the files a job collects from a Volunteer's Mac. No automatic expiry of people who stop signing in.
11. **The M team and Maintainers accept no terms.** A forgetting keeps the approver's handle in a Release frozen before 2026-11-16.
12. **No further machinery.** No disappearing-message timer on either Signal group, no list of past forgettings, no second kind of terms change.

### Forgetting a person

The person asks on their own page; the request shows on People; a Maintainer carries it out with one button within 30 days; an Admin for a Maintainer. A Blocked person, once Forgotten, stays Blocked. If the same GitHub account signs in again later it is a new person with no history. ("Terms and privacy"; "Data and identity")

| Thing | What happens |
|---|---|
| The person's record: account id, handle, marks, leave to lend, contact, request notes, acceptances | Erased |
| Browser sessions and Lab tokens | Erased; they stop at once |
| Leases | Ended, as when a Maintainer ends them |
| Mac sign-ins | Erased; those Macs are signed out |
| The Macs they lend | They Leave; each record is Retired and loses its Volunteer |
| The handle and account id stamped on their reports | Erased |
| Their handle as a Mac's handle | Erased: those Macs show no handle until another is assigned |
| The reports themselves, with Verified or Community and the machine id | Kept, Published |
| Report digests | Kept |
| Exec record lines they ran | Kept with the handle until each is 12 months old, then deleted |
| The Audit log on a Volunteer's own Mac | Kept |
| The lab's copy of an Audit log, Lease record lines, "who asked" on jobs and builds | Kept, the handle removed |
| People record lines, about them or by them | Kept, the handle removed |
| Verdict history entries; who froze a Release or an entry; who promoted | Kept with the time and the note, the handle removed |
| Who approved a Release's manifest | From 2026-11-16 a manifest names each approver by account id and the pages show the handle: the lab stops showing them, and the frozen manifest keeps its bytes. The approver's handle in a Release frozen before 2026-11-16 is kept: the manifest is pinned, byte for byte |
| A lab-published report's "who asked" | The handle removed |
| A run's kernel error log that holds the handle | Kept as it was: a Promotion compares it byte for byte, so it is evidence |
| The Blocked state | Kept: the account id, "Blocked", the date and who blocked. The handle and the typed reason are erased |
| Lines already posted to the Lab group or "Agents" | Kept on the members' phones |
| Backups | Kept until they age out, 6 months at most |

A Retired Mac's name is left as it was typed. The lines the People record and "Agents" get for a forgetting carry no handle.

### The Volunteer's terms

One line, dated 2026-11-17 (the owner's decision of 2026-11-17, replacing the eight-point terms of 2026-11-14). `lab lend` shows it on `/lend/confirm` with an explicit checkbox and approval button (while `lab enroll` for a Lab-owned Mac still asks `Type yes:` on the terminal); `/terms` shows it with its date, and "Lend a Mac" shows it in place of the old text and its sha256. Acceptance is recorded as before: the account, the Mac, the time and the sha256 of the text. Since the text changed, every enrolled Volunteer is asked again on My Macs (decision 7).

```
This Mac is for testing: the lab may install anything on it and run any test, and its data may be lost.
```

### Accepted costs

- If the GDPR or the UK GDPR reaches the lab, a representative in the EU or the UK is formally owed, and the lab has none.
- Every lab Mac's handle is public, and an export the edge keeps can show a Blocked or Forgotten person's handle until the owner purges the cache.
- A Volunteer who lends a Mac that is not a Test machine has broken the terms; nothing stops them.
- A change of terms, however small, quiets every Volunteer's Mac until its Volunteer accepts.
- A stolen browser session can accept changed terms for a Volunteer.
- A restore from a backup older than a forgetting brings that person back.
- A person's handle stays on Signal members' phones, and for up to 12 months on Exec record lines, after they are Forgotten.
- Journals, logs and screenshots collected from a Volunteer's Mac are not scrubbed as reports are, and are kept as long as the lab runs.

## 15. Fleet move

All from "Moving the fleet" unless another ticket is named.

**No Mac is moved. Every Mac Joins afresh**, at the Mac. Nothing is pushed to a Mac, and no proxy or DNS trick stands at an old address. `lab-agent move` stays for one use: a later change of the Lab address.

**Which Macs are in the lab, and whose, is read from the lab itself** (`lab status`, My Macs), never from this section or any other note. The team no longer uses Chris's lab; a team Mac found still enrolled there is told to the owner and Joins this lab.

| Macs | How they reach the lab |
|---|---|
| The owner's M1 Pro, `m1pro` in Chris's lab | The owner, a Maintainer there, ends it with `lab remove m1pro`; it Joins over SSH as `m1-pro`, Lab-owned |
| The owner's M2 Max | The owner enables `lab-only-autounlock`. It first Joins as the owner's own Volunteer's Mac by the Join command, for the Volunteer's checks in Preview, and Leaves (decision S12); then it Joins over SSH as `m2-max`, Lab-owned ("Out-of-band wiring") |
| An M team member's Mac | The member is asked directly and chooses. A Mac that is the one they use daily is not asked for ("Terms and privacy") |
| A Mac of someone outside the M team | Asked personally by the owner or by the member who first invited them; they Join as External volunteers after a Maintainer's approval |
| Any other Mac | section 4 |
| The records `m1pro` and `m1pro2` on `omarchy-gpu` | Match no living Mac. Carried as history and Retired at import: out of the fleet list, the Lease on `m1pro` ended, out-of-band entries cleared |

- **Joining from another lab.** The Join command finds the other enrollment, names that lab, asks once, and on yes leaves it properly, then enrolls. A Mac that is Lab-owned in the other lab cannot leave by itself. New device id and secret; no history follows the Mac.
- **Accepted**, for a Lab-owned Mac in Preview: checked in, baseline passed, one job run, sighted on its port or placed by a Proving reset, then one Hard reset. Its Machine key sign-in is made at the old site before the Freeze, carried by the import, and proved after Live by one Verified run (the Confirmed checklist). ("Cutover and shutting the old site down"; "Out-of-band wiring")
- **Order of telling people**: one heads-up line in the M team's Signal group the day `m1pro` leaves Chris's lab; nothing more until the M1 Pro is accepted; after Confirmed, the M team members whose Macs `lab status` does not yet show are asked directly, then the M team post, then the public notice on "Lend a Mac" and the people outside the team. Draft wording is in the ticket; each ask and post also says that only a Test machine is lent, and the M team post promises no builds until M team builds open. ("Terms and privacy"; "Hardening inside the lab")
- **The way back.** A Mac: ended here (`lab remove`, or `sudo lab-agent leave`), then enrolled again where it was. The data: the `omarchy-gpu` data directory stays untouched for 30 days after Confirmed, then is deleted. The old host stays on and on the tailnet for Unlock, with no labd.

## 16. Cutover

All from "Cutover and shutting the old site down" unless another ticket is named. Step numbers are that ticket's; lettered steps are placed here from the dated notes of the ticket named.

In one line: the lab runs closed at its own name until every test is green; then one day carries the old site across, opens the lab, turns the old name into a redirect and deletes the old site. Opening the lab is the point of no return. Every wait in the order is a check passing, not a date.

| Stage | What it is |
|---|---|
| **Preview** | The lab answers at the Lab address, closed. The old site is untouched. Macs Join and every gate test runs here |
| **Ready** | Every gate test is green. The owner picks a day to be at home, able to Unlock |
| **Live** | The lab is open, holds the old site's reports, and the old name leads to it |
| **Confirmed** | The owner's dated statement that the lab passed its checks. It can be the same day as Live |

**Who.** The owner does every step that needs a password, an account, a purchase, a cable or a message. Everything else is a script the owner starts; the day itself is one script that stops at each owner step and checks what must be true first.

**What Preview serves.** The real lab with the rehearsal copy of the old site's reports; public pages carry a banner naming `omarchy-m-testing.org` as the live site, and `noindex`; uploads and Mac sign-in are refused with a line pointing at the old site; the lab publishes no report; browser sign-in uses the development OAuth app; nobody is invited. (Decision S15 made one exception, the M team member who was to run the Front door's outside transfer test; it went with that test, dropped by the owner on 2026-11-19 (Brisbane).)

### Before Preview (in the build)

| # | Step | Who |
|---|---|---|
| 1 | The old repository's open work is settled: [maralcbr/omarchy-m-testing#61](https://github.com/maralcbr/omarchy-m-testing/pull/61) rebased and merged; [maralcbr/omarchy-m-testing#51](https://github.com/maralcbr/omarchy-m-testing/pull/51) merged if it passes review, else closed with a request to re-open on the new repository; [maralcbr/omarchy-m-testing#1](https://github.com/maralcbr/omarchy-m-testing/issues/1) closed; [maralcbr/omarchy-m-testing#63](https://github.com/maralcbr/omarchy-m-testing/issues/63) filed again by hand, then closed with a link | owner |
| 2 | The old repository's history is pushed into `omacom/omarchy-maclab`. Nothing merges in the old repository afterwards | owner |
| 3 | The name Macs and CLIs are given: the Lab address. Nothing to apply ("Serving maclab.omarchy.org") | - |
| 4 | The Release candidate of 0.2.0 is built | scripts |
| 5 | The existing signing key is put in the new repository's `release` environment and in Bitwarden | owner |
| 6 | The owner's sign-ups and purchases of section 13, the development OAuth app, and the owner's GitHub account id in the lab's configuration | owner |

The Release candidate carries: streamed `lab exec`, numbered-part upload, its own `User-Agent`, no re-send after a cut ("The front door"); the 4-hour Lease default, the new refusals, the table of single-Configuration boards ("Leases for the M team"); `lab login`'s prompt, the Lease rule on a Maintainer's `lab exec`, a `lab-agent` signed by itself ("Hardening inside the lab"); `--upload REPORT`, the new sign-in wording and "Omarchy Mac Lab" in every message ("CLI changes"); lab-agent's built-in test and labd's default publishing address naming the lab, not the old site.

### Preview

| # | Step | Who |
|---|---|---|
| 7 | The mini's changes of section 13, the LaunchDaemon that starts `container` among them ("`container` without a login session") | owner starts the scripts, types the passwords |
| 8 | DNSSEC on for `omarchy-mac.org`; the Cloudflare and Porkbun accounts on a security key or an authenticator; the tunnel-health and "tunnel created or deleted" alerts set | owner |
| 8a | The first Deploy: the owner runs it on the mini over SSH, naming the Release candidate; the signature is checked; it is verified on labd locally, not through the Front door, which does not answer yet. This is the check that a binary cross-compiled on Linux runs under launchd there (decision S3; "Repository layout and release pipeline") | owner |
| 9 | The tunnel and the hostname come up with the final edge settings. The name first answers here, serving Preview | scripts |
| 10 | The `omarchy-gpu` labd is stopped and disabled; its data directory is copied to the mini and upgraded in place; `m1pro` and `m1pro2` are Retired; `admin.token` is retired. The host stays on for Unlock | owner, then scripts |
| 11 | Rehearsal import: the owner uploads one throwaway report to the old site, looks at the certificate chain Railway's Postgres presents, has the import command read Railway's Postgres, its address and the CA file typed at prompts, and write the three tables to a file on the mini (decision S9), derives the machine-id key inside Railway into the mini's secrets and the off-machine copy, and gives one Mac's Machine public key. The import runs; its three acceptance checks pass | owner, then scripts |
| 12 | The Signal group "Omarchy Mac Lab" is created with the lab's sender in it (the owner himself when the sender is linked to his number); labd is given its group id. Until then events are recorded and not posted | owner |
| 13 | The pinned `--rid` tool and the one Out-of-band controller are installed. A Thunderbolt-capable cable on each rear port in use; the M2 Max's cable swapped once with the M1 Pro's to tell cable from kernel | scripts; owner for cables |
| 13a | If the owner's router allows it, the Lab-owned Macs go on a network of their own before they Join ("Hardening inside the lab") | owner |
| 14 | The heads-up line goes to the M team's Signal group; the owner ends `m1pro` in Chris's lab with `lab remove`; the M1 Pro Joins as `m1-pro` by the Maintainer's enroll path and is accepted | owner |
| 14a | The M2 Max as a Volunteer's Mac (decision S12). The owner enables `lab-only-autounlock` on it, typing its passphrase, since the Join command stops on a disk that waits for one; signs in and Joins it as their own Volunteer's Mac by the Join command; the Volunteer's side is checked on a real Mac (the Join command end to end through the Front door; Hardening's test 14); it Leaves | owner |
| 14b | Dropped by the owner on 2026-11-19 (Brisbane), with the Front door's test 5. It was: the owner asks one M team member and marks them on People; they sign in with their own GitHub account and take a Lease on `m1-pro`; the script the owner sends uploads and downloads through the real path, under their own login (decisions S13 and S15) | nobody |
| 15 | The M2 Max, its auto-unlock enabled in step 14a, Joins as `m2-max` by the Maintainer's enroll path and is accepted | owner |
| 16 | Each Lab-owned Mac shows a Configuration after its baseline, from the table or its kernel log | owner |
| 17 | Each Lab-owned Mac's Machine key is signed in at the old site, if it is not already | owner |
| 17a | The owner enters payment details on Cloudflare; the Alias rehearsal runs on a throwaway subdomain of `omarchy-m-testing.org`, while that name is still on Porkbun's nameservers. Not a gate for Ready or the day; it gates the ask ("Serving maclab.omarchy.org") | owner, then scripts |
| 17b | Recorded, not gates: what a signed-out visitor gets for a public page with `cloudflared` stopped, then labd alone stopped ("Operations leftovers"); that a signed-out page load sets no cookie, Cloudflare's included ("Terms and privacy") | scripts |

The Alias rehearsal: the certificate is issued with nothing but the CNAME in place; a page request gets the forward, path and query kept; an API request is refused with the plain line and `lab` pointed at the name stores nothing; no answer carries a cookie; a third name still gets 404 at the tunnel; the Front door's cache test is still green on the Lab address; the record is removed, the hostname is seen to lapse and the alert reaches "Agents"; the throwaway hostname and record are deleted. ("Serving maclab.omarchy.org")

### Ready

All green, with dated output committed under `docs/acceptance/`:

1. **The Front door's thirteen tests**, through the Lab address with the final edge settings, run by a script in the repository. The run sets the tunnel's transport; how many upload parts go at once is settled from the owner's home measurement (section 6). Numbers are the ticket's; 3 and 14 fell with the serial console, and 5 was dropped by the owner on 2026-11-19 (Brisbane). ("The front door"; "CLI changes")
   - 1: one-hour silent `lab exec` on a real Mac, Keepalive every 30 s, from labd itself.
   - 2: `freeze-entry` on a real Mac.
   - 4: 1 GB upload in parts, cut mid-part, resumes, checksum matches.
   - 6: ten clients at once (check-ins, three streams, a download): no cut, no throttle.
   - 7: Go CLI, Python CLI, agent and `curl … /install` pass the edge unchallenged; an exec body full of shell text is not blocked.
   - 8: a forged `CF-Connecting-IP` from outside does not change the logged address.
   - 9: `cloudflared` to the Unix socket, streams included; tunnel restarted mid-stream: clean error, agents back by themselves.
   - 10: origin closed: nothing answers on the LAN or tailnet; the router has no forwards, UPnP off.
   - 11: a cut job wait leaves its job untouched.
   - 12: the eleventh bad credential gets 429; a valid one from the same address passes.
   - 13: cache: each public page comes from the lab twice. Signed-in HTML and private API reads never HIT. A fingerprinted asset and public exports HIT, and the matrix export is served stale while refreshed.
   - 15: QUIC against HTTP/2 on the tunnel: 1 GB each way, CPU recorded.
   - 16: the four performance targets.
2. **Out-of-band wiring's eight tests.** ("Out-of-band wiring")
   - 1: the pinned `--rid` tool on all three ports: status, three resets, power-on from shutdown, a second cabled Mac undisturbed.
   - 2: a bad RID refused by the tool (missing, not a number, negative, no such port) and by the controller.
   - 3: two resets asked at the same moment for two Macs run one after the other, each Mac reset once.
   - 4: Sighting: each Mac sighted on each port after a move; two cables swapped and the resets follow the Macs; how the plug count and connection id move across a reset, a shutdown and a cable pull; the product id readable on a hung and a powered-off Mac.
   - 5: a truly hung M1 Pro (crashed, watchdog off) brought back from the mini.
   - 6: the M2 Max with auto-unlock: three Hard resets, back with no passphrase, timed.
   - 7: the controller as a root LaunchDaemon: after labd restarts alone, after an Unlock and after a planned restart, every Sighting is kept.
   - 8: refusals: a Mac with no Sighting, and the controller stopped (status page and "Agents").
3. **Operations**: one Restore drill, the off-site database copy and the PBS restore included; the Dead-man switch seen to fire and clear; the planned-restart rehearsal; the grid-switch test. ("Operations bar")
4. **The rehearsal import** and its three acceptance checks (step 11), read signed in.
5. **One Lease** taken, extended past its end by a running job, and ended by a Maintainer, the first and the last seen in the Lab group, the extension in the Lease record (decision S5). ("Leases for the M team")
6. **Both Lab-owned Macs accepted**, each showing a Configuration.
7. **The Release candidate built**; step 1 done.
8. **Hardening's tests**, fourteen. ("Hardening inside the lab")
   - 1: the console routes and serial exec are refused.
   - 2: exec without the caller's own Lease is refused, a Maintainer included; Admin's on a free Mac runs, marked in the Exec record as run without a Lease and told to the Lab group; with a Lease it is recorded, as is a refused attempt.
   - 3: `freeze-entry`, on a Lab-owned Mac: refused without the caller's Lease, and a freeze writes no Exec record.
   - 4: the shared builder token is refused; a named builder cannot fetch an artifact that is not its running build's input.
   - 5: a build source off the list, or carrying credentials, is refused and labd contacts nothing.
   - 6: no secret shows in the process list or in a service definition on the mini.
   - 7: revoking a token and "End all access" each stop the next request and end an open stream; the second also ends the Leases.
   - 8: a people change, a new Lab token and a cut each appear in "Agents".
   - 9: a Notice topic at a private address, or behind a redirect, is refused.
   - 10: a cross-site write is refused; a return address outside the lab lands on the home page; `/api/themes*` is gone; the deletion link asks before deleting.
   - 11: an Exec record is seen only by its three kinds of people, and a record past 12 months is deleted.
   - 12: a `lab-agent` with a bad signature, and an older one, are each refused.
   - 13: an upload from the internet that claims to be the lab's own is counted and treated as anyone's.
   - 14: an Installed run and a Promotion on a Volunteer's Mac are refused through `lab`, the site and a direct request. Run on the M2 Max while it is the owner's Volunteer's Mac, step 14a (decision S12).
9. **The Builder's gate test**, through `lab-builder` against labd on the mini: one cold linux-aurora kernel build, one warm rebuild, one linux-aurora package build; the page target (under 100 ms at the 95th percentile) measured again during the cold kernel build and the package build with a 1 GB transfer in flight. Pass: the builds succeed, the target holds, each volume stays inside its size. The times, peak memory and volume use are recorded with the run. ("Operations leftovers")

Ready waits for both Macs. **Accepted** in Preview means: checked in, baseline passed, one job run, sighted on its port or placed by a Proving reset, then one Hard reset; nothing depends on the serial console, and the Machine key sign-in is proved after Live. M team builds have two tests of their own (section 8), which do not gate Ready.

### The day

The day ran from 2026-11-20 to 2026-11-21. Done is when the owner's record of the day has the step, in Brisbane time; the closing record is `docs/acceptance/2026-12-19-cutover.md`.

| # | Step | Who | Must be true first | Done |
|---|---|---|---|---|
| 18 | The Front door's thirteen tests are run again | scripts | Ready | 2026-11-20 17:12, by that day's run: the owner waived the rerun |
| 19 | `omarchy-m-testing.org`'s DNS moves to Cloudflare: the zone is added to the same account with the same records, still pointing at Railway, and the nameservers are changed at Porkbun. DNSSEC is turned on once it is active | owner | step 18 green. The Alias rehearsal needs this name still on Porkbun's nameservers, so it has run before this step | 2026-11-20 19:43 |
| 20 | **Freeze.** Railway is disconnected from the old repository and the `site` service is stopped. `Postgres` stays up | owner | Cloudflare shows the old zone active and its certificate issued | 2026-11-20 19:45 |
| 21 | Final dump: the import command reads Railway's Postgres, its address and the rehearsal's CA file typed at prompts, and writes the three tables to a file on the mini (decision S9) | owner | step 20 | 2026-11-21 02:08 |
| 22 | The import fills an emptied `reports.db`. Its three acceptance checks pass and the row counts match the dump. Reports are spot-checked signed in | scripts, owner looks | step 21 | 2026-11-21 02:34; the import and its three checks passed at 02:09 |
| 23 | The OAuth app is renamed and its callback moved to the Lab address; its client secret goes into the mini's secrets; the lab switches from the development app to it | owner | step 22 | 2026-11-21 02:48 |
| 24 | The owner signs in and marks the 14 M team members on People | owner | step 23 | 2026-11-21 02:49; the lab opened with 13 marked |
| 24a | `/terms` is live with the terms of section 14 and the footer links to it; the lab has no privacy page and no mail address (ADR 0006) ("Terms and privacy") | owner, scripts | before step 25 | 2026-11-21 02:52, for the step as it stood that day: it also asked for `/privacy` and its mailbox, which ADR 0006 dropped on 2026-11-29 |
| 25 | **The lab opens. Point of no return.** In one step: uploads and Mac sign-in accepted; the Preview banner and `noindex` off; the edge cache purged once; a "omarchy-m-testing.org is now here" banner on the home page; the old name's 308 rule on, apex and `www`; 0.2.0 published in the new repository (the owner's approval of the tag); from this step the install lines serve the latest Lab release (decision S4). The lab is Live | scripts, owner starts | step 24; the owner says go | 2026-11-21 03:04; the lab opened at 02:52 |
| 26 | The owner attaches 0.2.0's three files as the old repository's last release | owner | step 25 | 2026-11-21 03:04 |
| 27 | One line in the M team's Signal group: "omarchy-m-testing.org moved to lab.omarchy-mac.org today. Old links still work. Update omarchy-m-test when it asks." | owner | step 25 | 2026-11-21 07:12 |
| 28 | The Confirmed checklist. The owner writes the dated line | owner | step 25; no copy of the lab's data kept longer than 6 months ("Terms and privacy") | 2026-11-21 07:14 |
| 29 | The Railway project is deleted. The dump on the mini is deleted | owner | Confirmed | 2026-11-21 07:14 |
| 30 | The old repository gets the MIT `LICENSE` and a README line and description pointing at the new repository and site; its `RELEASE_SIGNING_KEY` secret is deleted; it is archived | owner | Confirmed, step 26 | 2026-11-21 07:15 |
| 31 | On the M4 Pro, the owner removes the `oobd` and `lab-builder` LaunchDaemons and deletes the standing Cloudflare token from the Keychain; the copy in Bitwarden stays, for emergencies (decision S2). In the same sitting the Porkbun `full` key is swapped for one without `purchase`, limited to this domain, and the dead `CLOUDFLARE_KEY` line is dropped (decision S6). The Cloudflare token kept in Bitwarden gets no expiry (decision S8) | owner only | Confirmed | 2026-11-21 07:15 |
| 32 | The M team members whose Macs `lab status` does not yet show are asked directly; then the M team post; then the public notice on "Lend a Mac", and the people outside the team are asked | owner | Confirmed; the Lab group and the Configurations in place | 2026-11-21 07:29 |

The lab opens on the Release candidate that passed Ready. 0.2.0 is built from the same commit and the mini takes it at its next Deploy; no Deploy happens inside step 25. ("Repository layout and release pipeline")

**The Confirmed checklist.**

1. The smoke script is green against the new host: install, upload a golden report, see it, delete it by its link.
2. The old install line installs 0.2.0; an old report link and an old deletion link land on the right pages through the old name.
3. Sign-in with the production OAuth app works; People shows the 14 marked.
4. Each Lab-owned Mac shows as signed in, and the lab has published one Verified run from each.
5. One backup run by hand and restored; the daily summary sent once by hand to the Lab group; the Dead-man switch green since the lab opened.

### Afterwards

| # | Step | Who | When |
|---|---|---|---|
| 33 | The `omarchy-gpu` data directory is deleted. The host stays on for Unlock | owner | 30 days after Confirmed |
| 34 | The home-page banner comes off | scripts | 30 days after Live |
| 35 | The `omarchy-m-testing.org` registration renews by itself and the redirect stays | nobody | every year |
| 35a | The ask to Emir for the Alias, from the draft ("Serving maclab.omarchy.org") | owner | after Confirmed, rehearsal green |
| 35b | The two tests that open M team builds ("Hardening inside the lab") | scripts | when wanted |
| 35c | The mini takes 0.2.0 by a Deploy ("Repository layout and release pipeline") | owner | its next Deploy |

### The old world's end

- **The Freeze.** The old site is stopped; there is no second import. During it the old name answers with Railway's error page; an old CLI keeps its report on the Mac.
- **The old name** is a redirect and nothing else: one 308 rule on its own zone, path and query kept, apex and `www`. No Worker; the lab never answers at that name. Its registration is held indefinitely (auto-renew on, DNSSEC on, the same account security; it next expires 2027-09-26) and lapses only by a dated decision. Accepted: for up to 24 hours after the nameservers change, some resolvers still reach the stopped Railway service.
- **An older installed CLI after Live** is told a newer version exists and prints the old install line, which the redirect carries to the lab's `/install`. Its upload, sign-in, sign-out and status fail with "the site answered HTTP 308" until it is updated. A Mac signed in before the Freeze stays signed in.
- **Chris's deployment** keeps working untouched: its agents follow the redirect to the lab's installer, and its labd re-sends a redirected upload to the lab.
- **Announcements** are the owner's alone and go nowhere but: the M team's Signal group (steps 14, 27, 32), the lab's home page for 30 days, the old repository's README and description, direct messages and the "Lend a Mac" page (step 32).

### The way back

| Where | The way back |
|---|---|
| Preview and Ready | Nothing public has changed. Stop the tunnel. A Mac that Joined is ended with `lab remove` and enrolled again where it was. The `omarchy-gpu` data directory is untouched |
| The day, steps 19 to 24 | Start the Railway `site` service again and move the callback back. About 10 minutes |
| **Step 25** | The point of no return. From here problems are fixed forward |
| Live, before Confirmed | Railway's data is still there as a last resort. No way back is planned |
| After step 29 | Railway keeps a deleted project for 48 hours. After that the lab and its backups hold the only copy |

## 17. Not verified, and tests owed

Everything a ticket marked "Not verified", "not tested" or left as a test, with where it is checked. "Ready n" is item n of the Ready list; "FD", "OOB" and "H" are the Front door's, Out-of-band wiring's and Hardening's tests.

| What | Ticket | Where it is checked |
|---|---|---|
| A Keepalive patch inside labd itself; a real Mac as target; an hour-long `lab exec` | Tunnel spike | Ready 1, FD 1 |
| `freeze-entry` through the tunnel | Tunnel spike | Ready 1, FD 2 |
| Whether labd cancels a job when its waiter is cut | Tunnel spike | Ready 1, FD 11 |
| Large transfers from outside the house; parts 1 or 4 at a time | Tunnel spike; The front door | not gating: FD 5 dropped by the owner on 2026-11-19 (Brisbane); parts at once settled at 4 from the owner's home measurement that day (section 6) |
| More than one client at a time | Tunnel spike | Ready 1, FD 6 |
| The Join command end to end through the Front door | Volunteering a Mac | Ready 1, FD 7; on a real Mac at step 14a (decision S12) |
| An open console blocking a Hard reset | The front door | dropped with the serial console |
| The exact cache header pair | The front door | Ready 1, FD 13 |
| QUIC or HTTP/2 for the tunnel | The front door | Ready 1, FD 15 |
| HTTP/3 on its own; a LAN baseline | The front door | not gating |
| Chrome stalling large downloads over HTTP/3 | The front door | watched after Live |
| The Free plan's large-file threshold | The front door | accepted risk |
| What the edge serves for a cached page once the tunnel is gone | The front door; Operations leftovers | Preview, step 17b, recorded |
| That no cookie reaches a signed-out visitor | Terms and privacy | Preview, step 17b, recorded |
| The `--rid` tool: read, not built or run | Out-of-band wiring | Ready 2, OOB 1 |
| Two resets at the same moment | macvdmtool port selection on the mini | Ready 2, OOB 3 |
| That a cable pulled moves the plug count (a restart moves it too, seen 2026-11-16: the lab tells the two apart by the Mac's boot id) | Out-of-band wiring | Ready 2, OOB 4; if a pull does not move it, the controller watches the ports continuously |
| Recovery of a truly hung Mac | Mac mini bring-up; macvdmtool port selection on the mini | Ready 2, OOB 5 |
| The M2 Max's timed return after a Hard reset | macvdmtool port selection on the mini | Ready 2, OOB 6 |
| `oobd` itself on the mini, on any port | Mac mini bring-up | Ready 2, OOB 1 and 7 |
| Why the M2 Max shows no Thunderbolt link (it had one on 2026-11-16 until 12:40; at every boot since, its link training times out) | Out-of-band wiring | Preview, step 13 |
| Three Macs cabled at once | Out-of-band wiring | when a third Lab-owned Mac arrives |
| A hang inside m1n1 or U-Boot; the mini's front ports | Out-of-band wiring | accepted as unknown |
| Why the M2 Max came up on a lab kernel after its reset | macvdmtool port selection on the mini | not investigated |
| The grid main switch: the mini and network gear stay up; the Sigenergy backup is whole-home | Operations bar | Ready 3; if it fails, the UPS question reopens |
| Unlock from outside the house | Operations bar; `container` without a login session | not gating: dropped by the owner on 2026-11-19 (Brisbane) from Ready 3 |
| The Dead-man switch fires and clears | Operations bar | Ready 3 |
| First Restore drill, restic against R2 and the PBS restore of the guest included | Operations bar | Ready 3 |
| Litestream on the mini under launchd beside labd; `fullfsync` in the darwin build | SQLite consolidation and replication | Preview, step 7; Ready 3 |
| The `synchronous` level the SQLite driver uses by default; its `_txlock` option for `BEGIN IMMEDIATE`; Full Disk Access for LaunchDaemons reading the data directory; Litestream while the home uplink is gone | SQLite consolidation and replication | the build; not placed |
| Where the PBS on `pve2` keeps its datastore | Operations bar | not placed |
| How long the PBS keeps the backup guest (6 months promised) | Terms and privacy | before Confirmed, step 28 |
| Whether R2 asks for a payment method | Operations bar | step 6 |
| Whether `softwareupdate --restart` honours `authrestart` | `container` without a login session | first Maintenance run; it can restart with `fdesetup authrestart` itself |
| `container` under an account that has never logged in | `container` without a login session | Preview, step 7, one restart |
| Nothing restarts `container`'s server if it dies | `container` without a login session | settled: the LaunchDaemon checks it every minute (decision S11) |
| That the Homebrew answer covers `tailscaled`: the owner had first picked "Linux runner builds it"; the wider Homebrew answer is the orchestrating session's reading, told to him | decision S10 | stands unless the owner says otherwise |
| That daemons run as root or as `lab` from `/opt/homebrew`, a prefix the admin account can write | decision S10 | settled: they run from a root-owned copy (decision S14) |
| Which Litestream version Homebrew ships, and whether its formula is in core or a tap | decision S14 | Preview, step 7 |
| That "no script on the mini may need `git` or `cc`" still holds for the lab's own scripts, though Homebrew itself needs the command line tools | decision S10 | the build |
| That each tool named has a Homebrew formula with a bottle for this Mac; no formula is installed yet | decision S10 | Preview, step 7 |
| That the mini reaches Railway's Postgres at the address the owner types | decision S9 | Preview, step 11 |
| `container system status` asked from inside a login session about a server in `user/501` | `container` without a login session | not tested; the server is started at boot, before anyone can log in |
| The spike's VM networking failure | Tunnel spike; `container` without a login session | unexplained; what to read if it recurs is in the ticket |
| A linux-aurora kernel and package build on the mini, `lab-builder` end to end | `container` without a login session; Operations leftovers | Ready 9 |
| Whether `container` can cut a build off from the home network and the tailnet | Hardening inside the lab | M team builds' test 1 |
| How much slower an M team build is on a cache of its own; whether the volumes hold the copy | Hardening inside the lab | M team builds' test 2 |
| Whether escape from a build VM is practical | Hardening inside the lab | accepted risk 9 |
| Whether the owner's router can isolate the Lab-owned Macs | Hardening inside the lab | Preview, step 13a; else accepted risk 11 |
| An identity check sent to a Mac outside a job | Hardening inside the lab | Ready 8, H 3 |
| `freeze-entry` at Qualification | Hardening inside the lab | after Installed runs open on Volunteers' Macs |
| A binary cross-compiled on Linux under launchd on the mini | Repository layout and release pipeline | Preview, step 8a, the first Deploy; else the mini's binaries move to the macOS runner |
| The release files' sizes; `omacom`'s Actions settings | Repository layout and release pipeline | when the `release` environment is made, step 5 |
| That every installed Python raises on a 308 answer to a POST | Cutover and shutting the old site down | not checked; either result is harmless |
| How long Cloudflare takes to activate the old zone | Cutover and shutting the old site down | the day, step 20 waits for it |
| Whether the old site's Railway project has backups | Cutover and shutting the old site down | does not change the order |
| A name in another Cloudflare account | Serving maclab.omarchy.org | first seen with the real record, step 35a |
| Whether anything is charged when payment details are entered on Cloudflare | Serving maclab.omarchy.org | Preview, step 17a |
| That `sudo lab-agent uninstall` runs cleanly after `leave` | Volunteering a Mac | the build |
| How the Join command tells that a system is Omarchy | Volunteering a Mac | the build |
| That a check-in's copy of the window carries Pause and Open now | Volunteering a Mac | the build |
| Whether a maclab-built `lab` sends only Go's default `User-Agent` | CLI changes | the build |
| What Chris's server answers to our `lab` | CLI changes | never contacted |
| The `MACLAB_URL` rule against an address differing by a trailing slash or case | CLI changes | the build |
| What `lab` prints today on an edge 530 | Operations leftovers | the build |
| The M4 Pro builder's current limits | Operations leftovers | not readable |
| How long Cloudflare and ntfy.sh keep their own logs; the iPhone Notice path; Signal's 24 hours | Terms and privacy | not checkable; the statement is worded for it |
| Whether collected files are ever cleared by the artifact store's 20 GB budget | Terms and privacy | the build |
| Two wording points in the privacy statement ("shows you the report" for a lab run; the machine id of reports that predate Machine keys) | Terms and privacy | for the owner to weigh at the build |
| The narrow Porkbun key | Register the domain and stand up the zone | step 31, when the `full` key is swapped |
| The Releases page, and an expired token with Renew, were never prototyped | Publishing, Releases and verdicts; The remaining screens | the build |

## 18. Out of scope

From the map.

- Chris's deployment and its data: he is unreachable, so nothing can be exported or moved.
- A promised uptime, a second site or cloud failover.
- Rewriting the lab core (agent, recovery ladder, ESP handling).
- Porting `omarchy-m-test` to Go.
- Reading the house battery (Sigenergy), for an "on battery" line or a shutdown before it runs flat: the owner ruled it out in "Operations leftovers".
- Building the merged codebase and running the cutover: the map ends at the spec.

Also ruled out by tickets, after the lab opens and outside the map: Rollback on real Macs, then Installed runs on Volunteers' Macs ("Publishing, Releases and verdicts"); bringing the serial console back ("Out-of-band wiring").

## 19. Where a later ticket changed an earlier one

The later ticket won in every row. The earlier Answers are unedited: the change is carried by a dated note on the earlier ticket, or stated by the later Answer itself where it names what it replaces.

| What changed | Earlier | Later |
|---|---|---|
| The M team may lease a Mac at Qualification, run Qualification and record its verdict | People and access | Leases for the M team |
| An External volunteer's "first Mac approved" is the person approved once | People and access | Volunteering a Mac |
| No upstream is followed (was: fixes merged while cheap) | map, settled while charting | Fork mechanics and upstream policy |
| No UPS; off-site backups for the databases only; backups to the guest on `pve2` and R2, not B2 | map; SQLite consolidation and replication | Operations bar |
| Keepalive every 30 s (was at least every 60 s); numbered 32 MiB parts (was 30 MB) | Tunnel spike | The front door |
| The tunnel's route file lists two names (was one) | The front door | Serving maclab.omarchy.org |
| Thirteen Front door tests gate (was sixteen, then fourteen; test 5 dropped by the owner on 2026-11-19 (Brisbane)) | The front door; Cutover and shutting the old site down | CLI changes |
| The caller log is kept 30 days | The front door | Terms and privacy |
| The old host's API need not keep answering: a plain 308, an old CLI's upload fails | Site parity inventory | Cutover and shutting the old site down |
| A Lab token expires by disuse and can be renewed (was a date from creation) | Data and identity | The remaining screens |
| A person may end their own Mac sign-in | Data and identity | The remaining screens |
| Blocked also ends the M team mark, the Maintainer role and leave to lend | Data and identity | The remaining screens |
| `lab login` prompts for the token (was unchanged) | Data and identity | Hardening inside the lab |
| A third cut, "End all access"; a token's last use keeps the address | Data and identity; The remaining screens | Hardening inside the lab |
| Builder and out-of-band tokens are files, with no shared builder token (was as in maclab) | Data and identity | Hardening inside the lab |
| A person can be Forgotten | Data and identity | Terms and privacy |
| "Qualification" is no reason for no Lease; Releases opens to the M team | Interface shell and People screen | Leases for the M team; Publishing, Releases and verdicts |
| Open now and Full on My Macs are commands, not buttons | Interface shell and People screen | Volunteering a Mac |
| Updates "only when the owner starts them": the Deploy is a lighter act beside the Maintenance run | Operations bar | Repository layout and release pipeline |
| No copy of the lab's data is kept longer than 6 months | Operations bar | Terms and privacy |
| The conditional Screen Sharing login before a build drops out | Operations bar; Cutover and shutting the old site down | `container` without a login session |
| The M2 Max Joins after auto-unlock and is placed like any Mac (was: Joins without out-of-band) | Moving the fleet | Out-of-band wiring |
| Both Lab-owned Macs Join in Preview; the Machine key sign-in is proved after Live | Moving the fleet | Cutover and shutting the old site down |
| Only a Test machine is asked for; the posts say so | Moving the fleet; Volunteering a Mac | Terms and privacy |
| The Ready list gains "Hardening's tests" and the Builder's gate test; M team builds do not open with the lab | Cutover and shutting the old site down | Hardening inside the lab; Operations leftovers |
| A Maintainer needs their own Lease for `lab exec`; the Exec record covers every Mac | Leases for the M team | Hardening inside the lab |
| The console's fence and record apply only if a console returns; "lab-agent is unchanged" means the running agent | Leases for the M team | CLI changes |
| Installed runs on Lab-owned Macs only; no Install operation runs; the roll-back promise waits | Leases for the M team; Volunteering a Mac | Publishing, Releases and verdicts |
| The suggested name is the model alone (was `<handle>-<model>`) | Volunteering a Mac | Terms and privacy |
| One control on the site gives: accepting changed terms | Volunteering a Mac | Terms and privacy |
| A Notice carries fixed wording only (was maclab's texts), then five wordings (was three) | Volunteering a Mac; Operations leftovers | Operations leftovers; Terms and privacy |
| The owner's copy of the repository is a nightly mirror on the backup guest (was the mini's clone) | Fork mechanics and upstream policy | Repository layout and release pipeline |
| `lab-agent` is trusted by its own signature (was a sha256 from the lab server) | Repository layout and release pipeline | Hardening inside the lab |
| The Notice about a new `lab-agent` gives no line to run | Repository layout and release pipeline | Terms and privacy |
| `lab`'s installer never replaces a `lab` that is not ours; "Needs lab X or later." joins the fixed note lines | Repository layout and release pipeline | CLI changes |
| The same report posted twice is refused (was two reports) | Publishing, Releases and verdicts | CLI changes |
| `freeze-entry` is not an exec and follows the Installed run | Publishing, Releases and verdicts; The front door | Hardening inside the lab |
| A Mac's page has no serial console panel and no console record; the Exec record is for every Mac, shown to three kinds of people | The remaining screens | Hardening inside the lab |
| One named builder, the mini's own (was no named builder) | Operations leftovers | Hardening inside the lab |
| A forgetting's line in "Agents" carries no handle | Hardening inside the lab | Terms and privacy |

### Settled by the owner after the review

In each, two Answers disagreed with nothing to settle it, or a decision the spec or the build plan needs had never been made. Decided 2026-11-14 (Brisbane). Each ticket named carries a dated note: `From the spec's open conflicts (2026-11-14)` for S1 to S8, `From the build plan's questions (2026-11-14)` for S9 to S15. No Answer is edited.

| | What was unsettled | Decided | Tickets noted |
|---|---|---|---|
| S1 | "Hardening inside the lab" (point 17) keeps the Out-of-band controller's token in "a root-only file on both sides"; "Operations bar" (decision 3) runs labd under the unprivileged `lab` account, which cannot read one | Root-only on the controller's side; on labd's side a file only the `lab` account reads | Hardening inside the lab |
| S2 | "Operations bar" (decision 8) moves the standing Cloudflare API token into Bitwarden; "The front door" and "Cutover and shutting the old site down" (step 31) delete it | It is deleted from the M4 Pro's Keychain only, at step 31; a standing token stays in Bitwarden for emergencies. This changes "The front door", which deleted it outright; routine changes still use a short-lived token | Operations bar; The front door; Cutover and shutting the old site down |
| S3 | A Deploy verifies through the Front door ("Repository layout and release pipeline"), which first answers at step 9 ("Cutover and shutting the old site down"); no step put labd on the mini | A step before step 9 (8a): the owner runs the first Deploy over SSH with the Release candidate, its signature checked, verified on labd locally. It is the check that a binary cross-compiled on Linux runs under launchd. Every later Deploy verifies through the Front door | Cutover and shutting the old site down; Repository layout and release pipeline |
| S4 | Jobs install the latest `omarchy-m-test` before each run, but a Release candidate is never "latest" and 0.2.0 is published only at step 25; nothing said what the install lines serve in Preview | While the lab is in Preview, `/install` and `/install/lab` serve the Release candidate the mini runs; from step 25 the latest Lab release | Cutover and shutting the old site down; Repository layout and release pipeline |
| S5 | Ready item 5 wanted a Lease extension "seen in the Lab group"; "Leases for the M team" does not post extensions | Taken and ended are seen in the Lab group; the extension is seen in the Lease record. Extensions stay unposted | Cutover and shutting the old site down; Leases for the M team |
| S6 | "Register the domain and stand up the zone" owes a narrower Porkbun key and the dead `CLOUDFLARE_KEY` line dropped, "once setup is over", with no step | Done at step 31, in the same sitting as S2. The old name's nameserver change at step 19 is the last use of the wide key | Register the domain and stand up the zone; Cutover and shutting the old site down |
| S7 | "Data and identity" has one rule for a Verified run (the Mac's Machine key signed in as an M team member at upload, whoever its Volunteer is); "Publishing, Releases and verdicts" says without condition that a lab run on an External volunteer's Mac is a Community run | The one rule governs: such a run is a Verified run when an M team member signed that Mac in, a Community run otherwise | Publishing, Releases and verdicts; Data and identity |
| S8 | "Register the domain and stand up the zone" also owes "give the Cloudflare token an expiry"; with S2 a standing token is kept, and no ticket set a length | No expiry, as an accepted exception to that ticket: an emergency token must work when it is needed | Register the domain and stand up the zone |
| S9 | "Data and identity" and "Cutover and shutting the old site down" have the owner take a dump of Railway's three tables "straight onto the mini", with no tool named and none on the mini | The import command in the server bundle reads Railway's Postgres itself, its address typed by the owner at a prompt, and writes the three tables to a file on the mini; the import then reads that file. No `psql`, `pg_dump` or `python3` on the mini | Data and identity; Cutover and shutting the old site down; Repository layout and release pipeline; Hardening inside the lab |
| S10 | "Operations bar" (decision 10) has no Homebrew on the mini and every tool pinned by version and checksum; the owner has since installed Homebrew there | Any tool with a Homebrew formula comes from Homebrew: `cloudflared`, `tailscaled`, Litestream, restic, `signal-cli` with its Java. Versions follow Homebrew and are checked in the Maintenance run. `container` and the lab's reset tool stay as they were. The owner can be at the mini's screen for the first set-up if required; the lab's own scripts still need no `python3`, `git` or `cc` in normal running | Operations bar; Repository layout and release pipeline; Cutover and shutting the old site down; Hardening inside the lab |
| S11 | "`container` without a login session" left "nothing restarts the server if it dies" as a choice for the build | The root LaunchDaemon that starts it at boot also checks it every minute and starts it again through the same wrapper; "Agents" gets a line on each change | `container` without a login session; Operations bar; Operations leftovers |
| S12 | Hardening's test 14 and the real-Mac side of Joining need a Volunteer's Mac in Preview, when nobody is invited | The M2 Max first Joins as the owner's own Volunteer's Mac by the Join command, the Volunteer's checks run, it Leaves, then it Joins as `m2-max`, Lab-owned: step 14a, before step 15 | Cutover and shutting the old site down; Hardening inside the lab; Moving the fleet; Volunteering a Mac |
| S13 | The Front door's test 5 needs "a wired host outside the house"; no ticket says whose | An M team member's machine; the member runs a script the owner sends. The owner asks; a draft message is owed, and nobody sends for him. Dropped by the owner on 2026-11-19 (Brisbane), with the Front door's test 5 | The front door; Cutover and shutting the old site down |
| S14 | With S10 daemons would run as root or as `lab` from `/opt/homebrew`, a prefix the admin account can write | Set-up and each Maintenance run copy the Homebrew tools the lab uses (`tailscaled`, `cloudflared`, Litestream, `restic`, `signal-cli` with its Java) into a root-owned folder; every daemon runs from there, never from `/opt/homebrew`. The previous copy is kept, so a bad upgrade has a way back. Accepted: versions follow Homebrew, so gates do not bind tool versions and a rebuilt mini gets newer ones | Operations bar; Repository layout and release pipeline; Cutover and shutting the old site down; Hardening inside the lab |
| S15 | S13 named whose machine runs the Front door's test 5, not whose login, while "nobody is invited" in Preview | The member's own: in Preview the owner marks that M team member; they sign in with their GitHub account, take a Lease on `m1-pro`, and the script uploads and downloads through the real path. The test comes after step 14. The member is the one exception to "nobody is invited". Dropped by the owner on 2026-11-19 (Brisbane), with the Front door's test 5 | The front door; Cutover and shutting the old site down; Leases for the M team |

### Changed by ADR 0007

ADR 0007 (the lab's web is a Next.js app beside labd) came after every ticket and decision above, and wins in every row. Most rows do not hold yet: "From" says when each begins, by the states of section 2 or by the step of `docs/plans/lab-web.md` that brings it, and until then the earlier rule stands. Sections 2, 5, 6 and 11 state each rule in place; where another section still states only the earlier rule, the row says so.

| What changed | Earlier | From |
|---|---|---|
| A Node build chain is allowed, for the web alone, in `web/`; the mini runs the Node a Lab release ships, never Homebrew's (was: no Node build chain; any tool with a Homebrew formula comes from Homebrew) | map; decision S10 | the rule, now; the Node on the mini, the plan's step 2.2 |
| The lab's pages are rendered by the web, a second process beside labd; labd becomes headless and keeps one browser page, the report-deletion link's (was: one server binary that renders every page from templates compiled into it) | map; Repository layout and release pipeline | the switch to the web |
| A second address, the Docs address, which takes no sign-in; two origins behind the one tunnel (was: one address, one origin) | map; The front door | side by side |
| The tunnel's route file routes by hostname and path, and lists three names (was: two names, each whole to labd) | Serving maclab.omarchy.org | side by side for the Docs address and `/next`; the switch to the web for the split of the Lab address |
| labd names its listeners, and has a second Unix socket for the web, the only place a Web pass is accepted (was: any Unix connection is the tunnel's) | The front door | the plan's step 1.4 |
| The routes the web calls have a contract, `api/openapi.yaml`: a Go test holds labd to it, and the web's types are made from it (was: no contract; labd's pages are compiled into the binary that answers them) | Repository layout and release pipeline | the plan's step 1.2 |
| The browser's sign-in and session are the web's; labd's own browser session, its sign-in pages and its CSRF token end (was: labd's GitHub web sign-in and its cookie) | Data and identity; Hardening inside the lab | the web's, at `/next`, side by side; everyone's, and the end of labd's own, at the switch to the web |
| A write from a browser to the web is checked by origin in the web, with no token of labd's (was: labd checks the origin of every write, and its signed-in forms carry its CSRF token as well). Section 12, "The browser", still states only the earlier rule, which labd's own pages keep until the switch | Hardening inside the lab | the web's first write, at `/next`; the Lab address's pages at the switch to the web |
| A session's token is kept in the web's store only as a hash, as labd keeps it, its cookie signed with a secret the store does not hold, and Better Auth's bearer plugin is never turned on (was: labd's hash alone) | Data and identity | the web's first sign-in, at `/next`; everyone's at the switch to the web |
| A new credential, the Web pass, and with it the web's own pass, which names no person and is good only for the web's own calls. Whoever controls the web can sign a pass for anyone, Admin included: accepted, with the web under its own account and its key readable by that account alone. Section 12's accepted risks do not list it yet | Data and identity; Hardening inside the lab | the plan's step 1.7 |
| `lab sign-in <mac>`'s browser step is an approval by a signed-in person (was: a GitHub round trip of labd's own that made no session) | ADR 0006 | the switch to the web |
| Pages may run script for anything they show, who is signed in included (was: labd's pages load script only from the lab's own files, and show who is signed in from the server, with no script; the targets were measured without a script in the page) | The remaining screens; The front door | the web's own pages from its first; the Lab address's at the switch to the web |
| No page is cached at the edge, no stale copy is served while the lab is Dark, and a signed-out visitor no longer sees a page up to a minute old (was: public pages cached for 60 s and served stale for up to a day). | The front door; Operations leftovers | the plan's step 5.2, the last before the switch to the web |
| The web's pages carry a Content Security Policy with a nonce made for each request (was: host- or hash-based, which labd's own pages keep) | Site parity inventory | the web's own pages from its first; the Lab address's at the switch to the web |
| The interface is rebuilt around tasks in a new design, dark only, every capability kept (was: Console, a header of two rows). Section 9 describes Candidates and Releases | Interface shell and People screen; The remaining screens | the switch to the web |
| A Lab release carries the web and the Node it runs on; a Deploy switches labd and the web together, once the mini is set up for the web; and a macOS runner starts the shipped web once (was: the macOS runner builds the reset tool and the benchmark programs alone) | Repository layout and release pipeline | the plan's step 2.2 |
| A Deploy can go back to a named earlier Lab release, and holds the version it went back from, whether the owner asked or a failed check did: the auto-deploy does not take a held version until the owner clears the hold (was: the way back is the previous version, and the auto-deploy Deploys each newer Lab release) | Repository layout and release pipeline; Operations bar | the Deploy of the plan's step 5.3, built before step 2.2's, which carries the hold to labd and the web together |
| Docs pages reach the mini without a signed Lab release | Repository layout and release pipeline | labd's hook, the plan's step 1.5; the pages, Phase 4 |
| The web runs under an account of its own, as a process the Dead-man switch and the mini's check watch; its sign-in store is not backed up. Section 13 does not name the web yet | Operations bar | the account, the plan's step 1.4; the web under it, step 2.2 |

## 20. Where each ticket landed

| Ticket | Sections |
|---|---|
| Cloudflare Tunnel limits | 6 |
| Lab traffic inventory | 6 |
| Site parity inventory | 2, 5, 19 |
| SQLite consolidation and replication | 5, 13, 17 |
| The Mac mini as a headless server | 5, 13 (its findings as decided by "Operations bar") |
| Domain and Cloudflare automation | 2, 6 (as carried out by "Register the domain and stand up the zone") |
| Mapping to maclab.omarchy.org | 6 |
| Paths around the proxy | 6 |
| People and access | 3, 4 |
| Fork mechanics and upstream policy | 2, 5, 11 |
| Mac mini bring-up | 2, 5, 17 |
| Register the domain and stand up the zone | 6, 17 |
| Tunnel spike | 6, 17 |
| The front door | 5, 6, 12, 16, 17 |
| Data and identity | 3, 5, 14 |
| Interface shell and People screen | 5 |
| Operations bar | 5, 13, 16, 17 |
| Moving the fleet | 4, 15, 16 |
| Cutover and shutting the old site down | 16, 17 |
| Serving maclab.omarchy.org | 6, 16 |
| Leases for the M team | 3, 4, 8, 9 |
| Volunteering a Mac | 4, 13 |
| macvdmtool port selection on the mini | 7, 17 |
| Out-of-band wiring | 7, 15, 16 |
| `container` without a login session | 5, 13, 17 |
| Repository layout and release pipeline | 11, 13, 16 |
| CLI changes | 10, 9, 16 |
| Hardening inside the lab | 3, 8, 12, 16 |
| Publishing, Releases and verdicts | 9, 4 |
| The remaining screens | 3, 5 |
| Terms and privacy | 14, 3, 13 |
| Operations leftovers | 8, 13, 6, 16 |

## 21. Package sets and Compare

Agreed with the owner on 2026-11-17 (night 3 plan). Compare boots a Mac on a known-good stack and on a candidate one and benchmarks both; a Package set is what each side boots.

### Package sets

- **What a set is.** A name, who made it, when, and a list of packages, each with one source: `repo` (a version from the Mac's configured repositories), `file` (a package file sent with `lab upload`, named by its sha256) or `build` (a Builder build: a package from `lab package`, a recipe directory or a GitHub branch, pull request or commit of a PKGBUILD repository with `--commit`; or a kernel from `lab build`). A package is in a set once.
- **Resolved when made.** labd resolves every file to its sha256 as the set is made and stores the set in labd.db (`package_sets`); the files stay in the artifact store. A `file` must be in the store. A `build` must be done; for a package build the item is the build's file whose name, `NAME-PKGVER-PKGREL-ARCH.pkg.tar.*`, has the package's name, and its version is `PKGVER-PKGREL`; for a kernel build it is the kernel the build made, at the build's release. A `repo` item carries no sha256: the Mac's repositories hold the file. What cannot be resolved makes no set, with the reason.
- **Frozen.** A set is never changed or deleted: a name is used once, and a changed list is a new set.
- **Capture.** `lab set capture <name> --from <mac>` makes a set of the stack the Mac last reported: every package at its installed version, as `repo` items. lab-agent reports the stack in its Facts (`stack`, a map of package to `pkgver-pkgrel` from `pacman -Q`): `linux-aurora*` (kernel and headers), `m1n1`/`m1n1-*`, `uboot-*`, `mesa`/`mesa-*`, `vulkan-*`, `libva-v4l2_request-avd`, `libfprint`/`libfprint-*`, `asahi-fwextract`, and any package whose name has both `asahi` and `firmware`. Capture also records, by exact name, `ane-dkms`, `libane`, `python-libane`, `mlx`, `python-mlx`, `llama.cpp` and `llama.cpp-vulkan`. Beside the stack lab-agent reports, by exact name, what else a Performance run records it booted: `omarchy-ane`, `omarchy-ane-dkms`, `mil-hwx-compiler`, `omarchy-mlx`, `omarchy-mlx-vulkan`, `avd-fw`, `ffmpeg`, `libva`, `ocl-icd` and `opencl-aurora`; capture leaves those out (2026-11-27). A Mac whose agent reports no stack cannot be captured.
- **Who.** Maintainers only make, list and read sets: on the API, the `lab set` commands and their `lab mcp` tools, and on the site under Builds (Package sets, read only).
- **API.** `POST /api/sets` takes `{"name":"7.3-try","items":[{"package":"linux-aurora","source":"build","ref":"b-12"},{"package":"mesa-aurora","source":"file","ref":"<sha256>","version":"25.3.0-1"},{"package":"m1n1-aurora","source":"repo","ref":"1.5.2-1"}]}`; `POST /api/sets/capture` takes `{"name":"7.2","mac":"m2-max"}`; both answer the set. `GET /api/sets` lists them, newest first; `GET /api/sets/{name}` is one. A set is `{"name","created_by","created","captured_from"?,"items":[{"package","source","ref","version"?,"sha256"?,"file"?}]}`; `file` is the build's file an item resolved to. A taken name is 409; anything unresolvable 400.

### macOS runs

Moved to section 22 (2026-11-22): a macOS run is now the macOS side of a Performance run, and a Compare with `--macos` uses the Mac's macOS result.

### Benchmarks

Moved to section 22 (2026-11-22): the `bench` builtins run a Benchmark set's lists.

### Candidate boot

A Candidate boot runs a Package set on any Mac without changing its own system. labd sends lab-agent, in order:

1. `candidate_stage` with the set as labd resolved it from the Package set: every item a file with its sha256 (each package: name, version, a path or URL, sha256), the boot timeout, and whether the Mac has a Sighting. lab-agent checks every file's sha256 before anything changes, mounts the btrfs top level, deletes an old `@lab-candidate`, snapshots `@` to `@lab-candidate`, and runs `pacman --sysroot <candidate> -U --noconfirm` on the files; `@` is not changed. In the candidate it points `/` in fstab at `@lab-candidate`, keeps the journal persistent and inside the candidate (the `/var/log` mount is commented out), and mutes the speakers from the first boot: WirePlumber starts every sink at volume 0 without restoring routes, an ALSA unit mutes each card, and a user unit re-mutes the default sink every second, which is how an unmute is refused while the boot is a candidate. It builds a UKI from the candidate's kernel (the one whose `vmlinuz` a set's package owns in the candidate's pacman database, else the Known-good kernel: pacman's hooks keep the running kernel's modules through an upgrade, so the Known-good release stays in the candidate beside the set's) and an initramfs made from the candidate (`mkinitcpio -r`), with the Known-good cmdline booting `rootflags=subvol=@lab-candidate` and keeping its `rd.luks.*`, plus the Lab boot's parameters, and lists it as a staged Limine entry. The answer names the entry.
2. `boot_once` with that entry: the usual one-shot, deadlines and watchdog. lab-agent writes the Lab boot's deadline record into the candidate as well (and clears the last contact and early-unit note there): the snapshot was taken before `boot_once` and holds the last Lab boot's record, whose deadlines have passed, so the candidate's early unit would reboot it within seconds of starting.
3. `candidate_check` on the candidate boot, until it answers `candidate confirmed` (desktop session up, the GPU bound to the DRM driver the set names, `aurora` or `asahi`, no failed units) or the deadline passes. A boot not confirmed in time is reset by the deadline or the watchdog and comes back on the Known-good kernel and `@`.
4. Back on Known-good, `candidate_result`: lab-agent reads the candidate's journal from its subvolume (`journalctl -D`) and the early unit's note of the Lab boot it watched there, keeps the journal with the job as `candidate-<side>/journal.txt`, and the job records `boot failed` with it, naming the deadline that rebooted the candidate when its early unit did. A candidate with an empty journal and no Lab boot noted in it never ran: the side is `not booted`, and the job says the candidate entry was not booted.
5. `candidate_cleanup`: the entry is removed, and the subvolume deleted unless the job asked to keep it.

A set carrying m1n1, aura or U-Boot at another version than the Mac has installed changes the boot loader every boot shares (a captured set, at the Mac's own versions, does not). labd refuses such a Compare at once on a Mac with no Sighting, and lab-agent refuses it too unless labd says the Mac has a Sighting: a Wi-Fi-only Mac never gets a boot loader swap (owner, 2026-11-19; Wi-Fi-only recovery is not built). Allowed, lab-agent builds the candidate's image outside `boot.bin` with update-m1n1 (the candidate's m1n1/aura, U-Boot, kernel device trees and m1n1.conf), checks it the way m1n1 reads it (the candidate's m1n1/aura whole, whole device trees, U-Boot gzipped and whole, then only m1n1.conf options), enforces the 16 MiB (`16,777,216` B) limit when `boot-ctxr.bin` is present on execute-window Macs (M4, M5, Neo), keeps `boot.bin` as `boot-prev.bin` (and `boot-ctxr.bin` as `boot-ctxr-prev.bin`), and only then puts the new image(s) in place; one that is empty, cut short, oversized or of other parts is refused with no ESP mutation. It answers with the restore steps, hashes the live known-good files before copying them to `*-prev.bin` and records the known-good and candidate SHA-256 hashes in `candidate.json`, and `candidate_cleanup` (and `lab-agent leave`) verifies each backup against the recorded known-good hash before putting `boot-prev.bin` back as `boot.bin` (and `boot-ctxr-prev.bin` back as `boot-ctxr.bin` where swapped) when a live file is still the candidate's, missing, or empty, re-syncing a live file matching its recorded known-good hash on retry and leaving a non-empty live file matching neither hash untouched while returning a non-fatal note that labd records as a job event; once the restored files are synced and `candidate.json` is durably removed, `candidate_cleanup` deletes each backup file only when both the backup and its live file match the recorded known-good hash (and unowned `*-prev.bin` backups are deleted by full cleanup and before each stage, only when `WorkDir` sync succeeds and the backup is byte-identical to its live file). When that boot does not come back, labd marks the Mac Needs hands with those steps: from macOS Recovery, mount the EFI partition and copy `boot-prev.bin` to `boot.bin` (and `boot-ctxr-prev.bin` to `boot-ctxr.bin` on execute-window Macs). Staging a candidate needs Full access on a Volunteer's Mac.

### Mac lab controller

Any macOS Mac on arm64 can be an Out-of-band controller for the Lab-owned Macs cabled to its ports: a Mac lab controller.

- **What ships.** Every Lab release carries `lab-controller-darwin-arm64.tar.gz`, signed like its other files: `bin/oobd` (the mini's own controller program), `bin/macvdmtool` (the reset tool) and `install`. It unpacks to `lab-controller/`.
- **Install.** `sudo ./install --listen ADDRESS[:PORT] [--rids 0,1]` copies both programs to `/usr/local/lab-controller`, makes the controller's token (64 hex characters, root's alone) and its own self-signed TLS certificate, and installs and starts the LaunchDaemon `org.omarchy-mac.lab.controller`. With no `--listen` it takes the tailnet's address. It prints the `lab controller add` line with the address and the certificate's SHA-256; never the token. Run again, it keeps the token and the certificate. `--dry-run` changes nothing; `--root DIR` installs under DIR and starts nothing.
- **Updates.** Update all Mac lab controllers first. Run `install` again from the new bundle with the same settings on each Mac, then Deploy labd. The mini's Deploy updates its own controller only. Auto-deploy runs the installed build's script, so the first upgrade from an older build can still start labd before the controller. A new controller still accepts the previous labd's single request. If an older controller answers 404 when asked for a turn, labd says it must be updated and sends no reset.
- **How labd reaches it.** HTTPS on one named tailnet or LAN address, port 7780 by default, the certificate pinned by its SHA-256 and the token as a bearer token, as labd presents the mini's on loopback. The controller refuses an unspecified address (`0.0.0.0`, `::`), and any address but loopback without TLS. Call made: the token over pinned HTTPS rather than mTLS, the lab's existing pattern.
- **Adding one.** A Maintainer runs `lab controller add NAME --url https://ADDRESS:PORT --fingerprint SHA256 --token-file FILE`, the token copied from `/usr/local/lab-controller/secrets/oobd.token`. labd asks the controller for its ports with that token and pin before it keeps anything; refused, nothing is kept. labd keeps the list in `controllers.json` in its data and each token in `controllers/NAME.token`, its own alone. `lab controller list` shows each controller with its ports; `lab controller remove NAME` drops it and every Sighting on its ports. `mini` is the mini's own, made by labd's `--oobd-token-file`, and is neither added nor removed. No MCP tool: the command carries a token.
- **Ports.** On the mini: left, middle and right, as always. On a Mac lab controller: `NAME:RID`, such as `studio:1`; `lab reset MAC --prove studio:1` is a Proving reset there.
- **Sighting and Hard reset.** labd looks at every controller's ports. A Mac is sighted on the controller whose port shows its name, and its Hard reset goes to that controller alone. A Mac lab controller that does not answer keeps its ports as last seen, so its Macs keep their Sightings, and a reset through it is refused with the reason; the mini's Macs are not affected. The mini's own controller not answering stops every Hard reset, as before.
- **Boot loader.** A set that changes m1n1, aura or U-Boot is staged only on a Mac with a Sighting through a controller, the mini's or a Mac lab controller's.

### Compare job

`lab compare <mac> --before <set|current> --after <set> [--macos] [--tier default|extended] [--bench <benchmark set>] [--hands] [--no-wait]`, Maintainers only (`POST /api/compares` `{mac, before, after, macos, tier, bench, hands}`, answering the job). Calls made on 2026-11-18 without the owner are marked (call).

- **One job, one Lease.** A Compare is a job of the Mac (`spec.compare`) that runs under its person's Lease: labd takes one for them (holder `compare`) when they hold none, and releases it when the job ends, before the Mac is ready again, so nobody sees it ready under that Lease. Its two sets are read when it is asked and kept in the job as they were. Refused before anything is queued: no such Mac or set, `--after current`, an unknown tier, a set with a kernel build (a lab kernel is not a package pacman can install: build its package with `lab package`), `--macos` on a Mac whose macOS runner is not enrolled, and the Lease rule's refusals. On a Volunteer's Mac it needs Full access.
- **Side A.** `current` runs on the Mac's known-good system as it is, with no boot. A set is a Candidate boot, as B's.
- **Side B.** A Candidate boot of the set: labd resolves the set to files (below), then `candidate_stage`, `boot_once`, `candidate_check` every 5 s until `candidate confirmed` or the boot timeout and 2 minutes more (call: the desktop session starts after the Mac reaches labd), the side's tests on the confirmed boot, then back to known-good (a reboot), `candidate_result` when it was not confirmed (its journal is kept in the report) and `candidate_cleanup` always. A set that is not confirmed is `boot failed` (`not booted` when the candidate never ran): the job's outcome is `boot_failed`, and the report has A alone. A set with a boot loader that does not come back leaves the Mac Needs hands with the restore steps.
- **Resolving a set.** A `file` or `build` item is its file in the artifact store, by its sha256, which the job's `candidate_stage` lets the Mac fetch. A `repo` item is found by lab-agent on the known-good system (`candidate_resolve`): pacman's cache file `NAME-VERSION-*.pkg.tar.*` at exactly that version, else `pacman -Sw` of the package and the cache again; a repository that holds another version now leaves it unresolved, and the job fails staging saying so (call: the Mac's own cache and repositories, not labd, since only the Mac knows its repositories). The answer is each file's local path and sha256, which `candidate_stage` checks again and the report lists.
- **Each side runs**, on its boot and in this order: `compare-facts` (the GPU firmware version the device tree names, as the kernel logs none, and the GPU's failure line if it failed; whether SIO came up, by its protocol line, or the line it failed with, never the memory reserved for its firmware; the Thunderbolt devices, failed units, boot time, in `facts.json`), the current Benchmark set's Quick list (`--tier default`) or Full list (`extended`) and `omarchy-m-test` unattended, named `a-…` and `b-…`. The set is the one current when the Compare is asked, or the one `--bench` names, a set on trial too (an unknown one is refused), kept in the job, the same on both sides; labd lets a benchmark test fetch every file of the set.
- **macOS.** With `--macos`, after B: the Mac's macOS result for the job's set at its current macOS build, when one is kept; else labd queues a macOS run, sends `boot_macos_once` (lab-agent's `boot-macos-once`: labd is told the run started, macOS is set as the next boot only, and the Mac reboots once the command's result is in), and waits for the runner's results or for the run's deadline, which leaves the Mac Needs hands (section 22). A queued macOS run of another set, which no job has taken and nobody is at the Mac for, is set aside for the job's: cancelled, which is no try, and queued again after the Mac's next Omarchy side. A macOS value is matched by the set's metric id; one marked "API differs" is compared and shown with the mark (2026-11-21).
- **`--hands`.** On B's confirmed candidate boot, after its tests, the job waits up to 1 hour for a person (attended checks, the lid, Touch ID): Done on the Mac's page (a Maintainer, or the Mac's Volunteer), on the job's page, or `lab compare done <job>` (`POST /api/compares/{id}/done`) lets it go on; with no one, it goes on after the hour and says so. A candidate boot keeps its speakers muted, so what is checked by ear is not checked there (call).
- **Verdicts.** Per benchmark: A's and B's values, the change of B against A in percent, and `better`, `worse` or `no change`, which is a change within the metric's tolerance in the job's Benchmark set (section 22; review, 2026-11-22: it replaces the Mac's noise history); lower is better where the set says so. A benchmark that did not run on a side, was skipped or failed, is `not compared`, with the reason. macOS is compared against A the same way.
- **omarchy-m-test.** Each check's status on A and B: `regressed` (pass on A, fail on B), `fixed` (fail on A, pass on B), else `fail` or `pass`. A check a Candidate boot itself fails, whatever its set, is `not compared` with the reason when either side is one and the two differ: `system.snapshots`, as the candidate's root, a snapshot of `@`, holds `/.snapshots` (a subvolume inside `@`) as an empty directory, and `boot.chain`, as the candidate boots its kernel as a one-shot UKI from the ESP, not the `/boot/vmlinuz-*` the installed boot chain names. omarchy-m-test is not taught the lab's candidate root: the check is right about the root it sees.
- **The report**, in the job (`result.compare`): each side's set, boot, kernel, boot time, the files it installed with their sha256, GPU firmware, SIO, Thunderbolt, failed units, omarchy-m-test counts and any error; the rows; the checks; the pause for a person. `lab compare` waits for the job and prints it (`--no-wait` prints the job and returns); `lab compare show <job>` prints it again.
- **Private until published.** An unpublished Compare is seen by Maintainers alone: the M team and a Volunteer see neither the job nor its page, on the API or the site. `lab compare publish <job>` (`POST /api/compares/{id}/publish`), or Publish on the job's page, publishes a finished one: the job is then seen as any other, and its report has its own public page, `/compares/<job>`, a side-by-side table (not kept by the edge, like `/status`).
- **On the site.** Compares (`/compares`, Maintainers, in the lab row after Jobs) lists every Compare, private and published, newest first: the job, the Mac, before → after, the tier with macOS and a person at the Mac, its state and the report in a line (benchmarks better, worse, no change and not compared; omarchy-m-test regressed and fixed), published with a link to its public page or private, and when it was asked. No public list of published Compares (call: the spec names only each one's page). A Compare's job page says what it was asked (before (A), after (B), tier, macOS, a person at the Mac) in place of a kernel and tests, and how long it took to its end, not to a later publish.
- **Retry.** `lab retry <job>` or Retry on the job's page queues the same Compare again: the same Mac, the sets as the first job kept them, tier, `--macos` and `--hands`, as whoever asks, under their Lease (taken for the job when they hold none), with the first job's refusals. Only a Maintainer retries a Compare.

## 22. Performance

Agreed with the owner on 2026-11-22 (Brisbane), then reviewed the same day against the rest of this spec and the hardware; what the review changed is marked (review). The lab measures Omarchy against macOS on the same Mac, Configuration by Configuration, so that the gaps show and the work goes where they are. This section takes over section 21's macOS runs and Benchmarks, and the Benchmarks page. Calls made without the owner are marked (call). The pages are drawn on the design canvas "Performance pages", agreed the same day.

### Benchmark sets

- **What a set is.** One file, `internal/agent/tests/bench/sets/bench-N.json`: every benchmark the lab runs on both systems, each with a metric id the same on both, its version, settings, unit, direction, category, tolerance, and the files each system needs (program, model, clip, page), each by download address, sha256 and size. A set is frozen: a new tool version, setting, tolerance or file is a new set, made by pull request. `benchmarks.json` and `macos-bench.json` go; nothing about the macOS side is placed by hand any more.
- **Never compared across sets.** Every value carries its set. A page, a ratio or a verdict uses one set's values only; a new set starts the pages afresh, and the older sets stay readable.
- **On trial** (owner, 2026-12-13: a set is tried on a Lab-owned Mac, both systems, before it goes live). A set named in `sets.Trial` is frozen and committed but never the current or the newest set: no Performance run, macOS result or figure takes it on its own, and only a Compare that names it (`lab compare --bench`) runs it, on Omarchy and, with `--macos`, on macOS. It leaves trial by leaving that list, which changes no set. bench-4 is on trial from 2026-12-13, tried on m2mbp13-touchbar.
- **The current set** is the newest one not on trial. `lab bench mirror` (Maintainers) downloads every set's files, checks each sha256 and stores them in the artifact store, which never collects them; files of older sets are mirrored again by hash when a run needs them, within the store's 20 GB (section 8). A Mac fetches what a run needs from labd by sha256, into `/var/cache/lab-bench` on Omarchy and the runner's folder on macOS; a Mac never reaches the internet for a benchmark.
- **Two lists.** A set has a Full list and a Quick list (one benchmark per category, about 12 minutes on each system). Before a set is frozen, both whole lists are timed on both systems on the slowest Lab-owned Mac, preparation and cool-downs included, downloads and boots timed apart; a list over 45 minutes on either system is refused, and the timings go in the set's pull request (owner, 2026-11-22; review). Compare's `--tier default` runs the current set's Quick list and `extended` its Full list.
- **Built by the lab** where no pinned build fits both systems: CoreMark, STREAM and clpeak for both systems, with clang `-O2`, so both run the same compiler's code (call); fio for both systems (from bench-2; for Omarchy with every optional library left out, so that it needs only the C library, which the release workflow checks, 2026-11-27); and the lab's own `ane-bench` (Core ML, with a MobileNet v1 of fixed random weights it writes and compiles, owner, 2026-11-24), `smc-power` (the SMC's power key, through IOKit) and `mlx-bench`. The release workflow's macOS runner builds the macOS programs and its arm64 Linux runner the Omarchy ones (owner, 2026-11-22), each from pinned source, toolchain, SDK and flags, and a Lab release publishes them as signed archives; a later set pins their addresses, sizes and sha256s. The release's file list, `release/check.sh` and the release test grow by them. CoreMark's all-cores run takes a thread per core of the Mac it runs on; STREAM's arrays are at least four times the Mac's largest cache (review).
- **Unpacked, never installed**, as before: an entry is the program itself, and a library a Mac lacks is pinned beside the program that needs it.

### What runs

bench-2, in page order. (Q) marks the Quick list. bench-1 is the same but for Omarchy's video decode (V4L2 request through FFmpeg's own hwaccel), MLX (the Stack's MLX through `python3`), fio (Arch Linux ARM's package) and the Storage file, filled before each Storage benchmark.

| Category | Benchmarks | Omarchy | macOS |
|---|---|---|---|
| CPU | CoreMark one core (Q) and all cores, iterations/s; 7-Zip `7zz b`, MIPS | | |
| GPU | MotionMark 1.3 in Chrome (Q); clpeak global memory bandwidth and fp32 compute, GB/s and GFLOPS | Rusticl | Apple's OpenCL |
| Storage | fio, below: sequential read (Q) and write, MB/s; random 4K read and write, thousand IOPS | | |
| Memory | STREAM triad (Q) and copy, GB/s | | |
| Web | Speedometer 3.1 (Q) and JetStream 2.2, in Chrome | | |
| Video | hardware decode of a pinned H.264 1080p (Q) and HEVC 4K clip through FFmpeg, frames/s | VA-API (V4L2 request) | VideoToolbox |
| AI | Neural engine, MobileNet v1 fp16 batch 1 (Q), inferences/s; llama.cpp prompt and generation on the GPU and generation on the CPU, one pinned 3B Q4_K_M model with fixed prompt and token counts, tokens/s; MLX fp16 matmul, TFLOPS | libane; Vulkan (llama.cpp, and `omarchy-mlx` for MLX) | Core ML; Metal |
| Power | the SMC's whole-Mac power key (`PSTR`), below: idle with the screen on (Q), 1080p playback, all-core CPU load | `macsmc-hwmon` | `smc-power` |
| Omarchy only | boot time from `systemd-analyze` (Q) | | |

- **Like for like.** One pinned Chrome for Testing version on both systems, each archive by its sha256, run headless on the GPU at 1920 by 1080 at a device pixel ratio of 2 with a fresh profile owned by the user it runs as. The web benchmarks are the same pinned copies served on `127.0.0.1`; each has a driver page that posts its result. Chromium is in no set (review).
- **The work ran where it says** (review). A row counts only when the run shows it: the GPU drew the browser pages (a software renderer is an error) at the same effective 60 Hz on both boots, as MotionMark scales its work to the frame rate (from bench-4, MotionMark's and Speedometer's rate is measured on both systems while a canvas the size of the screen is redrawn every frame on about:blank, before the page loads: about:blank alone draws nothing and reads 60 on a driver that is slow at every drawn frame, and neither page serves, as Speedometer's starts as it loads); clpeak ran on the physical GPU (from bench-2, the Mac's own GPU among the devices it measured, its best vector width of those that ran); Core ML placed the model on the Neural engine; MLX ran on the GPU, synchronised before timing (on Omarchy, `omarchy-mlx`'s packaged Honeykrisp driver on the Mac's own GPU, through its own interpreter with no user's module or Vulkan override); llama.cpp offloaded every layer; FFmpeg decoded each codec in hardware, timing the same frames on both: every frame the set pins for the clip (600 and 1797), on Omarchy through the V4L2 request VA driver on the Apple GPU's render node, each frame a VA surface, and the clip's first 30 frames, read back from VA-API before timing, those FFmpeg's own decoder makes; on both systems a decode that spends over half its wall time on the CPU fell back (bench-2). A row that fell back reads "fell back", with no value.
- **API differs.** A row whose two systems reach the hardware through different APIs (video decode, llama.cpp on the GPU, MLX, the Neural engine) is compared and marked "API differs", naming both, wherever it shows (owner, 2026-11-21). clpeak's OpenCL C 1.2 kernels run the same on Rusticl and Apple's OpenCL; it is marked only where a kernel uses a feature one of them lacks.
- **Omarchy only** is boot time alone (owner, 2026-11-22). glmark2, vkmark, vkpeak, the kernel compile and suspend and resume are in no set, and so leave the `bench` builtins and Compare.
- **What the Stack lacks.** MLX on Omarchy runs only when the boot carries `omarchy-mlx`; the Neural engine only with an ANE driver and a MobileNet v1 program for libane, which no set has: on 2026-11-27 Omarchy's ANE compiler (`mil-hwx-compiler` 0.1.0) compiled only convolutions inside the shapes it has proven against macOS, as small as a 64-to-64 1×1 at 8×8, and none of MobileNet v1's on M1 (H13) or M2 (H14), and `omarchy-ane` runs no job on the M3 family. Splitting the model into many small programs would time the splitting, not the Neural engine, so the row stays "no build" until Omarchy's compiler takes the model. Otherwise the row reads "no build" or "no driver": listed as a gap, kept out of every mean.
- **Packages the lab adds** (owner, 2026-11-27: "The lab should be able to install packages to make everything work", in any Mac added to the lab; from bench-3). A metric whose Omarchy side names `adds` (packages, by name, such as `omarchy-mlx` for MLX and `opencl-aurora` for clpeak) is measured on a Candidate boot of the Release's set with them added, never on the Mac's own system. The first Lab-owned Mac that needs the set resolves it: lab-agent has pacman download, against copies of the Mac's pacman database and keyring in a folder of its own, with the Mac's repositories and no other cache, every package file the packages need beyond what the Mac has installed (pacman checks each package's signature), and sends each file to the job in parts of exactly 64 MiB but the last; labd takes at most 64 files, 2 GiB a file and 6 GiB in all, joins them into the artifact store, checks each part's size and each file's sha256 (a blob of that sha256 already there is checked too), removes the parts however it ends, and keeps the Package set `release-<version>-adds-<12 hex digits of the sha256 of the packages' names>`, frozen: the Release's items and the added files. A file the Release's set holds at another version, or no file of a package asked for, makes no set. A resolve that fails (a package Omarchy does not ship yet) opens no attempt of the metrics, and labd waits 24 hours before a Lab-owned Mac tries again. The set is resolved against the resolving Mac's installed packages, as Release manifests name only the stack: a Mac that lacks a package the set leaves out fails its offline stage, saying so (a known limit). Every Mac after boots that set, a Volunteer's Mac only once a Lab-owned Mac has resolved it (call: a Volunteer's Mac never chooses what the lab keeps). A Performance run, which only labd makes (generic job submission refuses one), takes only the metrics its attempt was asked for, and runs on lab-agent 0.12.0 or later; it stages its set offline: pacman installs the set's files with the candidate's own options and no repository, so staging fails on a package they need that the set lacks, rather than fetching it. The values are kept under the Release with the packages (`7.3+omarchy-mlx`), apart from the Release's own: a metric is measured one way or the other, never both. In public they carry the packages and are in none of the Release's figures, means, trends or Qualification; a Configuration's page shows them apart, under "With packages the lab added", with the same Macs' macOS values and ratios. A Release's sets stay in the artifact store, the added ones too. `lab perf rerun` reruns the Release's own metrics. Compare and `lab run` run a metric that adds packages on their boot as it is: it reads "no build" there.
- **Geekbench** is in no set (review): its licence has to cover the lab's Macs, handing it to them, and publishing its scores. A set that adds it passes `--no-upload` on both systems and keeps its scores out of the CC0 data unless the licence allows them there.

### Measuring

- **Once.** Each benchmark runs once per run, on each system (owner, 2026-11-22). A change is judged against the metric's tolerance in the set, a percentage the same for Performance and Compare; each benchmark's own spread is kept beside its value, with its unit, and judges nothing (review).
- **The same conditions on both systems.** Before the run: AC power (a Mac with no battery counts), no other benchmark run, and the Mac idle (under 25% CPU over 3 s), else the run is refused and nothing is measured. Backlight at half; Omarchy's power profile `balanced` and macOS's Low Power Mode off; all put back after. Before each benchmark, a cool-down until the hottest sensor is under 50 °C, at most 60 s (30 s with no sensor).
- **Storage** (review). One 8 GiB scratch file, filled before timing, once per run for the run's Storage benchmarks (bench-2; bench-1 fills it before each). Sequential: 1 MiB blocks. Random: 32 workers of depth 1 with `psync` (threads on both systems: macOS allows too little System V shared memory for 32 processes), each in its own 256 MiB range of the file, for a fixed 30 s, reported as a group. Direct I/O, checked to bypass the cache on btrfs and APFS alike; from bench-2, an Omarchy value stands only where `fincore` shows it did. 20% of the disk stays free with the file in place, else Storage is not run, with that reason. The file goes when the benchmark ends (from bench-2, when the run ends, or the benchmark fails), cancelled or not. The fill and the SSD's capacity are kept with every Storage value.
- **Power** (review). Only from `PSTR`, sampled once a second, valid samples only, on AC with the battery not charging. Idle: mean watts over 60 s, screen on at half brightness. Playback and all-core load: the energy a fixed amount of work takes (the pinned clip's frames; a fixed count of CoreMark iterations), so a system that does less is not credited for drawing less. The ratio is macOS's over Omarchy's. Where either boot has no usable `PSTR`, the row reads "no comparable sensor".
- **Output.** `bench.json`, one entry per measurement: `set`, `metric`, `category`, `version`, `value`, `unit`, `higher_is_better`, `spread`, `seconds`, the `cool_down` before it in seconds, `api` where it applies, `capacity` (the SSD, in GB) and `fill` (how full the disk was, in percent) on Storage values, and a reason code with a null value when it has none. Only those fields, and only fixed reason codes, never a tool's own text: a browser's error can carry a user name or a path (review). The tools' own output stays with the job as a private log. `bench-conditions.json` beside it. A skipped benchmark does not fail the run; an error does. The macOS runner writes the same shape.

### Performance run

- **What it is.** A job of the Mac (`spec.performance`) that measures one Release on one Mac with one Benchmark set: one Release per run (owner, 2026-11-22). Its Package set is the Release's frozen manifest, resolved by the manifest's digest (`release-<version>`, call). Every file must be in the artifact store, and the Release must support the Mac's board; otherwise staging is refused, with the reason. The run boots the set as a Candidate boot, staged offline (from 2026-11-27: no repository, so nothing outside the set is installed), so the Mac's own system is never changed, and measures only once the running kernel is the Release's. It records, by exact package name, the versions actually booted of the kernel, Mesa, m1n1, U-Boot, the firmware, the ANE driver and libane's compiler, MLX, llama.cpp, the AVD firmware, FFmpeg, libva and OpenCL (section 21's list); a column whose Macs differ in any of them says so (review).
- **When** (review). Scheduled lab work, as a first Reference run is: on Lab-owned Macs, and on a Volunteer's Mac whose Volunteer turned performance runs on at the Mac (`sudo lab-agent performance on`), inside the Mac's Availability window, with no Lease and no job, at Full access, on AC, not Paused, and not leaving. labd claims the Mac at once and keeps it until cleanup ends. labd works out what is missing per Mac, set, metric and Release whenever a Release is frozen, a Mac enrolls or turns performance runs on, a set or its files change, or a verdict is recorded, and queues it newest Release first: the Quick list while a Release has no verdict, and the rest of the Full list once it is qualified. A Release whose m1n1 or U-Boot differs from the Mac's is not run on a Mac with no Sighting, as for every Candidate boot.
- **Never repeated.** One value per Mac, set, metric and Release (owner, 2026-11-22); every attempt is kept, and an upload is taken once per attempt and metric. A benchmark that failed or was skipped for a passing reason is run once more, alone, at the Mac's next slot; after that it is "not run", with its reason. `lab perf rerun <mac> <release>` (a Maintainer, or the Mac's Lease holder) runs it again under the caller's Lease, taken for them when they hold none, as a Compare's; its values replace the last only when it succeeds, and the old ones stay in the Mac's history. Values and attempts belong to the Mac's enrollment: a Mac enrolled under a name used before starts with none.
- **Kept** in labd.db (`perf_runs`, `perf_results`), with each run's set, Release, booted versions, boot time and conditions (call: a migration, unlike section 21's file). Published values go to `reports.db` (below).

### The macOS side

- **A macOS result** is one Mac's measurements of one set in macOS at one macOS build. A Mac needs one per set and build, and never another (owner, 2026-11-22), but for the benchmarks that failed or were skipped for a passing reason, run once more in one further macOS run. The runner reports `sw_vers`'s product version and build at enrollment and at every macOS boot. When the Mac has no macOS result for the current set at its build, labd queues a macOS run, taken in the Mac's next slot after its Omarchy side. A Compare's macOS run counts, and a Compare with `--macos` uses a kept result in place of booting macOS.
- **Only the lab's own boot measures** (review). The runner measures only on a boot labd started for a queued macOS run. A person's own macOS boot reports its build and nothing else, and the runner leaves that session alone, even when it follows a one-shot that never started: a started run is taken only by a boot that began within 5 minutes of its start, and is cancelled when the Mac checks in from Omarchy on a new boot with no macOS boot having taken it.
- **Booting macOS once.** `sudo lab-agent boot-macos-once [--volume NAME]` reads `asahi-bless --list-volumes` and refuses unless the persistent default (the starred volume) is this Linux and exactly one other non-Linux volume is there (or the named one). It runs `asahi-bless --next --set-boot <that volume> --yes`, and only when that succeeds tells labd the run started (`POST /api/agent/macos-started`; refused, nothing changed, when none is queued) and reboots; a start that fails is cancelled. The boot after returns to Omarchy by itself. The Mac is ready again once its Known-good kernel has checked in and cleanup has ended.
- **The runner.** `lab-macos-runner`, built for macOS arm64 and shipped in every Lab release as `lab-macos-runner.pkg`: the program and the LaunchDaemon `org.omarchy.maclab.macos-runner`, run at every boot (2026-11-28, call: a package in place of `lab-macos-runner-darwin-arm64.tar.gz` and its `install.sh`). The package is signed with a Developer ID Installer certificate and notarized (how, section 1), and checks the program's signature by the release key before it installs anything. labd serves the current release's package at `<Lab address>/macos.pkg`. On the lab's boot it fetches the set's macOS files by sha256 (each checked), runs the list, uploads the results, and reboots with `shutdown -r now`, whatever happened. The web benchmarks run in the logged-in user's session.
- **Setting up macOS** (2026-11-28, call; researched in `docs/research/single-install-both-systems.md`). One command in Omarchy and one package opened in macOS set up both systems. Omarchy cannot do it alone: macOS's Data volume is encrypted even with FileVault off, its key held by the Secure Enclave; Linux has no driver that reads or writes it; and macOS runs nothing placed on a partition Linux can write. The Mac's ESP, which both systems can write, carries the exchange and decides nothing.
  1. **In Omarchy.** `lab-agent setup` ends by asking "Set up macOS on this Mac too? [y/N]", when `boot-macos-once`'s volume check passes (skipped during `lab lend --and-test`, which runs `lab test` first and offers `sudo lab-agent setup-macos` afterwards); an enrolled Mac runs `sudo lab-agent setup-macos`. lab-agent opens a macOS setup on labd over its device secret: one per Mac, a new one cancelling the old, good for 1 hour. It writes `<esp>/maclab/macos-setup`, holding the setup's id, a random value, the Lab address and the expiry, and nothing else. The ESP is the one this boot came from, the PARTUUID m1n1 puts in the device tree's `/chosen` `asahi,efi-system-partition`; nothing outside `<esp>/maclab/` is touched. It prints `<Lab address>/macos.pkg` with "log in to macOS and open this", then sets macOS as the next boot only, as `boot-macos-once` does but with no macOS run queued or started, and reboots.
  2. **In macOS.** The person logs in, downloads the package and opens it; Installer asks for an administrator's password itself, and the lab never sees it. The package checks the runner's signature by the release key and installs `lab-macos-runner` and its LaunchDaemon. It then looks for an unexpired `macos-setup` on the internal ESPs: when none is present, it skips ESP pairing and leaves the runner installed for the one-time `lab macos enroll` line below; when more than one internal ESP holds an unexpired `macos-setup`, it refuses ESP pairing without writing a reply. When exactly one internal ESP holds an unexpired `macos-setup`, it makes the runner's key pair and keeps the private key root-only in `/Library/Application Support/Omarchy Mac Lab/`. It writes the public key, signed over the setup, to `<esp>/maclab/macos-setup-reply`, reads it back, and asks to restart. It sends nothing to labd. The runner takes a Lab address from the setup only when it is the one its release names, or loopback in development. The restart returns to Omarchy.
  3. **Back in Omarchy.** If a reply is present, lab-agent hands it to labd over its device secret, retrying while labd is unreachable until labd answers or the setup expires, and deletes both files once labd accepts or refuses the reply, once the setup expires, or when no reply is present. labd takes the key only for that Mac's open setup, with a valid signature, before the expiry. The same reply sent again is taken again; any other is refused and changes nothing. The terminal and the Mac's page say "Paired (awaiting first macOS check-in)". The runner counts as enrolled from its first check-in with that key, which reports the macOS build; a key it replaces stays valid until then. When a newly paired enrollment has no macOS build recorded yet, labd queues its initial macOS check-in run (through the Attended Mac flow) so the first authenticated macOS boot reports the build, verifies the runner, and measures the macOS side.

  An ESP the agent cannot place, a package that finds no setup, or a setup that expires before its reply comes back leaves the Mac unpaired (with the runner installed by the package). The way then is the one-time line, after the package: `lab macos enroll <mac>` (a Maintainer), or "Set up macOS" on My Macs (the Mac's Volunteer), gives a line good for 1 hour to paste into Terminal in macOS (`… | sudo lab-macos-runner enroll --server <Lab address> --token-stdin`), which trades the token for the runner's own secret, kept root-only in the same folder. The key, or that secret, belongs to that enrollment and is revoked when the Mac Leaves or is Retired. A Mac starts as an Attended Mac. `sudo lab-macos-runner setup`, at the Mac, asks on the terminal whether to turn FileVault off (`fdesetup disable`, which asks for the person's password) and whether to log this user in automatically (`sysadminctl -autologin set`, the same). The runner changes FileVault and login only on those answers. It tells labd the Mac is an Unattended Mac only after a real boot has reached that user's desktop with nobody typing anything. Nothing asks for a privacy permission: the browsers are headless, `powermetrics` is not used, and nothing captures the screen.
- **Unattended Mac.** Its macOS run needs nobody. A started run must report within 60 minutes, else the run is needs_hands and the Mac Needs hands; results that arrive late are still taken.
- **Attended Mac** (review). When its macOS run is due, labd tells the Mac's Volunteer, or the Lab group for a Lab-owned Mac (call), and waits while the Mac stays in Omarchy. A person at the Mac says so on its page or on My Macs; only then does labd boot macOS, and they type the password and log in. With nobody within 24 hours the macOS side is dropped, the Omarchy side stands, and the pages keep the Mac's last macOS result with its date.

### Publishing and Counted

- **From `reports.db`** (review). The public pages render without `labd.db` (section 5): labd copies the published values of Performance runs and macOS results there, the fields above and nothing else, and a deletion in labd.db is carried there too. Candidate boots' own reports, private Compares and the tools' logs are never public.
- **A Volunteer's Mac** is published only while its publishing is on at the Mac, checked each time values are copied (review).
- **Counted** decides only whose values make the headline: Lab-owned Macs and Counted Macs. A Maintainer marks a Volunteer's Mac Counted, or not, on its page; every Mac of an M team volunteer is Counted while they are one (owner, 2026-11-22). Counting covers the Mac's values before and after, and ending it takes them all out of the headline again. A Volunteer's Mac that is not Counted shows on its own line under each row, marked Volunteer. A Configuration with no Lab-owned or Counted Mac shows its Volunteers' figures as its headline, marked; with Volunteers hidden it shows none.
- **Releases in public** (review). An exception to section 9: the Performance pages and their data name a frozen Release by its kernel version and its verdict state, "qualified" or "no verdict yet", and nothing else of it. A Release found not qualified, or whose verdict is revoked, leaves the columns, the picker and the data.

### The figures

- **A Mac's ratio.** Per metric, Omarchy's value against the same Mac's macOS result of the same set, as a percent of macOS; for Power as above, so higher is better throughout.
- **A Configuration's cell.** The median of its headline Macs' ratios, with the median values beside it. Each comparison names its macOS build and how many Macs it pairs. The build shown is the newest one the set has headline Macs measured on; Macs on older builds are shown under those builds, apart, and wait for their macOS run (owner, 2026-11-22; review). Storage is per SSD capacity.
- **A category** is the geometric mean of its rows, and **Overall** the geometric mean of the eight categories, weighted equally. "no build", "no driver", "fell back", "no comparable sensor" and "not run" rows stay out of both and are listed; a category with no row left leaves Overall blank. Every cell shows its coverage, the rows measured of the set's rows (review).
- **Trends** compare like with like: the same rows, the same Macs, macOS build and SSD capacity across the Releases shown; where those differ, no trend is drawn for Overall or a category (review).
- **Colour.** On the web’s overview, the score sets the cell’s background and the dot shows labd’s judgement, grey within tolerance. Beyond it: faster than macOS green, 85% and over yellow, 60% to 85% orange, under 60% red. The number is always shown.
- **Biggest gaps.** The rows furthest under macOS beyond tolerance, worst first, each with its trend; the "no build" rows after them.
- **The macOS version** is named wherever a figure is "of macOS": "of macOS 27.2.1" (owner, 2026-11-22).

### Pages

- **Performance** (`/performance`, public, in row 1 in place of Benchmarks; `/benchmarks` redirects to it). A Benchmark set picker (the current set), a Release picker (the newest qualified Release; with none qualified, the newest with no verdict yet) and "Show Volunteer Macs" (on). Biggest gaps across the lab. Then a collapsible section per chip generation (M1 with its Pro, Max and Ultra; M2; …), open when it has runs; its header gives its Configurations and how many have runs. A row per Configuration: its name, board and core counts; its Macs by kind, SSD sizes and macOS version; an Overall bar against a tick at 100%, bars running to 150%; the eight categories' figures. A row opens its Configuration's page; one with no runs says so and links to enrolling a Mac.
- **A Configuration's page** (`/performance/<board>/<cpu>c-<gpu>g`, such as `/performance/j314s/10c-16g`). Facts: its Macs by kind, SSD sizes, the set (a picker), macOS version and build with the date measured and the Macs paired, and the run time. A tile per category with its figure, its bar and its worst row. Biggest gaps, with trend. A collapsible section per category, CPU, GPU and AI open: rows are metrics with unit, direction and any "API differs"; columns are macOS with its version, the newest Release with no verdict yet (marked "no verdict yet"), and the four newest qualified Releases, the newest of them highlighted, older ones behind "Show older"; a column whose booted versions differ from the next older one's, or between its Macs, says so. Storage is split by SSD capacity. Each row's Volunteer line opens under it. Stacks: what each column booted (kernel, Mesa, m1n1, firmware, libane, MLX, llama.cpp). Omarchy only: boot time, with its change from the Release before.
- **Models.** `/models/<board>` keeps its benchmark bars, each linking to its own measurements, and links each of its Configurations to its Performance page. The catalogue's macOS references stay facts about a board and are never a value on these pages (review).
- **My Macs** gains, for each of the Volunteer's Macs, "Set up macOS", which shows `sudo lab-agent setup-macos` to run in Omarchy and, below it, the one-time line for when that cannot be done; and whether performance runs are on, which is changed at the Mac.
- **Privacy.** No Mac's name on either page: kinds, counts, SSD capacities and macOS versions only.
- **Data** (review). `GET /api/v1/performance.json?set=N&release=R&volunteers=true|false` (CC0): per Configuration, the macOS build, the Macs paired, coverage, and per metric the median values, the ratio and any reason code. Hiding Volunteers also hides a Volunteer-only headline. `/api/v1/benchmarks.json` stays as it is.

### Tests owed

- A one-shot that never started, then a person's own macOS boot: the runner reports the build only and leaves the session running (review).
- Quick then Full on one Release measures nothing twice; a rerun that fails leaves the old values.
- A slow row lost from one Release draws no Overall or category trend.
- A Volunteer's Mac with publishing off is never in `reports.db`; a Counted Mac whose publishing is off is in no headline.
- A Release recorded not qualified leaves both pages and the data.
- Setting up macOS (2026-11-28): a setup's files sent by another Mac's agent, after the expiry or for a cancelled setup are refused and change nothing; the same reply sent twice is taken once; two internal ESPs holding a setup make the package refuse ESP pairing without writing a reply, while no setup leaves the runner installed for `lab macos enroll`; a setup whose macOS is never opened leaves no file at the next Omarchy boot and the Mac as it was; a transient labd outage on return to Omarchy keeps the reply until labd answers or the setup expires; `lab lend --and-test` runs `lab test` before offering `setup-macos`; a newly paired enrollment with no macOS build recorded yet queues its initial macOS check-in run; a Lab address in the setup other than the release's is refused; a replaced key works until the new one's first check-in.
