# lab test

`lab test` runs Omarchy Mac Lab's test suite on an Apple Silicon Mac under Omarchy: it tests every hardware feature of the Mac, shows you the exact report and uploads it to [Omarchy Mac Lab](https://lab.omarchy-mac.org) only if you say so. It needs no Lab login.

It replaces `omarchy-m-test` over two Lab releases. In this one, `lab test` is the way to run the suite and the lab's jobs run it; `omarchy-m-test` and its install line (`/install`) still work, unchanged, for the lab-agents that have not updated. The next release removes `omarchy-m-test`.

## Install

On an Apple Silicon Mac running Omarchy:

    curl -fsSL https://lab.omarchy-mac.org/install/lab | bash
    lab test

The installer downloads the latest Lab release's `lab` for the machine, checks its signature and installs it as `~/.local/bin/lab`. Run it again to update. `lab` for Linux on arm64 carries the suite's engine (the Python package in `cli/`): the first `lab test` unpacks it under `~/.local/share/lab/engine`, never on `PATH`, and a newer `lab` unpacks its own. It needs `python3` and `ssh-keygen` (OpenSSH), both on a stock Omarchy install. The suite tells you before each run when a newer release exists.

`lab test` takes every option `omarchy-m-test` took, as it was: `--dry-run`, `--unattended`, `--skip SECTION`, `--output FILE`, `--upload REPORT`, `--explain REPORT`, `--record FILE`, `--site URL`, `--catalogue FILE`, the GPU benchmark's, and `--sign-in`, `--sign-out` and `--status` (`lab test --help` lists them). On macOS, and on a `lab` for another machine, `lab test` says where it runs and does nothing.

**Signing in.** A Mac in the lab is signed in from your own computer with `lab sign-in <mac>`. `lab test --sign-in` signs in a Mac at the Mac, with GitHub's device flow: it is the way for a Mac no lab-agent runs on.

**The Machine key.** Every report is signed with the Mac's own key. A Mac that has `omarchy-m-test`'s key, `~/.local/state/omarchy-m-test/machine-key`, keeps signing with it, where it is; a Mac with none gets `~/.local/state/lab/machine-key`. No key is moved or renamed. A report of `lab test` says `"tool": {"name": "lab"}`, in the same report schema v1.

## Release key

Releases are signed with this key (`release/allowed_signers`, also pinned in `installer/install-lab.sh` and `installer/install.sh`):

    release@omarchy-m-testing.org namespaces="omarchy-m-test-release" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIKHA9ywzf4hxAd5Ohzw8tRg5i2lxHAxp2mDV0PWi5o0u

To check a download by hand:

    ssh-keygen -Y verify -f release/allowed_signers -I release@omarchy-m-testing.org \
      -n omarchy-m-test-release -s lab-linux-arm64.sig < lab-linux-arm64

## Layout

- `cli/`: the suite's engine, which `lab test` and `omarchy-m-test` run.
- `internal/labtest/`: how `lab` carries the engine, unpacks it and runs it.
- `schema/`: the versioned report schema and the golden reports both are tested against.
- `installer/`: the install lines labd serves, `/install/lab` and `/install`, and their tests.
- `release/`: the release build and the release signing public key.
- `catalogue/`: the versioned feature catalogue every result is explained against, and the tool that keeps its Asahi layer in step with Asahi's feature tables.

## GPU benchmarking (unreleased)

The opt-in `--gpu-benchmark` mode runs seven fixed offscreen Vulkan workloads with full CPU correctness controls, repeated raw measurements and a separate local document with optional machine signing. It requires a reviewed AArch64 native helper; a source-only archive reports it unsupported. It never installs packages, uploads results or changes the normal hardware report. See [protocol, limitations and build instructions](benchmarks/gpu-v1.md).
