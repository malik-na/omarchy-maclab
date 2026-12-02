"""omarchy-mac's own check scripts, wrapped: their PASS/FAIL/SKIP lines become results.

The scripts are vendored unmodified (vendor/omarchy-mac/, see ORIGIN there)
and run through Host.run_bundled:

  mac-check                          every Omarchy stack and reference runs
  apple-audio-check.sh --no-sound    the converged image only (plays and records nothing)
  apple-display-check.sh --read-only the converged image only (changes no brightness)

mac-check runs its root-only checks (boot check, boot-file hashes, snapshots)
through sudo -n and prints SKIP "needs passwordless sudo" without it; those
become skipped results. Each result keeps the script's own lines as evidence.
Lines no result maps (mac-check's INFO lines, pending migrations, core dumps)
are software state rather than hardware results and stay out of the report;
the boot-loader line fills the report's system block.

Nothing they run can hold up the run (host.py): each IPC tool a script calls
has its own time limit, and a "TIMEOUT pactl 15" line (the host's shim) turns
the line right after it, if it's a failed result, into a skip; a script that runs out of time
altogether keeps the results it printed, and the rest are skipped as timed
out. A timeout is never a failure.
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field

from .host import SHIM_MARKER, CommandResult, Host
from .system import System

# mac-check id -> check id.
MAC_CHECK = {
    "kernel": "boot.kernel-package",
    "boot-check": "boot.chain",
    "boot-file": "boot.files",
    "repos": "packages.repositories",
    "kernel-repo": "packages.kernel-updates",
    "vendor-firmware": "setup.vendor-firmware",
    "units": "system.failed-units",
    "snapshots": "system.snapshots",
    "displays": "display.outputs",
    "sound-cards": "audio.sound-cards",
    "default-sink": "audio.default-sink",
    "speakersafetyd": "audio.speaker-protection",
    "wifi": "network.wifi",
    "wifi-backend": "network.wifi-backend",
    "bluetooth": "network.bluetooth",
}
# apple-audio-check.sh description -> check id.
AUDIO_CHECK = {
    "speaker amps unlocked this boot": "audio.speaker-amps-unlocked",
    "speaker DSP sink present": "audio.speaker-dsp",
    "mic mapper running": "audio.microphone-mapping",
}
# apple-display-check.sh description -> check id.
DISPLAY_CHECK = {
    "the display controller card exists": "display.controller",
    "appledrm is showing the notch strip": "display.notch-strip",
    "the panel backlight is apple-panel-bl": "display.backlight",
    "ALS and keyboard LED are available": "input.ambient-light",
    # Macs without a keyboard backlight (the MacBook Neo) report the sensor alone.
    "the ambient light sensor reads lux": "input.ambient-light",
    "the ALS keyboard loop runs": "input.auto-keyboard-light",
}

# The automatic keyboard light (omarchy-brightness-keyboard-auto and its user unit) came with the omarchy-mac line;
# Omarchy doesn't ship it yet. Without the tool, apple-display-check fails both lines that call it: the light sensor
# is then judged by its lux reading alone. The loop is left as the script reports it, with the tool's absence noted
# in its evidence. With the tool installed, both lines are judged as the script reports them.
KEYBOARD_AUTO = "omarchy-brightness-keyboard-auto"
KEYBOARD_AUTO_AVAILABLE = "ALS and keyboard LED are available"
KEYBOARD_AUTO_LOOP = "the ALS keyboard loop runs"
KEYBOARD_AUTO_COMMAND = ["sh", "-c", f"command -v {KEYBOARD_AUTO}"]
KEYBOARD_AUTO_UNIT = ["systemctl", "--user", "show", f"{KEYBOARD_AUTO}.service", "--property=LoadState", "--value"]
KEYBOARD_AUTO_MISSING = f"{KEYBOARD_AUTO} isn't installed: Omarchy doesn't ship the automatic keyboard light yet"

# apple-display-check reads the strip from appledrm's show_notch parameter. Kernels newer than the parameter drop it
# ("appledrm: unknown parameter 'show_notch' ignored"): the boot loader decides through /chosen's asahi,show-notch
# (m1n1). Without the parameter the script's line fails on every Mac, so the strip is judged from what is left:
# no notch on the board (skipped), /chosen, then the panel's native mode.
NOTCH_STRIP = "appledrm is showing the notch strip"
NOTCH_PARAMETER = "/sys/module/appledrm/parameters/show_notch"
NOTCH_CHOSEN = "/proc/device-tree/chosen/asahi,show-notch"
DRM = "/sys/class/drm"
# The built-in panels' native modes with the notch rows: 14" and 16" MacBook Pro, 13" and 15" MacBook Air (M2 on).
# Without the strip each is shorter: 1890, 2160, 1600 and 1800 rows.
NOTCH_PANEL_MODES = {"3024x1964", "3456x2234", "2560x1664", "2880x1864"}
_MODE = re.compile(r"^[0-9]+x[0-9]+$")

# Lab-only auto-unlock (scripts/lab-only-autounlock, docs/encrypted-macs.md) adds one key slot for a key file
# the initramfs carries, which omarchy-apple-silicon-boot-check counts as the throwaway provisioning slot. It is
# on when its mkinitcpio drop-in carries /etc/cryptsetup-keys.d/<volume>.key and this boot's command line gave
# the volume that key: rd.luks.name=<uuid>=<volume> and rd.luks.key=<uuid>=<that key>. That the key file really
# opens the extra slot goes unchecked: that takes `cryptsetup open --test-passphrase`, and the tool runs cryptsetup
# only for status and isLuks (safety.py), so the result says the slot wasn't verified.
EXTRA_KEYSLOT = re.compile(r"throwaway LUKS keyslot still present after provisioning \((\d+) keyslots, expected (\d+)\)")
AUTOUNLOCK_DROPIN = "/etc/mkinitcpio.conf.d/99-lab-only-autounlock.conf"
AUTOUNLOCK_KEY = re.compile(r"FILES\+=\((/etc/cryptsetup-keys\.d/([A-Za-z0-9_-]+)\.key)\)")
CMDLINE = "/proc/cmdline"
AUTOUNLOCK_PRESENT = "lab-only auto-unlock key slot present (scripts/lab-only-autounlock)"
AUTOUNLOCK_UNVERIFIED = ("the extra key slot wasn't verified as the lab's auto-unlock key: omarchy-m-test never opens"
                         " the disk with a key, so only the drop-in and this boot's rd.luks.key= say it is")

_MAC_CHECK_LINE = re.compile(r"^(PASS|FAIL|WARN|SKIP|INFO)\s+(\S+)\s+(.*?)\s*$")
_AUDIO_LINE = re.compile(r"^(PASS|FAIL) (.+?)\s*$")
_DISPLAY_LINE = re.compile(r"^(ok|FAIL) - (.+?)\s*$")
TIMED_OUT = "TIMEOUT"  # a line's status after the shim's marker: skipped, and so is its result (unless another line failed)
_TIMEOUT_LINE = re.compile(rf"^{SHIM_MARKER} (\S+) (\d+|-)$")


@dataclass
class ScriptResults:
    results: list[dict] = field(default_factory=list)
    boot_loader: str = "unknown"


def _result(check_id: str, status: str, evidence: list[str]) -> dict:
    return {"id": check_id, "kind": "automatic", "status": status, "evidence": evidence}


def _from_lines(check_id: str, lines: list[tuple[str, str]], nothing: str) -> dict:
    """One result from a script's (status, line) pairs for it: any FAIL fails, any timeout or all SKIP skips."""
    if not lines:
        return _result(check_id, "skip", [nothing])
    statuses = {status for status, _ in lines}
    if "FAIL" in statuses:
        status = "fail"
    elif TIMED_OUT in statuses or statuses == {"SKIP"}:
        status = "skip"
    else:
        status = "pass"
    return _result(check_id, status, [line for _, line in lines])


def _lines(run: CommandResult):
    """A script's output lines, each with the timeout the shim reported just before it, if any: (line, timeout).

    Only the line right after the marker gets it: a check's result line follows its own command's
    timeout at once, and anything the script prints in between (a diagnostic's output, a note)
    breaks the link, so a diagnostic's timeout rarely lands on another check's failure. When it does,
    the skipped result still shows the FAIL line in its evidence.
    """
    timeout = None
    for raw in run.stdout.splitlines():
        marker = _TIMEOUT_LINE.match(raw.strip())
        if marker:
            program, seconds = marker.groups()
            timeout = f"{program} timed out" + (f" after {seconds}s" if seconds != "-" else "")
            continue
        yield raw, timeout
        timeout = None


def _timed_out(status: str, raw: str, timeout: str | None) -> tuple[str, str]:
    """A failing line after a program timed out: skipped, with the timeout as its evidence."""
    if timeout and status in ("FAIL", "WARN"):
        return TIMED_OUT, f"skip: {timeout} ({raw.rstrip()})"
    return status, raw.rstrip()


def _why_not(name: str, run) -> str:
    if run.timed_out:
        return f"skip: {name} timed out after {run.timed_out}s"
    detail = (run.stderr.strip().splitlines() or run.stdout.strip().splitlines() or [f"exit {run.returncode}"])[-1]
    return f"{name} didn't run: {detail}"


def _read(host: Host, path: str) -> str | None:
    try:
        return host.read_file(path).decode("utf-8", "replace")
    except OSError:
        return None


def _lab_autounlock(host: Host) -> bool:
    """Lab-only auto-unlock is enabled and unlocked this boot's root volume."""
    dropin = (_read(host, AUTOUNLOCK_DROPIN) or "").strip()
    found = AUTOUNLOCK_KEY.fullmatch(dropin)
    if not found:
        return False
    key, volume = found.groups()
    words = (_read(host, CMDLINE) or "").split()
    uuids = {word.split("=")[1] for word in words if re.fullmatch(rf"rd\.luks\.name=[^=]+={re.escape(volume)}", word)}
    return any(f"rd.luks.key={uuid}={key}" in words for uuid in uuids)


def _boot_check(host: Host, lines: list[tuple[str, str]]) -> list[tuple[str, str]]:
    """boot-check's lines, with the one extra key slot lab-only auto-unlock adds skipped rather than failed.

    The boot check stops at its first problem, so the rest of the boot chain goes unchecked: skipped, not passed.
    Any other extra slot still fails.
    """
    for i, (status, raw) in enumerate(lines):
        extra = EXTRA_KEYSLOT.search(raw) if status == "FAIL" else None
        if extra and _lab_autounlock(host):
            slots, expected = int(extra[1]), int(extra[2])
            if slots == expected + 1:
                return [*lines[:i], ("SKIP", raw), ("SKIP", f"{AUTOUNLOCK_PRESENT}: it is the extra key slot"),
                        ("SKIP", AUTOUNLOCK_UNVERIFIED),
                        ("SKIP", "the boot check stops there, so the rest of the boot chain wasn't checked"), *lines[i + 1:]]
            if slots > expected + 1:
                return [*lines[:i + 1], (status, f"{AUTOUNLOCK_PRESENT}: it is one of the extra key slots, not all of them"), *lines[i + 1:]]
    return lines


def _keyboard_auto_missing(host: Host) -> bool:
    """Neither the command nor its user unit is there; False when either is, or either can't be told."""
    command = host.run(KEYBOARD_AUTO_COMMAND)
    if command.returncode not in (1, 127) or command.stdout.strip():
        return False
    unit = host.run(KEYBOARD_AUTO_UNIT)
    return unit.returncode == 0 and unit.stdout.strip() == "not-found"


def _keyboard_auto(host: Host, found: dict[str, list[tuple[str, str]]]) -> dict[str, list[tuple[str, str]]]:
    """apple-display-check's lines, with the sensor's availability line skipped rather than failed when the
    keyboard-auto tool it calls is missing, so the lux reading alone judges input.ambient-light.

    The loop's lines keep their status: a missing tool is only noted there. Only a failed `--available` line is
    looked into: when it passed, the tool ran.
    """
    if not any(status == "FAIL" for status, _ in found.get(KEYBOARD_AUTO_AVAILABLE, [])):
        return found
    if not _keyboard_auto_missing(host):
        return found
    adjusted = dict(found)
    adjusted[KEYBOARD_AUTO_AVAILABLE] = [*(("SKIP", raw) if status == "FAIL" else (status, raw)
                                          for status, raw in found[KEYBOARD_AUTO_AVAILABLE]), ("SKIP", KEYBOARD_AUTO_MISSING)]
    if KEYBOARD_AUTO_LOOP in found:
        adjusted[KEYBOARD_AUTO_LOOP] = [*found[KEYBOARD_AUTO_LOOP], ("INFO", KEYBOARD_AUTO_MISSING)]
    return adjusted


def _chosen_shows_notch(host: Host) -> bool | None:
    """The boot loader's choice, /chosen's asahi,show-notch (a flag, or a number that isn't 0); None when it isn't set."""
    value = _read_bytes(host, NOTCH_CHOSEN)
    if value is None:
        return None
    return not value or any(value)


def _panel_mode(host: Host) -> str | None:
    """The built-in panel's first (preferred) mode, as WxH."""
    try:
        names = [name for name in host.list_dir(DRM) if "-eDP-" in name]
    except OSError:
        return None
    for name in names:
        modes = (_read(host, f"{DRM}/{name}/modes") or "").split()
        if modes and _MODE.match(modes[0]):
            return modes[0]
    return None


def _read_bytes(host: Host, path: str) -> bytes | None:
    try:
        return host.read_file(path)
    except OSError:
        return None


def _notch_strip(host: Host, has_notch: bool | None, found: dict[str, list[tuple[str, str]]]) -> dict[str, list[tuple[str, str]]]:
    """apple-display-check's strip line, judged without show_notch when this kernel has no such parameter.

    A failed line is only looked into when /sys/module/appledrm/parameters/show_notch is missing: with the parameter,
    the script's answer (Y or not) stands. A Mac the catalogue says has no notch skips the check. On the others
    /chosen's asahi,show-notch says whether the boot loader keeps the strip, and when it says nothing the panel's
    native mode does (the full height of a notched panel is the strip shown). With neither the script's failure stands.
    """
    lines = found.get(NOTCH_STRIP, [])
    if not any(status == "FAIL" for status, _ in lines) or _read_bytes(host, NOTCH_PARAMETER) is not None:
        return found
    if has_notch is False:
        status, note = "SKIP", "this Mac has no notch; this kernel has no appledrm show_notch parameter"
    elif has_notch is None:
        return found
    else:
        chosen, mode = _chosen_shows_notch(host), None
        if chosen is None:
            mode = _panel_mode(host)
        if chosen or mode in NOTCH_PANEL_MODES:
            status = "PASS"
            note = ("this kernel has no appledrm show_notch parameter; /chosen asahi,show-notch is set" if chosen
                    else f"this kernel has no appledrm show_notch parameter; the panel runs {mode}, the notch rows included")
        else:
            seen = "/chosen asahi,show-notch is 0" if chosen is False else f"/chosen asahi,show-notch isn't set and the panel runs {mode or 'an unknown mode'}"
            return {**found, NOTCH_STRIP: [*lines, ("FAIL", f"this kernel has no appledrm show_notch parameter; {seen}")]}
    return {**found, NOTCH_STRIP: [*((status, raw) if st == "FAIL" else (st, raw) for st, raw in lines), (status, note)]}


def mac_check(host: Host) -> ScriptResults:
    run = host.run_bundled("mac-check")
    found: dict[str, list[tuple[str, str]]] = {}
    boot_loader = "unknown"
    for raw, timeout in _lines(run):
        match = _MAC_CHECK_LINE.match(raw)
        if not match:
            continue
        status, key, detail = match.groups()
        if key == "boot-loader":
            boot_loader = "limine" if detail.startswith("Limine") else "grub" if detail.startswith("GRUB") else "unknown"
        if key in MAC_CHECK:
            found.setdefault(key, []).append(_timed_out(status, raw, timeout))
    if "boot-check" in found:
        found["boot-check"] = _boot_check(host, found["boot-check"])
    ran = (bool(found) or run.returncode in (0, 1)) and not run.timed_out
    results = [
        _from_lines(check_id, found.get(key, []), f"mac-check reported nothing for {key}" if ran else _why_not("mac-check", run))
        for key, check_id in MAC_CHECK.items()
    ]
    return ScriptResults(results, boot_loader)


def _manual_check(host: Host, system: System, name: str, args: list[str], pattern: re.Pattern, mapping: dict[str, str],
                  adjust=None) -> list[dict]:
    if system.stack != "converged":
        why = f"{name} checks the converged image's omarchy-mac integration; not run on {system.describe()}"
        return [_result(check_id, "skip", [why]) for check_id in mapping.values()]
    run = host.run_bundled(name, args)
    found: dict[str, list[tuple[str, str]]] = {}
    for raw, timeout in _lines(run):
        match = pattern.match(raw)
        if match and match.group(2) in mapping:
            status = "PASS" if match.group(1) == "ok" else match.group(1)
            found.setdefault(match.group(2), []).append(_timed_out(status, raw, timeout))
    if adjust:
        found = adjust(host, found)
    ran = (bool(found) or run.returncode in (0, 1)) and not run.timed_out
    # A check several descriptions map to gets one result from all their lines.
    results = []
    for check_id in dict.fromkeys(mapping.values()):
        described = [description for description, mapped in mapping.items() if mapped == check_id]
        lines = [line for description in described for line in found.get(description, [])]
        nothing = f"{name} reported nothing for {described[0]!r}" if ran else _why_not(name, run)
        results.append(_from_lines(check_id, lines, nothing))
    return results


def audio_check(host: Host, system: System) -> list[dict]:
    return _manual_check(host, system, "apple-audio-check", ["--no-sound"], _AUDIO_LINE, AUDIO_CHECK)


def display_check(host: Host, system: System, has_notch: bool | None = None) -> list[dict]:
    """has_notch: the catalogue's fact for this board (None when it doesn't know)."""
    def adjust(host: Host, found: dict[str, list[tuple[str, str]]]) -> dict[str, list[tuple[str, str]]]:
        return _notch_strip(host, has_notch, _keyboard_auto(host, found))

    return _manual_check(host, system, "apple-display-check", ["--read-only"], _DISPLAY_LINE, DISPLAY_CHECK, adjust)
