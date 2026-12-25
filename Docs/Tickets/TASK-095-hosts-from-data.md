# TASK-095 — One card for a pipeline that takes its websites from data
**Type:** Task
**Status:** Done
**Gate:** 4
**Needs:** P4-06, P4-09, TASK-093

## Goal
A pipeline may request a URL whose host comes from data: a search result, a feed's link, a table row, or pieces an expression joins. Such a host gets no card at any approval level, and the request can carry project data (6.7, 6.8). Since P4-09 the agent can run such a pipeline at once, so a harmful web page could steer it into sending project data to a website the user never saw. The user decided on 2026-12-25: one card for the pipeline, not one per website.

## Scope
1. **The card** asks once per pipeline, for example "This pipeline opens websites it finds in its data. Allow it?", with what it can send and that it holds for later runs too. *Allow for this project* or *Deny*.
2. **When:** `save_pipeline`, `dry_run` and `run_pipeline` of a pipeline with a URL whose host isn't known from its text. Scheduled runs never ask, so the save covers them.
3. **Again** only when the agent changed that pipeline's text since the approval and the turn has read outside data (8.8's marks). A dry run or save under an approved ID with another text counts as such a change.
4. **Levels:** as for a new host. Strict and Standard ask; Auto approves by itself unless the turn has read outside data.
5. **No card** when every host the URL can have is written out in the pipeline, as a `for_each` over a written-out list: those hosts have their own approval.
6. **One card per call:** new written-out hosts and this question come together. The answer counts for both, with a record for each.
7. **Taken back:** a later *Deny* or *revoke* stops the pipeline's runs before the first step, scheduled ones too, with an error that says why.
8. **Pipelines saved before this rule** keep running on schedule and by hand. The agent's next save, dry run or run of one asks.
9. Every other way a pipeline's text gets into the project (a migration, an app over MCP) follows the rule its written-out hosts follow there.

## Done when
- Tests for each point, at each level, with and without outside data in the turn.
- A pipeline with only written-out hosts asks exactly what it asked before.
- A test that shows the attack: a turn that read a web page runs a pipeline whose host is joined from pieces, and nothing is requested before the user answers.

## Result
Done on 2026-12-25. Report: [TASK-095-report.md](reports/TASK-095-report.md).

- **The card** asks once per pipeline, on `save_pipeline`, `dry_run` and `run_pipeline`, together with new written-out hosts. The project format has step 14 for it, so an older Jenab can't open an updated project.
- **A *Deny* holds at every level**, Auto too, until the user allows the pipeline. This is stricter than for a host, which Auto approves again in a turn without outside data.
- **A message written instead of an answer** isn't recorded as a *Deny* for the pipeline, so its runs go on.
- **Migrations** can't change the text of such a pipeline in a turn that has read outside data, unless that text was approved.

Open:
- **Point 7's "revoke" isn't met:** the app has no list of approvals, for hosts either. Only a *Deny* on a later card takes one back.
- Outside data from an earlier turn counts as trusted after the user's next message, as for every card (8.8).
- An export without approvals makes a denied pipeline count as never asked: for the import ticket.
- Nobody has seen the card in the running app, and no live model has met a *Deny*.
