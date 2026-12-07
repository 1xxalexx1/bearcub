#!/usr/bin/env bash
# End-to-end smoke test of bearcub in a private tmux server, with fake agents only.
#
# It builds bearcub, runs it in tmux on its own socket with a temp HOME, and
# drives it with fake `claude` and `hermes` scripts that log their stdin. No
# real agent is started. Every wait is a bounded poll. See README "Testing".
set -euo pipefail

usage() {
  cat <<'EOF'
usage: scripts/smoke.sh [--help]

Runs the end-to-end checks in a private tmux server with fake claude and
hermes agents. Needs Linux with GNU coreutils (timeout, date -d, /proc), tmux
>= 3.2 and go. Not portable to macOS as it is.

  1  picker lists claude and hermes as found, the rest under "not found"
  2  launch hermes, READY, title "hermes · running"
  3  split, launch claude in the new pane, both READY
  4  broadcast "hello" to both PTY panes, bracketed paste and Enter in their logs
  5  auto-resume after a fake usage limit (only with SMOKE_SLOW=1, about 80s)
  6  quit with ctrl-a q: pane exits 0, workspace file has two pty nodes
  7  restart in the same directory: both agents relaunched, quit again
  8  SIGTERM to bearcub: exit 143, fake agents gone

Environment:
  SMOKE_SLOW=1   run step 5 (default off; it waits for a reset time about a minute away)
  SMOKE_KEEP=1   keep the temp dirs and print their paths at exit
  SMOKE_FORCE_FAIL=step1|step8
                 testing hook: makes that step's lookup find nothing, so its
                 FAIL line and capture are printed (checks the FAIL path)

Exit status: 0 when every check passes, 1 on the first FAIL (the capture is
printed), 2 on bad arguments.
EOF
}

if [ "$#" -gt 1 ]; then
  echo "smoke.sh: too many arguments" >&2
  usage >&2
  exit 2
fi
case "${1:-}" in
  "") ;;
  -h|--help) usage; exit 0 ;;
  *) echo "smoke.sh: unknown argument: $1" >&2; usage >&2; exit 2 ;;
esac

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
SOCK="bearcub-smoke-$$"
TMP=""
SESS=""
PASSES=0

# ---- polling helpers (bounded, 0.2s steps) --------------------------------

T() { tmux -L "$SOCK" -f /dev/null "$@"; }
keys() { T send-keys -t "$SESS" "$@"; }
text() { T send-keys -t "$SESS" -l -- "$1"; }
dead() { T display-message -p -t "$SESS" '#{pane_dead}' 2>/dev/null || echo 0; }
dead_status() { T display-message -p -t "$SESS" '#{pane_dead_status}' 2>/dev/null || echo none; }

# shows REGEX: the capture matches REGEX now. The capture is read into a
# variable first, so grep -q cannot cut tmux's pipe short under pipefail.
shows() {
  local c
  c=$(capture)
  grep -qE -- "$1" <<<"$c"
}

# wait_shows REGEX SECONDS: poll until the capture matches, or time out.
wait_shows() {
  local i n=$(( $2 * 5 ))
  for (( i = 0; i < n; i++ )); do
    if shows "$1"; then return 0; fi
    sleep 0.2
  done
  shows "$1"
}

# wait_until SECONDS COMMAND...: poll until COMMAND succeeds, or time out.
wait_until() {
  local limit=$1 i n=$(( $1 * 5 ))
  shift
  for (( i = 0; i < n; i++ )); do
    if "$@" >/dev/null 2>&1; then return 0; fi
    sleep 0.2
  done
  "$@" >/dev/null 2>&1
}

file_has() { [ -f "$1" ] && grep -aqF -- "$2" "$1"; }

pane_dead_is_1() { [ "$(dead)" = 1 ]; }

gone() { ! kill -0 "$1" 2>/dev/null; }

# ---- output and teardown -------------------------------------------------

pass() { PASSES=$((PASSES + 1)); printf 'PASS  %s\n' "$*"; }

capture() { tmux -L "$SOCK" -f /dev/null capture-pane -p -t "$SESS" 2>/dev/null || echo "(no capture: session $SESS is gone)"; }

fail() {
  printf 'FAIL  %s\n' "$*"
  echo "----- capture of $SESS -----"
  capture
  echo "----- end of capture -----"
  exit 1
}

cleanup() {
  local rc=$?
  trap - EXIT
  # Only this private server: never pkill, never another tmux server. The
  # pane processes are bearcub; SIGHUP makes it save its layout, which takes a
  # moment, so wait (bounded) for them to exit before the temp dirs go.
  local pids
  pids=$(tmux -L "$SOCK" -f /dev/null list-panes -a -F '#{pane_pid}' 2>/dev/null || true)
  tmux -L "$SOCK" -f /dev/null kill-server >/dev/null 2>&1 || true
  local p
  for p in $pids; do
    wait_until 10 gone "$p" || echo "smoke.sh: pid $p still running after 10s" >&2
  done
  if [ -n "$TMP" ]; then
    if [ "${SMOKE_KEEP:-0}" = 1 ]; then
      echo "kept: $TMP"
    else
      rm -rf -- "$TMP"
    fi
  fi
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP

# ---- requirements --------------------------------------------------------

if ! command -v tmux >/dev/null 2>&1; then
  echo "smoke.sh: tmux is not installed" >&2
  exit 1
fi
tv=$(tmux -V | sed -n 's/^tmux [^0-9]*\([0-9][0-9.]*\).*/\1/p')
if [ -z "$tv" ] || [ "$(printf '%s\n' 3.2 "$tv" | sort -V | head -n 1)" != 3.2 ]; then
  echo "smoke.sh: tmux >= 3.2 needed, found: $(tmux -V)" >&2
  exit 1
fi
if ! command -v go >/dev/null 2>&1; then
  echo "smoke.sh: go is not installed" >&2
  exit 1
fi

# ---- temp dirs, fake agents, bearcub build ---------------------------------

TMP=$(mktemp -d)
HOME_DIR="$TMP/home"
CONFIG_DIR="$TMP/config"
DATA_DIR="$TMP/data"
FAKEBIN="$TMP/fakebin"
FAKEPATH="$FAKEBIN:/usr/bin:/bin"
BIN_DIR="$TMP/bin"
WORK="$TMP/work"
WORK_LIMIT="$TMP/work-limit"
LOGROOT="$TMP/logs"
mkdir -p "$HOME_DIR" "$CONFIG_DIR" "$DATA_DIR" "$FAKEBIN" "$BIN_DIR" "$WORK" "$WORK_LIMIT" "$LOGROOT"
BIN="$BIN_DIR/bearcub"

echo "building bearcub into $BIN_DIR"
(cd "$ROOT" && go build -o "$BIN" ./cmd/bearcub)

# make_fake NAME VERSION_LINE: a fake agent. --version prints VERSION_LINE.
# Otherwise it enables bracketed paste, prints READY and its PID, and logs its
# stdin raw to $LOGDIR/NAME.in through tee. With FAKE_MODE=limit (claude only)
# it first prints a usage-limit line whose reset is at a whole minute 30 to 90
# seconds ahead. It exits by itself after FAKE_LIFE seconds (default 300).
make_fake() {
  local name=$1 version=$2
  cat >"$FAKEBIN/$name" <<EOF
#!/bin/sh
# Fake $name for scripts/smoke.sh. Runs no model and no real agent.
if [ "\${1:-}" = "--version" ]; then
  echo "$version"
  exit 0
fi
printf '\\033[?2004h'
echo "READY $name pid=\$\$"
LOG="\${LOGDIR:?LOGDIR not set}/$name.in"
LIFE="\${FAKE_LIFE:-300}"
if [ "\${FAKE_MODE:-}" = limit ] && [ "$name" = claude ]; then
  reset_epoch=\$(( (\$(date +%s) + 30 + 59) / 60 * 60 ))
  reset=\$(date -d "@\$reset_epoch" '+%-I:%M%p' | tr 'A-Z' 'a-z')
  echo "You've hit your limit · resets \$reset"
fi
stty raw -echo
exec timeout --foreground "\$LIFE" tee "\$LOG"
EOF
  chmod 755 "$FAKEBIN/$name"
}
make_fake claude "2.1.332 (Claude Code)"
make_fake hermes "Hermes Agent v0.0-fake"

# Config for the normal runs: auto-resume stays off.
mkdir -p "$CONFIG_DIR/bearcub"

# start_bear SESSION LOGDIR WORKDIR MODE [bearcub args...]
# Starts bearcub in a new detached session on the private socket, with a clean
# environment, as the only process in its pane (exec, so pane_pid is bearcub).
start_bear() {
  local sess=$1 logdir=$2 wd=$3 mode=$4
  shift 4
  mkdir -p "$logdir"
  local cmd
  cmd="exec /usr/bin/env -i HOME=$(printf %q "$HOME_DIR") XDG_CONFIG_HOME=$(printf %q "$CONFIG_DIR") XDG_DATA_HOME=$(printf %q "$DATA_DIR") PATH=$(printf %q "$FAKEPATH") TERM=xterm-256color LOGDIR=$(printf %q "$logdir") FAKE_MODE=$(printf %q "$mode") $(printf %q "$BIN")"
  local a
  for a in "$@"; do cmd="$cmd $(printf %q "$a")"; done
  tmux -L "$SOCK" -f /dev/null new-session -d -s "$sess" -x 120 -y 40 -c "$wd" "$cmd"
  tmux -L "$SOCK" -f /dev/null set-option -w -t "$sess" remain-on-exit on >/dev/null
  SESS="$sess"
}

# pick_agent NAME: move the picker cursor to the plain row of NAME and press
# Enter. Bounded to 60 presses of j.
pick_agent() {
  local name=$1 i
  wait_shows 'pick an agent' 10 || fail "picker is not shown before launching $name"
  for (( i = 0; i < 60; i++ )); do
    if shows "› $name {2,}"; then
      keys Enter
      return 0
    fi
    keys j
    sleep 0.2
  done
  fail "could not move the picker cursor to $name"
}

# line_of REGEX: line number of the first capture line matching REGEX, or 0.
# No match is a normal answer here, so the pipeline's failure is not an error.
line_of() {
  local c n
  c=$(capture)
  n=$(grep -nE -- "$1" <<<"$c" | head -n 1 | cut -d: -f1 || true)
  echo "${n:-0}"
}

# find_ws_file: the workspace file that names WORK (one per directory).
find_ws_file() {
  local f
  for f in "$CONFIG_DIR"/bearcub/workspaces/*.toml; do
    [ -f "$f" ] || continue
    if grep -qF -- "$WORK" "$f"; then
      echo "$f"
      return 0
    fi
  done
  return 1
}

ws_has_two_pty_nodes() {
  local f
  f=$(find_ws_file) || return 1
  [ "$(grep -c 'kind = "pty"' "$f")" = 2 ] &&
    grep -qF 'agent = "hermes"' "$f" &&
    grep -qF 'agent = "claude"' "$f"
}

# ---- the steps -------------------------------------------------------------

# Step 1: picker, found and missing agents.
start_bear smoke-main "$LOGROOT/main" "$WORK" "" 
wait_shows 'pick an agent' 15 || fail "1: picker did not appear"
if wait_shows 'claude +found' 15 && wait_shows 'hermes +found' 15; then
  pass "1: claude and hermes are listed as found"
else
  fail "1: claude and hermes are not both found"
fi
divider='── not found ──'
if [ "${SMOKE_FORCE_FAIL:-}" = step1 ]; then divider='no such line (SMOKE_FORCE_FAIL)'; fi
sep=$(line_of "$divider")
l_claude=$(line_of 'claude +found')
l_hermes=$(line_of 'hermes +found')
if [ "$sep" -gt 0 ] && [ "$l_claude" -lt "$sep" ] && [ "$l_hermes" -lt "$sep" ]; then
  pass "1: found agents come before the \"not found\" divider (line $sep)"
else
  fail "1: found agents are not above the \"not found\" divider"
fi
for name in codex vibe vibe-acp opencode agy gemini; do
  l=$(line_of "$name +missing")
  if [ "$l" -gt "$sep" ] && [ "$sep" -gt 0 ]; then
    pass "1: $name is listed under \"not found\""
  else
    fail "1: $name is not listed under \"not found\""
  fi
done

# Step 2: launch hermes.
pick_agent hermes
wait_shows 'READY hermes pid=' 10 || fail "2: hermes did not print READY"
pass "2: hermes launched, READY visible"
wait_shows 'hermes · running' 10 || fail "2: title does not show \"hermes · running\""
pass "2: title shows \"hermes · running\""

# Step 3: split, launch claude in the new pane.
keys C-a '|'
wait_shows 'pick an agent' 10 || fail "3: split did not open a picker"
pick_agent claude
wait_shows 'READY claude pid=' 10 || fail "3: claude did not print READY"
if shows 'READY hermes pid=' && shows 'READY claude pid='; then
  pass "3: split, claude launched in the new pane, both READY"
else
  fail "3: both panes are not READY"
fi

# Step 4: broadcast "hello" to both PTY panes.
# The checklist only takes an idle pane, and a pane reads "working" for 1.5s
# after its last output. Open the box, and if either row is not idle yet, close
# it with Escape and try again (bounded: 50 tries, 0.2s apart).
ready_rows() { shows '\[ \] hermes · idle' && shows '\[ \] claude · idle'; }
opened=0
for (( i = 0; i < 50; i++ )); do
  keys C-a b
  if wait_shows '\[ \] claude · ' 5 && ready_rows; then opened=1; break; fi
  keys Escape
  sleep 0.2
done
[ "$opened" = 1 ] || fail "4: hermes and claude never both idle with the broadcast box open"
pass "4: broadcast box lists both PTY panes, unchecked"
text hello
keys Tab
keys Space
keys Down
keys Space
wait_shows '\[x\] hermes ·' 5 || fail "4: hermes is not checked"
wait_shows '\[x\] claude ·' 5 || fail "4: claude is not checked"
keys Tab
keys Enter
wait_shows 'send to 2 agent panes\? y/n' 10 || fail "4: no y/n question for two PTY panes"
keys y
wait_shows 'sent to 2 panes' 10 || fail "4: notice \"sent to 2 panes\" not shown"
pmark=$(printf '\033[200~hello\033[201~')
for name in hermes claude; do
  f="$LOGROOT/main/$name.in"
  wait_until 5 file_has "$f" "hello" || fail "4: $name.in does not contain hello"
  file_has "$f" "$pmark" || fail "4: $name.in has no bracketed paste markers around hello"
  if ! file_has "$f" "$(printf '\r')"; then fail "4: $name.in has no Enter (CR)"; fi
  echo "      od -c $name.in:"
  od -c "$f" | sed 's/^/        /'
done
pass "4: both logs contain ESC[200~hello ESC[201~ and CR"

# Step 5: auto-resume after a fake usage limit (slow).
if [ "${SMOKE_SLOW:-0}" = 1 ]; then
  printf '[resume]\nenabled = true\njitter = "1s"\n' >"$CONFIG_DIR/bearcub/config.toml"
  start_bear smoke-limit "$LOGROOT/limit" "$WORK_LIMIT" limit --fresh
  pick_agent claude
  wait_shows 'hit your limit' 15 || fail "5: limit line not shown"
  wait_shows 'auto-resume: sent' 120 || fail "5: \"auto-resume: sent\" not shown within 120s"
  file_has "$LOGROOT/limit/claude.in" "continue" || fail "5: claude.in does not contain continue"
  pass "5: auto-resume sent \"continue\" after the reset"
  T kill-session -t smoke-limit >/dev/null 2>&1 || true
  rm -f "$CONFIG_DIR/bearcub/config.toml"
  SESS=smoke-main
else
  echo "SKIP  5: auto-resume (set SMOKE_SLOW=1, takes about 80s)"
fi

# Step 6: quit with ctrl-a q, y. The pane exits 0 and the workspace is saved.
keys C-a q
wait_shows 'y/n' 10 || fail "6: no quit question"
keys y
wait_until 15 pane_dead_is_1 || fail "6: the pane did not exit"
[ "$(dead_status)" = 0 ] || fail "6: pane_dead_status is $(dead_status), want 0"
pass "6: quit, pane_dead 1 with pane_dead_status 0"
ws_has_two_pty_nodes || fail "6: workspace file under $CONFIG_DIR/bearcub/workspaces does not hold two pty nodes (hermes, claude)"
pass "6: workspace file has two pty nodes (hermes, claude)"
T kill-session -t smoke-main >/dev/null 2>&1 || true

# Step 7: restart in the same directory (no --fresh): both agents come back.
start_bear smoke-restore "$LOGROOT/restore" "$WORK" ""
wait_shows 'READY hermes pid=' 20 || fail "7: hermes was not relaunched"
wait_shows 'READY claude pid=' 20 || fail "7: claude was not relaunched"
c=$(capture)
nready=$(grep -o 'READY \(hermes\|claude\) pid=' <<<"$c" | wc -l || true)
[ "$nready" -ge 2 ] || fail "7: want READY twice, saw $nready"
pass "7: both agents relaunched (READY twice)"
keys C-a q
wait_shows 'y/n' 10 || fail "7: no quit question"
keys y
wait_until 15 pane_dead_is_1 || fail "7: the pane did not exit on quit"
[ "$(dead_status)" = 0 ] || fail "7: pane_dead_status is $(dead_status), want 0"
pass "7: quit again, pane_dead_status 0"
T kill-session -t smoke-restore >/dev/null 2>&1 || true

# Step 8: SIGTERM to bearcub only, from #{pane_pid}.
start_bear smoke-term "$LOGROOT/term" "$WORK" ""
wait_shows 'READY hermes pid=' 20 || fail "8: hermes was not relaunched"
wait_shows 'READY claude pid=' 20 || fail "8: claude was not relaunched"
c=$(capture)
pid_re='READY (hermes|claude) pid=[0-9]+'
if [ "${SMOKE_FORCE_FAIL:-}" = step8 ]; then pid_re='no such line (SMOKE_FORCE_FAIL)'; fi
pids=$(grep -oE "$pid_re" <<<"$c" | sed 's/.*pid=//' || true)
[ "$(wc -w <<<"$pids")" = 2 ] || fail "8: want two recorded agent PIDs, got: $pids"
bear_pid=$(T display-message -p -t "$SESS" '#{pane_pid}')
comm=$(cat "/proc/$bear_pid/comm" 2>/dev/null || echo none)
if [ "$comm" != bearcub ]; then
  fail "8: pane_pid $bear_pid is \"$comm\", not bearcub; not sending a signal"
fi
kill -TERM "$bear_pid"
wait_until 15 pane_dead_is_1 || fail "8: bearcub did not exit after SIGTERM"
[ "$(dead_status)" = 143 ] || fail "8: pane_dead_status is $(dead_status), want 143"
pass "8: SIGTERM to bearcub, pane_dead_status 143"
for p in $pids; do
  wait_until 5 gone "$p" || fail "8: fake agent pid $p is still alive after bearcub exited"
done
pass "8: fake agents gone (recorded PIDs: $(echo $pids))"

echo "all checks passed: $PASSES PASS lines"
