#!/bin/sh
# arkism-entrypoint setup|roles|api|worker|retention|new-token|memoryd|memory-maintenance|mcp|health
#   setup   roles, schema (memoryd -init-db) and the owner/worker/agent principals; safe to run again
#   roles   only the first part of setup: a restore loads the schema next (guide/backup-restore.md)
#   api     the HTTP API on 0.0.0.0:8091
#   worker  embeddings, dreams and maintenance
#   retention  once a day, delete access records and traces past their days (guide/server.md) and replace
#           tokens before they end
#   new-token owner|agent|worker  replace a token now (docs/guides/docker.md)
#   memoryd FLAGS  one memoryd command with this server's settings, such as --collect-blobs
#   memory-maintenance COMMAND  the state and the steps of a global maintenance (guide/database-migrations.md)
#   mcp     the remote MCP on 0.0.0.0:8787 (docs/guides/remote-mcp.md)
#   rotate  [owner|agent|worker]: a new token in place of the current one (default owner)
#   retention  [preview|execute]: count or delete old audit events, model call and recall traces
#   -FLAG...   memoryd with these arguments, for tools/audit_retention.sh
# Tokens live 90 days. setup and api renew the worker's own token when 30 days are left and say how
# many days the owner and agent tokens have; those two are copied to clients, so rotate is manual.
# Secrets live in $ARKISM_SECRETS (a volume): generated once, never printed.
set -eu
SECRETS=${ARKISM_SECRETS:-/var/lib/arkism/secrets}
DB_HOST=${ARKISM_DB_HOST:-db}
DB_PORT=${ARKISM_DB_PORT:-5432}
DB_NAME=${ARKISM_DB_NAME:-arkism}
WORKSPACE=${ARKISM_WORKSPACE:-default}
PROJECT=${ARKISM_PROJECT:-default}

hex32() { od -An -tx1 -N32 /dev/urandom | tr -d ' \n'; }
secret() { # secret NAME: a 32-byte hex secret file, created once
	[ -s "$SECRETS/$1" ] || { umask 077; hex32 > "$SECRETS/$1.tmp"; mv "$SECRETS/$1.tmp" "$SECRETS/$1"; }
	cat "$SECRETS/$1"
}
token() { # token NAME: a principal token file, created once
	[ -s "$SECRETS/$1.token" ] || memory-principal --generate-token-file "$SECRETS/$1.token"
	tr -d '\n' < "$SECRETS/$1.token"
}
principal() { case $1 in owner) echo management:owner ;; *) echo "$1" ;; esac; }
read_token() { tr -d '\n' < "$SECRETS/$1.token"; }
token_status() { # token_status NAME: its lifecycle as JSON, without the token
	MEMORY_DATABASE_URL="$INIT" MEMORY_PRINCIPAL_TOKEN="$(read_token "$1")" \
		memory-principal --principal "$(principal "$1")" --token-status
}
# rotate_token NAME: the new token waits in NAME.token.next until the database has it, so a run that was
# cut off is finished by the next one with the same pair (memory-principal accepts the replay).
rotate_token() {
	next="$SECRETS/$1.token.next"
	[ ! -e "$next" ] || [ "$(wc -c < "$next")" -eq 44 ] || rm -f "$next"
	[ -e "$next" ] || memory-principal --generate-token-file "$next" || return 1
	MEMORY_DATABASE_URL="$INIT" MEMORY_PREVIOUS_PRINCIPAL_TOKEN="$(read_token "$1")" MEMORY_PRINCIPAL_TOKEN="$(tr -d '\n' < "$next")" \
		memory-principal --principal "$(principal "$1")" --rotate-token || return 1
	mv -f "$next" "$SECRETS/$1.token"
}
check_tokens() { # renew the worker token when due, warn about the others; never fails the caller
	for name in worker owner agent; do
		[ -s "$SECRETS/$name.token" ] || continue
		[ ! -e "$SECRETS/$name.token.next" ] || rotate_token "$name" || true
		status=$(token_status "$name") || { echo "warning: the $name token could not be checked" >&2; continue; }
		case $status in *'"needs_rotation":true'*) ;; *) continue ;; esac
		days=$(printf '%s' "$status" | sed -n 's/.*"days_left":\(-\{0,1\}[0-9]*\).*/\1/p')
		if [ "$name" = worker ]; then
			if rotate_token worker; then echo "the worker token was renewed"; else
				echo "warning: the worker token could not be renewed; days left: $days" >&2
			fi
			continue
		fi
		echo "warning: the $name token expires; days left: $days. Renew it with: docker compose -f deploy/docker/compose.yaml exec api arkism-entrypoint rotate $name" >&2
	done
}
# serve ARGS...: memoryd with the worker token, started again when that token is replaced. The api role
# also looks at the tokens once a day, so a server that never restarts does not outlive them.
serve() {
	while :; do
		used=$(read_token worker)
		MEMORY_WORKER_TOKEN="$used" memoryd "$@" &
		pid=$!
		(
			n=0
			while sleep "${ARKISM_TOKEN_WATCH_SECONDS:-10}"; do
				n=$((n + 1))
				[ "$ROLE" != api ] || [ $((n % 8640)) -ne 0 ] || check_tokens
				[ "$(read_token worker)" = "$used" ] || { kill -TERM "$pid"; exit; }
			done
		) &
		watch=$!
		stop=
		trap 'stop=1; kill -TERM "$pid" 2>/dev/null || true' TERM INT
		code=0
		wait "$pid" || code=$?
		while kill -0 "$pid" 2>/dev/null; do code=0; wait "$pid" || code=$?; done # a signal ends wait early
		kill "$watch" 2>/dev/null || true
		[ -z "$stop" ] && [ "$(read_token worker)" != "$used" ] || exit "$code"
		echo "the worker token changed: starting memoryd again"
	done
}
url() { printf 'postgres://%s:%s@%s:%s/%s?sslmode=disable' "$1" "$2" "$DB_HOST" "$DB_PORT" "$DB_NAME"; }
PRINCIPALS="owner:management:owner:human worker:worker:service agent:agent:agent" # token file:ID:role
renew() { # renew FILE ID OPTIONS...: replace the token in a file when it is time (--reset-token: now)
	renewed=$SECRETS/$1.token; id=$2; shift 2
	MEMORY_DATABASE_URL="$(url arkism_init "$(cat "$SECRETS/init.pass")")" memory-principal --principal "$id" --renew-token-file "$renewed" "$@"
}
tokens() { # A token lasts at most 90 days. One caller at a time: setup, api and retention look at them.
	(
		flock 9
		for p in $PRINCIPALS; do
			file=${p%%:*}; rest=${p#*:}
			[ -e "$SECRETS/$file.registered" ] || continue
			case $file in
			# Used in here only: replaced in good time, and when the database does not know it (a restore with older secrets).
			worker) renew worker worker || renew worker worker --reset-token ;;
			# These have holders outside, whom a new token locks out: 30 days of warnings, then replaced on the last day.
			*) renew "$file" "${rest%:*}" --renew-within 25h ;;
			esac || echo "WARNING: $file.token was not looked after (see above); docs/guides/docker.md has the command for a new one" >&2
		done
	) 9> "$SECRETS/tokens.lock" || echo "WARNING: the tokens were not looked after" >&2
}
online() { # false when nothing but lo is left: the container whose network this one shares (embed) has ended
	for i in /sys/class/net/*/operstate; do
		case $i in */lo/*) ;; *) [ "$(cat "$i" 2> /dev/null)" = down ] || return 0 ;; esac
	done
	return 1
}
watch() { # watch [FILE]: end this container when the file or the network it started with was replaced. Compose starts it again.
	used=$(cat "$@" /dev/null)
	while sleep 20 && kill -0 $$ 2> /dev/null; do
		if [ "$(cat "$@" /dev/null)" != "$used" ]; then why="the worker token is new"
		# Docker does not try again when the other container is not running yet: give it time to be back.
		elif ! online && sleep 10 && ! online; then why="the embed service has a new network"
		else continue; fi
		echo "$why: starting again with it" >&2; kill $$; break
	done &
}
wait_db() {
	i=0
	until pg_isready -q -h "$DB_HOST" -p "$DB_PORT"; do
		i=$((i + 1)); [ "$i" -lt 60 ] || { echo "database not ready" >&2; exit 1; }
		sleep 1
	done
}

case "${1:-api}" in
setup | roles)
	: "${POSTGRES_PASSWORD:?POSTGRES_PASSWORD is required for setup}"
	wait_db
	export PGPASSWORD="$POSTGRES_PASSWORD"
	psql -q -h "$DB_HOST" -p "$DB_PORT" -U "${POSTGRES_USER:-postgres}" -d postgres -tAc "SELECT 1 FROM pg_database WHERE datname='$DB_NAME'" | grep -q 1 ||
		# The file folder knows its database by name and number, and the first database of every new cluster has the
		# same number. With a number of its own, a restored database does not pass for the one that was backed up.
		# CREATE DATABASE takes a number since PostgreSQL 15.
		psql -q -h "$DB_HOST" -p "$DB_PORT" -U "${POSTGRES_USER:-postgres}" -d postgres \
			-c "CREATE DATABASE $DB_NAME OID $((16384 + $(od -An -tu4 -N4 /dev/urandom) % 2000000000))"
	# Every user of the host can see the command line of psql, but not its environment.
	INIT_PASSWORD="$(secret init.pass)" APP_PASSWORD="$(secret app.pass)" \
		psql -q -v ON_ERROR_STOP=1 -h "$DB_HOST" -p "$DB_PORT" -U "${POSTGRES_USER:-postgres}" -d "$DB_NAME" \
		-c '\getenv init_pw INIT_PASSWORD' -c '\getenv app_pw APP_PASSWORD' -f /usr/local/share/arkism/roles.sql
	unset PGPASSWORD
	[ "$1" = setup ] || exit 0
	INIT=$(url arkism_init "$(secret init.pass)")
	MEMORY_STORE=postgres MEMORY_DATABASE_URL="$INIT" memoryd -init-db
	secret archive.key > /dev/null
	for p in $PRINCIPALS; do
		file=${p%%:*}; rest=${p#*:}; role=${rest##*:}; id=${rest%:*}
		# The marker names the space the grant is for: another ARKISM_WORKSPACE or ARKISM_PROJECT adds a grant.
		if [ -e "$SECRETS/$file.registered" ]; then
			at=$(cat "$SECRETS/$file.registered")
			[ "${at:-default/default}" != "$WORKSPACE/$PROJECT" ] || continue
			# Granting would turn a revoked principal on again.
			case $(token_status "$file") in *'"active":true'*) ;; *)
				echo "warning: $file is revoked or its token is not the current one; no grant for $WORKSPACE/$PROJECT" >&2
				continue ;;
			esac
		fi
		# User scopes besides its own: the owner administers all of them, the agent works for the owner.
		case $file in owner) users='*' ;; agent) users='management:owner' ;; *) users='' ;; esac
		MEMORY_DATABASE_URL="$INIT" MEMORY_PRINCIPAL_TOKEN="$(token "$file")" \
			memory-principal --principal "$id" --role "$role" --organization "$WORKSPACE" --project "$PROJECT" --actions '*' --users "$users"
		echo "$WORKSPACE/$PROJECT" > "$SECRETS/$file.registered"
	done
	tokens
	echo "setup done: tokens are in the secrets volume (owner.token, agent.token)"
	;;
api)
	wait_db
	INIT=$(url arkism_init "$(cat "$SECRETS/init.pass")")
	[ "${ARKISM_AUTO_MIGRATE:-1}" != 1 ] || MEMORY_STORE=postgres MEMORY_DATABASE_URL="$INIT" memoryd -init-db
	check_tokens
	# A new embedding model re-queues every record once; only the owner role may (as the desktop app does).
	# Without one there is nothing to queue, but the marker changes, so turning it on again queues them all.
	want="${MEMORY_EMBEDDER:-none}:${OLLAMA_MODEL:-}"
	if [ "$(cat "$SECRETS/embedder" 2>/dev/null)" != "$want" ]; then
		[ "${MEMORY_EMBEDDER:-none}" = none ] || MEMORY_STORE=postgres MEMORY_DATABASE_URL="$INIT" memoryd -reindex
		echo "$want" > "$SECRETS/embedder"
	fi
	tokens
	watch "$SECRETS/worker.token" # memoryd reads it once
	MEMORY_STORE=postgres MEMORY_DATABASE_URL="$(url arkism_app "$(cat "$SECRETS/app.pass")")" \
		MEMORY_SESSION_ARCHIVE_KEY="$(cat "$SECRETS/archive.key")" MEMORY_BLOB_DIRECTORY=/var/lib/arkism/blobs \
		MEMORY_WORKER_TOKEN="$(tr -d '\n' < "$SECRETS/worker.token")" MEMORY_PRIVACY_NO_AGENT_RUNTIME=true \
		exec memoryd -listen "${ARKISM_LISTEN:-0.0.0.0:8091}"
	;;
worker)
	wait_db
	watch "$SECRETS/worker.token" # memoryd reads it once
	MEMORY_STORE=postgres MEMORY_DATABASE_URL="$(url arkism_app "$(cat "$SECRETS/app.pass")")" \
		MEMORY_SESSION_ARCHIVE_KEY="$(cat "$SECRETS/archive.key")" MEMORY_BLOB_DIRECTORY=/var/lib/arkism/blobs \
		MEMORY_WORKER_TOKEN="$(tr -d '\n' < "$SECRETS/worker.token")" exec memoryd -worker
	;;
retention)
	# Only the schema owner may delete audit rows, so this is not the worker's job. Without it they grow forever.
	trap 'exit 0' TERM INT
	while :; do
		wait_db
		MEMORY_STORE=postgres MEMORY_DATABASE_URL="$(url arkism_init "$(cat "$SECRETS/init.pass")")" memoryd -audit-expiry execute ||
			echo "retention did not finish; it runs again in a day" >&2
		tokens
		sleep 86400 &
		wait $!
	done
	;;
new-token)
	case "${2:-}" in owner) id=management:owner ;; worker | agent) id=$2 ;; *) echo "usage: arkism-entrypoint new-token owner|agent|worker" >&2; exit 2 ;; esac
	wait_db
	( flock 9; renew "$2" "$id" --reset-token ) 9> "$SECRETS/tokens.lock"
	;;
memoryd)
	# A server and the worker's own jobs run as arkism_app, under row security. The rest is maintenance, which
	# needs the owner of the schema.
	shift
	wait_db
	role=init
	case " $* " in "  " | *-listen* | *" -recovery "* | *" --recovery "* | *"-worker "* | *-consolidate* | *-privacy-backup-expiry*) role=app ;; esac
	MEMORY_STORE=postgres MEMORY_DATABASE_URL="$(url "arkism_$role" "$(cat "$SECRETS/$role.pass")")" \
		MEMORY_SESSION_ARCHIVE_KEY="$(cat "$SECRETS/archive.key")" MEMORY_BLOB_DIRECTORY=/var/lib/arkism/blobs \
		MEMORY_WORKER_TOKEN="$(tr -d '\n' < "$SECRETS/worker.token")" exec memoryd "$@"
	;;
memory-maintenance)
	shift
	wait_db
	MEMORY_DATABASE_URL="$(url arkism_init "$(cat "$SECRETS/init.pass")")" exec memory-maintenance "$@"
	;;
mcp)
	[ -s "$SECRETS/mcp.token" ] || secret mcp.token > /dev/null
	watch
	ARKISM_URL=${ARKISM_URL:-http://api:8091} ARKISM_TOKEN_FILE="$SECRETS/agent.token" ARKISM_MCP_HTTP_TOKEN_FILE="$SECRETS/mcp.token" \
		ARKISM_WORKSPACE="$WORKSPACE" ARKISM_PROJECT="$PROJECT" ARKISM_USER=${ARKISM_USER:-management:owner} \
		exec arkism skill-router --http "${ARKISM_MCP_LISTEN:-0.0.0.0:8787}"
	;;
rotate)
	name=${2:-owner}
	case $name in owner | agent | worker) ;; *) echo "usage: arkism-entrypoint rotate [owner|agent|worker]" >&2; exit 2 ;; esac
	wait_db
	INIT=$(url arkism_init "$(cat "$SECRETS/init.pass")")
	rotate_token "$name" || { echo "the $name token was not rotated; run the same command again" >&2; exit 1; }
	echo "the $name token was replaced and the old one no longer works; the new one is in $SECRETS/$name.token"
	;;
retention)
	wait_db
	MEMORY_STORE=postgres MEMORY_DATABASE_URL=$(url arkism_init "$(cat "$SECRETS/init.pass")")
	export MEMORY_STORE MEMORY_DATABASE_URL
	exec memoryd -audit-expiry "${2:-preview}"
	;;
-*)
	exec memoryd "$@"
	;;
health)
	online || { echo "cut off: the container whose network this one shares has ended" >&2; exit 1; }
	exec curl -fsS -o /dev/null http://127.0.0.1:8091/healthz
	;;
*)
	echo "usage: arkism-entrypoint setup|roles|api|worker|retention|new-token|memoryd|memory-maintenance|mcp" >&2
	exit 2
	;;
esac
