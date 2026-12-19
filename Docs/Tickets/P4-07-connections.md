# P4-07 — API connections
**Type:** Feature
**Status:** Open
**Gate:** 4 (Phase 4)
**Needs:** P4-06
**Requirements:** R-60, R-61

## Goal
The user can save an API with their key once. After that, chats and pipelines use it by name and never see the key (SPEC 6.7, 6.9).

## Scope
- **Format:** a connection's fields as 6.9 lists them, stored in `registry.db`'s `connections` table, which exists already. The key is kept in the keychain as `jenab:conn:<id>` (6.7, `internal/secret`).
- **Making one:** the agent calls `connect_api` with the fields, and the chat shows a form with the title, the host, where the key goes and a key field.
  - The user pastes the key and confirms in an approval card (8.8). The key goes straight to the keychain and never passes through the LLM, the chat, the log or the change log.
  - The same confirmation approves the host for the project.
  - The agent then tests it with one `call_api`.
- **Use:**
  - `call_api(connection, path, query)` in chat stores the response as a ref with a preview, as `fetch_page` does.
  - `api.get` in pipelines works like `http.get`.
  - Paths start with `/` and stay on the connection's host; a full URL or `//` fails validation.
  - A redirect to another host drops the key.
  - `rate_limit` makes requests wait for a free slot.
- **Errors:** a 401 or 403 becomes "OpenWeather rejected the key", with a button to enter it again. A 429 waits and retries once, respecting `Retry-After`.
- **Settings → Connections:** list, test, change the key, and remove. A pipeline that uses a removed connection fails validation with a hint. The project card lists connections (3.2).
- **Redaction:** the key's value is redacted everywhere through P4-03's seam, including a key echoed back in a response body.
- **Keychain in the background:** a scheduled run reads the key with the screen locked and the window hidden, with no prompt (SPIKE-006).

## Done when
- Tests against a local server for both auth placements (`header` with a prefix, and `query`), a path that tries to leave the host, a redirect that would carry the key, 401 with the re-enter flow, 429 with `Retry-After`, and `rate_limit`.
- A test fails if the key reaches a log, a ref, a run preview, a change-log entry or anything sent to a provider.
- Tests use a scratch keychain service name, never the user's real `jenab` entries. They clean up after themselves and never use `cmdkey`.
