#!/bin/bash
# Runs lab test, the test suite, inside the GUI user's desktop session and
# keeps its signed report. Before each run it installs the latest lab, which
# carries the suite, from the release the lab's own install line for lab
# (<Lab address>/install/lab) names. The line is read for that location only
# and never run: lab is installed only once its signature verifies against
# the release key lab-agent itself pins (MACLAB_RELEASE_KEY), the check
# `lab-agent update` makes, and a lab-agent that pins none installs nothing.
# A lab at ~/.local/bin/lab that is not Omarchy Mac Lab's is never replaced.
#
# The test keeps the name omarchy-m-test, which labd's jobs and the lab-agents
# before this one know it by. An older lab-agent runs omarchy-m-test itself,
# from <Lab address>/install, which still serves it.
#
# It runs with --unattended: automatic checks only, no tone, brightness steps
# or camera window, nothing disruptive. It still reads the microphone for 3 s
# and 30 camera frames, measured and discarded. One Enter accepts the
# disclaimer, and then input ends.
# --dry-run: it never uploads by itself; labd publishes known-good runs.
set -u
out=${MACLAB_OUT:-.}
export PATH="$HOME/.local/bin:$PATH"
lab=${MACLAB_SERVER:-}
lab=${lab%/}
bin_dir="$HOME/.local/bin"
bin="$bin_dir/lab"

# releases_of LINE: the release location the install line's script names,
# from its one `local releases=` line.
releases_of() {
    sed -nE 's#^[[:space:]]*local releases="\$\{OMARCHY_LAB_RELEASES:-((https|file)://[^"$`\\[:space:]]+)\}"$#\1#p' "$1" | head -1
}

# version_of PROGRAM: the release a lab of Omarchy Mac Lab's says it is,
# asked in an empty home with no login so that it reaches no lab; nothing
# for any other program.
version_of() (
    home=$(mktemp -d) || exit 0
    trap 'rm -rf "$home"' EXIT
    said=$(env -i HOME="$home" XDG_CONFIG_HOME="$home/.config" PATH="$PATH" "$1" version </dev/null 2>/dev/null)
    first=${said%%$'\n'*}
    case "$first" in "lab "*) ;; *) exit 0 ;; esac
    case "$said" in *"Omarchy Mac Lab"*) echo "${first#lab }" ;; esac
)

# is_legacy_omarchy_lab PROGRAM: true when PROGRAM is an early Omarchy Mac Lab
# binary from before `lab version` printed "Omarchy Mac Lab"; those builds
# answered `--help` with "lab: run kernels and tests on Omarchy Macs" and
# exited 0. Never used to validate a newly downloaded release.
is_legacy_omarchy_lab() (
    home=$(mktemp -d) || exit 1
    trap 'rm -rf "$home"' EXIT
    help=$(env -i HOME="$home" XDG_CONFIG_HOME="$home/.config" PATH="$PATH" "$1" --help </dev/null 2>/dev/null) || exit 1
    first=${help%%$'\n'*}
    [ "$first" = "lab: run kernels and tests on Omarchy Macs" ]
)

# A subshell, so that its trap cleans up whatever way it ends.
install_from_lab() (
    signer="release@omarchy-m-testing.org"
    namespace="omarchy-m-test-release"
    if [ -z "$lab" ]; then
        echo "lab-agent did not say where the lab is"
        exit 1
    fi
    if [ -z "${MACLAB_RELEASE_KEY:-}" ]; then
        echo "this lab-agent pins no release key, so it cannot check lab's signature: nothing was installed"
        exit 1
    fi
    for tool in curl ssh-keygen uname; do
        command -v "$tool" >/dev/null 2>&1 || { echo "installing lab needs $tool, which isn't installed"; exit 1; }
    done
    case "$(uname -s)" in Darwin) os=darwin ;; Linux) os=linux ;; *) echo "lab is not built for $(uname -s)"; exit 1 ;; esac
    case "$(uname -m)" in arm64 | aarch64) arch=arm64 ;; x86_64 | amd64) arch=amd64 ;; *) echo "lab is not built for $(uname -m)"; exit 1 ;; esac
    file="lab-$os-$arch"
    previous=""
    if [ -e "$bin" ] || [ -L "$bin" ]; then
        previous=$(version_of "$bin")
        if [ -z "$previous" ]; then
            if is_legacy_omarchy_lab "$bin"; then
                previous="pre-version"
            else
                echo "$bin is not Omarchy Mac Lab's lab, so it was left alone: nothing was installed"
                exit 1
            fi
        fi
    fi
    work=$(mktemp -d) || exit 1
    trap 'rm -rf "$work"' EXIT
    if ! curl -fsSL --max-time 120 -o "$work/install" "$lab/install/lab"; then
        echo "the lab's install line ($lab/install/lab) did not answer"
        exit 1
    fi
    releases=${OMARCHY_LAB_RELEASES:-$(releases_of "$work/install")}
    if [ -z "$releases" ]; then
        echo "the lab's install line names no release of lab: nothing was installed"
        exit 1
    fi
    if ! curl -fsSL --proto '=https,file' --max-time 300 -o "$work/$file" "$releases/$file" ||
        ! curl -fsSL --proto '=https,file' --max-time 60 -o "$work/$file.sig" "$releases/$file.sig"; then
        echo "the release at $releases did not download"
        exit 1
    fi
    printf '%s namespaces="%s" %s\n' "$signer" "$namespace" "$MACLAB_RELEASE_KEY" > "$work/allowed_signers"
    if ! ssh-keygen -Y verify -f "$work/allowed_signers" -I "$signer" -n "$namespace" \
        -s "$work/$file.sig" < "$work/$file" > "$work/verify.log" 2>&1; then
        echo "the release's signature doesn't match the release key this lab-agent pins: nothing was installed"
        sed 's/^/  /' "$work/verify.log"
        exit 1
    fi
    echo "Signature verified against the release key this lab-agent pins."
    chmod 755 "$work/$file"
    version=$(version_of "$work/$file")
    if [ -z "$version" ]; then
        echo "the release doesn't look like lab: nothing was installed"
        exit 1
    fi
    # One rename from a fresh staging file, so a lab is never half written
    # and a pre-existing symlink in $bin_dir cannot clobber $bin.
    mkdir -p "$bin_dir" || exit 1
    staged=$(mktemp "$bin_dir/.lab.new.XXXXXX") || exit 1
    trap 'rm -rf "$work" "$staged"' EXIT
    cp "$work/$file" "$staged" && chmod 755 "$staged" && mv -f "$staged" "$bin" || exit 1
    staged=""
    if [ -n "$previous" ] && [ "$previous" != "$version" ]; then
        echo "Updated lab $previous -> $version."
    elif [ -n "$previous" ]; then
        echo "Reinstalled lab $version."
    else
        echo "Installed lab $version."
    fi
)

have=""
had=""
if [ -x "$bin" ]; then
    have=$(version_of "$bin")
    had="$have"
    if [ -z "$had" ] && is_legacy_omarchy_lab "$bin"; then
        had="pre-version"
    fi
fi
echo "installing lab from the release $lab/install/lab names (had ${had:-none})"
if ! install_from_lab; then
    [ -n "$have" ] || { echo "FAIL: could not install lab"; exit 1; }
    echo "install failed; running lab $have"
fi
running=$("$bin" test --version 2>&1)
case "$running" in
    "lab test "*) ;;
    *)
        echo "FAIL: this lab has no lab test: $running"
        exit 1
        ;;
esac
echo "$running on $(uname -r)"

args=(--dry-run --unattended)
# A Volunteer's Mac is locked while this runs (MACLAB_SKIP_ON_SCREEN=1), so the
# video section's full-screen test card is left out of the reference and the
# test run alike, and kept off a Volunteer's screen.
if [ -n "${MACLAB_SKIP_ON_SCREEN:-}" ]; then
    args+=(--skip video)
    echo "locked screen: on-screen checks left out"
fi

printf '\n' | "$bin" test "${args[@]}" --output "$out/omt-report.json" > "$out/omt-run.txt" 2>&1
rc=$?
grep -E '^\s*(PASS|FAIL|SKIP)\b' "$out/omt-run.txt" | sed 's/^\s*//' | head -200
if [ ! -s "$out/omt-report.json" ]; then
    echo "FAIL: lab test exited $rc without a report; see omt-run.txt"
    tail -20 "$out/omt-run.txt"
    exit 1
fi
echo "report: $(wc -c < "$out/omt-report.json" | tr -d ' ') bytes (exit $rc)"
