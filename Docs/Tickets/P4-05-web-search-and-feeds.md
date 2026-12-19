# P4-05 — Web search and feeds
**Type:** Feature
**Status:** Open
**Gate:** 4 (Phase 4)
**Needs:** –
**Requirements:** R-64, R-65

## Goal
The agent can search the web through the user's provider and read keyless sources and feeds. The same code serves the pipeline steps later (P4-06). See SPEC 6.5, 8.1 and SPIKE-020.

## Scope
- **Tools:** `web_search(query, limit, freshness, source)` and `read_feed(url, match)` (8.1). Both join the *Web* group and the `web-research` skill (8.9).
- **Sources:**
  - `web` goes through the user's provider: Tavily with their key, or the URL of a SearXNG instance they run. With none set up, the result is "no search provider set up", and the chat shows where to add one.
  - `wikipedia` uses MediaWiki search, with the wiki picked from the query's language. It has no dates, so `freshness` is ignored with a warning.
  - `hn` uses Hacker News through Algolia's `search_by_date`.
  - `news` (GDELT) is later (R-66). It is refused with a message that says so.
- **Feeds:** RSS and Atom. `match` keeps items whose title or summary has one of the keywords, ignoring case; `since` defaults to 7 days and `limit` to 50; newest first, each with its feed.
  - Parse with `encoding/xml` if that covers SPIKE-020's feeds. A feed library is a new dependency: ask Main-Session first.
- **Rules for every source:** a User-Agent with the app name, version and project URL, and never scraping of search result pages (6.5).
- **Network:** every request follows 6.7. A feed's host asks for approval like any literal host, and private addresses ask, as `fetch_page` does (TASK-036, TASK-041).
- **Settings:** a *Search* section where the user picks Tavily (key into the keychain as `jenab:provider:<id>`) or SearXNG (a URL), tests it, and removes it. The first web search with none set up shows a card that leads there (3.9).
- **Results:** untrusted content, marked as such; long results become a ref with a preview, as `fetch_page` does.

## Done when
- Each source has tests against local test servers, with recorded answers for Tavily, SearXNG, MediaWiki, Algolia and three feeds (RSS 2.0, Atom, and one with a BOM and a declared charset). No live third-party page is used in tests.
- No key ever appears in a URL, a log or a result.
- A model check on the reference model: "find this week's news about X from these two feeds" calls `read_feed` and answers from the items.
- Docs: the report lists what was measured. Main-Session updates SPEC 6.5 and 8.1 if anything changed.
