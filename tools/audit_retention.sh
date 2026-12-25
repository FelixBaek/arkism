#!/bin/sh
# Audit events past MEMORY_AUDIT_RETENTION_DAYS, model call traces past
# ARKISM_LLM_TRACE_RETENTION_DAYS and recall traces past ARKISM_RETRIEVAL_TRACE_RETENTION_DAYS
# (30 days each when unset, 0 keeps them): preview by default, `execute` deletes. Runs memoryd from the deployed image as the schema owner
# (config/init.url), the only role that sees every scope's rows.
# Usage: tools/audit_retention.sh [preview|execute]
set -eu
root="${ARKISM_ROOT:-/srv/arkism}"
mode="${1:-preview}"
umask 077
env_file=$(mktemp -p "$root/config" .audit-env.XXXXXX)
trap 'shred -u "$env_file" 2>/dev/null || rm -f "$env_file"' EXIT
printf 'MEMORY_STORE=postgres\nMEMORY_DATABASE_URL=%s\nMEMORY_AUDIT_RETENTION_DAYS=%s\n' \
    "$(tr -d '\n' < "$root/config/init.url")" "${MEMORY_AUDIT_RETENTION_DAYS:-30}" > "$env_file"
for name in MEMORY_AUDIT_EXPIRY_BATCH ARKISM_LLM_TRACE_RETENTION_DAYS ARKISM_RETRIEVAL_TRACE_RETENTION_DAYS; do
    value=$(printenv "$name") || continue
    [ -z "$value" ] || printf '%s=%s\n' "$name" "$value" >> "$env_file"
done
docker run --rm --network host --env-file "$env_file" "$(cat "$root/config/image")" -audit-expiry "$mode"
