# Contexta

Personal WhatsApp data platform and authenticated MCP server. Contexta receives UAZAPI webhooks, keeps an independent PostgreSQL history, exposes an administrative REST API, and gives authenticated MCP clients progressive access to conversations.

The administrative Next.js interface lives in the separate [contexta-web](https://github.com/leofelipet/contexta-web) repository.

Contexta does not contain an LLM, chatbot, or response automation. The only WhatsApp sending paths are the MCP tools `send_whatsapp`, `send_whatsapp_media` and `send_whatsapp_pix`, which send one human-approved message at a time. Optional corporate email accounts (IMAP/SMTP) can be connected so MCP agents can read, organize, and send email.

## Requirements

- Go 1.25 or newer
- PostgreSQL 14 or newer
- A UAZAPI instance

Docker Compose can run PostgreSQL locally.

## Local setup

```sh
cp .env.example .env
docker compose up -d postgres
set -a; . ./.env; set +a
go run ./cmd/contexta migrate
go run ./cmd/contexta serve
```

Generate independent random values containing at least 32 characters for `API_BEARER_TOKEN` and `UAZAPI_WEBHOOK_SECRET` before starting the server.

To run PostgreSQL, migrations, and the backend together in containers, fill `.env` and run:

```sh
docker compose --profile backend up --build
```

The Compose profile publishes the backend at `http://localhost:8082` by default.

Configure UAZAPI after the public HTTPS endpoint is available:

```sh
go run ./cmd/contexta uazapi-status
go run ./cmd/contexta uazapi-configure-webhook
```

`UAZAPI_WEBHOOK_PUBLIC_URL` is the URL without the secret, for example `https://context.example.com/webhooks/uazapi`. The configuration command appends the secret.

UAZAPI 2.1.1 does not document a webhook signature or custom authorization header. Configure the reverse proxy to redact the webhook path from access logs, apply rate limiting, and rotate `UAZAPI_WEBHOOK_SECRET` if the callback URL may have been exposed.

## Audio transcription

Contexta can transcribe new WhatsApp audio messages asynchronously with Groq. The webhook stores the message and enqueues a durable PostgreSQL job; a background worker downloads decrypted OGG media through UAZAPI and uploads it directly to Groq without creating a public media URL or retaining the audio.

Enable transcription with:

```text
TRANSCRIPTION_ENABLED=true
GROQ_API_KEY=gsk_...
GROQ_TRANSCRIPTION_MODEL=whisper-large-v3-turbo
GROQ_TRANSCRIPTION_LANGUAGE=pt
```

The supported models are `whisper-large-v3-turbo` and `whisper-large-v3`. Failed jobs use bounded retries, survive application restarts, and never block webhook acknowledgement. Only messages received after this feature is deployed are enqueued. Transcripts are searchable and available through REST and MCP responses.

Conversation names are reconciled from UAZAPI every six hours. Direct chats prefer the saved contact name, WhatsApp push name, and phone number in that order; internal `@lid` identifiers are never used as display titles.

## Email accounts

Contexta can connect IMAP/SMTP mailboxes. Mail is read live from the IMAP server and is not stored in PostgreSQL; only account settings are persisted. Passwords are encrypted at rest with AES-256-GCM using `EMAIL_CREDENTIALS_KEY`:

```sh
openssl rand -base64 32
```

Without the key, email endpoints respond `503` and existing accounts cannot be used. Losing or rotating the key makes stored passwords unreadable; re-enter each account password after changing it.

Register an account through the REST API, then verify connectivity:

```sh
curl -X POST http://localhost:8080/api/v1/email-accounts \
  -H "Authorization: Bearer $API_BEARER_TOKEN" -H "Content-Type: application/json" \
  -d '{"name":"Work","address":"me@company.com","username":"me@company.com","password":"...",
       "imap_host":"mail.company.com","imap_port":993,"smtp_host":"mail.company.com","smtp_port":465}'
curl -X POST http://localhost:8080/api/v1/email-accounts/{id}/test -H "Authorization: Bearer $API_BEARER_TOKEN"
```

TLS is on by default: IMAP port 143 and SMTP port 587 use STARTTLS, other ports use implicit TLS. `save_sent_copy` files sent mail in the Sent folder via IMAP; it defaults to `false` for Gmail and Microsoft 365, which already do this, and `true` elsewhere. Each IMAP/SMTP operation times out after 25 seconds; `download_attachment` gets 2 minutes.

`send_email` accepts attachments as a filename, optional MIME content type, and Base64-encoded content. The combined decoded attachment size is limited to 10 MiB; file paths on the Contexta host are never accepted.

`get_email` never marks messages as read; agents call `mark_email_read` explicitly. It downloads only the text parts and lists attachments with a `part_id`; `download_attachment` (read-only) returns one attachment's bytes as Base64, up to 10 MiB. `delete_email` moves mail to the Trash folder. When the message is already in Trash, or the account has no Trash folder, it permanently expunges only that message and refuses when the server lacks UIDPLUS.

## Pushover

Configure the global Pushover application token and recipient user/group key through the admin UI or authenticated REST API. Both are encrypted at rest with `EMAIL_CREDENTIALS_KEY` and are never returned by the API or MCP. The MCP `send_pushover_notification` tool and the web UI send a title, message, priority (`-2` through `2`), optional URL, and optional `sound` (a sound id; empty keeps the recipient's default tone). `GET /api/v1/integrations/pushover/sounds` and the MCP `list_pushover_sounds` tool list the built-in and custom sounds available to the configured application. Emergency priority `2` accepts optional `retry` (seconds, minimum 30, default 60) and `expire` (seconds, at most 10800 and not less than `retry`, default 3600) and returns the Pushover `receipt`; `retry`/`expire` are rejected for other priorities. Contexta does not poll receipts.

## Trello

Contexta can receive one Trello board through a signed webhook and mirror its cards into local tasks. Configure `TRELLO_WEBHOOK_PUBLIC_URL` and a separate random `TRELLO_WEBHOOK_SECRET` (at least 32 characters), then `PATCH /api/v1/integrations/trello` with the Trello API key, application secret, token, board ID, and a map of list IDs to Contexta task statuses. Credentials are encrypted at rest with `EMAIL_CREDENTIALS_KEY` and never returned by the API.

Only mapped lists are imported. A card update creates or updates its linked task; events are idempotent and older events cannot overwrite newer state. Archived cards are marked `cancelled`; no local task is deleted. Trello verifies the callback with `HEAD /webhooks/trello/{secret}` and Contexta verifies each POST using `X-Trello-Webhook`.

### Reminders and scheduled notifications

- **One-off reminders** (`/api/v1/reminders`, MCP `create_reminder`) send a Pushover notification at `send_at`. `send_at` is RFC3339 with offset or a local `YYYY-MM-DDTHH:MM` interpreted in `timezone` (default `America/Sao_Paulo`). Each reminder has a `message` (required, up to 1024 characters), optional `title`, `priority` (`-2` through `2`; emergency uses the default retry/expire), and `sound`. The worker checks for due reminders every minute. A failed delivery is retried on the next ticks up to 3 attempts, then the reminder is marked `failed` with `last_error`. Only `pending` reminders can be changed; deleting a pending reminder cancels it.
- **Recurring notifications**: a task schedule with `notify=true` also sends a Pushover notification each time it creates a task, using the schedule title as title and its description (or title) as message, with `notify_priority` and `notify_sound`. A failed notification is logged and does not prevent the task.
- Both require the Pushover integration to be configured and enabled at delivery time. A notification is sent before its run commits, so a crash in between can resend it on the next tick, but replicas never double-send.

## Sending WhatsApp messages (MCP)

Three MCP tools send through UAZAPI. There are no REST routes for them.

- `send_whatsapp` (`POST /send/text`): `recipient`, `text` and optional `mentions`.
- `send_whatsapp_media` (`POST /send/media`): `recipient`, `type` (`document` for any file format, `image`, `video`, `audio`), either `url` or `content` (Base64), optional `doc_name` (documents only), `caption` (not for audio) and `mentions`.
- `send_whatsapp_pix` (`POST /send/pix-button`): WhatsApp's native PIX button. `recipient`, `pix_type` (`CPF`, `CNPJ`, `PHONE`, `EMAIL`, `EVP`), `pix_key` and optional `pix_name`.

Rules shared by all three:

- `recipient`: a phone number in international format (`+`, spaces, `-`, `.` and parentheses are stripped; 8 to 15 digits), a `<digits>@s.whatsapp.net` JID, or a group JID ending in `@g.us` (digits, or the legacy `<creator>-<timestamp>` form). Find groups with `find_conversations`. `@lid`, channels (`@newsletter`), `@broadcast` and any other suffix are rejected.
- `text` and `caption`: at most 4096 characters, sent byte-for-byte. Content containing `{{` is rejected because UAZAPI would expand `{{placeholders}}` and deliver something other than what was approved.
- `mentions`: only when the recipient is a group. Either phone numbers (normalized like `recipient`) or exactly `["all"]` to tag every member. Include `@<number>` in the text for the tag to render highlighted.
- `url` or `content`: exactly one. `url` is a public `http(s)` link that UAZAPI downloads itself. `content` is Base64 file bytes (a `data:` URL is accepted); decoded size is limited to 10 MiB. Local paths are not supported. The MIME type is sent explicitly from the `doc_name` or URL extension (common office formats included), so UAZAPI does not depend on the remote server's `Content-Type`; without a known extension UAZAPI detects it.
- A failed send returns `whatsapp send failed: <detail>`, with UAZAPI's status and error body (one line, up to 300 characters) or the transport error without the instance URL.
- `pix_key` is validated and normalized before sending: CPF (11 digits, check digits), CNPJ (14 characters, numeric or the 2026 alphanumeric format, check digits), PHONE (Brazilian, sent as `+55...`), EMAIL (plain address), EVP (UUID, lowercased). The tool returns the normalized `pix_key`.

The tools are annotated as destructive and their descriptions require the user's explicit approval of the recipient and the exact content before every call; any change requires approval again. Every attempt is recorded in activity (`GET /api/v1/activity`, category `mcp`, operation `send_whatsapp`, `send_whatsapp_media` or `send_whatsapp_pix`, entity type `whatsapp_message`) with outcome `sent`, `failed` or `rejected` and metadata holding `recipient_jid`, the exact content (`text`, `mentions`, `url`, `doc_name`, `content_bytes`, `content_sha256`, `pix_type`, `pix_key`, `normalized_pix_key`, `pix_name` as applicable), `message_id`, `status` and any `error`. Base64 file bytes and the UAZAPI token are never recorded.

## Downloading WhatsApp media

`GET /api/v1/messages/{id}/media` and the read-only MCP tool `download_whatsapp_media` fetch the file of a stored message (image, document, video, sticker, audio) from UAZAPI on demand; nothing is stored in Contexta, so media UAZAPI no longer holds cannot be downloaded. The REST route streams the file (up to 25 MiB; images inline, everything else as an attachment). The MCP tool takes the Contexta `message_id` and returns `mime_type`, `file_name`, `size` and Base64 `content`, up to 10 MiB.

## Companies

Companies group tasks, recurring schedules, WhatsApp contacts, conversations, and memories. A company has a unique name (case-insensitive), free-text notes, standing `rules`, and `links` (`[{label,url}]`, http/https only). Each task, schedule, contact, conversation, and memory links to at most one company through `company_id`.

- `GET /api/v1/tasks?company_id=`, `GET /api/v1/contacts?company_id=`, `GET /api/v1/conversations?company_id=`, `GET /api/v1/memories?company_id=`, and `GET /api/v1/task-schedules?company_id=` list what is linked to a company. `list_tasks` also accepts `company` as a name substring.
- MCP `get_company` returns a dossier: cadastro plus contacts, conversations, open tasks, schedules, and up to 20 memories.
- MCP `get_conversation` includes `company_rules` when the conversation is linked to a company, or, for an unlinked direct chat, when its contact is. The agent sees the standing rules while handling it.
- A task created with a `contact_id` and no `company_id` inherits the contact's company.
- Deleting a company keeps its tasks, schedules, contacts, conversations, and memories, which lose the link.
- Migration `013` converted the previous free-text `company` field of tasks and schedules into companies, merging names that differ only by case or surrounding whitespace. Migration `018` added rules, links, and `company_id` on memories and conversations.

## Recurring tasks

The task scheduler turns cron schedules into tasks. A background worker ticks every 5 minutes on the wall clock (`:00`, `:05`, `:10`…) and once at startup; each enabled schedule whose `next_run_at` has passed creates one `pending` task from its template (`title`, `description`, `company_id`, `conversation_id`, `contact_id`, and an optional `due_in_minutes` offset). Created tasks carry `schedule_id`, and `list_tasks` / `GET /api/v1/tasks?schedule_id=` filter by it.

- `cron` is a standard 5-field expression (`0 9 * * 1-5`) or a descriptor (`@daily`, `@weekly`, `@monthly`). Expressions that fire more often than every 5 minutes are rejected; minutes off the 5-minute grid run on the next tick.
- `timezone` is an IANA name and defaults to `America/Sao_Paulo`.
- Runs missed while the server was down are collapsed into a single task on the next tick; there is no backfill.
- `skip_if_open=true` skips an occurrence while the task created by the previous run is still open.
- Each schedule is claimed with `FOR UPDATE SKIP LOCKED`, so multiple replicas never create duplicates. Set `SCHEDULER_ENABLED=false` to stop the worker on a replica.
- Deleting a schedule keeps the tasks it already created.
- `notify=true` also sends a Pushover notification on each run; see [Reminders and scheduled notifications](#reminders-and-scheduled-notifications).

## Bulk actions

Bulk endpoints take a JSON body with `ids` (1 to 100 IDs; duplicates are merged and IDs that no longer exist are ignored) and return `count`, the number of rows touched. Each call runs in one transaction.

| Endpoint | Body | MCP tool |
|----------|------|----------|
| `POST /api/v1/tasks/bulk-delete` | `ids`, `delete_memories` | `delete_tasks` |
| `POST /api/v1/tasks/bulk-update` | `ids`, `status`, `delete_memories` | `update_tasks_status` |
| `POST /api/v1/memories/bulk-delete` | `ids` | `delete_memories` |
| `POST /api/v1/task-schedules/bulk-delete` | `ids` | `delete_task_schedules` |
| `POST /api/v1/task-schedules/bulk-update` | `ids`, `enabled` | `set_task_schedules_enabled` |
| `POST /api/v1/companies/bulk-delete` | `ids` | `delete_companies` |
| `POST /api/v1/denylist/bulk-delete` | `ids` | `remove_denylist_entries` |
| `POST /api/v1/conversations/bulk-delete` | `ids` | — |

- Task status changes follow `update_task`: moving a task to `done` sets `due_at` to now, and `delete_memories=true` requires `done` or `cancelled`. With `delete_memories`, memories linked only to tasks in the batch are deleted; the response lists them in `deleted_memory_ids` and the ones kept because a task outside the batch links them in `kept_memory_ids`.
- Resuming a schedule computes a fresh `next_run_at`; pausing clears it.
- Conversations have no MCP bulk tool, as agents cannot delete conversations.

## Endpoints

Health checks:

```text
GET /health/live
GET /health/ready
```

UAZAPI callback:

```text
POST /webhooks/uazapi/{secret}
```

REST API, protected by `Authorization: Bearer $API_BEARER_TOKEN`:

```text
GET /api/v1/contacts
GET /api/v1/contacts/{id}
GET /api/v1/conversations
GET /api/v1/conversations/{id}
GET /api/v1/conversations/{id}/messages
GET /api/v1/messages
GET /api/v1/messages/unread
POST /api/v1/messages/acknowledge
GET /api/v1/messages/{id}
GET /api/v1/messages/{id}/around
GET /api/v1/messages/{id}/media
GET /api/v1/dashboard
GET /api/v1/integrations/uazapi
POST /api/v1/integrations/uazapi/configure-webhook
GET /api/v1/integrations/pushover
GET /api/v1/integrations/pushover/sounds
PATCH /api/v1/integrations/pushover
POST /api/v1/integrations/pushover/send
GET /api/v1/integrations/trello
PATCH /api/v1/integrations/trello
GET /api/v1/companies
POST /api/v1/companies
POST /api/v1/companies/bulk-delete
GET /api/v1/companies/{id}
PATCH /api/v1/companies/{id}
DELETE /api/v1/companies/{id}
POST /api/v1/companies/{id}/contacts
DELETE /api/v1/companies/{id}/contacts/{contact_id}
POST /api/v1/companies/{id}/conversations
DELETE /api/v1/companies/{id}/conversations/{conversation_id}
GET /api/v1/email-accounts
POST /api/v1/email-accounts
GET /api/v1/email-accounts/{id}
PATCH /api/v1/email-accounts/{id}
DELETE /api/v1/email-accounts/{id}
POST /api/v1/email-accounts/{id}/test
GET /api/v1/task-schedules
POST /api/v1/task-schedules
POST /api/v1/task-schedules/bulk-delete
POST /api/v1/task-schedules/bulk-update
GET /api/v1/task-schedules/{id}
PATCH /api/v1/task-schedules/{id}
DELETE /api/v1/task-schedules/{id}
GET /api/v1/reminders
POST /api/v1/reminders
GET /api/v1/reminders/{id}
PATCH /api/v1/reminders/{id}
DELETE /api/v1/reminders/{id}
GET /api/v1/mcp/status
GET /api/v1/activity
GET /api/v1/android/update
GET /api/v1/android/apk
```

Common message filters are `query`, `from`, `to`, `contact_id`, `conversation_id`, `direction`, `type`, `consumer_id`, `read_state`, `limit`, and `cursor`. Dates accept RFC3339 or `YYYY-MM-DD` in UTC.

The Streamable HTTP MCP endpoint is:

```text
POST /mcp
Authorization: Bearer <MCP key>
```

MCP keys are created in the admin panel (MCP page) or via `POST /api/v1/mcp/keys`. Each key has a name, an optional expiry, and an access level: `read` (every read-only tool), `write` (every tool), or `custom` (a chosen tool list). The secret is shown only once; the server stores its SHA-256 hash. A key only sees and can call the tools in its scope.

Available tools:

```text
search_messages
list_unread_messages
acknowledge_messages
acknowledge_messages_bulk
count_unread
find_conversations
get_conversation
get_messages
get_messages_around
download_whatsapp_media
list_contacts
get_contact
list_companies
get_company
create_company
update_company
delete_company
delete_companies
attach_contact_to_company
detach_contact_from_company
attach_conversation_to_company
detach_conversation_from_company
list_task_schedules
get_task_schedule
create_task_schedule
update_task_schedule
delete_task_schedule
delete_task_schedules
set_task_schedules_enabled
delete_tasks
update_tasks_status
delete_memories
remove_denylist_entries
```

Email and Pushover tools, registered when the email and Pushover services are available:

```text
list_email_accounts
list_mailboxes
search_emails
get_email
download_attachment
mark_email_read
set_email_flags
move_email
delete_email
send_email
send_pushover_notification
list_pushover_sounds
list_reminders
get_reminder
create_reminder
update_reminder
delete_reminder
```

Message read state is tracked independently for each agent `consumer_id`. Use `list_unread_messages` to fetch pending work without changing state, then call `acknowledge_messages` only after processing succeeds. `search_messages` accepts optional `consumer_id` and `read_state` (`all`, `read`, or `unread`) filters. Existing search and conversation tools always remain available for historical access.

To drain the queue, call `list_unread_messages` without `cursor`, acknowledge the returned IDs, and call it again without `cursor`: acknowledged messages leave the queue, so the first page always holds the next pending messages. `next_cursor` is only needed to browse further without acknowledging. `acknowledge_messages` accepts up to 100 IDs and reports `not_acknowledged` for IDs that were unknown or still awaiting transcription.

For large backlogs, `count_unread` returns the unread total grouped by month (`timezone` defaults to `America/Sao_Paulo`), and `acknowledge_messages_bulk` marks every unread message matching `before` (required, exclusive), `after`, `conversation_id`, `contact_id`, and `direction` (`incoming`, `outgoing`, or `all`) in one server-side statement. Run it with `dry_run: true` first; filters covering more than 5,000 unread messages require `confirm: true`.

All existing messages start unread for a new consumer. Audio messages with an active transcription job are held out of the unread queue until transcription completes or permanently fails. Acknowledgement only writes local read receipts; it never modifies or sends WhatsApp messages.

## Android updates

Optional. Set `ANDROID_DIST_DIR` to a directory containing `latest.json` and `app.apk` (the APK is built in the [contexta-android](https://github.com/leofelipet/contexta-android) GitHub Actions workflow, then copied here). The two routes above require the API bearer token. Missing files return 404; the server never embeds an APK.

`latest.json`:

```json
{ "version_code": 2, "version_name": "1.0.1", "notes": "optional" }
```

`version_code` must match the Android `versionCode` of `app.apk`. The handler reads the files on each request.

## Webhook fixtures

UAZAPI 2.1.1 does not document complete `messages`, `history`, and `messages_update` webhook payloads. Set `UAZAPI_CAPTURE_DIR=.contexta-captures` temporarily to capture real payload structures. Captures are written with mode `0600`, credential-like fields are redacted, and the directory is ignored by Git.

Captured files still contain private conversation data. Keep capture mode disabled during normal operation and delete files after producing sanitized synthetic fixtures.

## Security

- REST and MCP use separate Bearer tokens.
- The webhook secret is never emitted by the route logger.
- Logs do not include message bodies or authentication headers.
- UAZAPI credentials and application tokens only come from environment variables.
- Groq API keys, UAZAPI media keys, signed media URLs, audio bytes, and transcript contents are never logged.
- Downloaded audio is size-limited, kept in memory only for processing, and is not persisted by Contexta.
- MCP WhatsApp data is read-only except for `send_whatsapp`, `send_whatsapp_media` and `send_whatsapp_pix`, which are destructive and send one approved message to one contact or group. Read receipts are local and per-agent and never alter WhatsApp content.
- Email passwords are encrypted at rest, never returned by the API or MCP, and never logged. `send_email` and `delete_email` are annotated as destructive so MCP clients can require confirmation.
- Pushover credentials are encrypted at rest, never returned by the API or MCP, and never logged. `send_pushover_notification` is destructive so MCP clients can require confirmation.
- Operational activity excludes message bodies, payloads, authentication headers, and secrets, except that the WhatsApp send tools record the exact content they sent or attempted as an audit trail.

Run checks with:

```sh
go test ./...
go test -race ./...
go vet ./...
```
