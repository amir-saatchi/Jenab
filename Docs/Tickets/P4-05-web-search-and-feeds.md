# P4-05 — Web search and feeds
**Type:** Feature
**Status:** Done
**Gate:** 4 (Phase 4)
**Needs:** –
**Requirements:** R-64, R-65

## Goal
The agent can search the web through the user's provider and read keyless sources and feeds. The same code serves the pipeline steps later (P4-06). See SPEC 6.5, 8.1 and SPIKE-020.

## Scope
- **Tools:** `web_search(query, limit, freshness, source)` and `read_feed(url, match)` (8.1). Both join the *Web* group and the `web-research` skill (8.9).
- **Sources:**
  - `web` goes through the user's provider, only if they set one up: Tavily with their key, or the URL of a SearXNG instance they run.
  - `wikipedia` uses MediaWiki search, with the wiki picked from the query's language. It has no dates, so `freshness` is ignored with a warning.
  - `hn` uses Hacker News through Algolia's `search_by_date`.
  - `news` (GDELT) is later (R-66). It is refused with a message that says so.
- **Feeds:** RSS and Atom. `match` keeps items whose title or summary has one of the keywords, ignoring case; `since` defaults to 7 days and `limit` to 50; newest first, each with its feed.
  - Parse with `encoding/xml` if that covers SPIKE-020's feeds. A feed library is a new dependency: ask Main-Session first.
- **Rules for every source:** a User-Agent with the app name, version and project URL, and never scraping of search result pages (6.5).
- **Network:** every request follows 6.7. A feed's host asks for approval like any literal host, and private addresses ask, as `fetch_page` does (TASK-036, TASK-041).
- **No key needed, nothing blocks (decided 2026-12-19, SPEC 6.5):** most users have no search key, so a provider is optional and never asked for.
  - Without a provider, `web` is left out of `web_search`'s `source` enum and its description, which names only the keyless sources and says nothing about keys or providers. The tool's schema and text are built from whether a provider is set up, the same way for every model (1).
  - A call that names `web` anyway gets an ordinary tool error listing the sources that work. It never tells the model to ask the user for a key, and no card asks for one.
  - **General web search without a key** goes through the user's browser with desktop control (8.10), when its Settings switch is on. Update the `desktop` and `web-research` skills: for a general search with no provider, ask for a browser window (`desktop_start` with `chrome` or the user's browser, saying why), open a search page and read the results, stopping at a CAPTCHA or consent wall. With the switch off, use the keyless sources, feeds and `fetch_page` on sites the model knows, and don't nag the user to turn things on.
  - Pipelines can't use a browser: `source: web` there still needs a provider (P4-06).
- **Settings:** an optional *Search* section where a user who has a key picks Tavily (key into the keychain as `jenab:provider:<id>`) or SearXNG (a URL), tests it, and removes it.
- **Results:** untrusted content, marked as such; long results become a ref with a preview, as `fetch_page` does.

## Done when
- Each source has tests against local test servers, with recorded answers for Tavily, SearXNG, MediaWiki, Algolia and three feeds (RSS 2.0, Atom, and one with a BOM and a declared charset). No live third-party page is used in tests.
- No key ever appears in a URL, a log or a result.
- A model check on the reference model: "find this week's news about X from these two feeds" calls `read_feed` and answers from the items.
- Model checks with no provider set up: a general question that needs the web never makes the model ask for a search key or call `source: web`. With the desktop switch off it uses keyless sources or `fetch_page`. With it on, scenario hooks fake the desktop tools: it asks for a browser window and searches there.
- Docs: the report lists what was measured. Main-Session updates SPEC 6.5 and 8.1 if anything changed.

## Result
Done on 2026-12-22. Report: [P4-05-report](reports/P4-05-report.md).

- **Tools:** `web_search` (Wikipedia, Hacker News, and Tavily or SearXNG once the user sets one up) and `read_feed` (RSS 2.0, RSS 1.0, Atom). Without a provider, nothing the model reads mentions `web`, keys or providers. Adding or removing one changes the tool at the next turn, with a cut.
- **Added to the plan:** `lang` for Wikipedia, and `since` and `limit` for `read_feed` (SPEC 8.1). `encoding/xml` covers the feeds, so there is no new dependency.
- **Settings → Search:** test, save and remove a provider. The key is stored in the keychain only.
- **Skills:** a new `web-research` skill, and the `desktop` skill's part on general web search in the user's browser.
- **Model checks** (gemini-3.5-flash-lite, every web and desktop tool faked): 98 requests. Two feeds 3/3; no provider and no desktop tools 3/3; no provider with desktop tools 1/3, where both failures came from the fake browser, and 3/3 once it was fixed. No run asked for a key or tried `web`.
- **Review:** three rounds, all findings fixed. The second found ordinary feeds with unclosed `<br>` refused, and the third a 50 KB hostile feed that took 9 s, growing with the square of its size.
- **Open:** a SearXNG on this computer or the local network is blocked in pipelines, scheduled runs and subagents unless its host is in the project's private-network exceptions (P4-06). The parser is tested on made-up feeds, since SPIKE-020's own files aren't in the repo. No live browser search was run.
