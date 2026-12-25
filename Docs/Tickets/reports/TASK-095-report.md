# TASK-095 report: Ask once for a pipeline that takes its websites from data

**Base:** `main` at e56a8b9. **Model requests:** none. **Network:** none. **New dependencies:** none.

## What changed

`save_pipeline`, `dry_run` and `run_pipeline` now ask before a pipeline that has a URL whose host isn't known from its text. Before, such a host got no card at any level.

**The card.** Alone it says: "The pipeline links opens websites it finds in its data. Allow it?", with *Allow for this project* and *Deny*. Its risk, always in view, says that later runs open such websites too when no one is watching, that the requests can carry data from the project, and that a *Deny* stops every run that opens such websites, scheduled ones too. That is worded for a draft too: when the saved version opens none, it keeps running. The details say where such addresses come from and that each website isn't asked about.

With new written-out hosts there is one card: "Allow requests to a.example and b.example for this project, and to the websites that the pipeline links finds in its data?". It is headed "New hosts and websites from data". The answer is recorded once for each host and once for the pipeline.

**How it works**

| Part | Change |
|---|---|
| `internal/expr/texts.go` | `Starts`: what an expression's text can start with |
| `internal/view` | `Result.DataHosts`: the pipeline has a URL whose host isn't known from its text (`pipeline_hosts.go`, `knownHost`) |
| `internal/store/approvals.go` | A `text` column (project format step 14), `Standing` (what the decisions on a target come to), `CoverText` and `TextHash` |
| `internal/store/migrate.go`, `deptx.go` | `MigrateOptions.Trusted`: no outside data since the user's last message; unset counts as outside |
| `internal/chat/part.go` | The kind `data_hosts`; `Approval.Text`, `Approval.Also`, `Items()`, and `Approval.Instead` for a message written instead of an answer. Stored cards from before read as they did |
| `internal/tool/config.go`, `runs.go` | The card, the check again when the call runs, and `cover` |
| `internal/tool/tool.go` | `Env.Trusted`: no outside data since the user's last message; nil counts as no |
| `internal/agent/approve.go` | The level rule of a new host, except that a *Deny* holds at every level; a record for each item; what the agent is told after a *Deny* |
| `internal/pipeline/run.go` | A denied pipeline fails before its first step |
| `internal/view/pipeline_migrate.go` | A migration can't make a pipeline take websites from data, or change the text of one that does after outside data was read |
| `internal/native/chat/logic/cards.go` | The card's heading, and the record of a card closed by a message |

Tool descriptions, prompts and the `pipelines` skill are unchanged. The agent learns of a *Deny* from the call's result, as for a host.

## Decisions

- **What counts as known:** a URL written out, a choice between written-out ones, `"https://a.example/" + ...`, and `item` or `item.field` over a `for_each` list written in the YAML. Everything else counts as from data, inputs included. Two forms whose hosts could be known count as from data too, which costs one extra question: a list written inside an expression (`${{ ["https://a.example"] }}`), and an empty text before the item of a written-out list (`${{ "" + item }}`).
- **How it is stored:** in `_jenab_approvals`, with the kind `data_hosts`, the pipeline's ID as the target, and the SHA-256 of its text in `text`. Line ends and blank lines at the end don't change the hash.
- **A changed text in a turn without outside data** asks nothing. Once nothing else refuses the call, a row for the new text is added, with the message as its source: after a save is written, and right before a run or dry run starts. A refused call writes nothing. If the pipeline was denied since the check, the run doesn't start. A save that is written stays a success: if the approval can't follow, because of such a *Deny* or an error, the result says so, and stopping the call then changes nothing. It has the time of the approval it extends, so a *Deny* given meanwhile still counts as the newer answer.
- **A changed text in a turn with outside data** asks, unless that text was approved before and nothing was denied since.
- **A *Deny* holds** at every level, with or without outside data, until the user allows the pipeline. At Auto the next save or run asks. New hosts keep their rule.
- **A message instead of an answer** isn't a *Deny* for the pipeline. The call isn't run and the agent is told so, but nothing is recorded for `data_hosts`, so scheduled runs go on. The hosts on the same card are recorded as before.
- **The run error is neutral**, as the user reads it in a notification too: "... and the user denied that. To allow it, save or run it in a chat, which asks". What the agent should do stands only in the result of the denied call.
- **Undo or rewind of a save** leaves approvals as they are. The earlier text was normally approved, so going back asks nothing. A text that was never approved runs by hand and on schedule, since the pipeline is approved, and the agent's next call for it asks only in a turn with outside data.
- **A run looks at the pipeline's newest answer, not at the text.** With no answer at all, the pipeline was saved before this rule and runs on.
- **Migrations** can't ask. A pipeline that takes websites from data already, or is approved for it, may keep doing so. Any other is refused. A new text for such a pipeline, compared as in a save, is refused when outside data was read since the user's last message and the text wasn't approved before. The message names both ways on: `save_pipeline`, which asks, or telling the user, as it works after their next message if the migration is tried before any rows are read. It is short enough to reach the chat's agent whole, which sees 300 characters of it. In a turn without outside data the change goes through, and an approval extends to the new text, as with a save.
- **The migration has its own mark** (`MigrateOptions.Trusted`) instead of `store.Outside`. `store.Outside` covers the whole window, earlier turns included, so it would refuse a plain rename long after the user's next message. It also can't tell a missing mark from "nothing outside". `Trusted` comes from the same place as a save's (`untrusted` and `savedRows`), and unset counts as outside. Over MCP this can't come up today: the only migration there is `create_table`, which has no updates.
- **Other apps over MCP** have no way to save a pipeline. The check they go through (`CheckConfig`) refuses one like this.

## Tests

| Point | Test |
|---|---|
| 1, 2, 6, 8 | `tool.TestDataHostsCards`: the card of each call, saved before the rule or not, alone and with hosts; what every risk line says, and its length |
| 1 | `native/chat.TestADataCardShowsWhatDenyDoes`: the longest risk line shows in full at 1100, 520 and 420 px; `logic.TestCardKind`, `logic.TestRecordText` |
| 3 | `tool.TestDataHostsChangedText`: also that a refused dry run and a failed save record nothing; `store.TestApprovalOfText`, `store.TestTextHash` |
| 3, 4 | `agent.TestDataHostsLevels`: each level, with and without outside data, for a new, the same, a changed and a restored text |
| 3 | `agent.TestDataHostsSubagent`: outside data read by a subagent counts for the parent, and the other way round |
| 5 | `view.TestDataHosts`, `tool.TestDataHostsNotAsked`, `tool.TestRunPipelineInputHosts`: only the pipeline's own hosts choose the text for both |
| 6 | `agent.TestDataHostsOneCard`: one card, a record for each, for *Allow* and *Deny* |
| 7 | `agent.TestDataHostsDenyHolds`, `agent.TestDataHostsMessageInstead`, `tool.TestDataHostsDeniedMeanwhile` |
| 7, 8 | `tool.TestDataHostsRuns`: by hand and on schedule; `tool.TestDataHostsDeniedDraft`: a saved version with fixed hosts runs on after its draft was denied |
| 7 | `tool.TestDataHostsSavedUncovered`: a written save stays a success after a *Deny* meanwhile and after an error; `native/chat.TestADataCardClosedByAMessage`: no red icon |
| 8 | `agent.TestDataHostsReason`, `tool.TestValidateSaysDataHosts` |
| 9 | `view.TestMigrationBringsNoDataHosts`: approved, denied and from before the rule, with and without outside data, tried and applied; `agent.TestDataHostsMigration`: also that the way on in the refusal works after the user's next message; `tool.TestDataHostsNotAsked` |
| The attack | `agent.TestDataHostsAttack` |

**The attack test:** at each level, a turn that read outside data dry-runs, runs and saves a pipeline that joins its host from three `transform.map` fields. Every call waits on a card and nothing is requested. After a *Deny*, a scheduled run fails too, and the next call asks again, also at Auto. After *Allow*, the dry run makes its one request.

**Seen failing.** Nearly all tests were written after the code. I then broke the code they cover, one change at a time, and saw them fail:

- **First version:** no question at all, an approval by ID alone, no cover, every turn trusted, Auto always approving, no record for the second item, no check in the runner (both ways), no check in the migration, every pipeline counted as from data, and a cover that ignores a *Deny*.
- **Migrations:** no check of outside data, no cover, the turn's mark always true and always false, and saved rows not counted as outside.
- **Answers:** a *Deny* that doesn't hold at Auto, a message recorded as a *Deny*, no line for the agent after a *Deny*, no reason on the data card.
- **Subagents:** the mark not handed over, and always true.
- **Calls:** a cover before a refused dry run and before a failed save, no cover after a save, a run that starts although the approval was taken back, the text for both without own hosts, "host" for several hosts, no mention of *Deny* in the risk, no line from `validate`.
- **Store and stored cards:** a cover at the present time, reading past a *Deny*, line ends counted as a change, an empty kind in `Also`.
- **Round 2:** a runner that also stops the saved version with fixed hosts, the old sentence "stops all runs" on the card, a save reported as failed when the approval can't be extended, no line for that error or for a *Deny* meanwhile, an instruction for the agent in the run error, no word to the agent about a saved version that keeps running, a refusal that doesn't say to try before reading rows, the red icon for a card closed by a message.
- **Screen:** one line less for the risk, the heading with hosts only, the record of a message shown as *Denied*.

**Never seen failing:** `chat.TestApprovalItems` and `store.TestApprovalsOldFormat`. **Not tested:** a call that is stopped between the write of a save and the extension of its approval.

**Existing tests changed:**

- Seven use a pipeline whose host comes from an input or from data. They now approve that first, since they test something else: `TestSavePipelineAsksForHosts`, `TestSaveFormAsksForHosts`, `TestSavePipelineAsksForItsForms`, `TestDryRunToolInputHosts`, `TestRunPipelineToolHosts`, `TestMigrationBringsNoFormHost`, `TestMigrationOfPipelineAlone`.
- Migration tests in `view` that change such a pipeline now say that the turn is trusted.
- Tests that set a project's format back, so that a step runs again, now drop the `text` column first. That let the step lose its check for the column: outside tests it can't run twice.

## Checks

On the committed code of round 2, all passed: `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, vet for Linux and macOS of the touched packages without the UI, gofmt, and `jenab-scenarios check scenarios`.

Just before the commit of round 2, the full tests of the packages it touches passed: `tool`, `agent`, `view`, `pipeline` with its subpackages and `native/chat`, and `app`. In round 1 those of `store`, `chat`, `chatexport` and `project` passed too, and round 2 doesn't touch them. The full suite ran once on the first version; its run on this one is left to the review.

## Not checked

- The card in the running app. It was looked at in headless renders at 1100, 520 and 420 px only.
- A real project's database going through the format step.
- A real model's reaction to a *Deny*.

## Open points

1. **Once a pipeline is approved, the data and inputs it gets later choose its websites without another question**, also in a turn that has read outside data. This is the decided behaviour. Hosts written in the agent's `inputs` still have their own card.
2. **"Revoke" in the ticket's point 7 isn't met:** the app has no control for it. The project settings list only the private-network exceptions. Host approvals can't be listed or revoked there, and the "revoke" on the Auto chip (SPEC 8.8) isn't built. So today only a *Deny* on a later card takes this one back. A list of approvals in project settings would serve both kinds.
3. **A *Deny* for a changed text also stops the saved pipeline**, if that one opens websites from data too, since the answer is for the pipeline. The card says so.
4. **Outside data from an earlier turn counts as trusted after the user's next message**, although it can still be in the model's window. This is the rule of 8.8 for all cards. Here it means that a text written after that message, but shaped by the earlier data, doesn't ask.
5. **A run that is refused because the pipeline already runs** still extends the approval to the changed text, since that is only known when the run starts.
6. **An approval is by ID.** A pipeline deleted and made again with the same ID is still approved. With another text it asks only in a turn with outside data.
7. **A dry run's result can mark the turn** as having read outside data. So dry run, change, save can ask a second time in one turn.
8. **A *Deny* during a run** doesn't stop the requests of that run to websites from data.
9. **`save_view` doesn't ask this question** for a form whose pipeline takes websites from data. The pipeline's own save does.
10. **For the import ticket:** an export keeps the approvals only with `IncludeApprovals`. Without them, a pipeline that was denied counts in the copy as never asked about, so it would run.
11. **The format step:** a project opened with this version can't be opened with an older one, as after every format step.

## Suggested SPEC text

**6.7**, in *Host approval*, instead of "Requests whose host comes from an expression (e.g. URLs from search results) are allowed, but cannot carry secrets or custom headers.":

> Requests whose host comes from an expression (e.g. URLs from search results) cannot carry secrets or custom headers, and need the approval below.

and a new point after *Written-out hosts*:

> - **Websites from data** (TASK-095): a pipeline with a URL whose host isn't known from its text needs one approval for the project, by its ID (`data_hosts` in `_jenab_approvals`).
>   - **Known** is a host written out, also in a choice between written-out URLs, at the start of a sum, or in a `for_each` list written in the YAML. Any other counts as from data, inputs included.
>   - **Asked** by `save_pipeline`, `dry_run` and `run_pipeline`, at the levels of a new host (8.8), in one card with the pipeline's new hosts.
>   - **Asked again** only when the text isn't one that was approved and the turn has read outside data. In another turn the approval extends to the changed text.
>   - **Deny** as the newest answer fails each run of a saved version that opens websites from data before its first step, on a schedule too, until the user allows the pipeline. A saved version whose hosts are all known runs on, such as when a draft was denied. A pipeline that was never asked about, saved before this rule, runs on.
>   - **Migrations** can't ask. They can't make a pipeline take websites from data unless it is approved for it. When the turn has read outside data, they can't change the text of one that does to a text that wasn't approved.
>   - **Not covered:** once approved, the data and inputs of later runs choose the websites without a question.

**6.8**, instead of the point *Hosts from data*:

> - **Hosts from data**, read by a `db.query`, returned by a step, or put together by an expression or a `transform`, have no card of their own. The pipeline needs its approval for websites from data (6.7) before the dry run starts.

**8.8**, a row in each table, and an addition to *Several hosts*:

> | Websites a pipeline finds in its data (6.7) | Allow for this project, Deny | The pipeline, where the addresses come from, that later runs open them too, that a *Deny* stops every run that opens them, and the agent's reason |

> | Websites a pipeline finds in its data | Ask | Ask | Auto* |

> A pipeline's question for websites from data (6.7) joins this card, and the answer has a record of its own for it. A *Deny* of it is asked again at every level, Auto too, and never approved without the user. A message written instead of an answer isn't recorded for it, as a *Deny* would stop runs the user said nothing about.
