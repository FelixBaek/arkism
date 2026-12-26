# Principal token lifecycle

These commands are for an operator holding the `arkism_init` database connection.
They are not HTTP endpoints. The application role cannot inspect or modify token
history. Never place an init connection in an agent configuration.

## Generate and provision

Use `memory-principal --generate-token-file PATH` to create a new token file.
The command generates 32 random bytes, writes base64url without padding, and
never prints the token. It does not connect to a database or overwrite an
existing file. Unix files use 0600; Windows files are created with a protected
DACL granting the current user access before secret bytes are written.

New credentials must encode 32 bytes as 43-character unpadded base64url or
64-character hex. Inputs with fewer than 16 distinct decoded bytes are rejected.
This rejects obvious repeated inputs, but cannot prove the entropy of an
externally supplied value. Do not use a password, a password hash, or a public
test fixture as a token. Use the generator or an equivalent cryptographic RNG.

For example, in PowerShell, after setting `MEMORY_DATABASE_URL` to the init
connection through your normal secret-management process:

```powershell
$adminDir = Join-Path $env:LOCALAPPDATA 'ArkismAdmin'
New-Item -ItemType Directory -Force $adminDir | Out-Null
$tokenFile = Join-Path $adminDir 'owner-token'
memory-principal.exe --generate-token-file $tokenFile
$env:MEMORY_PRINCIPAL_TOKEN = (Get-Content -Raw -LiteralPath $tokenFile).Trim()
memory-principal.exe --principal management:owner --role human `
  --organization default --project default --actions '*' --users '*' --expires-in 2160h
Remove-Item Env:MEMORY_PRINCIPAL_TOKEN
```

`--actions` takes `'*'` or a comma-separated list, and replaces the principal's
permissions in that project. A list also gets `db:read` and `db:write`: without
them the database shows a token nothing and refuses its calls, because even a
read leaves an audit row. They allow nothing by themselves; the service checks
the listed action of every call. A principal that an older version registered
with a list answers every read with 403 `access_denied`: register it again with
the same token and the same list.

The default and maximum lifetime is 2160 hours (90 × 24 hours); the minimum is
one minute. An existing principal must use its current token when updating
project permissions. This does not rotate or extend its credential, even when
`--expires-in` is supplied. Use explicit rotation to replace a token.

## User scopes

A project grant opens the project-level scope (`user_id` empty), which every
member of the project shares. A user scope (`user_id` set) is private: a
principal reaches it only when

- the `user_id` is its own principal ID,
- it holds `as_user:<user_id>` in that project (an agent working for that person),
- it holds `as_user:*` in that project (the project's owner or administrator), or
- its role is `service`, `pipeline` or `classifier` (the worker, pipelines and
  the reviewer, which process every scope of the projects they are granted), or
- it is a delegated credential: a connected assistant's OAuth grant acts for
  the person who approved it, and an API key bound to a user acts for that user
  while the person who created the key may still act for that user.

`--actions '*'` grants every action but no other person's user scope. Give the
user bindings with `--users` (comma-separated user IDs, or `*`); they are part
of the project grant and are replaced with it:

```powershell
memory-principal.exe --principal team:owner --role human `
  --organization default --project team --actions '*' --users '*'
memory-principal.exe --principal agent:alice --role agent `
  --organization default --project team --actions '*' --users team:alice
```

The app's lists show a person more than their own level: the review list, its
counters and the memory list also hold what the project shares and what the
person's named agents keep (`agent_id` set), and say who uses each one. Other
people's levels never show there, not even with `as_user:*`. The list routes
do this with `levels` (`true`) on a server whose `/v1/capabilities` answers
`record_levels: true`. Search and recall still read exactly the scope they are
asked for, so an agent that works under a user scope does not find a memory of
the project-level scope.

The service checks this for every request and forced RLS checks it again on
every row. Operations on a whole space across its users (erase, clearing its
memories, rename, the space-wide retrieval trace list) need `as_user:*`; without
it they answer `403` and name it in `detail`. An export or a copy of a space by a
member leaves other people's records out and says so. When migration 0020 ran, it
kept single-person installs working: in a project with exactly one human member,
that person received `as_user:*` and each agent of the project
`as_user:<that person>`; `management:owner` received `as_user:*` in every
project it belonged to. Everybody registered since then, and the agents of
projects shared by several people, get theirs from `--users`. An owner registered
without it is registered again with the current token and `--users '*'` added.

## Inspect and rotate

Set `MEMORY_PRINCIPAL_TOKEN` to the current token and run:

```powershell
memory-principal.exe --principal management:owner --token-status
```

The JSON contains `principal_id`, `issued_at`, `expires_at`, `active`,
`rotate_before`, `needs_rotation` and `days_left` (negative once expired); it
contains neither a secret nor a digest.
New tokens request rotation with 720 hours remaining. Already expired tokens
can still be inspected by this offline administrator command.

Prepare the new token and client configuration before the cutover. Stop workers
that use the old credential, then perform the rotation:

```powershell
$nextFile = Join-Path $adminDir 'owner-token.next'
memory-principal.exe --generate-token-file $nextFile
$env:MEMORY_PREVIOUS_PRINCIPAL_TOKEN = (Get-Content -Raw -LiteralPath $tokenFile).Trim()
$env:MEMORY_PRINCIPAL_TOKEN = (Get-Content -Raw -LiteralPath $nextFile).Trim()
memory-principal.exe --principal management:owner --rotate-token --expires-in 2160h
Remove-Item Env:MEMORY_PREVIOUS_PRINCIPAL_TOKEN, Env:MEMORY_PRINCIPAL_TOKEN
```

After success, switch clients and their private configuration to the new file,
then restart them. The old token stops working immediately; there is no grace
overlap. A rotation preserves all project grants and the principal role.
Concurrent rotations with the same predecessor cannot both win. Retrying an
already committed rotation with exactly the same old/new pair succeeds without
extending expiry. Retired digests still in history cannot be reused, including
under another principal. History stores SHA-256 digests and metadata, not tokens.

An expired predecessor can be rotated by the administrator. A revoked principal
cannot be rotated. Revocation remains:

```powershell
memory-principal.exe --principal management:owner --revoke
```

A client that still sends a replaced, expired or revoked token gets 403
`access_denied` with a `detail` that says so.

### One command for a token file

`--renew-token-file` does the steps above for a file that holds a token: it makes
the new token, tells the database and puts the token in the file. It leaves a token
alone that does not end within `--renew-within` (30 days unless you set it), and
warns when that is less than 30 days away. A run that was interrupted is finished by
the next one, which is what the `.next` file next to it is for. Run it as the user
who owns the file, with the `arkism_init` connection in `MEMORY_DATABASE_URL`:

```bash
memory-principal --principal worker --renew-token-file ~/.local/share/arkism-admin/worker-token
```

Once a day is right for the worker token, which only the server uses: start the API
and the worker again when the file has changed, because `memoryd` reads its token at
the start. With `--reset-token` the file gets a new token at once, whatever it holds.
The Docker server does all this by itself: see
[Renew tokens](../docs/guides/docker.md#renew-tokens).

Keep both files until a failed/uncertain cutover is resolved. If a command reports
failure after a possible commit, retry the exact pair or inspect the new token;
do not generate a succession of replacements and discard the pending secret.

## Replace a lost token

Rotation needs the old token. When that one is lost, or the principal was
revoked because its token leaked, give the principal a new token without it:

```powershell
$nextFile = Join-Path $adminDir 'owner-token.next'
memory-principal.exe --generate-token-file $nextFile
$env:MEMORY_PRINCIPAL_TOKEN = (Get-Content -Raw -LiteralPath $nextFile).Trim()
memory-principal.exe --principal management:owner --reset-token
Remove-Item Env:MEMORY_PRINCIPAL_TOKEN
```

or `memory-principal --principal management:owner --reset-token --renew-token-file FILE`,
which also writes it to the file.

The principal keeps its role and its grants, the old token stops working at once,
and a revoked principal is active again. Repeating the command with the same new
token changes nothing. Connected assistants and API keys are refused here: make a
new connection or key in the app.

## Upgrade and managed desktop tokens

Migration 0003 preserves legacy digests and gives them 720 hours from migration
to rotate. Their original issuance time is unknown, so `issued_at` is null rather
than fabricated. They request immediate rotation. Re-running initialization
does not refresh this grace period. Existing DB migrations remain immutable.

Both service authorization and forced RLS consult the current, active,
unexpired credential. Expiry is checked at each SQL statement, including inside
a transaction that began earlier. SQL clocks and constraints use fixed hours
to avoid daylight-saving changes extending or shortening a lifetime.

For the built-in desktop database, startup inspects the managed owner and worker
tokens. When rotation is due it first saves a pending secret privately, stops
the local consumers, commits the database change, and records completion. A
restart can replay either side of a crash. Agent connection files are refreshed
before consumers resume. The [Docker server](../docs/guides/docker.md#renew-tokens)
renews its worker token by itself. It warns for 30 days before the owner or agent
token ends and replaces it on its last day; the old one stops working at once, and
the new one is in `secrets/owner.token` or `secrets/agent.token`. Its `rotate`
command does the same on a day you choose. Other self-hosted principals require operator rotation; the desktop
does not possess their administrative connection.

Backups now use format 2 and preserve pending token state as well as current
tokens. Format 1 backups remain readable. Older apps reject format 2 rather
than restoring a snapshot whose current credential they cannot recover.
No operating database or installed application is changed merely by editing
this source. See the [Windows runtime validation record](work-records/2026-10-21-managed-token-runtime-check.md)
for actual packaging and validation status.

An assistant app that cannot run a local agent can use an API key instead: see [Connecting an assistant app with an API key](assistant-api-keys.md).
