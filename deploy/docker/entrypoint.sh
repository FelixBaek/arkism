#!/bin/sh
# arkism-entrypoint setup|api|worker|mcp|health
#   setup   roles, schema (memoryd -init-db) and the owner/worker/agent principals; safe to run again
#   api     the HTTP API on 0.0.0.0:8091
#   worker  embeddings, dreams and maintenance
#   mcp     the remote MCP on 0.0.0.0:8787 (docs/guides/remote-mcp.md)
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
url() { printf 'postgres://%s:%s@%s:%s/%s?sslmode=disable' "$1" "$2" "$DB_HOST" "$DB_PORT" "$DB_NAME"; }
wait_db() {
	i=0
	until pg_isready -q -h "$DB_HOST" -p "$DB_PORT"; do
		i=$((i + 1)); [ "$i" -lt 60 ] || { echo "database not ready" >&2; exit 1; }
		sleep 1
	done
}

case "${1:-api}" in
setup)
	: "${POSTGRES_PASSWORD:?POSTGRES_PASSWORD is required for setup}"
	wait_db
	export PGPASSWORD="$POSTGRES_PASSWORD"
	psql -q -h "$DB_HOST" -p "$DB_PORT" -U "${POSTGRES_USER:-postgres}" -d postgres -tAc "SELECT 1 FROM pg_database WHERE datname='$DB_NAME'" | grep -q 1 ||
		psql -q -h "$DB_HOST" -p "$DB_PORT" -U "${POSTGRES_USER:-postgres}" -d postgres -c "CREATE DATABASE $DB_NAME"
	psql -q -v ON_ERROR_STOP=1 -h "$DB_HOST" -p "$DB_PORT" -U "${POSTGRES_USER:-postgres}" -d "$DB_NAME" \
		-v init_pw="$(secret init.pass)" -v app_pw="$(secret app.pass)" -f /usr/local/share/arkism/roles.sql
	unset PGPASSWORD
	INIT=$(url arkism_init "$(secret init.pass)")
	MEMORY_STORE=postgres MEMORY_DATABASE_URL="$INIT" memoryd -init-db
	secret archive.key > /dev/null
	for p in owner:management:owner:human worker:worker:service agent:agent:agent; do
		file=${p%%:*}; rest=${p#*:}; role=${rest##*:}; id=${rest%:*}
		[ -e "$SECRETS/$file.registered" ] && continue
		# User scopes besides its own: the owner administers all of them, the agent works for the owner.
		case $file in owner) users='*' ;; agent) users='management:owner' ;; *) users='' ;; esac
		MEMORY_DATABASE_URL="$INIT" MEMORY_PRINCIPAL_TOKEN="$(token "$file")" \
			memory-principal --principal "$id" --role "$role" --organization "$WORKSPACE" --project "$PROJECT" --actions '*' --users "$users"
		: > "$SECRETS/$file.registered"
	done
	echo "setup done: tokens are in the secrets volume (owner.token, agent.token)"
	;;
api)
	wait_db
	INIT=$(url arkism_init "$(cat "$SECRETS/init.pass")")
	[ "${ARKISM_AUTO_MIGRATE:-1}" != 1 ] || MEMORY_STORE=postgres MEMORY_DATABASE_URL="$INIT" memoryd -init-db
	# A new embedding model re-queues every record once; only the owner role may (as the desktop app does).
	want="${MEMORY_EMBEDDER:-none}:${OLLAMA_MODEL:-}"
	if [ "$(cat "$SECRETS/embedder" 2>/dev/null)" != "$want" ] && { [ "${MEMORY_EMBEDDER:-none}" != none ] || [ -e "$SECRETS/embedder" ]; }; then
		MEMORY_STORE=postgres MEMORY_DATABASE_URL="$INIT" memoryd -reindex
		echo "$want" > "$SECRETS/embedder"
	fi
	MEMORY_STORE=postgres MEMORY_DATABASE_URL="$(url arkism_app "$(cat "$SECRETS/app.pass")")" \
		MEMORY_SESSION_ARCHIVE_KEY="$(cat "$SECRETS/archive.key")" MEMORY_BLOB_DIRECTORY=/var/lib/arkism/blobs \
		MEMORY_WORKER_TOKEN="$(tr -d '\n' < "$SECRETS/worker.token")" MEMORY_PRIVACY_NO_AGENT_RUNTIME=true \
		exec memoryd -listen "${ARKISM_LISTEN:-0.0.0.0:8091}"
	;;
worker)
	wait_db
	MEMORY_STORE=postgres MEMORY_DATABASE_URL="$(url arkism_app "$(cat "$SECRETS/app.pass")")" \
		MEMORY_SESSION_ARCHIVE_KEY="$(cat "$SECRETS/archive.key")" MEMORY_BLOB_DIRECTORY=/var/lib/arkism/blobs \
		MEMORY_WORKER_TOKEN="$(tr -d '\n' < "$SECRETS/worker.token")" exec memoryd -worker
	;;
mcp)
	[ -s "$SECRETS/mcp.token" ] || secret mcp.token > /dev/null
	ARKISM_URL=${ARKISM_URL:-http://api:8091} ARKISM_TOKEN_FILE="$SECRETS/agent.token" ARKISM_MCP_HTTP_TOKEN_FILE="$SECRETS/mcp.token" \
		ARKISM_WORKSPACE="$WORKSPACE" ARKISM_PROJECT="$PROJECT" ARKISM_USER=${ARKISM_USER:-management:owner} \
		exec arkism skill-router --http "${ARKISM_MCP_LISTEN:-0.0.0.0:8787}"
	;;
health)
	exec curl -fsS -o /dev/null http://127.0.0.1:8091/healthz
	;;
*)
	echo "usage: arkism-entrypoint setup|api|worker|mcp" >&2
	exit 2
	;;
esac
