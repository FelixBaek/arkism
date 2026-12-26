# Capture privacy boundaries

`<private>…</private>` removes marked text from extraction input. Nested spans stay hidden until the outer span closes. An unfinished span hides the remainder of the message. User, assistant and tool text, prior state and queued extraction input follow the same boundary.

If an encoded or incomplete marker remains after span redaction, extraction masks that string value. Other safe records in the same batch remain available; marked identifiers and object keys still stop the request.

| Path | Before sending or saving |
| --- | --- |
| Hooks and extraction | Redact text before search and model authorization. Refuse marked identifiers and object keys rather than changing their identity. |
| Model requests and responses | Inspect the final request and response. The authorized structured request is exactly the request sent to the model. |
| Archive and evidence | Inspect a stable copy before the first upload. Skip an entire marked archive, including its hashes and evidence locators. Keep accepted archives byte for byte. |
| Execution history | Redact assistant replies and tool commands before recording behavior. Mark obscured behavior as incomplete so it cannot be treated as fully observed evidence. |
| Prepared delivery retries | Reuse the exact safe request or wait. Never rewrite an already prepared event under the same event ID. |

Pause, folder exclusions and `.arkism-ignore` apply to the source folder and explicit project paths recorded in supported session metadata. They are checked again before archive requests and retries, and before queued extraction or checkpoint delivery. Windows drive and UNC exclusions also work for imported metadata on another operating system. Local symbolic links are checked against their resolved folders.

What was typed while capture was paused, in an excluded folder or while the agent was switched off is not collected after you turn it back on. What was typed before and after is, also when a pause begins or ends in the middle of a turn. This holds for the hooks, for agents whose own logs are read, for the periodic lessons and for the import of old sessions:

- Every typed message is judged by the settings of its own time and folder. For this Arkism keeps the times of these changes beside the settings (`capture-history.json`, and `agents-history.json` beside the list of agents). The files hold times, folders and agent names, never text.
- The agent's reply is left out with the message it answers. Once the agent has touched an excluded folder, everything it says is left out until your next message.
- The settings are looked at in every hook and once a minute while the app runs. If the file was written again in between without any difference, the time since the last look counts as a pause.
- What was typed before the settings last changed is left out when no history from that time exists yet, as right after an upgrade. `arkism import-sessions`, which a person starts, reads it.
- What was typed before a pause and not sent yet waits until capture is back on, for up to seven days.

A conversation that touched an excluded folder is not archived and does not leave the PC as a transcript. What you typed in other folders is still captured, without a link to its source.

With automatic extraction switched off for the space (`extraction_enabled`, 자동으로 기억 뽑기), conversations and the periodic lessons are not sent to the model at all, and what was said meanwhile is not read once it is back on. The checkpoint of a work item a conversation belongs to then stays as it is. The import of old sessions is a command a person starts and does not follow this switch. Only a message that asks to be remembered (기억해, remember) still goes to the model and becomes a candidate.

A missing capture settings file keeps the default behavior. Invalid JSON, invalid setting types, unreadable settings or settings larger than 1 MiB pause capture. Inspection errors stop archive transmission. Waiting does not approve a memory, change its scope or advance its durable processing cursor.

If a legacy job's transcript no longer exists, it can still extract from its redacted queued text without archive links. Other inspection errors retain the batch for bounded retries. Structured session processing continues to require verified archive evidence.

## Archive inspection limits

Inspection recognizes plain UTF-8 JSON/JSONL, JSON strings nested inside records, JSON Unicode escapes and UTF-16 SQLite text. SQLite logical TEXT and BLOB values are checked as well as raw bytes, because a value can span storage pages. Opaque compressed or encrypted payloads are not decoded.

- Archives and reconstructed output: at most 2 GiB, matching the existing 2,048 chunk limit.
- Structured metadata: at most 8 MiB per record, 64 nesting levels and 4,096 explicit paths.
- SQLite logical inspection: at most 1,024 tables, 1,000,000 rows, 64 MiB per value and 30 seconds per inspection. Snapshot backup also has a 30 second limit.

An archive outside these inspection limits waits instead of sending unchecked bytes. Large unstructured records retain their original bytes and are still scanned for private markers.

These boundaries apply to new capture and retries. They do not erase existing backups, archives or memories. To remove previously saved data, delete it in the app, or find it by a name or phrase under 설정 › 데이터와 개인정보 › 개인정보 지우기, which looks through every place the server keeps words in and says what it does not search. Legacy marked archive text is refused as a source for new automatic checkpoint evidence.

## Verification

The capture tests use synthetic input and fake transports. They check zero requests for marked input across JSONL, reconstructed exports and SQLite overflow pages; all dialogue roles and prior state; old spool and prepared retries; policy changes during extraction or upload; source mutations; staging cleanup; behavior traces and receipt replay; and unchanged bytes, hashes and delivery behavior for ordinary sessions. Actual queue tests pause repeatedly without spending retry attempts, then resume the original delivery. Windows CI also runs the privacy boundaries, native short-path and junction checks, and atomic receipt publication tests. No real provider or user session is needed.
