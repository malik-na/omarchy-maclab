# `lab sign-in`, 2026-11-30

ADR 0006, its second part: a lab Mac signed in from the person's own computer. What the release that carries it must show on the real lab, through the Lab address, before this note says pass. Written before that release; nothing below has been run on the lab yet. Each Mac runs the release's lab-agent first (`lab agent-update <mac>`): an older one answers that it is too old, and nothing is changed.

1. A Maintainer runs `lab sign-in m2-max` on their own computer. `lab` prints an address on the Lab address and opens it; GitHub asks nothing more than the site's Sign in does, and the tab then says whom m2-max is signed in as. `lab` prints the same line within seconds. If m2-max's handle was another account, the tab and `lab` say so and name `--replace`, and nothing changed; `lab sign-in m2-max --replace` then makes the Maintainer its handle.
2. `lab status m2-max` shows the Maintainer's handle, validated. The People record has one line, "Agents" one line, and the Mac's next lab job publishes a Verified run.
3. The address, opened again or in another person's browser signed in to GitHub as someone else, signs nothing in.
4. Outside the Mac's Availability window, the Volunteer of a Volunteer's Mac runs `lab sign-in <their mac>`: it signs in, and the Mac's Audit log has the line. A Maintainer running it on that Mac is refused.
5. With a Mac off, `lab sign-in` answers at once that it is offline; with its lab-agent stopped after the address was opened, the tab and `lab` say it did not answer within 20 seconds, and nothing changed.
6. `omarchy-m-test --sign-in` at a Mac still signs it in.

Result: waits for the release
