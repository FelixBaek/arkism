# Discord bots

`arkism discord` connects the Discord bots you added to Arkism and turns channel posts into work. The app has no page for bots right now, so you add and change them over the REST API ([step 4](#4-add-it-to-arkism)).

- It collects each bot token once from Arkism and keeps it in the OS keyring (service `arkism-discord`), or in a `0600` file on a machine without one. It never sends the token back. Arkism keeps only the last four characters.
- Only allowed users are heard (by default, the Discord server owner). Other bots are ignored.
- Everything it starts is read-only. Channel text reaches models only as quoted data.

## 1. Create the bot

1. Create an application at <https://discord.com/developers/applications>.
2. Open **Bot** and press **Reset Token**. Keep the token for step 4.
   You can use one bot for every channel, or one bot per team or workflow.
3. On the same **Bot** page, turn on **Message Content Intent**. Without it the bot sees empty messages, so `@name` questions and auto-start channels do nothing.

## 2. Invite it

```bash
arkism discord invite APPLICATION_ID
```

This prints an invite link with the scopes `bot applications.commands` and only these permissions:

- View Channels
- Read Message History
- Send Messages
- Send Messages in Threads
- Create Public Threads
- Use Application Commands

**Do not give the bot Administrator.** The permission check reports `no_administrator` until you remove it.

## 3. Run it

Run `arkism discord` on the machine where Arkism runs.

On a server with systemd:

1. Create a service token with `memory-principal --role service` that has `handoff:discord` and write access to crew meetings, runs and assists.
2. Save it as `/srv/arkism/config/discord.token`, the path the unit sets in `ARKISM_DISCORD_TOKEN_FILE` (the default outside the unit is `~/.config/arkism/discord.token`). Without a token file, the owner token is used.
3. Write a systemd unit named `arkism-discord` that runs `arkism discord run` with `ARKISM_DISCORD_TOKEN_FILE` set, then run `systemctl enable --now arkism-discord`.

The bot only passes work on. Workflows, team meetings and most `@name` questions are done by `arkism-crew serve`; a channel that starts an agent, and an agent on an [agent runner connection](agent-backends.md), are answered by the [model runner](server.md#model-runner). Without them the thread gets no answer.

Other commands:

```bash
arkism discord run      # connect every bot and keep working (what the service runs)
arkism discord once     # one round: collect tokens, connect, check, then exit
```

## 4. Add it to Arkism

Do this on the Arkism server while `arkism discord` runs: the server holds a new token in memory only, for at most ten minutes, until the bot process collects it.

```bash
OWNER_TOKEN=$(sudo cat /srv/arkism/config/owner.token)
read -rsp "Bot token: " BOT_TOKEN; echo

curl -sS http://127.0.0.1:8091/v1/discord/bots -H "Authorization: Bearer $OWNER_TOKEN" \
  -H 'Content-Type: application/json' --data @- <<JSON
{"scope": {"workspace_id": "default", "project_id": "default", "user_id": "management:owner"},
 "bot": {"name": "Arkism", "token": "$BOT_TOKEN"}}
JSON
```

The answer holds the bot's `id`. Then choose what each channel does:

```bash
SCOPE='workspace_id=default&project_id=default&user_id=management:owner'
# the bot's state and its current revision, and the channels it can see
curl -sS "http://127.0.0.1:8091/v1/discord?$SCOPE" -H "Authorization: Bearer $OWNER_TOKEN"
curl -sS "http://127.0.0.1:8091/v1/discord/bots/BOT_ID/channels?$SCOPE" -H "Authorization: Bearer $OWNER_TOKEN"

curl -sS http://127.0.0.1:8091/v1/discord/bots/BOT_ID/update -H "Authorization: Bearer $OWNER_TOKEN" \
  -H 'Content-Type: application/json' --data '{
  "scope": {"workspace_id": "default", "project_id": "default", "user_id": "management:owner"},
  "expected_revision": 3,
  "bot": {"name": "Arkism", "channels": [
    {"channel_id": "123456789012345678", "action": {"kind": "workflow", "id": "WORKFLOW_ID"}, "auto_start": true},
    {"channel_id": "123456789012345679"}]}}'
```

- `kind` is `workflow`, `meeting` (a team) or `agent`; `GET /v1/crew` lists the IDs. Without `auto_start` the channel only answers `@name` and `/물어보기`.
- The bot answers only in the channels listed here. Each update replaces the saved list, so send all of them. `"allowed": {"user_ids": [], "role_ids": []}` next to `channels` sets who is heard; an empty list means the owner of the Discord server.
- `POST /v1/discord/bots/BOT_ID/check` with the scope checks the permissions again. An update with `"archive": true` instead of `bot` disconnects the bot.

## Using it

In a connected channel:

- A post in an **auto-start** channel opens a thread and starts that channel's team meeting, workflow or agent.
- `@name question` (plain text) or `/물어보기` gets one answer from that work agent. A team holds a meeting instead.
- Replies in a meeting thread become notes for the next round. `/회의 멈춤` stops the meeting.
- When the daily Discord budget is reached, the bot asks in the thread (계속 / 멈춤, continue / stop) before going on.
- When a workflow reaches an approval step, the bot posts the question with two commands. Only a person may decide, so run one of them in a terminal on the Arkism server: `arkism crew decide RUN_ID --approve` or `--reject`. The result then arrives in the same thread.

Permissions are checked every five minutes, and when a check is asked for (step 4).
