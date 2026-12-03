#!/usr/bin/env bash
# The zone script: every edge setting of the Lab address's zone, set and
# checked from edge.json beside it.
#
#   zone-settings.sh            print the API calls; send nothing
#   zone-settings.sh --check    read everything; exit 1 and name what drifted
#   zone-settings.sh --apply    set what drifted, then check
#
#   --token-file FILE     the Cloudflare API token, in a file only you can
#                         read; without it the script asks, and does not show it
#
# Set and checked: each setting that is off or on, the one skip rule, the one
# rate rule, the cache rules, that there is no redirect rule. Checked and
# never set, because they are the owner's: DNSSEC and the two tunnel alerts.
# The Alias (its fallback origin and its custom hostname) is made and checked
# once edge.json says alias.wanted, which it does from the day the other side
# says yes; alias.sh is the same calls for that one thing.

# shellcheck source=scripts/cloud/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
parse_mode "$@"
[[ ${#ARGS[@]} == 0 ]] || usage 2 17

EDGE="$SCRIPTS_DIR/edge.json"
DRIFTED=()
SENT=""
GOT=""
GOT_PATH=""

drifted() {
  DRIFTED+=("$1")
  say "drifted  $1: $2"
}

# get PATH: the answer to GET PATH, in GOT. The last one is kept.
get() {
  if [[ $1 != "$GOT_PATH" ]]; then
    GOT="$(cf GET "$1")" || exit 1
    GOT_PATH="$1"
  fi
}

# send METHOD PATH BODY: one write, once a run.
send() {
  local call="$1 $2 $3"
  GOT_PATH=""
  case "$SENT" in *"$call"$'\n'*) return 0 ;; esac
  cf "$1" "$2" "$3" >/dev/null || exit 1
  SENT+="$call"$'\n'
}

# rows KEY: edge.json's list KEY, an entry a line, separated by tabs: name,
# state, path, how to read it, the values accepted, method, body.
rows() {
  jq -r --arg key "$1" '.[$key][] | [
      .name, (.state // "-"), .path, (.read // ".result.value"),
      ((.accept // [.state]) | tojson),
      (.method // (if .how then "-" else "PATCH" end)),
      ((.body // {value: .state}) | tojson)
    ] | @tsv' "$EDGE"
}

# settings KEY fix|judge: each entry of KEY read; one that is not as wanted
# is set (fix) or named (judge). An entry with no method is the owner's.
settings() {
  local name state path read accept method body is want good
  while IFS=$'\t' read -r name state path read accept method body <&3; do
    get "$path"
    IFS=$'\t' read -r is want good < <(printf '%s' "$GOT" |
      jq -r --argjson accept "$accept" "($read | tostring) as \$is | [\$is, \$accept[0], (\$accept | index(\$is) != null)] | @tsv")
    if [[ $good == true ]]; then
      [[ $2 != judge ]] || say "ok       $name: $is"
    elif [[ $method == - ]]; then
      [[ $2 != judge ]] || drifted "$name" "is $is, want $want. The owner sets it: $(jq -r --arg n "$name" '.owner[] | select(.name == $n) | .how' "$EDGE")"
    elif [[ $2 == fix ]]; then
      send "$method" "$path" "$body"
      say "set      $name: $state"
    else
      drifted "$name" "is $is, want $want"
    fi
  done 3< <(rows "$1")
}

# What rules a phase has against what it should have: prints "same", or what
# differs. A rule matches when it has everything written here; Cloudflare
# adds fields of its own (ids, versions, defaults). A list of plain values is
# compared as a set, any other list in order.
# shellcheck disable=SC2016
RULES_JQ='
def plain: all(.[]; type != "object" and type != "array");
def covers($w; $h):
  if ($w | type) == "object" then
    ($h | type) == "object" and all($w | keys[]; . as $k | covers($w[$k]; $h[$k]))
  elif ($w | type) == "array" then
    ($h | type) == "array" and ($w | length) == ($h | length) and
    (if ($w | plain) and ($h | plain) then ($w | sort) == ($h | sort)
     else all(range(0; $w | length); . as $i | covers($w[$i]; $h[$i])) end)
  else $w == $h end;
(.result.rules // []) as $have
| [ $have[] | (.action_parameters // {}) | keys[] | select(. as $k | $never | index($k) != null) ] as $forced
| if ($forced | length) > 0 then "a rule sets \($forced | unique | join(" and "))"
  elif ($have | length) != ($want | length) then "has \($have | length) rules, want \($want | length)"
  else ([range(0; $want | length) | select(covers($want[.]; $have[.]) | not) | . + 1]) as $off
    | if ($off | length) > 0 then "rule \($off | map(tostring) | join(" and ")) is not as written" else "same" end
  end'

# rules fix|judge
rules() {
  local n i name phase want never out rc verdict path
  n="$(jq '.rules | length' "$EDGE")"
  for (( i = 0; i < n; i++ )); do
    {
      read -r name
      read -r phase
      read -r want
      read -r never
    } < <(jq -r ".rules[$i] | .name, .phase, (.want | tojson), ((.never // []) | tojson)" "$EDGE")
    path="/zones/{zone}/rulesets/phases/$phase/entrypoint"
    rc=0
    out="$(cf GET "$path")" || rc=$?
    case "$rc" in
      0) ;;
      4) out='{"result":{"rules":[]}}' ;;
      *) exit 1 ;;
    esac
    verdict="$(printf '%s' "$out" | jq -r --argjson want "$want" --argjson never "$never" "$RULES_JQ")"
    if [[ $verdict == same ]]; then
      [[ $1 != judge ]] || say "ok       $name"
    elif [[ $1 == fix ]]; then
      send PUT "$path" "{\"rules\":$want}"
      say "set      $name"
    else
      drifted "$name" "$verdict"
    fi
  done
}

# the_alias fix|judge: nothing of the Alias is read before it is wanted,
# since Cloudflare takes none of its calls until the owner has entered
# payment details.
the_alias() {
  if [[ $ALIAS_WANTED != true ]]; then
    [[ $1 != judge ]] || say "ok       the Alias: not made yet (edge.json says alias.wanted is false), so nothing of it is read. alias.sh makes it the day the other side says yes"
    return 0
  fi
  alias_origin "$1"
  alias_hostname "$1" "$ALIAS_HOST" present
}

plan() {
  local name state path read accept method body n i phase want
  say "$ME: a dry run. These are the calls --apply makes; nothing is sent."
  say "A write is sent only for what has drifted."
  say
  say "the zone"
  would "GET /zones?name=$LAB_DOMAIN"
  while IFS=$'\t' read -r name state path read accept method body <&3; do
    say "$state: $name"
    would "GET $path"
    would "$method $path $body"
  done 3< <(rows settings)
  n="$(jq '.rules | length' "$EDGE")"
  for (( i = 0; i < n; i++ )); do
    name="$(jq -r ".rules[$i].name" "$EDGE")"
    phase="$(jq -r ".rules[$i].phase" "$EDGE")"
    want="$(jq -c ".rules[$i].want" "$EDGE")"
    say "$name"
    would "GET /zones/{zone}/rulesets/phases/$phase/entrypoint"
    would "PUT /zones/{zone}/rulesets/phases/$phase/entrypoint {\"rules\":$want}"
  done
  say "the Alias, once edge.json says alias.wanted (now: $ALIAS_WANTED)"
  alias_plan "$ALIAS_HOST" present
  while IFS=$'\t' read -r name state path read accept method body <&3; do
    say "checked, the owner's to set: $name"
    would "GET $path"
  done 3< <(rows owner)
}

pass() {
  GOT_PATH=""
  settings settings "$1"
  rules "$1"
  the_alias "$1"
  settings owner "$1"
}

if [[ $MODE == dry-run ]]; then
  plan
  exit 0
fi
load_token
find_zone "$LAB_DOMAIN"
[[ -n $ZONE_ID ]] || die "the account has no zone $LAB_DOMAIN: cloudflare-zone.sh makes it"
if [[ $MODE == apply ]]; then
  pass fix
fi
pass judge
if (( ${#DRIFTED[@]} )); then
  list="$(printf '%s; ' "${DRIFTED[@]}")"
  say "$ME: ${#DRIFTED[@]} not as the spec has it: ${list%; }"
  exit 1
fi
say "$ME: every edge setting of $LAB_DOMAIN is as the spec has it"
