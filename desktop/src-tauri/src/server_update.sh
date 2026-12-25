# Arkism server update, run over SSH by the desktop app (server_update.rs).
# stdin: arkism-server-<version>-linux-<arch>.tar.gz, already signature-checked on the PC.
# $1: the version to install, $2: the remote arkism path from the connection form (optional).
# stdout: "step <name>" lines and a final "ok <version>"; stderr: one error code line.
# Order: find what blocks the update (write, restart, service, database schema) before changing
# anything, back up, replace by rename, restart, check, and roll back when the check fails.
# A lost connection does not stop it once the bundle has arrived. If it is killed all the same,
# .update-pending still names the last good backup and its services: the next run rolls back to that
# one and never backs up a half-replaced folder.
set -u
want=$1
hint=${2:-}
# memoryd is replaced last: when the new one runs, every file is new.
files="arkism arkism-crew memory-principal memoryd"
trap '' HUP PIPE
exec 3>&2 2>/dev/null # the app reads the first error line as the code: no tar or sudo messages before it
fail() { printf '%s\n' "$1" >&3; exit 3; }
step() { printf 'step %s\n' "$1"; }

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

# The running systemd services whose command line starts a program in this folder.
for u in $(systemctl list-units --type=service --state=running --no-legend --plain 2>/dev/null | awk '{print $1}'); do
  case "$units " in *" $u "*) continue;; esac
  case "$(systemctl show -p ExecStart --value "$u" 2>/dev/null)" in *"$dir/"*) units="$units $u";; esac
done
[ -n "$units" ] || fail "no_service $dir"
if [ "$(id -u)" != 0 ] && [ -z "$as" ]; then fail "needs_sudo_restart:$units"; fi
step "services$units"

restart() { rc=0; for u in $units; do $as systemctl restart "$u" || rc=1; done; return $rc; }
pids() { for u in $units; do systemctl show -p MainPID --value "$u" 2>/dev/null || echo 0; done; }
# healthy VERSION WAIT: the API answers with VERSION (empty: any), and every service keeps its process
# for ten seconds. The API answers without its worker, so a worker that keeps crashing shows only here.
healthy() {
  "$tmp/.check" server-check --want "$1" --wait "$2" >/dev/null 2>&1 || return 1
  first=$(pids)
  sleep 10
  [ "$(pids)" = "$first" ] || return 1
  case " $(echo $first) " in *" 0 "*) return 1;; esac
}

$as rm -rf "$dir"/.update-?????? "$dir"/.backup-*.part "$dir"/.rollback-* # left by a killed run
tmp=$($as mktemp -d "$dir/.update-XXXXXX") || fail "needs_write $dir"
$as chmod 0755 "$tmp" # made by root: the checks below read it as the SSH user
cleanup() { $as rm -rf "$tmp"; }
trap cleanup EXIT
$as tar -xzf - -C "$tmp" || fail bad_archive
[ "$(ls -A "$tmp" | sort | tr '\n' ' ')" = "arkism arkism-crew memory-principal memoryd " ] || fail bad_archive
for f in $files; do [ -f "$tmp/$f" ] && [ ! -L "$tmp/$f" ] || fail bad_archive; done
$as chmod 0755 $(for f in $files; do printf '%s ' "$tmp/$f"; done)
[ "$("$tmp/arkism" version 2>/dev/null)" = "$want" ] || fail "bad_archive version"
# The checker stays outside the swapped files so it also runs after a rollback to an older build.
$as cp "$tmp/arkism" "$tmp/.check" || fail "needs_write $dir"

# Ask the new memoryd about the database schema with the running service's own settings. They are read
# from the process and exported inside a shell, so no secret reaches a command line or this output.
schema=
for pid in $(pids); do
  [ "$pid" != 0 ] || continue
  schema=$($as sh -c '
    tr "\0" "\n" < "/proc/$2/environ" | {
      found=
      while IFS= read -r v; do
        case "${v%%=*}" in ""|[0-9]*|*[!A-Za-z0-9_]*) continue;; MEMORY_DATABASE_URL) found=1;; esac
        export "$v"
      done
      [ -z "$found" ] || timeout 30 "$1" --check-indexes 2>&1 | grep -o "schema history inco[a-z]*"
    }' sh "$tmp/memoryd" "$pid" 2>/dev/null)
  [ -z "$schema" ] || break
done
case $schema in
*incomplete)
  # Migrations need the owner login and a database backup, so a person runs them, with the new program.
  $as rm -rf "$dir"/.next-* "$tmp/.check"
  $as mv "$tmp" "$dir/.next-$want" || fail "needs_write $dir"
  fail "needs_migration $dir/.next-$want/memoryd";;
*incompatible) fail schema_incompatible;;
esac

if [ -n "$backup" ]; then
  # The last run did not finish. When the installed build answers after all, it is the good one now.
  now=$("$dir/arkism" version 2>/dev/null)
  if [ -n "$now" ] && healthy "$now" 5s; then backup=; $as rm -f "$pending"; fi
fi
if [ -z "$backup" ]; then
  backup="$dir/.backup-$(date +%Y%m%d-%H%M%S)"
  [ ! -e "$backup" ] || backup="$backup-$$"
  $as mkdir "$backup.part" || fail "needs_write $dir"
  for f in $files; do
    if [ -e "$dir/$f" ]; then
      $as cp -p "$dir/$f" "$backup.part/$f" && $as cmp -s "$dir/$f" "$backup.part/$f" || { $as rm -rf "$backup.part"; fail "needs_write $dir"; }
    fi
  done
  $as mv "$backup.part" "$backup" || fail "needs_write $dir"
  sync
fi
printf '%s\n%s\n' "$backup" "$units" | $as tee "$pending.tmp" >/dev/null && $as mv -f "$pending.tmp" "$pending" || fail "needs_write $dir"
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
if restore && restart && healthy "" 60s; then
  $as rm -f "$pending"
  fail health_failed_rolled_back
fi
fail "rollback_failed $backup"
