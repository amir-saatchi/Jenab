# TASK-096 — An IPv6 address with a zone must not pass as a public one
**Type:** Task
**Status:** Done
**Gate:** 4
**Needs:** P1-09, TASK-036, P4-06

## Goal
A code review on 2026-12-25 found that `http://[::%251]:11434/` is taken as a public address, though it reaches this computer (6.7). `CheckURL` (`internal/webcheck/webcheck.go`) accepts an address with a zone. `blocked` and `onThisComputer` (`internal/web/fetch.go`) say nothing against `::%1`, because Go's `netip` prefix and `IsUnspecified` checks are false for a zoned address.

Checked by a run on 2026-12-25, on Windows with Go 1.27.3:
- For `::%1` and `64:ff9b::7f00:1%1`, `blocked` gave "" and `onThisComputer` gave false. Without the zone both are blocked. `::1%1` and `fe80::1%1` are still blocked.
- `CheckURL` accepted `http://[::%251]:11434/x`.
- A dial to `[::%1]:<port>` connected to a listener on `127.0.0.1:<port>`.
- A whole fetch through `web.Client` was not run.

Ways in, from reading the code (not run): a pipeline step whose host comes from data, a redirect from a public site, and `fetch_page` at the Auto level, where the private card that must ask at every level never shows. TASK-095 covers the pipeline card for hosts from data. This ticket is the address check itself.

## Scope
1. **`CheckURL` refuses** a host that is an address with a zone. This covers first requests and redirects. A link-local URL with a zone is refused too.
2. **`blocked` and `onThisComputer` drop the zone** before they check. A zoned address from DNS or from a later caller is judged as the same address without a zone.
3. **The same answer everywhere:** `Client.Private`, `PrivateName` and the exceptions' host parsing (`webcheck.ParseHost`, which already refuses zones) agree with points 1 and 2.
4. **The address table** in `internal/web/fetch_test.go` gets zoned rows.

## Done when
- Tests for the zoned forms of unspecified, loopback, link-local, NAT64, 6to4 and IPv4-compatible addresses, in `blocked` and in `CheckURL`.
- A test that a redirect to a zoned address is refused.
- A test through `web.Client` that such a URL makes no connection.
- The existing address tests pass unchanged.
- No test uses real DNS or the network: web clients get a fake resolver.

## Result
Merged on 2026-12-27. Report: [TASK-096-report.md](reports/TASK-096-report.md).

- All claims held, and a whole fetch through `web.Client` reached this computer without a question.
- `CheckURL` refuses every host with a `%`. The dialer checks, asks about and connects to one form of each address, without a zone.
- Added in the review: more reserved ranges, and IPv4 addresses inside Teredo, ISATAP and IPv4-translated addresses. `198.18.0.0/15` stays allowed, since "fake IP" DNS of VPN and proxy apps uses it for public names.
- A saved pipeline with a zoned address written out no longer validates or runs.
