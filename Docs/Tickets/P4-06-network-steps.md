# P4-06 — Network steps and host rules in pipelines
**Type:** Feature
**Status:** Done
**Gate:** 4 (Phase 4)
**Needs:** P4-03, P4-05
**Requirements:** R-50, R-62, R-63, R-65

## Goal
Pipelines can fetch, download, search and read feeds, and the host rules keep that safe while they run unattended (SPEC 6.5, 6.7).

## Scope
- **Steps:**
  - `http.get` with `query`, `headers`, `fail_on_status` (default `true`), and a 5 MB response limit. Outputs `status`, `headers`, `body` and `json`.
  - `http.download` saves to the bucket under `key`, which may hold expressions. `max_size` defaults to 50 MB, and only the MIME types allowed in `config.yaml` are kept (6.5).
  - `html.extract` has `readable` mode (3.7) and `selector` mode, with the selector parsed by cascadia at validation.
  - `web.search` and `feed.read` share P4-05's code.
- **Host approval:**
  - Saving a pipeline lists its literal hosts. Hosts not yet approved for the project ask in one approval card (8.8), or Auto approves them when the turn hasn't read untrusted content. The pipeline is saved only if all of them are approved.
  - Approvals go in `_jenab_approvals`, as `fetch_page`'s do.
  - A host that comes from an expression (a URL from search results) is allowed, but such a request can't carry custom headers or a connection.
- **Private network:** a run can't ask, so a request that would reach a loopback, private, link-local or unique-local address is blocked unless the host is one of the project's exceptions. The check is on the resolved address and on every redirect. The error names the project setting (6.7, TASK-036).
- **Redirects:** never to a host that isn't approved. Only `http` and `https`.
- **Validation:** step 8 of SPEC 10 now checks hosts for real, and a `web.search` with `source: web` fails when no search provider is set up.

## Done when
- Tests with local servers for each step and limit: a 6 MB body, a 60 MB download, a disallowed MIME type, a bad selector refused at save, and a redirect to an unapproved host.
- A run whose host resolves to `127.0.0.1` is blocked with the setting's name, and runs once the host is an exception. DNS is faked in tests.
- Saving `daily_btc` asks once for its two feed hosts and its price host. Saving it again asks nothing.

## Result
Done on 2026-12-23. Report: [P4-06-report.md](reports/P4-06-report.md).

- **Steps:** `http.get`, `http.download`, `html.extract`, `web.search` and `feed.read`, on P4-05's request path. `api.get` and `connection` wait for P4-07.
- **Hosts:** saving a pipeline, or a form that runs one, asks for all new hosts in one card. A run checks them again before its first step and at each request. Hosts written out in expressions, defaults and lists count too.
- **Redirects** (decided by the user on 2026-12-23): strict for written-out hosts, any public host for a URL that comes from data.
- **Dependency:** `github.com/andybalholm/cascadia` v1.3.5 is now direct; it was indirect at the same version.
- **Also fixed:** `fetch_page` had no limit on the memory for written-out link addresses (P1-09); a small page could use gigabytes.
- **Review:** four rounds. The full test suite passed on the merged code.
- **Not checked:** the app itself was not run. The card for several hosts was seen in pictures from headless tests only.

Open:
- Reading hostile pages can still take minutes or much memory, in the HTML parser and the readability library: solved in [TASK-092](TASK-092-page-worker.md).
- Rows a pipeline saved from the web don't mark a turn as untrusted, so Auto may still approve a host after reading them (8.8). The user decides.
- A change between a submit's check and the run's start isn't covered.
- `downloads.allowed_mime` has no page in Settings, and one dead feed fails the whole `feed.read`.
