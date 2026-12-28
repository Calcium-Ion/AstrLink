#!/bin/sh
# The only destination for session hints is the local desktop.
set -eu
export LC_ALL=C
directory=requests
wsl_name=
# WSL desktop paths
if [ "${1:-}" = "--dev" ]; then
  directory=requests-dev
  shift
fi
account_switch=false
reuse_ref=
case "${1:-}" in
  --switch-account)
    account_switch=true
    shift ;;
  --reuse)
    [ "$#" -ge 3 ] || exit 2
    reuse_ref=$2
    case "$reuse_ref" in
      alr_*) ;;
      *) exit 2 ;;
    esac
    case "${reuse_ref#alr_}" in
      ''|*[!A-Z2-7]*) exit 2 ;;
    esac
    [ "${#reuse_ref}" -ge 30 ] && [ "${#reuse_ref}" -le 68 ] || exit 2
    shift 2 ;;
esac
# Only descriptors travel over the local socket. Answers are entered in the
# desktop window. A line break must never introduce another curl header.
for arg in "$@"; do
  case "$arg" in
    *[[:cntrl:]]*) exit 2 ;;
  esac
done
structured=false
case "${1:-}" in
  /input|/terminal|/api)
    structured=true
    [ "$#" -eq 2 ] && [ "$account_switch" = false ] && [ -z "$reuse_ref" ] || exit 2
    [ -n "$2" ] && [ "${#2}" -le 16384 ] || exit 2
    route="/v2$1" ;;
  /capabilities)
    [ "$#" -eq 1 ] && [ "$account_switch" = false ] && [ -z "$reuse_ref" ] || exit 2
    route=/capabilities ;;
  /bearer/*|/basic/*|/api-key/*|/fields/*)
    [ "$#" -ge 2 ] && [ "$#" -le 3 ] && [ -n "$2" ] || exit 2
    route="/v2$1" ;;
  *) exit 2 ;;
esac

# Only stable conversation IDs. Never send a login, tracing ID, terminal ID,
# credential, working directory or a dump of the environment.
session() {
  case "$2" in
    ''|*[!a-zA-Z0-9_.:-]*) return 0 ;;
  esac
  [ "${#2}" -le 128 ] || return 0
    if [ "$structured" = true ]; then
    printf '%s"%s":"%s"' "$separator" "$1" "$2"
    separator=,
  else
    printf 'X-AstrLink-Session-%s: %s\n' "$1" "$2"
  fi
}
request_data() {
  if [ "$route" = /capabilities ]; then return; fi
  if [ "$account_switch" = true ]; then
    printf 'X-AstrLink-Switch-Account: true\n'
  fi
  if [ -n "$reuse_ref" ]; then
    printf 'X-AstrLink-Reuse: %s\n' "$reuse_ref"
  fi
  printf 'X-AstrLink-Reason: %s\n' "$2"
  if [ "$#" -eq 3 ]; then
    printf 'X-AstrLink-Fields: %s\n' "$3"
  fi
  sessions
}
sessions() {
  session claude "${CLAUDE_CODE_SESSION_ID:-}"
  session codex "${CODEX_THREAD_ID:-}"
  session gemini "${GEMINI_SESSION_ID:-}"
  session pi "${PI_SESSION_ID:-}"
  session oi "${OI_SESSION_ID:-}"
  session opencode "${OPENCODE_SESSION_ID:-}"
}
# Input descriptors go in the POST body, never in headers or a URL.
# Only the declaration is sent. The client cannot fill in any answers.
if [ "$structured" = true ]; then
  spec=$2
  set -- --data-binary @- --header 'Content-Type: application/json'
else
  data=$(request_data "$@")
  set -- --header @-
fi
payload() {
  if [ "$structured" = true ]; then
    printf '{"request":%s,"sessions":{' "$spec"
    separator=
    sessions
    printf '}}'
  elif [ -n "$data" ]; then
    printf '%s\n' "$data"
  fi
}

# The host owns just its child, in this agent's process tree. Never send a
# terminal request through curl, substitute a program from PATH or fall back.
if [ "$route" = /v2/terminal ]; then
  if [ -z "$wsl_name" ]; then
    payload | "$HOME/.astrlink/$directory/astrlink-input" "$directory"
  else
    [ "${WSL_DISTRO_NAME:-$wsl_name}" = "$wsl_name" ] || exit 2
    payload | /bin/sh -ec '
      pipe=$(readlink "/proc/$$/fd/0")
      "$1" "$2" "$3" "$$:$pipe"
      exit $?
    ' terminal "$wsl_home/$directory/astrlink-input.exe" "$directory" "$wsl_name"
  fi
  exit $?
fi

# --include works on curl versions before 7.84. Read the single local HTTP
# response into memory. A final marker preserves trailing newlines through
# shell command substitution. Never send a header to the JSON output stream.
if [ -z "$wsl_name" ]; then
  socket="$HOME/.astrlink/$directory/api.sock"
  reply=$(payload | curl -q -sS --globoff --noproxy '*' --header 'X-AstrLink-Client: local-skill' "$@" \
    --include --write-out . --unix-socket "$socket" "http://localhost$route")
else
  # WSL interop keeps the destination on Windows loopback in both NAT and
  # mirrored mode. The discovery file contains only a port and public key pin.
  [ "${WSL_DISTRO_NAME:-$wsl_name}" = "$wsl_name" ] || exit 2
  case "$wsl_name" in *[[:cntrl:]]*) exit 2 ;; esac
  endpoint=$(cat "$wsl_home/$directory/api.json") || exit 1
  port=${endpoint#*'"port":'}
  port=${port%%,*}
  pin=${endpoint#*'"pin":"sha256//'}
  pin=${pin%%\"*}
  case "$port" in ''|*[!0-9]*) exit 2 ;; esac
  [ "${#port}" -le 5 ] && [ "$port" -gt 0 ] && [ "$port" -le 65535 ] || exit 2
  case "$pin" in *[!A-Za-z0-9+/=]*) exit 2 ;; esac
  [ "${#pin}" = 44 ] && [ "$endpoint" = "{\"port\":$port,\"pin\":\"sha256//$pin\"}" ] || exit 2

  # Keep the shell and its anonymous input pipe alive while the desktop
  # checks the caller's lineage in the installed distribution. Never send a
  # caller-selected executable or put an approval reference in curl's argv.
  reply=$(payload | /bin/sh -ec '
    pipe=$(readlink "/proc/$$/fd/0" 2>/dev/null || :)
    "$@" --header "X-AstrLink-WSL-Peer: $$:$pipe"
    exit $?
  ' request "$wsl_curl" -q -sS --globoff --noproxy '*' --proto '=https' \
    --insecure --pinnedpubkey "sha256//$pin" --header 'X-AstrLink-Client: local-skill' \
    --header "X-AstrLink-WSL: $wsl_name" "$@" --include --write-out . \
    "https://127.0.0.1:$port$route")
fi

# This connection has no proxy or redirects. Only trust the header block
# before the first empty line, even if the JSON contains a header-like string.
separator=$(printf '\r\n\r\n.')
separator=${separator%.}
case "$reply" in
  HTTP/*"$separator"*.) ;;
  *) exit 1 ;;
esac
response_headers=${reply%%"$separator"*}
body=${reply#*"$separator"}
selector=$(printf '%s\n' "$response_headers" | awk '
  tolower($1) == "x-astrlink-reuse-ref:" {
    sub(/\r$/, "", $2)
    if (++count > 1 || NF != 2 || $2 !~ /^alr_[A-Z2-7]+$/ || length($2) < 30 || length($2) > 68) exit 1
    print $2
  }')
if [ -n "$selector" ]; then printf '%s\n' "$selector" >&2; fi
printf '%s' "${body%.}"
