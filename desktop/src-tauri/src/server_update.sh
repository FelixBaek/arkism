# Arkism server update, run over SSH by the desktop app (server_update.rs).
# stdin: arkism-server-<version>-linux-<arch>.tar.gz, already signature-checked on the PC.
# $1: the version to install, $2: the remote arkism path from the connection form (optional).
# stdout: "step <name>" lines and a final "ok <version>"; stderr: one error code line.
# Order: find what blocks the update (write, restart, service, database schema) before changing
# anything, back up, replace by rename, restart, check, and roll back when the check fails.
# A lost connection does not stop it once the bundle has arrived. If it is killed all the same,
# .update-pending still names the last good backup and its services: the next run rolls back to that
# one and never backs up a half-replaced folder.
# Only a service that ran steadily before the update has to run steadily after it.
set -u
umask 022 # the service's user must reach the new and the saved programs
want=$1
hint=${2:-}
# memoryd is replaced last: when the new one runs, every file is new.
files="arkism arkism-crew memory-principal memoryd"
trap '' HUP PIPE
exec 3>&2 2>/dev/null # the app reads the first error line as the code: no tar or sudo messages before it
fail() { printf '%s\n' "$1" >&3; exit 3; }
step() { printf 'step %s\n' "$1"; }
# refuse CODE ERROR: stop with CODE, or with disk_full when that is what ERROR says.
refuse() {
  case $2 in *"No space left"*|*"Disk quota"*) fail "disk_full $dir";; esac
  fail "$1"
}
# try CODE COMMAND...: run COMMAND as root and refuse when it fails.
try() {
  code=$1; shift
  err=$($as env LC_ALL=C "$@" 2>&1 >/dev/null) || refuse "$code" "$err"
}

dir=
for b in "$hint" /srv/arkism/bin/arkism /srv/arkism/bin/ark "$(command -v arkism 2>/dev/null)"; do
  if [ -n "$b" ] && [ -x "$b" ]; then dir=$(cd "$(dirname "$b")" && pwd -P); break; fi
done
[ -n "$dir" ] || fail arkism_not_found
step "found $dir"

# Root needs nothing; anyone else writes the folder themselves or uses passwordless sudo.
as=
if [ "$(id -u)" != 0 ]; then
  if sudo -n true >/dev/null 2>&1; then as="sudo -n"; elif [ ! -w "$dir" ]; then fail "needs_write $dir"; fi
fi

# One update at a time: an earlier one may still be running after its connection was lost.
[ -r "$dir" ] || fail "needs_write $dir"
command -v flock >/dev/null 2>&1 || fail needs_flock
exec 9<"$dir"
flock -n 9 || fail update_running

pending="$dir/.update-pending"
backup=
units=
if [ -e "$pending" ]; then
  backup=$($as sed -n 1p "$pending")
  units=$($as sed -n 2p "$pending")
  [ -n "$backup" ] && [ -f "$backup/memoryd" ] || { backup=; units=; }
fi

# The services to restart: those of an unfinished update, and the running (or crashing) ones whose command
# line starts a program in this folder. Not the jobs a timer starts or that end by themselves.
prop() { systemctl show -p "$1" --value "$2" 2>/dev/null; }
saved=$units
units=
for u in $saved $(systemctl list-units --type=service --state=running,auto-restart,auto-restart-queued --no-legend --plain 2>/dev/null | awk '{print $1}'); do
  case "$units " in *" $u "*) continue;; esac
  case "$(prop ExecStart "$u")" in *"$dir/"*) ;; *) continue;; esac
  [ "$(prop Type "$u")" != oneshot ] || continue
  case "$(prop TriggeredBy "$u")" in *.timer*) continue;; esac
  units="$units $u"
done
[ -n "$units" ] || fail "no_service $dir"
if [ "$(id -u)" != 0 ] && [ -z "$as" ]; then fail "needs_sudo_restart:$units"; fi
step "services$units"

restart() { for u in $units; do $as systemctl restart "$u"; done; }
# pids UNIT...: "unit=main process" lines; 0 is none.
pids() { for u; do p=$(prop MainPID "$u"); echo "$u=${p:-0}"; done; }
# healthy VERSION WAIT: the API answers with VERSION (empty: any), and each service in $must keeps its
# process for ten seconds. The API answers without its worker, so a crashing worker shows only here.
healthy() {
  "$tmp/.check" server-check --want "$1" --wait "$2" >/dev/null 2>&1 || return 1
  first=$(pids $must)
  sleep 10
  [ "$(pids $must)" = "$first" ] || return 1
  case "$first" in *=0|*"=0
"*) return 1;; esac
}

$as rm -rf "$dir"/.update-?????? "$dir"/.backup-*.part "$dir"/.rollback-* # left by a killed run
tmp=$($as env LC_ALL=C mktemp -d "$dir/.update-XXXXXX" 2>&1) || refuse "needs_write $dir" "$tmp"
$as chmod 0755 "$tmp" # made by root: the checks below read it as the SSH user
cleanup() { $as rm -rf "$tmp" "$dir"/.backup-*.part; }
trap cleanup EXIT
try bad_archive tar -xzf - -C "$tmp"
[ "$(ls -A "$tmp" | sort | tr '\n' ' ')" = "arkism arkism-crew memory-principal memoryd " ] || fail bad_archive
for f in $files; do [ -f "$tmp/$f" ] && [ ! -L "$tmp/$f" ] || fail bad_archive; done
$as chmod 0755 $(for f in $files; do printf '%s ' "$tmp/$f"; done)
[ "$("$tmp/arkism" version 2>/dev/null)" = "$want" ] || fail "bad_archive version"
# The checker stays outside the swapped files so it also runs after a rollback to an older build.
try "needs_write $dir" cp "$tmp/arkism" "$tmp/.check"

# $must: what has to run steadily afterwards. The API always, the others when they do so now: a worker
# that already crashes must not stand in the way of the build that fixes it.
first=$(pids $units)
sleep 10
must=
for u in $units; do
  now=$(pids "$u")
  case "$(prop ExecStart "$u")" in
  *-worker*) ;;
  *"path=$dir/memoryd "*) must="$must $u"; continue;;
  esac
  case "$now" in *=0) continue;; esac
  if printf '%s\n' "$first" | grep -qxF "$now"; then must="$must $u"; fi
done

# The settings and the user of a running service, for the schema question below. Only names memoryd uses
# for its database, and never on a command line.
settings=
read_settings() {
  for pid in $(pids $units | sed 's/.*=//'); do
    [ "$pid" != 0 ] || continue
    owner=$($as awk '/^Uid:/{u=$2} /^Gid:/{print "--reuid " u " --regid " $2}' "/proc/$pid/status" 2>/dev/null)
    settings=$($as cat "/proc/$pid/environ" 2>/dev/null | tr '\0' '\n' | grep -E '^((MEMORY|ARKISM|TEI|OLLAMA|GEMINI)_|PG)[A-Za-z0-9_]*=')
    case "$settings" in *MEMORY_DATABASE_URL=*) [ -z "$owner" ] || return 0;; esac
  done
  settings=
  return 1
}
# ask MEMORYD: does the database schema fit this program? Asked as the service's own user. Status 1 is no.
ask() {
  [ -n "$settings" ] || read_settings || return 0 # none ran at the start of a repeated update
  printf '%s\n' "$settings" | $as setpriv $owner --clear-groups sh -c '
    PATH=/usr/sbin:/usr/bin:/sbin:/bin
    while IFS= read -r v; do export "$v"; done
    exec timeout 30 "$1" --check-indexes 2>&1' sh "$1"
}
read_settings
case "$(ask "$tmp/memoryd" 2>/dev/null)" in
*"schema history incomplete"*|*"schema history unavailable; run --init-db"*)
  # Migrations need the owner login and a database backup, so a person runs them, with the new program.
  $as rm -rf "$dir"/.next-* "$tmp/.check"
  try "needs_write $dir" mv "$tmp" "$dir/.next-$want"
  fail "needs_migration $dir/.next-$want/memoryd";;
*"schema history incompatible"*) fail schema_incompatible;;
esac

if [ -n "$backup" ]; then
  # The last run did not finish. When all of the installed build runs after all, it is the good one now.
  now=$("$dir/arkism" version 2>/dev/null)
  if [ -n "$now" ] && [ "$must" = "$units" ] && healthy "$now" 5s; then backup=; $as rm -f "$pending"; fi
else
  # Earlier versions of this script could stop between replacing the files and the restart: a service then
  # still runs a program that is no longer the installed one. The good build is the backup of that program.
  for u in $units; do
    case "$(prop ExecStart "$u")" in *"path=$dir/memoryd "*) ;; *) continue;; esac
    exe="/proc/$(prop MainPID "$u")/exe"
    $as cmp -s "$exe" "$dir/memoryd"
    [ $? = 1 ] || continue # 2: no such process
    for b in $(ls -d "$dir"/.backup-[0-9]* 2>/dev/null | sort -r); do
      if $as cmp -s "$exe" "$b/memoryd"; then backup=$b; break; fi
    done
    [ -n "$backup" ] || fail "restart_needed $u"
    break
  done
fi
if [ -z "$backup" ]; then
  backup="$dir/.backup-$(date +%Y%m%d-%H%M%S)"
  [ ! -e "$backup" ] || backup="$backup-$$"
  try "needs_write $dir" mkdir "$backup.part"
  for f in $files; do
    [ -e "$dir/$f" ] || continue
    try "needs_write $dir" cp -p "$dir/$f" "$backup.part/$f"
    try "needs_write $dir" cmp "$dir/$f" "$backup.part/$f"
  done
  try "needs_write $dir" mv "$backup.part" "$backup"
fi
try "needs_write $dir" sh -c 'printf "%s\n%s\n" "$1" "$2" > "$3.tmp" && mv -f "$3.tmp" "$3"' sh "$backup" "$units" "$pending"
sync
step "backup $backup"

replaced=1
for f in $files; do $as mv -f "$tmp/$f" "$dir/$f" || { replaced=; break; }; done
step replace
if [ -n "$replaced" ]; then
  restart
  step restart
  if healthy "$want" 60s; then
    $as rm -f "$pending"
    $as rm -rf "$dir"/.next-*
    # Keep the three newest backups and the one this update started from.
    ls -d "$dir"/.backup-[0-9]* | sort -r | tail -n +4 | while IFS= read -r old; do
      [ "$old" = "$backup" ] || $as rm -rf "$old"
    done
    step check
    printf 'ok %s\n' "$want"
    exit 0
  fi
  # After a migration the old program cannot start any more: going back would only stop a server that runs.
  ask "$backup/memoryd" >/dev/null 2>&1
  if [ $? = 1 ] && ask "$dir/memoryd" >/dev/null 2>&1; then
    $as rm -f "$pending"
    fail "health_failed_kept $want"
  fi
fi

# Roll back: the backup copies return, new files without a predecessor leave.
restore() {
  for f in $files; do
    if [ -e "$backup/$f" ]; then
      $as cp -p "$backup/$f" "$dir/.rollback-$f" && $as cmp -s "$backup/$f" "$dir/.rollback-$f" && $as mv -f "$dir/.rollback-$f" "$dir/$f" || return 1
    else $as rm -f "$dir/$f" || return 1; fi
  done
}
step rollback
if restore; then
  restart
  if healthy "" 60s; then
    $as rm -f "$pending"
    fail health_failed_rolled_back
  fi
fi
fail "rollback_failed $backup"
