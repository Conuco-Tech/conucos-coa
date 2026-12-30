#!/usr/bin/env bash
# Try Coa on the starter notes: export them, serve them on this machine, ask one question for each of
# Coa's three jobs, print the answers with their sources, and stop the service again.
# Platform: macOS and Linux. Needs the programs from the build step of QUICKSTART.md, and curl.
# It writes only to a temporary folder of its own, which it removes, and stops only the service it started.
#
# Usage: try-starter-notes.sh [--dry-run] [--port N]
#   --dry-run  print the commands and run none of them
#   --port N   the port to serve on (default 18765)
set -euo pipefail

DRY=0 PORT=18765
while [ $# -gt 0 ]; do case "$1" in
  --dry-run) DRY=1; shift;;
  --port) [ $# -ge 2 ] || { echo "--port needs a number" >&2; exit 64; }; PORT="$2"; shift 2;;
  *) echo "usage: try-starter-notes.sh [--dry-run] [--port N]" >&2; exit 64;;
esac; done
case "$PORT" in ''|*[!0-9]*|??????*) echo "--port needs a number from 1024 to 65535" >&2; exit 64;; esac
PORT=$((10#$PORT))
[ "$PORT" -ge 1024 ] && [ "$PORT" -le 65535 ] || { echo "--port needs a number from 1024 to 65535" >&2; exit 64; }

cd "$(dirname "${BASH_SOURCE[0]}")/.."
NOTES=examples/starter-notes
URL="http://127.0.0.1:$PORT"
WORK="" PID=""

cleanup() {
  if [ -n "$PID" ]; then kill "$PID" 2>/dev/null || true; wait "$PID" 2>/dev/null || true; fi
  if [ -n "$WORK" ]; then rm -f "$WORK/notes.jsonl" "$WORK/service.log"; rmdir "$WORK" 2>/dev/null || true; fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if [ "$DRY" = 1 ]; then
  WORK_SHOWN=/tmp/coa-starter
  echo "Dry run: these are the commands, and none of them is run. The real run uses a new temporary"
  echo "folder in place of $WORK_SHOWN."
else
  for p in brainexport memoryd; do
    [ -x "bin/$p" ] || { echo "bin/$p is missing. Build first: mkdir -p bin && go build -o bin/ ./cmd/..." >&2; exit 1; }
  done
  command -v curl >/dev/null || { echo "curl is missing" >&2; exit 1; }
  TMP="${TMPDIR:-/tmp}"
  WORK="$(mktemp -d "${TMP%/}/coa-starter.XXXXXX")"
  WORK_SHOWN="$WORK"
fi

# The commands are kept as lists, so what a dry run prints is what a real run does.
EXPORT=(./bin/brainexport -out "$WORK_SHOWN/notes.jsonl" "$NOTES/rules" "$NOTES/people" "$NOTES/projects" "$NOTES/lessons")
GENERATION="starter-$$"
SERVE=(./bin/memoryd -items "$WORK_SHOWN/notes.jsonl" -generation "$GENERATION" -links-ready -addr "127.0.0.1:$PORT" -max-audience internal)

# Prints the fields a reader needs from an answer, so that no JSON tool has to be installed. It walks the
# text one string at a time, because a note may itself contain quotes and brackets.
show_answer() {
  LC_ALL=C awk '
    function unescape(s,   out, i, c, h) {
      out = ""
      for (i = 1; i <= length(s); i++) {
        c = substr(s, i, 1)
        if (c != "\\") { out = out c; continue }
        i++; c = substr(s, i, 1)
        if (c == "n") out = out "\n"
        else if (c == "t") out = out "\t"
        else if (c == "u") {
          h = tolower(substr(s, i + 1, 4)); i += 4
          if (h == "003c") out = out "<"
          else if (h == "003e") out = out ">"
          else if (h == "0026") out = out "&"
          else out = out "\\u" h
        } else out = out c
      }
      return out
    }
    function indent(s) { gsub(/\n/, "\n     ", s); return s }
    { all = all $0 }
    END {
      n = length(all); key = ""; inpath = 0; path = ""
      for (p = 1; p <= n; p++) {
        c = substr(all, p, 1)
        if (c == "]" && inpath) { inpath = 0; if (hops > 1) print "     Reached by: " path; continue }
        if (c != "\"") continue
        q = p + 1
        while (q <= n && (d = substr(all, q, 1)) != "\"") q += (d == "\\") ? 2 : 1
        s = substr(all, p + 1, q - p - 1); p = q
        if (inpath) { path = path (hops++ ? ", then " : "") unescape(s); continue }
        if (substr(all, p + 1, 1) == ":") {
          key = s
          v = substr(all, p + 2, 5)
          if (key == "fell_back" && substr(all, p + 2, 4) == "true") print "   No link led further, so search answered (fell_back: true)"
          if (key == "path") { inpath = 1; hops = 0; path = "" }
          continue
        }
        if (key == "route") print "   Route: " s
        else if (key == "id") id = unescape(s)
        else if (key == "title") print "\n   " unescape(s) " [" id "]"
        else if (key == "text") print "     " indent(unescape(s))
        else if (key == "source") print "     Source: " unescape(s)
        key = ""
      }
    }'
}

# -q comes first in every call: it keeps settings in ~/.curlrc, such as saving answers to files, out of it.
ask() { # heading, call, body
  local answer
  printf '\n== %s ==\n' "$1"
  printf "curl -q --noproxy 127.0.0.1 -sS -X POST %s -d @- <<'END'\n%s\nEND\n" "$URL$2" "$3"
  [ "$DRY" = 0 ] || return 0
  answer="$(printf '%s' "$3" | curl -q --noproxy 127.0.0.1 -fsS --max-time 10 -X POST "$URL$2" -d @-)" \
    || { echo "the service did not answer this question" >&2; exit 1; }
  echo
  printf '%s\n' "$answer" | show_answer
}

printf '\n== Export the notes ==\n%s\n' "${EXPORT[*]}"
[ "$DRY" = 1 ] || "${EXPORT[@]}"

printf '\n== Start the service ==\n%s &\n' "${SERVE[*]}"
if [ "$DRY" = 0 ]; then
  # A stop that arrives here is held until the service's number is known, so the service is never left behind.
  HELD=""
  trap 'HELD=130' INT
  trap 'HELD=143' TERM
  "${SERVE[@]}" >"$WORK/service.log" 2>&1 &
  PID=$!
  trap 'exit 130' INT
  trap 'exit 143' TERM
  [ -z "$HELD" ] || exit "$HELD"
  # Wait until the service on this port is the one started here, not another program that already had it.
  # A service that cannot have the port ends at once, so it gets a moment to do so before anything is asked.
  sleep 0.3
  up=0
  for _ in $(seq 1 100); do
    kill -0 "$PID" 2>/dev/null || break
    case "$(curl -q --noproxy 127.0.0.1 -fsS --max-time 1 "$URL/v1/status" 2>/dev/null || true)" in
      *"\"generation\":\"$GENERATION\""*) up=1; break;;
    esac
    sleep 0.1
  done
  if [ "$up" = 0 ]; then
    echo "The service did not start. It said:" >&2; cat "$WORK/service.log" >&2
    echo "If the port is in use, choose another one with --port." >&2
    exit 1
  fi
fi

ask "Fact: find the note that answers. The replaced note that says 7 days is not served." /v1/recall \
  '{"caller":"me","audience":"internal","intent":"fact","text":"how long can a member keep a tool","budget_tokens":1500,"cut":0.95}'
ask "Rules: every standing rule in force, word for word" /v1/rules \
  '{"caller":"me","audience":"internal","model_build":"any","budget_tokens":20000}'
ask "Linked notes: the band saw note alone does not say when. Its links do." /v1/recall \
  '{"caller":"me","audience":"internal","intent":"multi_hop","text":"when can the band saw be lent again","budget_tokens":200}'

printf '\n== Stop the service ==\n'
if [ "$DRY" = 1 ]; then
  echo "kill the service started above, and remove the temporary folder"
else
  kill "$PID"; wait "$PID" || true; PID=""
  echo "stopped"
fi
