# TASK-096 report: addresses with a zone, and other ranges

## What was broken
The behaviour the ticket describes is real (Windows, Go 1.27.3). Reproduced with tests first:

- **A whole fetch got through.** `web.Client` with no exception and no question fetched `http://[::%251]:<port>/text` from a listener on `127.0.0.1`, with the real dialer. The ticket had not run this.
- **A redirect** from a public host to such an address was followed.
- **A pipeline step** whose URL comes from data tried to connect to `[::%1]`, directly and after a redirect.
- **No private card:** `Client.Private` was false and the fetch asked nothing.
- `CheckURL` accepted every zoned form. `blocked` let through the zoned forms of unspecified, NAT64, 6to4 and IPv4-compatible addresses.
- `blocked` also didn't know some ranges that aren't public, with or without a zone. They are closed here too (below).

## What changed
- `internal/webcheck/webcheck.go`: `CheckURL` refuses a host with a `%`. It looks at the host as the URL has it, since `Host` drops the zone of an IPv4-mapped address.
- `internal/web/fetch.go`:
  - `target` brings an address into one form: IPv4-mapped as IPv4, without a zone. The check, the question and the connection all use it.
  - `blocked` now covers site-local `fec0::/10`, `240.0.0.0/4` with `255.255.255.255`, and `192.0.0.0/24`.
  - `carried` now finds the IPv4 addresses in IPv4-translated (`::ffff:0:0:0/96`), Teredo and ISATAP addresses. `blocked` and `onThisComputer` judge them as they do for NAT64.

## Decisions
- **Any `%` in a host is refused**, not only a zone that parses. No valid name has one, and `http://127.0.0.1%251/` went to the resolver as a name.
- **No zone is kept for a connection.** Go's own resolver gives none: `LookupNetIP` goes through `net.IP`, which has no zone (read in Go's source). URLs with one are refused. So only another resolver could give a zone, and the app uses none.
- **Teredo: the carried addresses are judged, the prefix isn't refused.** Both the server's and the client's address count. This is the rule for every other address that carries an IPv4 one, so a public one stays public and the question's "this computer" or "your local network" is true. Refusing the prefix would ask about a public peer as if it were on the local network. Only `2001::/32` is Teredo; the rest of `2001::/16` is untouched.
- **ISATAP** is told by the second half of the address (`0:5efe` or `200:5efe`), under any prefix, 6to4 and Teredo included.
- **`192.0.0.0/24` is held back whole.** Its normal uses are a device's or provider's own side of a tunnel (464XLAT, DS-Lite), NAT64 discovery and two anycast service addresses. None is a web site's address.
- **`198.18.0.0/15` stays allowed.** VPN and proxy apps with "fake IP" DNS give every public name an address there, so holding it back would cut their users off from the web. A comment says so and test rows keep it.
- **The question's text fits.** The new ranges are never public addresses, so "your local network" is right, and an address that carries a loopback one says "this computer". The text didn't change.
- **SearXNG in Settings needed no change.** An earlier version of this report said the form saves an address with a zone. It doesn't: saving runs a test search first, which is refused with the reason, and nothing is saved. A test now holds this.

## Tests
New: `TestCheckURLZones`, `TestFetchZonesBlocked` (first URL and redirect, shared and own client, no connection, no question), `TestDialZones` (zones from a resolver, with a question and with an exception), `TestOnThisComputer`. New rows in the address table, `TestParseHost`, `TestClientPrivate`, `TestPrivateName`, `TestHostOf`, `TestFetchPagePreflight`, `TestDataHostRedirects` and `TestSearchProviderSettings`. The address table has the neighbours of each new range, which stay public.

Seen failing before the fix, save for the rows of addresses that stay public or were blocked already, the `TestParseHost` rows (it refused zones already) and the SearXNG ones, which were added after `CheckURL` was fixed. No row that was there before the ticket changed. The tests use fake resolvers and listeners on 127.0.0.1 only.

## Looked at and found fine
- **Between check and connection:** the dialer looks a name up once and connects to the addresses it checked, never to the name. There is no proxy.
- **Other spellings:** upper case, long forms, IPv4-mapped (dotted and hex), IPv4-compatible and a trailing dot all come to one address. Go's URL parser refuses percent-encoded digits and colons in a host, and `[::1].`.
- **MCP server:** it uses a pipe or a socket file, so there is no host check to pass.
- **Provider base URLs** (read only): `isLoopback` uses `net.ParseIP`, which refuses zones. Not changed.
- **Bench update feed and the fake site:** both accept only loopback addresses.

## Open points
1. `198.18.0.0/15` stays allowed, for the reason above.
2. A saved pipeline with a zoned address written out no longer validates or runs.

## Suggested SPEC text (6.7, Private network)
> **Also held back:** site-local (`fec0::/10`), shared (`100.64.0.0/10`) and reserved addresses (`0.0.0.0/8`, `192.0.0.0/24`, `240.0.0.0/4`). An IPv6 address that carries an IPv4 one (NAT64, 6to4, IPv4-compatible, IPv4-translated, Teredo, ISATAP) is judged by that one too. `198.18.0.0/15` is allowed, since VPN and proxy apps with "fake IP" DNS give public names an address there.
>
> **Zones:** a URL whose host is an address with a zone (`http://[fe80::1%25eth0]/`) is refused, on a redirect too. The app checks, asks about and connects to an address without its zone.
