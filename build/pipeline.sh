#!/usr/bin/env bash
# pipeline.sh 0.1.0 - the Coa release pipeline: check, build, prove, package.
# Platform: macOS and Linux. Writes only under the output folder (default ./dist beside this file)
# and a temporary folder it removes. Sends nothing anywhere: publishing a release is a separate,
# human step.
#
# Stages, in order; the first failure stops the run with that stage's number as the exit code:
#   1 check    the module's own gate (check.sh, sandboxed) when present and --gate is given,
#              otherwise gofmt -l, go vet (linux and darwin), go test -race ./...
#   2 build    every command for linux and darwin, arm64 and amd64: CGO off, -trimpath, -buildvcs=false, no build id
#   3 repeat   builds one target a second time and compares hashes (a release must be reproducible)
#   4 smoke    runs the freshly built service on this machine: serve a small record, publish a git
#              commit with gitexport, see the running service answer from it with no restart,
#              see a broken pointer refused, see a clean stop
#   5 package  one archive per target with README, contract, licence notes and docs images, plus SHA256SUMS
#              and MANIFEST.txt (version, Go version, modules, file hashes)
#
# Usage: pipeline.sh --src DIR --version X.Y.Z [--commit SHA] [--out DIR] [--docs DIR] [--gate] [--dry-run]
# --commit is written into each MANIFEST.txt; the caller vouches that --src is that commit.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
SRC="" VERSION="" OUT="$HERE/dist" DOCS="" GATE=0 DRY=0 COMMIT=""
while [ $# -gt 0 ]; do case "$1" in
  --src) SRC="$2"; shift 2;; --version) VERSION="$2"; shift 2;; --out) OUT="$2"; shift 2;; --commit) [ $# -ge 2 ] || { echo "--commit needs a value" >&2; exit 64; }; COMMIT="$2"; shift 2;;
  --docs) DOCS="$2"; shift 2;; --gate) GATE=1; shift;; --dry-run) DRY=1; shift;;
  *) echo "unknown argument: $1" >&2; exit 64;; esac; done
[ -n "$SRC" ] && [ -f "$SRC/go.mod" ] || { echo "--src must be the module folder (with go.mod)" >&2; exit 64; }
case "$VERSION" in [0-9]*.[0-9]*.[0-9]*) ;; *) echo "--version must look like 0.1.0" >&2; exit 64;; esac
case "$COMMIT" in *[!0-9a-f]*) echo "--commit must be a hex commit id" >&2; exit 64;; esac
case "$VERSION" in *[!0-9A-Za-z.-]*) echo "--version holds a character that is not allowed" >&2; exit 64;; esac
SRC="$(cd "$SRC" && pwd)"
CMDS="memoryd memorymcp gitexport brainexport memorypack"
TARGETS="linux/arm64 linux/amd64 darwin/arm64 darwin/amd64"
sum() { if command -v sha256sum >/dev/null; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }
say() { printf '\n== stage %s: %s ==\n' "$1" "$2"; }
if [ "$DRY" = 1 ]; then
  echo "would check $SRC, build [$CMDS] for [$TARGETS], repeat one build, smoke test, package into $OUT as coa-$VERSION-<os>-<arch>.tar.gz"
  exit 0
fi
WORK="$(mktemp -d)"; PIDS=""
cleanup() { for p in $PIDS; do kill "$p" 2>/dev/null || true; done; rm -rf "$WORK"; }
trap cleanup EXIT
# -buildvcs=false: without it a build inside a git clone stamps the commit
# into the programs and no longer gives the published hashes.
export CGO_ENABLED=0 GOFLAGS="-trimpath -buildvcs=false" GOTOOLCHAIN=local GOWORK=off

say 1 check
( cd "$SRC"
  if [ "$GATE" = 1 ] && [ -x ./check.sh ]; then ./check.sh
  else
    bad="$(gofmt -l . | grep -v '^\.sandbox/' || true)"; [ -z "$bad" ] || { echo "gofmt: $bad"; exit 1; }
    GOOS=linux go vet ./... && GOOS=darwin go vet ./... && CGO_ENABLED=1 go test -race -count=1 ./...
  fi ) || exit 1

say 2 build
build() { # os arch outdir
  for c in $CMDS; do
    ( cd "$SRC" && GOOS="$1" GOARCH="$2" go build -ldflags "-s -w -buildid=" -o "$3/$c" "./cmd/$c" )
  done
}
for t in $TARGETS; do
  os="${t%/*}"; arch="${t#*/}"; mkdir -p "$WORK/bin/$os-$arch"
  build "$os" "$arch" "$WORK/bin/$os-$arch" || exit 2
  echo "built $os/$arch"
done

say 3 repeat
mkdir -p "$WORK/again"; build linux arm64 "$WORK/again" || exit 3
a="$(cd "$WORK/bin/linux-arm64" && sum $CMDS)"; b="$(cd "$WORK/again" && sum $CMDS)"
[ "$a" = "$b" ] || { echo "a second build gave different files:"; echo "$a"; echo "$b"; exit 3; }
echo "second build identical"

say 4 smoke
HOST="$(go env GOOS)-$(go env GOARCH)"; B="$WORK/bin/$HOST"
[ -x "$B/memoryd" ] || { echo "no build for this machine ($HOST)"; exit 4; }
G="git -c user.name=pipeline -c user.email=pipeline@example.org -c init.defaultBranch=main -c commit.gpgsign=false"
R="$WORK/repo"; P="$WORK/pub"; mkdir -p "$R" "$P"
( cd "$R" && $G init -q && printf '# Runbook\n\nRestart the feed job with the wrapper script.\n' > runbook.md && $G add -A && $G commit -qm one ) || exit 4
"$B/gitexport" -repo "$R" -rev main -out-dir "$P" -publish -class internal >/dev/null 2>"$WORK/ge.log" || { cat "$WORK/ge.log"; exit 4; }
PORT=$((20000 + RANDOM % 20000))
"$B/memoryd" -current "$P/current.json" -addr "127.0.0.1:$PORT" -max-audience internal -reload-every 100ms >"$WORK/md.log" 2>&1 &
MD=$!; PIDS="$PIDS $MD"
ask() { curl -s --max-time 5 -X POST "http://127.0.0.1:$PORT/v1/recall" -d "{\"caller\":\"pipeline\",\"audience\":\"internal\",\"intent\":\"fact\",\"text\":\"$1\",\"budget_tokens\":2000}"; }
for i in $(seq 1 50); do curl -s --max-time 1 "http://127.0.0.1:$PORT/v1/status" >/dev/null 2>&1 && break; sleep 0.1; done
ask "restart the feed job" | grep -q '"id":"git:runbook.md"' || { echo "first commit not found"; cat "$WORK/md.log"; exit 4; }
( cd "$R" && printf '# Pay day\n\nSalaries go out on the last Friday.\n' > payday.md && $G add -A && $G commit -qm two ) || exit 4
"$B/gitexport" -repo "$R" -rev main -out-dir "$P" -publish -class internal >/dev/null 2>>"$WORK/ge.log" || { cat "$WORK/ge.log"; exit 4; }
ok=0; for i in $(seq 1 50); do ask "when do salaries go out" | grep -q '"id":"git:payday.md"' && { ok=1; break; }; sleep 0.1; done
[ "$ok" = 1 ] || { echo "second commit not served by the running service"; cat "$WORK/md.log"; exit 4; }
gen="$(curl -s "http://127.0.0.1:$PORT/v1/status")"
printf '{"generation":"x","items":"../../etc/passwd"}\n' > "$P/current.json.new" && mv "$P/current.json.new" "$P/current.json"
sleep 0.5
[ "$(curl -s "http://127.0.0.1:$PORT/v1/status" | sed 's/"failed_loads":[0-9]*,"last_load_failed":[a-z]*//')" = "$(echo "$gen" | sed 's/"failed_loads":[0-9]*,"last_load_failed":[a-z]*//')" ] || { echo "a broken pointer changed what is served"; exit 4; }
grep -q "live update refused" "$WORK/md.log" || { echo "a broken pointer was not refused"; cat "$WORK/md.log"; exit 4; }
ask "when do salaries go out" | grep -q '"id":"git:payday.md"' || { echo "service stopped answering after a broken pointer"; exit 4; }
kill "$MD"; wait "$MD" 2>/dev/null || true; PIDS=""
echo "smoke: commit served live, second commit served with no restart, broken pointer refused"

say 5 package
mkdir -p "$OUT"; GOV="$(go version)"
for t in $TARGETS; do
  os="${t%/*}"; arch="${t#*/}"; name="coa-$VERSION-$os-$arch"; d="$WORK/pkg/$name"; mkdir -p "$d/bin"
  cp "$WORK/bin/$os-$arch/"* "$d/bin/"
  if [ -n "$DOCS" ]; then for f in README.md LICENSE NOTICE THIRD-PARTY.md CONTRACT.md QUICKSTART.md SOURCE-OF-TRUTH.md; do if [ -f "$DOCS/$f" ]; then cp "$DOCS/$f" "$d/"; fi; done; if [ -d "$DOCS/licenses" ]; then cp -R "$DOCS/licenses" "$d/licenses"; fi; if [ -d "$DOCS/docs" ]; then cp -R "$DOCS/docs" "$d/docs"; fi; fi
  { echo "Coa $VERSION for $os/$arch"; echo "Source commit: ${COMMIT:-not named}"; echo "Cross-built on a build machine with: $GOV (that line names the build machine, not this archive's platform), CGO off, -trimpath -buildvcs=false, -ldflags \"-s -w -buildid=\""; echo; echo "Modules:"; ( cd "$SRC" && go list -m all ); echo; echo "Files (sha256):"; ( cd "$d" && find . -type f ! -name MANIFEST.txt | LC_ALL=C sort | while read -r f; do sum "$f"; done ); } > "$d/MANIFEST.txt"
  tar -C "$WORK/pkg" --sort=name --owner=0 --group=0 --numeric-owner --mtime='2026-01-01 00:00Z' -cf - "$name" 2>/dev/null | gzip -n > "$OUT/$name.tar.gz" \
    || tar -C "$WORK/pkg" -czf "$OUT/$name.tar.gz" "$name"
done
( cd "$OUT" && sum coa-"$VERSION"-*.tar.gz > "SHA256SUMS-$VERSION" && cat "SHA256SUMS-$VERSION" )
echo; echo "pipeline: all five stages passed for Coa $VERSION; archives are in $OUT (nothing was published)"
