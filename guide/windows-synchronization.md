# Optional Windows synchronization tasks

Connecting an agent installs the Go client and three embedded PowerShell helpers
in `$HOME\.config\arkism`. The helpers ship inside the binary, so a missing
source helper fails compilation and both Windows packaging paths carry the same
payload. No adjacent download or Python installation is needed.

Installation and connection do not register scheduled tasks. If you use the
Windows-to-server synchronization outbox and want periodic retries, explicitly
run the relevant helper from PowerShell. Preview first:

```powershell
& "$HOME\.config\arkism\install_arkism_work_task.ps1" -Agents codex,claude_code -WhatIf
& "$HOME\.config\arkism\install_arkism_export_task.ps1" -WhatIf
```

Omit `-WhatIf` to register. `-EveryMinutes` accepts 1–60, with 5 as the default.
`-Arkism` can select another installed executable. The work helper also accepts
`-SshHost` for an explicit SSH alias; otherwise the Go client's existing
connection settings apply. The task arguments never contain API tokens or
passwords.

The export helper invokes `arkism export-zcode --execute` and the work helper
invokes `arkism windows drain-work` for the selected supported agents. These are
outbox synchronization tools, not database backups or replacements for agent
hooks. They run only while the current user is logged on, request no elevation,
ignore overlapping runs, and stop a run after five minutes. Repetition has no
end date. Registration errors are reported rather than treated as success.

Disconnecting Arkism removes its four known task names and backs up and removes
the registration helpers. Unrelated files and tasks are preserved. Reconnecting
repairs a missing helper from the binary. This does not change existing data,
encryption, server permissions or backup support.

The Windows CI contract constructs actions, triggers, principals and settings
with native ScheduledTasks cmdlets, but replaces task registration with a test
double. It never registers tasks or runs synchronization. Installed-app checks
and an actual scheduled retry are separate acceptance steps.

The repeat behavior follows Microsoft's [task repetition duration contract](https://learn.microsoft.com/en-us/windows/win32/taskschd/taskschedulerschema-duration-repetitiontype-element).

## Hermes Agent on this PC

Connecting the agents also connects Hermes Agent: its desktop app, its terminal
program and its TUI. In `config.yaml` of its home (`%LOCALAPPDATA%\hermes`, or
`HERMES_HOME`) the installer adds the `arkism` MCP server and one entry each
under `hooks.pre_llm_call` and `hooks.post_llm_call`, both running
`"<client>" windows hook hermes`. Everything else in the file stays, and
disconnecting takes these entries out. A file it cannot edit safely, for example
one with hooks in flow style, is left alone and named.

**Hermes asks you to allow each hook, and Arkism never answers for you.** Open a
terminal on the PC, run `hermes chat`, and answer `y` both times. Then open a new
chat in the app. `hermes hooks list` shows whether both are allowed. Until then
nothing said in Hermes is kept; **Settings › Agents › Hermes Agent** and
`arkism doctor` say so.

From then on Hermes works like the other agents, on a PC of its own and on one
connected to a server:

- What you type is captured, and an order such as "remember this" is saved at
  once. Matching memories come with the first message and with later ones.
- The conversation is archived with its title, read from Hermes's `state.db`,
  which is only ever read. Tool results are cut at 64 KiB each.
- The folder is the one Hermes notes for the conversation. A chat of the desktop
  app without a chosen folder counts as one of the home folder. While Hermes has
  not written the conversation down yet, nothing is captured before the end of
  the turn, and with excluded folders no memories are looked up either.
- Pause, excluded folders, `<private>` marks and the secret rules apply as
  everywhere. A conversation in which a Hermes tool names a path in an excluded
  folder is not archived. A message with a credential is kept masked and without
  a link to its archive.
- What Hermes writes itself in your place (notices, a turn picked up after a
  crash, heartbeats, steps towards a goal) is not taken for your words.
- Chats of the messenger gateway, where other people write too, scheduled and
  one-shot runs, task board workers, other programs that call Hermes, subagents
  and rooms are never captured, archived or imported.

On a server, enable `arkism-capture@hermes.timer` as well (see
[server.md](server.md)). Named Hermes agents have a home of their own, with their
own settings and conversations; Arkism neither connects nor reads those.

This follows the documented hook payloads and the public source of Hermes. It was
tested with made-up payloads and databases, not with a running Hermes.

### A reader of its own

A PC with its own Arkism can give Hermes a separate, narrower credential instead.
Set the following in the environment used to start Hermes.

| Setting | Value |
| --- | --- |
| `ARKISM_HERMES_RECALL_MODEL` | The exact model identifier sent by Hermes. |
| `ARKISM_HERMES_RECALL_DESTINATION` | The external destination authorized for this model, such as `external:hermes-test` in a test installation. |
| `ARKISM_HERMES_RECALL_TOKEN_FILE` | Absolute path to a dedicated reader credential with search and external-transfer permission for that destination and scope. |

The hook then uses only this credential and returns only eligible public or
internal content. On a stock local profile it only reads; a managed profile with
a dedicated capture credential and database identity can also queue the typed
turn for capture. Recall checks the model and destination before searching.
Capture exclusions and private prompts suppress the hook. To go back to the way
above, remove these settings from the Hermes environment.
