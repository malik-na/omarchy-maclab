#!/usr/bin/env bash
# Install or update lab, the command line of Omarchy Mac Lab.
#
#   curl -fsSL https://lab.omarchy-mac.org/install/lab | bash
#
# Downloads the latest Lab release's lab for this machine (macOS on Apple
# Silicon, Linux on arm64 or x86-64), verifies its signature against the
# release key pinned below (ssh-keygen -Y verify) and installs it as
# ~/.local/bin/lab. Running it again updates in place. Nothing else changes,
# and nothing needs root. lab for Linux on arm64 carries the test suite,
# which `lab test` unpacks for itself the first time it runs.
#
# On an Apple Silicon Mac under Omarchy that is not already in this lab, an
# interactive install asks whether to lend this Mac (Test machines only), run
# `lab test`, both, or exit. Set LAB_NO_PROMPT=1 to skip the menu.
#
# A lab already at ~/.local/bin/lab that is not Omarchy Mac Lab's (a build of
# maclab's own, for another lab) is never replaced: the install stops.
#
# OMARCHY_LAB_RELEASES overrides where the release is downloaded from; the
# signature is still checked against the pinned key.

# Everything runs inside main, so a download cut short never runs half a script.
main() {
  set -euo pipefail

  local releases="${OMARCHY_LAB_RELEASES:-https://github.com/omacom/omarchy-maclab/releases/latest/download}"
  local lab_url="${OMARCHY_LAB_URL:-https://lab.omarchy-mac.org}"
  local signer="release@omarchy-m-testing.org"
  local namespace="omarchy-m-test-release"
  # The release signing public key, the same one every file of a Lab release is checked against.
  local allowed_signer='release@omarchy-m-testing.org namespaces="omarchy-m-test-release" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIKHA9ywzf4hxAd5Ohzw8tRg5i2lxHAxp2mDV0PWi5o0u'

  local bin_dir="$HOME/.local/bin"
  local bin="$bin_dir/lab"

  local tool
  for tool in curl ssh-keygen uname mktemp; do
    if ! command -v "$tool" >/dev/null 2>&1; then
      echo "Installing lab needs $tool, which isn't installed." >&2
      exit 1
    fi
  done

  local os arch
  case "$(uname -s)" in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    *) echo "lab is built for macOS and Linux, not for $(uname -s). Nothing was installed." >&2; exit 1 ;;
  esac
  case "$(uname -m)" in
    arm64 | aarch64) arch=arm64 ;;
    x86_64 | amd64) arch=amd64 ;;
    *) echo "lab is built for arm64 and x86-64, not for $(uname -m). Nothing was installed." >&2; exit 1 ;;
  esac
  if [[ "$os-$arch" == darwin-amd64 ]]; then
    echo "lab is built for macOS on Apple Silicon only. Nothing was installed." >&2
    exit 1
  fi
  local file="lab-$os-$arch"

  # Global, not local: the EXIT trap runs after main has returned.
  OMARCHY_LAB_WORK="$(mktemp -d)"
  OMARCHY_LAB_STAGED=""
  trap 'rm -rf "$OMARCHY_LAB_WORK" "${OMARCHY_LAB_STAGED:-}"' EXIT
  local work="$OMARCHY_LAB_WORK"
  mkdir -p "$work/home"

  # What is there now. Ours answers `lab version` by naming Omarchy Mac Lab
  # (early builds before `lab version` existed answered `--help` with
  # "lab: run kernels and tests on Omarchy Macs"); it is asked in an empty
  # home with no login, so it reaches no lab.
  local previous=""
  if [[ -e "$bin" || -L "$bin" ]]; then
    local said=""
    said="$(env -i HOME="$work/home" XDG_CONFIG_HOME="$work/home/.config" PATH="$PATH" "$bin" version </dev/null 2>/dev/null || true)"
    if [[ "$said" == "lab "* && "$said" == *"Omarchy Mac Lab"* ]]; then
      previous="${said%%$'\n'*}"
      previous="${previous#lab }"
    else
      local help=""
      if help="$(env -i HOME="$work/home" XDG_CONFIG_HOME="$work/home/.config" PATH="$PATH" "$bin" --help </dev/null 2>/dev/null)" \
          && [[ "${help%%$'\n'*}" == "lab: run kernels and tests on Omarchy Macs" ]]; then
        previous="pre-version"
      else
        echo "$bin is not Omarchy Mac Lab's lab (it may be a lab built for another lab), so it was left alone. Nothing was installed." >&2
        echo "Move it to a name of your choosing, then run this again." >&2
        exit 1
      fi
    fi
  fi

  echo "Downloading lab for $os on $arch..."
  curl -fsSL --proto '=https,file' -o "$work/$file" "$releases/$file"
  curl -fsSL --proto '=https,file' -o "$work/$file.sig" "$releases/$file.sig"

  printf '%s\n' "$allowed_signer" > "$work/allowed_signers"
  if ! ssh-keygen -Y verify -f "$work/allowed_signers" -I "$signer" -n "$namespace" \
      -s "$work/$file.sig" < "$work/$file" > "$work/verify.log" 2>&1; then
    echo "The download's signature doesn't match the release key of Omarchy Mac Lab. Nothing was installed." >&2
    sed 's/^/  /' "$work/verify.log" >&2
    exit 1
  fi
  echo "Signature verified."

  chmod 755 "$work/$file"
  local version=""
  version="$(env -i HOME="$work/home" XDG_CONFIG_HOME="$work/home/.config" PATH="$PATH" "$work/$file" version </dev/null 2>/dev/null || true)"
  if [[ "$version" != "lab "* || "$version" != *"Omarchy Mac Lab"* ]]; then
    echo "The release doesn't look like lab. Nothing was installed." >&2
    exit 1
  fi
  version="${version%%$'\n'*}"
  version="${version#lab }"

  # One rename from a fresh staging file, so a lab is never half written
  # and a pre-existing symlink in $bin_dir cannot clobber $bin.
  mkdir -p "$bin_dir"
  OMARCHY_LAB_STAGED="$(mktemp "$bin_dir/.lab.new.XXXXXX")"
  cp "$work/$file" "$OMARCHY_LAB_STAGED"
  chmod 755 "$OMARCHY_LAB_STAGED"
  mv -f "$OMARCHY_LAB_STAGED" "$bin"
  OMARCHY_LAB_STAGED=""

  if [[ -n "$previous" && "$previous" != "$version" ]]; then
    echo "Updated lab $previous -> $version."
  elif [[ -n "$previous" ]]; then
    echo "Reinstalled lab $version."
  else
    echo "Installed lab $version."
  fi

  # Remove our temp dir before handing off to an interactive command.
  rm -rf "$OMARCHY_LAB_WORK"

  # On an Apple Silicon Mac under Omarchy that is not already in this lab,
  # offer to lend, test, or both when a terminal is attached.
  local tty_dev="${OMARCHY_LAB_TTY:-/dev/tty}"
  local compat_file="${OMARCHY_LAB_DT_COMPAT:-/proc/device-tree/compatible}"
  local pacman_dir="${OMARCHY_LAB_PACMAN_DIR:-/var/lib/pacman/local}"
  local server_file="${OMARCHY_LAB_SERVER_FILE:-/var/lib/maclab/server}"
  local is_omarchy=0
  if [[ "$os-$arch" == linux-arm64 && -r "$compat_file" ]]; then
    local compat=""
    compat="$(tr '\0' '\n' < "$compat_file" 2>/dev/null || true)"
    if [[ $'\n'"$compat"$'\n' == *$'\n'apple,* ]]; then
      if [[ -d "$pacman_dir" ]]; then
        local d base pkg
        for d in "$pacman_dir"/*; do
          [[ -d "$d" ]] || continue
          base="${d##*/}"
          pkg="${base%-*-*}"
          case "$pkg" in
            omarchy | omarchy-mac | omarchy-dev | omarchy-mac-keyring)
              is_omarchy=1
              break
              ;;
          esac
        done
      fi
      if (( ! is_omarchy )) && [[ -f /usr/share/omarchy/bin/omarchy-version || -f "$HOME/.local/share/omarchy/bin/omarchy-version" ]]; then
        is_omarchy=1
      fi
    fi
  fi
  local in_this_lab=0
  if [[ -r "$server_file" ]]; then
    local current_lab=""
    current_lab="$(tr -d '[:space:]' < "$server_file" 2>/dev/null || true)"
    if [[ "${current_lab%/}" == "${lab_url%/}" ]]; then
      in_this_lab=1
    fi
  fi

  if [[ -z "${LAB_NO_PROMPT:-}" && "$is_omarchy" -eq 1 && "$in_this_lab" -eq 0 ]] && ( : < "$tty_dev" && : >> "$tty_dev" ) 2>/dev/null; then
    local choice=""
    while true; do
      {
        echo ""
        echo "What would you like to do on this Mac?"
        echo "  1) Lend this Mac (Test machines only)"
        echo "  2) Test this Mac (lab test)"
        echo "  3) Lend and test this Mac (Test machines only)"
        echo "  4) Exit"
        printf "Press Enter to lend this Mac, or type a number and press Enter: "
      } >> "$tty_dev"
      if ! IFS= read -r choice < "$tty_dev"; then
        choice="4"
      fi
      # "[1]", "(1)" and "1)" are the number as the menu shows it.
      choice="${choice//[][()[:space:]]/}"
      case "$choice" in
        "" | 1)
          "$bin" lend --server "$lab_url" < "$tty_dev"
          return $?
          ;;
        2)
          "$bin" test < "$tty_dev"
          return $?
          ;;
        3)
          "$bin" lend --server "$lab_url" --and-test < "$tty_dev"
          return $?
          ;;
        4 | q | Q)
          break
          ;;
        *)
          echo "Type just the number (1, 2, 3 or 4) and press Enter, or press Enter to lend this Mac." >> "$tty_dev"
          ;;
      esac
    done
  fi

  local run="lab"
  case ":$PATH:" in
    *":$bin_dir:"*) ;;
    *) run="$bin" ;;
  esac
  # On an Apple Silicon Mac under Omarchy, lab carries the test suite.
  if [[ "$os-$arch" == linux-arm64 ]]; then
    echo "Test this Mac with: $run test (it needs no login)"
    if [[ "$lab_url" == "https://lab.omarchy-mac.org" ]]; then
      echo "Lend this Test machine with: $run lend (it needs no login)"
    else
      echo "Lend this Test machine with: $run lend --server $lab_url (it needs no login)"
    fi
    if ! command -v python3 >/dev/null 2>&1; then
      echo "lab test needs python3, which isn't installed. Install it with: sudo pacman -S python"
    fi
  fi
  if [[ "$run" == lab ]]; then
    echo "Log in with: lab login $lab_url"
  else
    echo "Log in with: $bin login $lab_url (add $bin_dir to your PATH to type just lab)"
  fi
}

main "$@"
