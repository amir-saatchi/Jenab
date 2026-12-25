# Code outline
**Status:** Draft, 2026-09-30

The high-level code: packages, main types, interfaces and functions, built from the answers in [QUESTIONS.md](QUESTIONS.md) (`Q<n>` below) and the SPEC (plain section numbers). Signatures are sketches: names and shapes, not final code. Error returns and `ctx` are shown where they matter.

## 0. Additions to the Q1 map

Writing the code out, and checking it against later phases, added these to the map:

1. **`internal/id`:** all typed IDs (`id.Project`, `id.Chat`, `id.Message`, `id.Run`, `id.Task`, `id.Change`), the ULID generator, and `id.Source`, the one format for who did something (SPEC 2.5). `ProjectID` must sit below `store`, and chat events need it, so the IDs can't live in `chat` as Q5 said. IDs come from `oklog/ulid/v2` with `crypto/rand` as the random source.
2. **`internal/logfile`:** the rotating log writer and the `slog` setup (Q36).
3. **Publisher seams:** `agent`, `pipeline` and `project` each define a small `Publisher` interface for their events; `app.Publisher` implements it, and `cmd/desktop` gives it the function that sends the events to the UI's stores (section 2). This is the Q13 rule (the seam lives with its user), and it's how lower packages send events without importing `app`.
4. **`internal/workspace`:** the linked folder and its rules (8.5): paths stay inside, no links out, `.gitignore`, blocked credential files. The v1 read tools use it, and Phase 6's `edit_file` and `write_file` reuse the same checks.
5. **`internal/proc`:** child processes in a Job Object on Windows, with a memory cap, only the listed environment, and the whole tree killed on stop. It holds the query and page workers' process code since TASK-092; the Starlark worker (v1), MCP stdio servers (Phase 5) and `run_command` (Phase 6) are to use it too.
6. **`internal/mcp`** (Phase 5): the MCP client and one server process per project (8.7).
7. **`internal/sysmem`** (P1-14): free memory and its level (ok, low, critical) for the bottom bar (5.12), and later for the memory check before a command starts (8.5). Commit headroom out of the commit limit on Windows, MemAvailable out of MemTotal on Linux, the pressure level on macOS.

## 1. Import graph

A package imports only from rows below its own.

```
cmd/desktop, cmd/jenab-scenarios
native                                the UI layer, on MyGo (SPIKE-048)
app, scenario, lifecycle              app has the services, without the UI; scenario is the scenario runner; lifecycle the lock and the quit order
agent
pipeline, view
tool, update
project, provider, web, expr, script, mcp
store
sqlguard, bucket, workspace, proc, skill
id, chat, config, limit, secret, logfile, sysmem, crash, cron, power, login
```

- `agent` imports `pipeline`: Mother's chats and the finish notices need runs. `pipeline` never imports `agent`.
- `view` and `pipeline` share a row and don't import each other; a form that starts a run goes through a small `view.Runs` interface.
- `update` doesn't import MyGo: `cmd/desktop` gives it MyGo's `mygo.Updater` behind a small interface (TASK-059, SPEC 2.8).
- In `native`, only `kit` imports MyGo's `ui`; the screens import `kit` and `state` (section 10).

## 2. `cmd/desktop`: start

The app, on MyGo (SPIKE-048). It builds the services in import order, then the stores and the screens (section 10), and blocks until the app quits (Q28). Error checks are left out of this sketch.

```go
func main() {
    sqlworker.IfWorker()                        // a query worker (2.2) is this exe started again; it exits here
    pageworker.IfWorker()                       // a page worker (3.7), the same way
    // later: with --script-worker, script.Serve(os.Stdin, os.Stdout), the Starlark child process (Q4)
    mygo.App.SetName(appinfo.Name)
    if !mygo.App.RequestSingleInstanceLock() { return } // a second launch shows the running window
    if err := run(); err != nil { lifecycle.Fatal(…); os.Exit(1) }
}

func run() error {
    paths, err := config.DefaultPaths(appinfo.Name)             // <user data dir>/<app>/
    lock, err := lockApp(paths.Root, os.Args[1:])               // app.lock: one copy of the app at a time; waits for a copy that is quitting
    crashFile, stopCrash, err := crash.Start(paths.Logs)        // a crash writes its stacks here; stopCrash at the end of a normal quit, never deferred
    settings, problems := config.LoadSettingsOrDefaults(paths.Settings) // a broken config.yaml gives Defaults and a Problem
    paths = paths.WithDataFolder(settings.DataFolder)           // projects/ (2.1)
    log, closeLog, err := logfile.Open(paths.Logs, settings.DevTools)
    for _, p := range problems { log.Warn("setting ignored", "problem", p) }
    kit.RegisterFonts(); kit.SetThemeSource(settings.UI.Theme)
    ctx, cancel := context.WithCancel(context.Background()) // the app context (Q20)

    live    := app.NewSettings(paths.Settings, settings, problems) // a save applies at once
    secrets := secret.New(newKeyring())                         // the OS keychain; in memory in the bench build
    crashes, err := crash.Collect(paths.Logs, crashFile, crashRedactor(live.Get(), secrets)) // earlier crashes become logs without secrets; a toast after the stores exist
    registry, err := store.OpenRegistry(ctx, paths.Registry)
    moved, err := project.MoveProjects(ctx, paths, registry, log) // the data folder changed (2.1); logged, not fatal
    calls  := limit.NewGate(settings.LLM.MaxParallelCalls)
    models := provider.NewRegistry(provider.Deps{Settings: settings.LLM, Secrets: secrets, Gate: calls, Backends: backends.All(), Log: log})
    live.OnChange(func(s config.Settings) { calls.SetSize(s.LLM.MaxParallelCalls); models.Apply(s.LLM) })

    var mailbox state.Mailbox                   // keeps events sent before the window exists
    var stores *state.Stores
    pub := app.NewPublisher(func(name string, data any) { mailbox.Post(func() { stores.Apply(name, data) }) })

    projects := project.NewManager(project.Deps{Paths: paths, Registry: registry, Events: pub, Log: log})
    tools    := tool.NewRegistry()
    tools.Add(tool.Builtin(tool.Deps{Web: web.NewClient(web.Options{})})...)
    var traces *agent.Traces // the turn inspector's record (8.4), only with DevTools on at the start
    if settings.DevTools { traces = agent.NewTraces() }
    orch := agent.New(agent.Deps{Context: ctx, Projects: projects, Models: models, Tools: tools, Settings: live.Get, Events: pub, Traces: traces, Log: log})
    // P4-03, P4-10: runs := pipeline.New(…); sched := pipeline.NewScheduler(pipeline.SchedulerDeps{Runs: runs, Projects: projects, Power: power.Watch, …}); go sched.Start()

    b := app.NewServices(app.Services{Orchestrator: orch, Projects: projects, Registry: registry, Models: models, Secrets: secrets,
        Settings: live, Traces: traces, Logs: paths.Logs, Log: log, Events: pub, Notify: notifier(…), OpenFile: mygo.Shell.OpenPath})
    stores = state.NewStores(state.API{Projects: b.Project, Chats: b.Chat, Settings: b.Settings, System: b.System, …}, mailbox.Post)
    updates := update.New(update.Deps{Updater: mygoUpdater{}, …})
    go updates.Run(ctx)                         // owned by the app root (Q15)
    sh := shell.New(stores, chat.New(stores), mailbox.Post)
    mygo.App.WhenReady(func() {
        win = mygo.NewWindow(mygo.WindowOptions{MinWidth: 640, MinHeight: 480, StateKey: "main", Content: kit.View(sh.View)})
        win.OnClose(…)                          // hides the window unless the app is quitting
        mailbox.Attach(win.Update)              // events now go to the UI thread
        sh.Start(); newTray(…)                  // the tray shows the window and quits
    })
    err = mygo.App.Run()
    lifecycle.Shutdown{Refuse: {orch.Refuse}, Cancel: cancel, Wait: {orch.Wait}, Close: projects.CloseAll + registry.Close, Log: log}.Run() // Q30
    return err
}
```

`lifecycle.Shutdown.Run` runs the Q30 order within 10 s: the `Refuse` functions (no new work), `Cancel` the app context and wait up to 5 s for the `Wait` functions, then `Close` (drain writers, checkpoint, remove the lock files) with the rest of the time. Errors are joined and logged. Past 10 s plus 2 s it calls `Exit` (nil: `os.Exit(1)`), for a step that ignores its deadline. With the scheduler (Phase 3), `sched.Stop` joins `Refuse` and `runner.Wait` joins `Wait`.

`internal/lifecycle` is what the app does around the UI: `LockRoot` (one copy at a time), `Shutdown` (above) and `Fatal`, the message box when the app can't start.

- **Notifications:** `mygo.NewNotification`; a click shows the window and sends `app:open`.
- **Files:** attachments go through the upload route (`app.UploadHandler`), called in the same process.
- **Updates** (TASK-059): `updater.go` wraps `mygo.Updater` as `update.Updater`. `update.New` gets the settings, `CanRestart` and `Relaunch`, which is `mygo.App.Relaunch("--after-update")`. `CanRestart` is `appBusy` false (`orch.Busy() || projects.Busy()`: every turn with its subagents and title, every memory refresh and call, every project lease; TASK-067) and the window not in front. The copy that starts with `--after-update` waits up to a minute for the app lock (`lockApp`, `lifecycle.LockRootWait`), as MyGo starts it before the old copy's `lifecycle.Shutdown`; a plain start waits up to `quitWait` (15 s), as MyGo gives up the single-instance check before that shutdown too. Settings › General shows the status (`state.Updates`). At each start on Windows, `appsentry.go` writes the running version into the Apps entry's DisplayVersion if the entry belongs to this folder, since MyGo's updater doesn't (TASK-062).
- **Crashes** (TASK-067): `crash.go` builds the redactor for the crash logs (every provider's key and base-URL fields, as `exportRedactor` does) and the sticky toast with *Open the log* (`mygo.Shell.OpenPath`). There is no top-level `recover`: the crash output covers every goroutine.
- **Pipelines** (P4-03, P4-10): the steps are registered (`RegisterDataSteps`, `llmstep.Register`) before the scheduler starts, in a goroutine; `projectEvents.Set(sched)` passes config changes on, and `Refuse` stops the scheduler first. `appBusy` doesn't count runs on its own yet.
- **Bench build:** `-tags bench` adds `bench.go` and `bench_shot.go` (and `bench_update.go`, `bench_file.go`): microsecond log stamps, marks in the log, and a loopback port (`JENAB_BENCH_PORT`) that `cmd/jenab-bench` drives, with the run's token (`JENAB_BENCH_TOKEN`) required in `X-Jenab-Bench-Token` on every route (P3-13). `bench_input.go` adds `/click` and `/type` on the app's own window. `GET /state` has `busy` (`appBusy`), and `POST /panic` posts a closure that panics, for the crash log (TASK-067). Secrets stay in memory (`newKeyring`). The release build has no bench code.
- **MCP server** (SPEC 8.12, TASK-085):
  - `main()` runs `mcpserver.BridgeMain` for `Jenab.exe mcp` right after `sqlworker.IfWorker()` and `pageworker.IfWorker()`, before the single-instance lock.
  - In the app, `mcpserver.Host` follows the `mcp_server` setting: it creates the pipe (or the Unix socket), retries it with backoff, and reports errors to *Settings → General*.
  - Calls go to `app.MCPService`, which runs the agent's tools and the page runner and opens projects with `project.Manager.OpenQuietly`.
  - `internal/mcpserver` holds the channel protocol (one connection per call, plus watch connections), the pipe with its owner, DACL and label, the bridge on `modelcontextprotocol/go-sdk`, and the gate and tap around the SDK.
  - Writes (TASK-086): `internal/app/mcpwrite.go` runs the checks, then the approval waits (`mcpWaits`: cards, held answers, `ask` and `takeOver`, keyed on the canonical call), and the write through the agent's tools. The UI side is `internal/native/state/mcp.go`, `shell/mcp.go` and `projects/changes.go`.
  - The permission (TASK-087): `config.Settings.MCPOn`, `MCPWrites` and `MCPProjectOn` read `mcp`, `mcp_ask` and `mcp_off`; `config.MigrateSettings` maps the old keys at start. `NewServices` registers `Settings.OnChange` to call `mcpWaits.setMode`.
  - `store.ProjectDB.OnTables` reports the tables a commit, undo or migration touched; `project.TablesChanged` sends `project:tables`, and `OpenPages.TablesChanged` reruns the blocks whose `viewrun.Block.Reads` name one.
- **Version:** `internal/version` reads the number from `mygo.json`, which the root package `jenab` (`jenab.go`) embeds, and the commit from Go's build info (DEVELOPMENT.md).

## 3. Bottom packages

### `id`

```go
type Project string // also Chat, Message, Run, Task, Change, Approval
func New() string   // ULID, from time and crypto/rand

// Source says who did something (SPEC 2.5): "app", "user", "auto", "message:<id>", "run:<id>" …
// Used by the change log, chats.created_by, objects, links and approvals.
type Source string
func SourceOf(kind string, id string) Source // "message:01J…"; an empty id gives just the kind
func (s Source) Kind() string
func (s Source) ID() string                   // "" when there is none; "user" and "user:<id>" both parse
```

### `chat`: the types every layer shares (Q5, Q7)

```go
type Chat struct {
    ID          id.Chat
    Kind        Kind   // KindMother, KindChat
    Title       string
    TitleFixed  bool
    Role        string
    Skills      []string
    Model       string
    DefaultPage string
    CreatedBy   id.Source // "app" (the Mother chat), "user", or "message:<id>" of Mother's create_chat call
    CreatedAt   time.Time
    Archived    bool
}

type Message struct {
    ID        id.Message
    Chat      id.Chat
    Turn      int
    Role      Role // RoleUser, RoleAssistant, RoleTool
    Model     string
    Usage     Usage
    CreatedAt time.Time
    Parts     []Part
}

type Part struct {
    Kind       PartKind
    Text       *Text
    Thinking   *Thinking   // text plus signature, sent back unchanged (3.8)
    ToolCall   *ToolCall   // ID, name, JSON arguments, provider extras (Gemini's signature)
    ToolResult *ToolResult // call ID, text or ref, preview, IsError
    Image      *Image
    Notice     *Notice
    Approval   *Approval
    Question   *Question
}
func (p Part) Validate() error // exactly one field set, it matches Kind, and the kind's own rules
// Approval (8.8): ID, Kind ("host", "starlark" …), Target, Ask, Why, Options, then Answer, Note, By and AnsweredAt;
// Stopped when Stop closed it unanswered. Question: ask_user's items, then Answers, Note, AnsweredAt or Stopped.
type ApprovalOption struct { Label string; Grant Grant } // a card needs a Deny option and no grant twice
type Grant string // GrantOnce, GrantAlways, GrantDeny
// JSON names are snake_case (2.3). ToolCall.Extra and Thinking.Signature are strings, so they come back byte for byte.

type SessionNote struct { Chat id.Chat; Content string; Revision int; UpdatedAt time.Time }

// Event payloads (Q32); every one carries its IDs and the chat's sequence number.
type Delta   struct { Project id.Project; Chat id.Chat; Message id.Message; Seq uint64; Part int; Kind PartKind; Text string; Offset int } // Offset: where Text starts in the part, in UTF-16 units
type PartDone struct { Project id.Project; Chat id.Chat; Seq uint64; Message id.Message; Index int; Turn int; Part Part }
type Status  struct { Project id.Project; Chat id.Chat; Seq uint64; State State; Tasks int; Waiting *Waiting; Retry *Retry; Streaming id.Message }
// Streaming is the answer being streamed. The first PartDone of a message replaces the copy built from its deltas;
// deltas for a message neither stored nor Streaming are dropped (a failed try).
```

### `config`: settings and configs (1, 10)

```go
type Paths struct { Root, Settings, Registry, Logs, LastData, DataFolder, Projects string } // LastData: the folder used last time
func DefaultPaths(appDir string) (Paths, error)
func (p Paths) WithDataFolder(dir string) Paths

type Settings struct { DataFolder string; Context ContextSettings; LLM LLMSettings; Scheduler SchedulerSettings; Approvals ApprovalSettings; UI UISettings; Updates UpdateSettings; DevTools bool }
func Defaults() Settings                                       // from the embedded default.yaml
func LoadSettings(path string) (Settings, []Problem, error)    // problems: ignored keys and values, with lines
func LoadSettingsOrDefaults(path string) (Settings, []Problem) // at start: a file that doesn't parse gives Defaults and a Problem
func SaveSettings(path string, s Settings) error               // keeps comments, unknown keys and entries rejected at load; a broken file is copied to config.yaml.broken first

type View struct { … }     // also Page, Form, Pipeline, Step, Connection, MCPServer
func ParseView(src []byte) (View, error) // YAML or JSON with the strict rules of 1; errors are Errors
func ParsePipeline(src []byte) (Pipeline, error)
func ToYAML(v any) ([]byte, error)       // display form (1)

// Schema is what the checks need from the database, as plain data; store fills it.
type Schema struct { Version int; Tables map[string]Table }
func CheckView(v View, s Schema) Errors  // section 10; also CheckPipeline, CheckPage, CheckForm

type Errors []FieldError
type FieldError struct { Path string; Line, Col int; Msg string } // "steps[2].with.table: …"
func (e Errors) Error() string
```

### `limit`: shared limits (Q19)

```go
type Priority int
const (Interactive Priority = iota; Background)

// Fair is the 10:1 rule for the writer queues (7.3).
type Fair struct { streak int }
func (f *Fair) Next(interactive, background bool) Priority

// Gate: Interactive never waits but counts as in use; Background waits FIFO (7.6).
type Gate struct { … }
func NewGate(n int) *Gate
func (g *Gate) Acquire(ctx context.Context, p Priority) (release func(), err error)
func (g *Gate) SetSize(n int)    // a changed setting applies at once
func (g *Gate) Stats() GateStats // size, slots in use, waiters
```

### `secret`: keychain and redaction (6.7, Q36)

```go
type Value struct { name, v string }
func (s Value) Reveal() string          // only for the auth header
func (s Value) String() string          // "[secret:NAME]"; also GoString, LogValue, MarshalJSON

type Keyring interface { Get(name string) (string, error); Set(name, v string) error; Delete(name string) error }
func OSKeyring(service string) Keyring  // zalando/go-keyring; the app passes "jenab"

type Store struct { kr Keyring }
func New(kr Keyring) *Store
func (s *Store) Get(name string) (Value, error)
func (s *Store) Set(name, v string) error
func (s *Store) Redact(text string) string // replaces every known secret with [secret:NAME]
```

### `logfile`

```go
func Open(dir string, debug bool) (*slog.Logger, func() error, error) // text handler, 10 MB × 5 files
func Tail(dir string, match string) ([]string, error)                 // for *Copy details*
```

### `crash` (TASK-067)

```go
func Start(dir string) (path string, stop func(), err error) // debug.SetCrashOutput to crash-<time>-<pid>.raw, traceback "all"
func Collect(dir, current string, redact func(string) string) ([]string, error) // earlier .raw files become .log; keeps Keep (5)
```

A panic runs its goroutine's defers before the runtime writes it, so `stop` is called at the end of a normal quit, never in a defer.

### `skill`: skills (8.9)

Imports only `chat`. A skill is a folder: `SKILL.md` (front matter and body) and extra `.md` files.

```go
type Skill struct { Name, Description string; LoadWith []string; Body string; Files map[string]string; Mother bool } // Mother: only Mother lists it; set by the app
func Parse(file string, src []byte) (Skill, error) // a SKILL.md; each bad field is its own *Error
func Read(fsys fs.FS, name string) (Skill, error)  // the folder name: SKILL.md, extra files, the name matches the folder
type Error struct { File, Field, Msg string }      // errors.Is(err, ErrInvalid)
func (s Skill) Text() string                       // "Skill loaded: <name>" and the body: the skill_text notice and block 1's text
func Tokens(s string) int                          // 4 bytes a token, as requests are counted
const (MaxDescription = 200; MaxBodyTokens = 3000; MaxLoaded = 6; MaxLoadedTokens = 10000)

type Set struct { … } // by name; names are unique
func New(ss ...Skill) (*Set, error)
func Builtin() (*Set, error)                                 // embedded in the app; Phase 1 has config-guide
func (s *Set) For(k chat.Kind) []Skill                       // the skills a chat can use; a nil Set has none
func (s *Set) Get(k chat.Kind, name string) (Skill, bool)
func (s *Set) With(k chat.Kind, tool string) []Skill         // load_with
func (s *Set) Block(k chat.Kind, loaded []string) string     // the loaded skills' text, then the `## Skills` list
```

## 4. Data

### `sqlguard`: the three layers (2.2)

```go
func Check(query string) error // layer 1: the lexer; returns *RejectError

type Guard struct { … }         // caches the table map per schema_version
func New() *Guard
func (g *Guard) Explain(ctx context.Context, c *sql.Conn, query string) error // layer 2
func Prepare(ctx context.Context, c *sql.Conn) error                          // layer 3: query_only and limits on a reader

type RejectError struct { Layer int; Reason string; Pos int }
```

### `bucket`: bytes only (4.8)

```go
type ObjectStore interface {
    Put(ctx context.Context, r io.Reader, max int64) (Blob, error) // tmp/ while hashing, fsync, rename; ErrTooLarge
    Open(ctx context.Context, hash string) (io.ReadSeekCloser, error)
    Delete(ctx context.Context, hash string) error
    All(ctx context.Context) iter.Seq2[Stored, error]               // for the sweep (4.4)
    CleanTmp(ctx context.Context, t time.Time) (int, error)
}
type Blob struct { Hash string; Size int64; Head []byte }          // Head: the first 512 bytes, for DetectMIME
type Folder struct { … }                                            // objects/ab/12/ab12f9…
func NewFolder(objects, tmp string) *Folder
func CheckKey(key string) error                                     // 4.1
func Link(p id.Project, key string) string                          // jenab://<project_id>/<key> (4.5)
func ParseLink(s string) (id.Project, string, error)
func DetectMIME(head []byte, key string) string                     // from the bytes, never the source (4.7)
```

The index tables and the write order (4.3) are in `store`, which calls `bucket`. The app serves no objects route: its screens read objects through the services (`app.NativeBucket`, SPEC 4.5).

### `store`: databases, writers, readers (2, 7)

```go
// DB is one database file: a writer goroutine and a reader pool (7.2).
type DB struct { … }
type Options struct { Format Format; Snapshots string; Readers int; WriterPragmas []string; ReadOnly bool } // ReadOnly: readers only, for a damaged file (2.7)
type Format struct { Name string; Steps []func(*sql.Tx) error }     // version = len(Steps), in user_version (2.8)
func Open(ctx context.Context, path string, o Options) (*DB, error) // pragmas, format version (2.8), starts the writer
func (db *DB) Close(ctx context.Context) error                     // drain, checkpoint(TRUNCATE) with 100 ms, close
func (db *DB) Checkpoint(ctx context.Context) (bool, error)         // at idle; false if a reader held it up
func (db *DB) Snapshot(ctx context.Context, target string) error    // VACUUM INTO with the safe-copy rule (7.5)
func (db *DB) Stats() WriterStats                                   // queue per priority, current request and age, last error
func QuickCheck(ctx context.Context, path string) (problem string, err error) // before open, after a crash (2.7); "" when sound

func Do[T any](ctx context.Context, db *DB, p limit.Priority, fn func(*sql.Tx) (T, error)) (T, error) // Q27
func Query[T any](ctx context.Context, db *DB, q string, args []any, scan func(*sql.Rows) (T, error)) ([]T, error)
```

The writer loop, per request: pick the queue with `limit.Fair`, switch the request from waiting to taken (skip it if its caller gave up, Q21), run it in one transaction with `recover` (Q26), send the answer to the reply channel (room for one). Outside `store`, code uses the typed requests below, never `Do`.

```go
type ProjectDB struct { db *DB; guard *sqlguard.Guard; objects bucket.ObjectStore }

// Reads
func (p *ProjectDB) AgentQuery(ctx context.Context, q string, args []any, max int) (Rows, error) // guarded, 10 s
func (p *ProjectDB) ViewQuery(ctx context.Context, q string, args []any, page Page) (Rows, error)  // guarded, 2 s
func (p *ProjectDB) Schema(ctx context.Context) (config.Schema, error)
func (p *ProjectDB) Card(ctx context.Context) (Card, error)                                        // 3.2

// Writes: one request each, with a change-log entry (2.5); src is an id.Source
func (p *ProjectDB) Insert(ctx context.Context, pr limit.Priority, src id.Source, t string, rows []Row, c Conflict) (WriteResult, error) // 500-row chunks (7.4)
func (p *ProjectDB) Update(ctx context.Context, pr limit.Priority, src id.Source, u UpdateReq) (WriteResult, error)
func (p *ProjectDB) InsertMatched(ctx context.Context, pr limit.Priority, src id.Source, t string, rows []Row, c Conflict) (InsertResult, error) // match columns (2.2, TASK-088); PlanInsert plans it without writing, InsertUnchanged writes only if nothing changes
// Match keys: internal/matchkey folds values (Fold, Key, Close, Index); store/match.go keeps _jenab_match and _jenab_match_on current on every chunked write, undo batch and migration step.
func (p *ProjectDB) SaveConfig(ctx context.Context, src id.Source, c SavedConfig, rev int) (int, error)        // ErrConflict on a stale revision
func (p *ProjectDB) UpdateMemory(ctx context.Context, src id.Source, section, content string, rev int) (int, error)
func (p *ProjectDB) Migrate(ctx context.Context, src id.Source, m Migration, try bool) (MigrationReport, error) // 7.5, with the schema guard
func (p *ProjectDB) Undo(ctx context.Context, t UndoTarget, skip []Conflict, ext Restorers) (UndoReport, error) // 2.6
func (p *ProjectDB) PutObject(ctx context.Context, pr limit.Priority, src id.Source, key string, r io.Reader, o PutOptions) (Object, error) // bytes first, then the index (4.3)
func (p *ProjectDB) DeleteObject(ctx context.Context, pr limit.Priority, src id.Source, key string) error   // versions and bytes stay
func (p *ProjectDB) MoveObject(ctx context.Context, pr limit.Priority, src id.Source, from, to string) (Object, error)
func (p *ProjectDB) SweepObjects(ctx context.Context) (SweepReport, error) // bytes no version points to, old tmp/ files (4.4); after a crash (2.7)
// Object reads: HeadObject, OpenObject, ListObjects (prefix, "/" delimiter, pages), ObjectVersions

// Runs (6.2)
func (p *ProjectDB) StartRun(ctx context.Context, r Run) error
func (p *ProjectDB) FinishStep(ctx context.Context, s RunStep) error
func (p *ProjectDB) FinishRun(ctx context.Context, id id.Run, st RunState) error

// Approvals (8.8): the newest decision for a (kind, target) counts, so a later Deny revokes an Always.
type Approval struct { ID id.Approval; Kind, Target string; Answer chat.Grant; Note string; Source id.Source; CreatedAt time.Time }
func (p *ProjectDB) RecordApproval(ctx context.Context, a Approval) error
func (p *ProjectDB) Approved(ctx context.Context, kind, target string) (bool, error) // the newest decision is Always
func (p *ProjectDB) Approvals(ctx context.Context) ([]Approval, error)              // newest first, for project settings

// ChatsDB is chats.db. Every write to a chat adds one to its seq and returns it (Q32).
type ChatsDB struct { *DB }
func OpenChats(ctx context.Context, dir string) (*ChatsDB, error)          // and OpenChatsReadOnly after damage
func (c *ChatsDB) EnsureMother(ctx context.Context) (chat.Chat, error)     // at create and at every open (8.6)
func (c *ChatsDB) CreateChat(ctx context.Context, src id.Source, ch chat.Chat) (chat.Chat, error) // model "default"
func (c *ChatsDB) Chats(ctx context.Context) ([]chat.Chat, error)          // Mother first
func (c *ChatsDB) Usage(ctx context.Context, from time.Time, offset time.Duration) ([]UsageRow, error) // tokens by local day, chat and model
func (c *ChatsDB) Messages(ctx context.Context, ch id.Chat, from, to int) ([]chat.Message, uint64, error) // turns, with the seq they are current at
func (c *ChatsDB) AppendMessage(ctx context.Context, m chat.Message) (chat.Message, uint64, error) // before any tool runs (2.3)
func (c *ChatsDB) AppendPart(ctx context.Context, m id.Message, p chat.Part) (int, uint64, error) // a finished part; its index
func (c *ChatsDB) SetSkills(ctx context.Context, ch id.Chat, skills []string) (uint64, error) // the chat's loaded skills (8.9)
func (c *ChatsDB) SetPart(ctx context.Context, m id.Message, i int, p chat.Part) (uint64, error) // an approval or question part, once answered or closed (8.8); ErrNotPending if it already was
func (c *ChatsDB) SetTitle(ctx context.Context, ch id.Chat, title string, fixed bool) (string, uint64, error) // unique; generated ones get a number
func (c *ChatsDB) SetRole(ctx context.Context, ch id.Chat, role string, src id.Source) (uint64, error) // ≤ 500 tokens; recorded in role_changes
func (c *ChatsDB) Clear(ctx context.Context, ch id.Chat) (uint64, error)  // messages, notes, review results; any chat
func (c *ChatsDB) SaveNotes(ctx context.Context, n chat.SessionNote) (int, error) // revision rule as memory (3.3); ErrConflict
func (c *ChatsDB) Search(ctx context.Context, s SearchReq) (SearchResult, error) // whole words by FTS, or a 500 ms scan inside words (2.3)
func SearchText(text, query string, max int) ([]TextHit, int, error) // lines whose words start with the query's, as Search compares; search_ref
type SearchReq struct { Query string; Chat id.Chat; Substring bool; Limit int } // Chat "" is the whole project; Limit 20, at most 100
type Hit struct { Chat id.Chat; Message id.Message; Turn int; Role chat.Role; CreatedAt time.Time; Snippet string }
type SearchResult struct { Hits []Hit; Stopped bool }                     // Stopped: the scan ran out of time
func Normalize(s string) string                                            // for indexed text and queries (2.3)
// Also: Chat, Seq, SetModel, SetUsage, Archive and DeleteChat (not for Mother: ErrMother), Notes, RoleChanges.

// Registry is registry.db: one connection, no writer goroutine (2.4).
type Registry struct { … }
func OpenRegistry(ctx context.Context, path string) (*Registry, error)
// Projects, UserMemory, Connections, MCPServers: list, get, save with revision.

var (ErrNotFound, ErrConflict, ErrClosed, ErrNewerFormat, ErrReadOnly error) // ErrNewerFormat: the file is from a newer app

// Restorer undoes a change outside the database, such as a workspace file (Phase 6),
// so store never writes into the user's folder itself. Keyed by target prefix ("file:").
type Restorer interface {
    Current(ctx context.Context, target string) (hash string, err error) // for the conflict check
    Restore(ctx context.Context, target string, before Object) error
}
type Restorers map[string]Restorer
```

Store-only types: `Run`, `RunStep`, `ChangeEntry`, `Memory`, `Object`, `Migration` and its steps (8.2).

### `project`: lifetime and leases (2.7, Q29)

```go
type Manager struct { … }
func NewManager(d Deps) *Manager
func (m *Manager) Open(ctx context.Context, p id.Project) (*Project, error) // takes a lease; opens and recovers if needed
func (m *Manager) Create(ctx context.Context, name string) (id.Project, error)
func (m *Manager) List(ctx context.Context) ([]store.ProjectEntry, error)  // adds folders the registry lost (2.1)
func (m *Manager) Busy() bool                                              // for the update restart
func (m *Manager) CloseAll(ctx context.Context) error                      // Q30 steps 3–4
func (m *Manager) FolderWarning() *FolderWarning                           // network drive or synced folder (2.1)
func (m *Manager) Activities() []Activity                                  // the open projects' Activity by name, for the runtime panel; opens nothing

// MoveProjects runs at start, before any project opens: every registered project under the projects
// folder of an earlier data folder moves to the current one (a rename, or a copy only across drives:
// copy, rename into place, update the registry, then delete the old folder). The new folder is
// recorded only when all moved, so a failed one is tried again at the next start. A registered
// folder that is gone but sits in Projects/<id> is pointed there (also in Manager.load and scan).
// ErrNested: the new data folder and the old one are inside each other.
func MoveProjects(ctx context.Context, paths config.Paths, reg *store.Registry, log *slog.Logger) (*MoveResult, error)

type Project struct {
    ID     id.Project
    Name   string
    Dir    string
    DB     *store.ProjectDB
    Chats  *store.ChatsDB // read-only with DB after damage
    Damage *Damage        // set when a quick_check failed; the project is then read-only (2.7)
    // unexported: lease count, idle timer, reporters
}
func (p *Project) Context() context.Context                  // cancelled at close; for background tasks and runs (Q22)
func (p *Project) Release()                                  // the last release starts the 10-minute idle timer
func (p *Project) Report(r Reporter) (unregister func())     // chat runners and runs register (Q19a)
func (p *Project) Activity() Activity                        // one snapshot of every Reporter plus writer Stats
func (p *Project) OnClose(fn func()) (remove func())         // for work that lives as long as the project, e.g. MCP servers

// Settings in _jenab_meta. A new project's level comes from Deps.Level (approvals.default_level in config.yaml).
type Level string // Strict, Standard, Auto (8.8)
func ParseLevel(s string) (Level, error)
func (p *Project) Level(ctx context.Context) (Level, error)                 // Standard when none or an unknown one is stored
func (p *Project) SetLevel(ctx context.Context, l Level) error
func (p *Project) PrivateHosts(ctx context.Context) ([]string, error)       // private-network exceptions (6.7)
func (p *Project) SetPrivateHosts(ctx context.Context, hosts []string) error // lower case, punycode, sorted, no duplicates

type Reporter interface { Status() []Status }
type Status struct { ID string; Kind, State string; Title string; Started, LastActivity time.Time; Limit time.Duration; Progress string; Err string }
// Limit: how long the work may go without moving before the runtime panel flags it (8.4): the provider's
// first-event limit during a request, the tool's timeout during a tool call, 0 while it waits for the user or a retry.
type Publisher interface { Notice(Notice); Activity(Activity) }
type Notice struct { Project id.Project; Kind NoticeKind; Text string; Damage *Damage } // recovered, damaged
type Activity struct { Project id.Project; Name string; Open bool; Leases int; Work []Status; Writer store.WriterStats }
```

Recovery on open (2.7) is unexported in `project`: `quick_check`, mark runs `interrupted`, empty `tmp/`, sweep `objects/`.

## 5. The outside world

### `provider` (3.8, Q10)

```go
type Provider interface {
    Stream(ctx context.Context, req Request) iter.Seq2[Event, error]
    Models(ctx context.Context) ([]ModelInfo, error)
}

type Request struct {
    Model     string         // "<connection>/<modelID>" or an alias; the Registry resolves it
    System    []Block        // with cache points (3.1)
    Messages  []chat.Message
    Tools     []ToolDef      // name, description, JSON Schema; agent converts tool.Spec to this
    MaxTokens int
    Thinking  bool
    Known     *Model         // the catalog entry, set by the Registry: protocol facts such as ThinkingBudget
    Context   int            // the context window, set by the Registry; Ollama sends it as num_ctx
    Image     func(ctx context.Context, ref string) ([]byte, error) // reads image parts from the bucket
}
// Events: deltas (for the screen), finished parts (stored), then done with usage and the stop reason.
// EventWait comes from the Registry while the provider is paused.
type Event struct { Kind EventKind; PartKind chat.PartKind; Text string; Part *chat.Part; Usage *chat.Usage; Stop StopReason; Wait time.Duration }

type Error struct { Kind ErrorKind; Provider string; Status int; RetryAfter time.Duration; Message string; Err error }
// Kinds (3.8): RateLimited, Overloaded, Transport (cut-off and stalled streams too) are retried with the
// waits; Quota and Request (auth included) never are; TooLarge shrinks the context.

// Registry picks the backend for a model and adds the shared rules in one place: the global Gate
// and one Gate per provider (background calls take the provider's slot first), the pause per
// provider and its halved limit (3.8), the stall timeouts, secret redaction in errors.
type Registry struct { … }
func NewRegistry(d Deps) *Registry
func (r *Registry) Stream(ctx context.Context, p limit.Priority, req Request) iter.Seq2[Event, error]
func (r *Registry) Apply(s config.LLMSettings)                     // settings changed: limits, connections
func (r *Registry) Connect(ctx context.Context, name string, kind Kind, baseURL, key string, fields map[string]string) (Connected, error) // 3.9
// Connected: Settings to save, Other models, NoModelList (the user types the models)
// Errors wrap ErrBadName, ErrBadBaseURL, ErrBadField, ErrNeedKey (only a local Ollama goes without) or
// ErrKeyTooLong; a URL in a message has no user info, query or fragment.
func (r *Registry) Models(ctx context.Context, provider string) ([]ModelInfo, error)
func (r *Registry) Status() []Status                               // pauses, limits, last problem
func (r *Registry) Catalog() *Catalog                              // the built-in catalog, for names and alias picks
func (r *Registry) Calls() limit.GateStats                         // the max_parallel_calls slots, for the runtime panel
func (r *Registry) FirstEvent(provider string) time.Duration       // the stall limit before the first event (3.8)
```

`Block.Name` names a system block for the turn inspector; backends don't send it.

- Connections are `llm.providers` in the settings: a name, a kind (`anthropic`, `openai`, `gemini`, `openai_compatible`, `ollama`), a base URL and the models that are on. The key is in the keychain as `provider:<name>`.
- A base URL may hold placeholders such as `{account_id}` (`Placeholders`); their values are in the keychain as `provider:<name>:<field>` (`FieldName`) and filled in when the backend is built.
- `Presets` lists well-known providers for the *Connect* form: a name, kind and base URL, never models.
- `Connect` needs a key for every kind but Ollama, as calls without a stored key are refused.
- A local Ollama (by kind and a loopback base URL) gets a background limit of 1 unless `provider_max_parallel_calls` names it.
- `models.json` is the built-in catalog (3.9): facts only (limits, prices, `thinking_budget`), never prompts.
- Backends implement `Provider` and handle only their protocol. `backends.All()` maps each kind to one, apart from `provider` so there is no import cycle:
  - `provider/anthropic`: the Messages API.
  - `provider/openai`: the Responses API for OpenAI; Chat Completions for Gemini and OpenAI-compatible APIs.
  - `provider/ollama`: Ollama's native `/api/chat`, which takes `num_ctx` and `keep_alive`.
- `provider/fake`: `fake.New(replies ...fake.Reply)` plays scripted events, waits and errors.

### `web` (6.5, 6.7)

```go
type Client struct { … }  // the address checks in the dialer, so they cover DNS answers and every redirect; no proxy
func NewClient(o Options) *Client // Options{Resolver, UserAgent}; tests give a fake resolver
func (c *Client) Search(ctx context.Context, q SearchReq, p *Provider, r Rules) (Searched, error) // p nil: no provider; news, or web without one, is a *SourceError
func (c *Client) SourceHost(source string, p *Provider) string // the host a search goes to
type Provider struct { Kind, URL string; Key secret.Value } // Tavily or SearXNG (Settings, Search)
type SearchReq struct { Query string; Limit int; Freshness, Source, Lang string }
type Searched struct { Source, Lang string; Results []SearchResult; Warnings []string }
func (c *Client) Feed(ctx context.Context, url string, r Rules) (Feed, error) // RSS 2.0, RSS 1.0, Atom; at most the first 5,000 items (Feed.Truncated)
func FilterItems(items []FeedItem, f FeedFilter) []FeedItem // keywords, since, newest first, limit
func (c *Client) Fetch(ctx context.Context, url string, r Rules) (Page, error) // readable text (3.7); 5 MB, 10 redirects
type Rules struct { Private HostCheck; Redirect RedirectCheck } // Redirect is asked before a redirect to another host
type RedirectCheck func(ctx context.Context, to *url.URL) error  // fetch_page: the host must be approved (6.7)
type RedirectError struct { URL string; Err error }              // a refused redirect; the model can fetch URL itself
func Host(u *url.URL) string // lower case, punycode, no trailing dot, IPs in standard form
type Page struct { URL, Title, Text, MIME string; Truncated, NeedsJavaScript bool } // URL after redirects; plain text and JSON as they are
func CheckURL(raw string) (*url.URL, error) // http and https, a host, no user name, no numeric host but dotted IPv4
type BlockedError struct { URL, Reason string } // loopback, private, link-local, unspecified, multicast; a scheme
type StatusError struct { URL, Status string }
var ErrNotPage error // a PDF, an image, other binary
func (c *Client) Feed(ctx context.Context, urls []string, f FeedFilter) ([]FeedItem, error)
func (c *Client) CallAPI(ctx context.Context, conn config.Connection, key secret.Value, r APIReq) (Response, error) // 6.9
type HostCheck func(host string) bool // hosts allowed to be private (a NAS at home)
```

### `workspace` (8.5)

```go
// P4-13: internal/workspace, read through os.Root; tool/workspace.go has the three tools; project/workspace.go links and checks the folder
type Root struct { … }                                        // the linked folder, the blocked list (DefaultBlocked), .gitignore
func Open(dir string, blocked []string) (*Root, error)
func FinalPath(dir string) (string, error)                    // every link, junction, short name and case resolved
func (r *Root) Resolve(p string) (Entry, error)               // stays inside; .., absolute, streams, 8.3 and links out refused
func (r *Root) List(ctx context.Context, p, pattern string, o ListOptions) (Listing, error) // hidden, blocked and hard-linked entries counted
func (r *Root) ReadFile(p string, max int64) (File, error)    // one plain file with one name, at the path checked; binary refused
func (r *Root) Search(ctx context.Context, re *regexp.Regexp, p, glob string, o SearchOptions) (Searched, error) // 500 matches or 2 s; 64 KB of a line
func (r *Root) Card() (string, error)                         // folder name and top level, names quoted
// Phase 6: Write, Edit and Hash, used by edit_file, write_file and the file Restorer.
```

### `proc`

```go
type Spec struct { Path string; Args []string; Dir string; Env []string; MemoryMax int64; Stdin io.Reader; Stdout, Stderr io.Writer }
type Process struct { … }
func Start(ctx context.Context, s Spec) (*Process, error)     // in a Job Object on Windows
func (p *Process) Wait() error
func (p *Process) Kill() error                                // the whole tree; also on ctx cancel
```

### `mcp` (Phase 5, 8.7)

```go
type Manager struct { … }                                     // one server process per project, stopped by Project.OnClose or 10 min idle
func (m *Manager) Tools(ctx context.Context, p id.Project) ([]ToolInfo, error) // names, descriptions, readOnlyHint
func (m *Manager) Describe(ctx context.Context, p id.Project, server, tool string) (json.RawMessage, error)
func (m *Manager) Call(ctx context.Context, p id.Project, server, tool string, args json.RawMessage) (Result, error)
```

### `expr`, `script`, `cron`, `power`

```go
// expr (6.4, P4-01): internal/expr on expr-lang/expr v1.17.8
func Compile(src string, c Config) (*Program, error)         // whitelist check, then a rewrite into strict, checked and counted calls; Config{Location, Now, Scope}
func (p *Program) Eval(ctx context.Context, env *Env) (any, error) // EvalStart adds the 1 s watchdog; Refs lists steps/inputs/item reads
func CompileTemplate(v any, c Config) (*Template, error)      // a YAML value with ${{ }} in it, shared by validation and the runner; EvalEach for per-item fields
func NewEnv(v Vars) (*Env, error)                            // JSON-like values only, whole numbers as int64; WithItem adds item

// script (SPIKE-016)
func Serve(in io.Reader, out io.Writer) error                 // child side
func Run(ctx context.Context, code string, inputs map[string]any, q Querier) (any, error) // parent side; a proc child, killed on cancel
type Querier func(ctx context.Context, sql string, args []any) ([]map[string]any, error) // db.query through the parent

// cron (6.2, P4-10): Jenab's own strict check and search, no library
func Check(expr string) error                                 // the strict 5-field check and the 9-year lookahead; view.CronCheck is this
func Parse(expr string, now time.Time) (*Schedule, error)
func (s *Schedule) Next(t time.Time, loc *time.Location) time.Time // first run after t, cronie's DST rule
func (s *Schedule) Fixed() bool                               // minute and hour don't start with *

// power (P4-10): suspend and resume events
func Watch(h func(Event)) (stop func(), err error)            // Windows: PowerRegisterSuspendResumeNotification via x/sys/windows; elsewhere errors.ErrUnsupported
```

### `update` (2.8)

```go
type Updater interface { Enabled() bool; Check(ctx context.Context, prereleases bool) (Available, error) } // mygo.Updater in cmd/desktop
type Available interface { Version() string; Notes() string; Install(ctx context.Context, progress func(done, total int64)) error }
type Deps struct { Updater Updater; Current string; Settings func() config.UpdateSettings; CanRestart func() bool; Relaunch func(); OnStatus func(Status); Log *slog.Logger }
func New(d Deps) *Service
func (s *Service) Run(ctx context.Context)  // check at start, then every 6 h; restarts into an installed version when CanRestart (automatic)
func (s *Service) CheckNow(); Install(); Restart(); SettingsChanged() // Settings › General; each returns at once
func (s *Service) Status() Status            // off, unavailable, idle, checking, up-to-date, available, downloading, ready, failed
```

A version whose install failed is not installed again on its own; the user can try it from Settings. Once a version is installed, a failed check or install keeps it shown as ready. `Install` runs on its own goroutine while `Run` keeps reading requests: switching to off cancels its context, gives off and doesn't refuse the version (TASK-067).

## 6. Tools (8.1, Q11)

```go
type Tool interface {
    Spec() Spec
    Run(ctx context.Context, call Call) (Result, error)
}
type Spec struct { Name, Description string; Schema json.RawMessage; Effects Effects; Timeout time.Duration; Mother bool; Check json.RawMessage } // Timeout 0 is 1 min; Mother: Mother chat only; Check: what arguments are checked against when looser than Schema, only apply_migration (TASK-090)
// Spec.Variant names the form of a tool whose schema follows a setting (web_search). Frozen(t) keeps the form a cut offered until the next one.
type Effects uint // ReadsDB, WritesDB, Network, Bucket, Workspace, Memory, Schema, AsksUser, Untrusted, NoUndo
// Untrusted: the result is outside data (web pages, files, MCP results); after one, the turn is marked (8.5, 8.7).
// NoUndo: the change is outside the app (MCP), so *Undo turn* skips it and the chip says so.

// Preflighter is optional. A tool whose needs depend on its arguments reports them before Run:
// fetch_page (a new host), mcp_call (readOnlyHint), run_command (the pattern), edit_file (the path).
type Preflighter interface {
    Preflight(ctx context.Context, call Call) (Needs, error)
}
type Needs struct { Effects Effects; Approvals []chat.Approval } // the agent asks for, or auto-approves, each approval before Run (8.8)

// Call carries the arguments and where the call runs.
type Call struct { ID string; Args json.RawMessage; Env *Env }
type Env struct { Project *project.Project; Chat id.Chat; Message id.Message; Source id.Source; Priority limit.Priority; PreviewTokens int; PrivateHosts web.HostCheck; ChatStatus func(id.Chat) string;
    Ask func(ctx context.Context, q chat.Question) (chat.Question, error);   // Ask: shows a question form and waits; nil for subagents
    Skill func(ctx context.Context, name, file string) (Result, error) }     // load_skill (8.9); set by the agent
// Workspace *workspace.Root joins Env with the workspace package.

type Result struct { Text string; Ref string; Images []chat.Image; Whole bool } // Whole: never stored with a preview (a skill)
type Error struct { Msg string; Err error } // the model can fix it (Q24)

func Func[A any](s Spec, fn func(ctx context.Context, env *Env, args A) (Result, error)) Tool // Q27; args checked by JSON Schema, then decoded
func Run(ctx context.Context, t Tool, c Call) (Result, error) // with the tool's timeout (none for AsksUser); running over it is an *Error, a cancel stays a cancel

// Previews and refs (3.7)
func Output(ctx context.Context, c Call, name string, n int, r Result, err error) (chat.ToolResult, error) // stores a large result under cache/tool/
func Stub(r chat.ToolResult) string // a result's header without its size, for previous turns
func HostApproval(host, by string) chat.Approval // the card for a new host (6.7, 8.8)
func Host(u *url.URL) string // web.Host, as approvals name hosts

type Deps struct { Web *web.Client }
func Builtin(d Deps) []Tool // the Phase 1 tools of this package

type Registry struct { … }
func NewRegistry() *Registry
func (r *Registry) Add(ts ...Tool)
func (r *Registry) Get(name string) (Tool, bool)
func (r *Registry) For(k chat.Kind) []Tool // by name; tools with Spec.Mother only for the Mother chat. Skill tools wait for SPIKE-028
```

Where each tool is written:

| Package | Tools |
|---|---|
| `tool` | `query`, `describe_table`, `insert`, `save_view`, `save_page`, `save_pipeline`, `read_config`, `validate`, `update_memory`, `update_session_notes`, `search_history`, `read_messages`, `read_ref`, `search_ref`, `web_search`, `read_feed`, `fetch_page`, `connect_api`, `call_api`, `list_files`, `read_file`, `search_code`, `bucket_*`, `save_link`, `list_chats` (the agent gives each chat's status); later `mcp_describe`, `mcp_call` (Phase 5), `edit_file`, `write_file`, `run_command` (Phase 6) |
| `tool` (`runs.go`) | `dry_run`, `run_pipeline`, `run_status`: beside `save_pipeline`, whose host check they share |
| `agent` | `subagent`, `task_status`, `ask_user`, `create_chat`, `send_to_chat`, `load_skill`, `request_schema_change`, `open_page` |

## 7. `agent`: the orchestrator (8.3, Q16)

[HARNESS.md](HARNESS.md) walks one turn through these types and lists every control on the model: what it sees, what it can do, approvals, limits and what it is told.

```go
type Orchestrator struct { … }
func New(d Deps) *Orchestrator

type Deps struct {
    Context  context.Context // the app's; cancelling it ends every turn
    Projects *project.Manager
    Models   *provider.Registry
    Tools    *tool.Registry
    Settings func() config.Settings // read at the start of each turn
    Events   Publisher
    Skills   *skill.Set // the skills chats can load (8.9); nil has none
    Card     func(ctx context.Context, p id.Project) (string, error) // the project card (3.2), block 4; nil or "" leaves it out
    Traces   *Traces    // the turn inspector's record (8.4); nil records nothing
    Log      *slog.Logger
}

// Called by app.ChatService; each returns at once.
func (o *Orchestrator) Send(ctx context.Context, p id.Project, c id.Chat, m UserMessage) (id.Message, error) // stores the message, then joins the running turn or queues one; after Stop, a new turn
func (o *Orchestrator) Retry(ctx context.Context, p id.Project, c id.Chat) error // Retry now while waiting, or continue a failed turn (after a restart too); ErrNoRetry otherwise
func (o *Orchestrator) Stop(p id.Project, c id.Chat)                   // the running turn and a queued one
func (o *Orchestrator) Clear(ctx context.Context, p id.Project, c id.Chat) error  // ErrInTurn during a turn; resets the turn count and window
func (o *Orchestrator) Delete(ctx context.Context, p id.Project, c id.Chat) error // ErrInTurn during a turn; not Mother
func (o *Orchestrator) Wrote(p id.Project, c id.Chat, seq uint64)      // a chat write made elsewhere (title, role), so events carry its seq
func (o *Orchestrator) Live(p id.Project, c id.Chat) Live              // for a chat opened mid-turn: the streaming answer's parts and text so far
func (o *Orchestrator) ChatStatus(c id.Chat) string                    // "waiting for the user", "in a turn" or "", for list_chats and Mother's chat list
func (o *Orchestrator) State(p id.Project, c id.Chat) chat.State       // idle, working (running or queued) or waiting, for the chat list
func (o *Orchestrator) Waits() []Wait                                  // every chat waiting for the user, by chat ID, for *Waiting* in the rail
func (o *Orchestrator) Answer(p id.Project, c id.Chat, a Answer) error // the card or form the turn waits for (8.8); ErrNotWaiting, ErrBadAnswer
func (o *Orchestrator) SetLevel(ctx context.Context, p id.Project, c id.Chat, l project.Level) error // from the next tool call; adds a notice to the chat
func (o *Orchestrator) Busy() bool                                     // any turn, refresh or call going; for the update restart (TASK-067)
func (o *Orchestrator) Refuse()                                        // shutdown step 1: Send, Retry, Clear and Delete fail
func (o *Orchestrator) Wait(ctx context.Context) error

// Answer: the card's message and part index, then an approval's Grant, or a form's Answers by header
// (the picked labels or the Other text), and a Note. A message sent while waiting is a Deny with the message as the note.
type Answer struct { Message id.Message; Index int; Grant chat.Grant; Answers map[string][]string; Note string }
// Live also has Waiting, the card or form the turn waits for.
type Wait struct { Project id.Project; Chat id.Chat; Waiting chat.Waiting }

// Traces keeps what recent turns sent and got back, in memory only: the last 100 turns, and 32 MiB of request
// text across them. Over that, the oldest requests lose their texts (Dropped); their block sizes stay.
type Traces struct { … }
func NewTraces() *Traces
func (s *Traces) List() []TurnTrace                    // newest first, without the request texts
func (s *Traces) Turn(k TraceKey) (TurnTrace, bool)
type TurnTrace struct { Project; Chat; Turn int; Title, Model string; Started, Ended time.Time; Requests []RequestTrace; Tools []ToolTrace }
type RequestTrace struct { Started time.Time; Took time.Duration; Done, Last bool; Req provider.Request; Dropped bool;
    Blocks []TraceBlock; Message id.Message; Usage chat.Usage; Stop provider.StopReason; Parts []chat.PartKind; Err string }
type TraceBlock struct { Name string; Tokens int; Cache bool } // tokens estimated at 4 bytes; Cache: a cache point after it
type ToolTrace struct { Request int; CallID, Name string; Started time.Time; Took time.Duration; Bytes int; Ref string; Error bool }
func Blocks(req provider.Request, turn int) []TraceBlock // Tools, each system block, History window, This turn
func SplitTurn(ms []chat.Message, turn int) (before, now []chat.Message)
// The runner records one RequestTrace per try, around the stream, and one ToolTrace per tool call.

func Tools() []tool.Tool // ask_user (1–4 questions, 2–4 options each; Other is added by the UI); later the other agent tools

type Publisher interface {
    Delta(chat.Delta)
    Part(chat.PartDone)
    Status(chat.Status) // Retry while a request waits to be tried again; Streaming during a try
    // Called under the chat's lock, so it must not block; a panic is logged, not passed on.
    // OpenPage(OpenPage) comes with the pages (Phase 2)
}

// Tools() also has load_skill(name, file): it loads a skill into the chat (chats.skills, a skill_loaded notice
// in the tool message for the chip), or reads an extra file. At most skill.MaxLoaded skills or MaxLoadedTokens a chat.
```

Inside `agent` (unexported):

```go
type chatState struct { … }  // per chat, kept by the Orchestrator: turn number, seq, the newest user message,
                             // the queued and running turn, the retry wait, the streaming answer and the history window;
                             // its pub lock keeps a store write and its events in seq order
type runner struct { … }     // at most one goroutine per chat: runs the queued turn, then the next one a message queued
                             // meanwhile, and ends when none is left; holds a project lease and reports its Status;
                             // the project's close cancels it and waits up to 5 s for its last writes
func (r *runner) turn(ctx context.Context, n int) (*turn, bool) // steps until the model stops, the cap is hit, or Stop;
                                                                // at the end, a user message the last request didn't see means another step
func (r *runner) step(ctx context.Context, t *turn, last bool) (more bool, err error)
    // 1. request: shape the window (stubs, results for calls a crash left open), trim, tools (none on the last request)
    // 2. ask: stream into memory, deltas to the coalescer; retry with the wait shown, up to 10 minutes;
    //    a message sent during the wait goes into the next try
    // An answer without calls that hit the output limit, was refused or has no text adds an answer_cut notice
    // 3. write the answer in one AppendMessage, then run its calls and write their results in one tool message
func (r *runner) runTool(ctx context.Context, t *turn, tm *toolMsg, msg id.Message, n int, c chat.ToolCall) []chat.Part
    // preflight, approvals, private hosts, then the tool: recover, error mapping, cancelled on Stop;
    // after an Untrusted tool the chat is marked untrusted until the user's next message
    // rows from a table with data from outside set a mark of their own (savedRows): it asks for a new host, but a page still docks (TASK-093)
type toolMsg struct { … } // an answer's tool message: its results and the cards and forms they wait for
func (r *runner) approve(ctx context.Context, n tool.Needs) (asks, autos []chat.Approval, err error)
    // 8.8 levels and the untrusted mark, in one place: approvals already given are dropped; autos are recorded with source auto
func (r *runner) await(ctx context.Context, tm *toolMsg, p chat.Part) (chat.Part, error)
    // writes the card or form, waits with no transaction held (status "waiting"), writes the answer into the same part;
    // Stop marks it stopped
func (r *runner) startTitle(ctx context.Context, wg *sync.WaitGroup, t *turn) // after the first turn, with the fast model, beside
    // the next turn; one at a time, dropped if the chat was cleared meanwhile; the runner waits for it

type window struct { start, stubBelow int; stubbed map[string]bool; chatList string; system []provider.Block; last time.Time } // 3.6;
    // the system blocks are built at a cut and kept until the next, so a role change waits for it
func (r *runner) cutIfDue(ctx context.Context, t *turn) error // past the max turns or tokens, idle over 5 min, or a new process
func shape(ms []chat.Message, w *window) []chat.Message
type coalescer struct { … }             // ≤ 1 Delta per 16 ms per chat (Q17); a new message, part or kind is sent at once

// Later:
type task struct { … }                  // a background subagent or a Mother chat task; its finish notice starts a turn
type subagent struct { … }              // not a chat: in-memory messages, no subagent tool of its own (one level);
                                        // writes use the parent's Source; at the end its transcript goes to the bucket
                                        // and the parent's tool_result gets the ref (8.6)
type schemaAgent struct { … }           // 8.2: steps, try, needs_approval
```

IDs: each try makes its answer's ID and its tool message's ID when it starts, under the chat's lock like Send, and messages sort by (turn, ID). So a user message sent during the try sorts after the answer and its results, and a retried try leaves nothing behind.

A turn in one picture:

```
Send → AppendMessage → runner.turn → step ─┬─ models.Stream ──► coalescer ──► Publisher.Delta
                                           ├─ ChatsDB.AppendMessage ──► Publisher.Part
                                           └─ runTool ──► tool.Run ──► ProjectDB (writer)
```

Skills (8.9): block 1 has the chat's loaded skills after the role, then the skill list. A tool's first call in a chat also
loads the skills whose `load_with` names it, if they fit. Each skill's text is a `skill_text` notice after its chip,
which `shape` joins to the call's result; in the turns before the last cut, a skill in block 1 joins as a stub.

Scenario runner (TASK-001, 8.4): `internal/scenario` builds a project, the real orchestrator and its tools for each run,
with fake tools from the set's files in place of the tools the app doesn't have yet. `cmd/jenab-scenarios` runs sets on
the models of a models file and writes a report to `<set>/results/`:

```go
func Load(dir string) (*Set, error)                       // _set.yaml and one YAML file per scenario
func RunSet(ctx context.Context, s *Set, opt Options) (*Report, error)
func (f *ModelsFile) Select(names []string, env Env) (*Models, error) // keys from the environment or a .env file
func (rep *Report) Write(dir string, prev *Report) (string, error)    // <time>.json, <time>.md and the transcripts
```

Store and provider additions (P1-10): `ChatsDB.LastTurn`, `ChatsDB.LastActivity` (with the `messages_activity` index), `provider.Registry.Resume` (ends a provider's pause and wakes the calls waiting on it), `Event.Paused` and the `EventWait` with `Wait` 0 when the wait is over, `fake.Provider.Replace`.

## 8. `pipeline` and `view`

```go
// pipeline (6)
type Runner struct { … }
func New(d Deps) *Runner
func (r *Runner) Start(ctx context.Context, p id.Project, pl string, t Trigger, in map[string]any) (id.Run, error)
func (r *Runner) StartScheduled(ctx context.Context, j schedule.Job)  // catch-up and skip rules (6.2)
func (r *Runner) StartFromForm(ctx context.Context, p id.Project, pl string, in map[string]any) (id.Run, error) // for view.Runs
func (r *Runner) DryRun(ctx context.Context, p id.Project, cfg config.Pipeline, in map[string]any) (DryRunReport, error) // 6.8
func (r *Runner) Stop(p id.Project, run id.Run)
func (r *Runner) Wait(ctx context.Context) error
func (r *Runner) Tools() []tool.Tool

type Step interface { Run(ctx context.Context, in StepInput) (StepOutput, error) } // Q11
var catalog = map[string]func(config.Step) (Step, error){ "http.get": …, "db.insert_many": …, "llm.select": … } // 6.5
type Publisher interface { RunStatus(RunStatus) }

// P4-02: pipeline validation lives in internal/view (pipeline.go, pipeline_steps.go, schema/pipeline.json); view.ForProject(db) is the one Validator
// for tools and the card, with seams CronCheck (P4-10), Conns (P4-07), Model (P4-08) and SearchProvider; Result.Hosts lists literal hosts (P4-06).
// Storage: store/configs.go keeps pipelines in _jenab_pipelines with the Paused flag; tool.WhenConfigs offers validate, read_config and delete_config.

// view (5)
func Load(ctx context.Context, p *project.Project, viewID string, f Filters, pg store.Page) (Result, error)
func Submit(ctx context.Context, p *project.Project, runs Runs, formID string, values map[string]any) (SubmitResult, error)
func Action(ctx context.Context, p *project.Project, viewID, action string, keys [][]any) (ActionResult, error)
type Result struct { Columns []Column; Rows [][]any; Total int } // shaped (Q33)
type Runs interface { StartFromForm(ctx context.Context, p id.Project, pl string, in map[string]any) (id.Run, error) }
```

P4-03 built the runner as `pipeline.New(Deps)` with `Start` (prepare, then launch), `Stop`, `Status`, `WaitRun`, `Refuse`, `Wait` and `Abandoned`; steps register with `pipeline.Register(use, Step{Run, Writes})`. A run reads, writes and logs through its own `*store.DB` (the copy, for a dry run). Writes carry `store.WithWriteGuard`, `store.SchemaGuard` and `store.WithCommitHook`; `store.DB.Fence` waits out writes already taken. The run log is `store.StartRun`, `FinishStep`, `FinishRun`, `InterruptRuns` and `CleanRuns`. `app.FormPipelines` is the `viewwrite.Pipelines` seam.

P4-04 added the data steps in `internal/pipeline/steps_data.go`, registered with `pipeline.RegisterDataSteps(cat, DataSteps{Notify})`; `Input.ItemIndex` is the `for_each` item's index. `store.RevertRun` reverts in chunks (`undo_part` entries name the rows a chunk flips); `store.UpdateWhere` updates in stoppable chunks; `store.ProjectDB.AddNotification` writes `_jenab_notifications`.

P4-08 added `internal/pipeline/llmstep` (`llm.select`, `llm.extract`), registered with `llmstep.Register`. `provider.Request.OnSend` is called once the slot and pause are past; `provider.Registry.OutputLimit` gives a model's known output limit; `view.SetModels` lets validation check aliases.

P4-10 added the scheduler in `internal/pipeline/scheduler.go`: `NewScheduler(SchedulerDeps)`, `Start`, `Stop`, `Changed` (config events through `SchedulerEvents`) and `NextRun`. `Runner.RecordSkipped` writes a skipped row stamped with the missed time (`skipped.go`); `Runner` refuses scheduled starts of a paused pipeline with `ErrPaused`; `pipeline.Projects.OpenQuietly` opens without marking the project opened; `store.ProjectDB.LastScheduled` gives where missed times start.

P4-11 added the failure streak (`store.FailureStreak`, read from the run log) and alerts: `pipeline/alerts.go` and `failurekey.go` decide what is told, `app.RunAlerts` (`internal/app/schedules.go`) turns an alert into a notification row, a desktop notification and `agent.Orchestrator.RunEnded` (`internal/agent/runs.go`, Mother's notices). `Scheduler.SetPaused`, `Upcoming`, `Flagged` and `Runner.Active` feed `app.PipelineService.Schedules` for the rail and the bottom bar (`native/state/schedules.go`, `native/shell/schedules.go`). `internal/login` is start at login behind a `Values` seam (the Run key on Windows).

P4-06 added `internal/pipeline/netstep` (`http.get`, `http.download`, `html.extract`, `web.search`, `feed.read`), on the one request path in `internal/web/call.go`. `internal/webcheck` holds the checks of URLs, hosts, headers, selectors and spans and opens no connection, so `view` and `viewrun` can use it without `web` (R-48). `view/pipeline_hosts.go` finds the hosts a pipeline or a form writes out; `internal/tool/config.go` asks for them in one card (`chat.Approval.Targets`); `app.FormService` checks them again at the submit; `view/pipeline_migrate.go` checks them after a migration's updates. The redirect rules are `tool.ApprovedRedirect` and `tool.PublicRedirect`.

P4-09 added `store.DryCopy` (`drycopy.go`) and `pipeline.Runner.DryRun` (`dryrun.go`), the run tools in `internal/tool/runs.go`, and the finish notices in `internal/agent/background.go`, with a chat's open tasks in `chat_tasks` (`store/tasks.go`). `view.Validator.InputHosts` finds the hosts a call's inputs can bring in. The skill is `internal/skill/builtin/pipelines`. `web.Options.RootCAs` is for the scenario runner's servers in memory; the app leaves it nil.

TASK-092 moved the reading of pages out of `internal/web`, which keeps the requests, feeds and search. `internal/webpage` takes a page's title, text and links and opens nothing; only `internal/pageworker`, the pool and the worker, calls it. Their limits are in `pageworker/limits.go`. A program that reads pages, and `TestMain` of a package whose tests do, calls `pageworker.IfWorker` first; without it a read is an error. `internal/webpage/webpagetest` holds the hostile pages.

`view` gets a `Runs` value for forms that start a pipeline; `pipeline.Runner` has that method, so `app` passes the runner in and `view` never imports `pipeline`.

## 9. `app`: the services (Q31–33)

`app` holds the services and the `Publisher`, and doesn't import MyGo. `cmd/desktop` builds the services with `NewServices` and hands them to the stores (section 10); the Publisher's events go to the stores on the UI thread (section 2).

```go
type Services struct { Orchestrator; Projects; Registry; Models; Secrets; Settings *Settings; Started Started; Traces *agent.Traces; Logs string; Log;
    Events *Publisher; Notify func(Notification) error; OpenFile func(string) error } // the last three from cmd/desktop
func NewPublisher(emit func(name string, data any)) *Publisher
type Bound struct { Project *ProjectService; Chat *ChatService; Settings *SettingsService; Bucket *BucketService; System *SystemService; Dev *DevService }
func NewServices(s Services) Bound        // tests call the services without a window
func (b Bound) CleanOpened()              // at the start: removes opened copies older than a day

// Settings holds the settings while the app runs (7.6).
func NewSettings(path string, s config.Settings, problems []config.Problem) *Settings
func (s *Settings) Get() config.Settings
func (s *Settings) OnChange(fn func(config.Settings)) // after each save

type ProjectService struct { … } // List, Create, Open → OpenedProject{ID, Name, Mother, Level, Damage}, Activity, FolderWarning
type ChatService struct { … }
func (s *ChatService) List(ctx context.Context, p id.Project) ([]ChatItem, error) // the chat, its State, last activity
func (s *ChatService) Waiting(ctx context.Context) ([]WaitingItem, error)        // every chat waiting, in every open project, with the project's title
func (s *ChatService) Snapshot(ctx context.Context, p id.Project, c id.Chat) (ChatSnapshot, error) // last 30 turns + Seq + Live (Q32)
func (s *ChatService) Messages(ctx context.Context, p id.Project, c id.Chat, from, to int) ([]chat.Message, error) // older turns
func (s *ChatService) Send(ctx context.Context, p id.Project, c id.Chat, text string) (id.Message, error)
func (s *ChatService) Answer(ctx context.Context, p id.Project, c id.Chat, a agent.Answer) error
// Also Create, Stop, Retry, Clear, Delete, Rename, SetRole, SetModel, Archive, SetLevel, Search.
// SettingsService: Get, Save → SettingsView{Settings, Problems}; Providers → []ProviderStatus;
//   Started → the data folder, dev tools and MoveResult of this start; CheckFolder → a FolderWarning;
//   Models → []ModelGroup (the models that are on, by provider, with their aliases);
//   Presets → []PresetItem (a running local Ollama first, with no key);
//   Connect(ConnectRequest) → ConnectResult: checks the key by listing models, stores it, saves the
//   provider with its catalog models on, and points default and fast at it when they point nowhere (3.9).
//   Connect again with the same name, kind and base URL replaces the key and keeps the models; another
//   kind or base URL under a taken name is invalid. Settings changes go through Settings.update, one at a time.
//   Remove(name): deletes the provider, its limit and its key; aliases move to another provider's models.
//   ProviderModels(name) → the catalog models it lists, *Other models* the catalog doesn't know, NoModelList.
//   Usage(days) → UsageReport: tokens by day, chat and model across all projects, with catalog prices.
// BucketService: List → ObjectPage (100 a page), Versions.
// DevService (8.4), read-only, every text redacted: Providers, Log;
//   Turns → []TurnItem (the recorded turns, newest first); Turn(p, c, n) → TurnView: requests with usage,
//   parts and context blocks (Tokens, Point, Cache hit, part or miss: the estimates scaled to the provider's
//   prompt count, compared with its cache read), and tool calls, times from the turn's start; not_found if not recorded;
//   Block(p, c, n, request, block) → the block's text, as BlockText renders it from what was sent;
//   Runtime → the LLM-call slots, providers, and per open project its work and writers, with Stuck flags
//   (work past its Limit, a write running over 30 s).
// SystemService: Memory → sysmem.Reading{Total, Free, Level} for the bottom bar (ok, low or critical);
//   Notify(Notification{Project, Chat, Title, Body}) → a desktop notification (Services.Notify: MyGo's notifications);
//   a click shows the window and sends app:open with the chat.
// Later tickets add files to Send, UndoTurn, PageService and PipelineService in the same style.

type UIError struct { Kind, Message, Details string } // the kind, and the text for *Copy details* (Q25)
// Kinds: invalid, not_found, busy, read_only, closing, provider, internal.
func toUI(err error, log *slog.Logger, redact func(string) string, what string) error // known errors get a message; else logged, "Something went wrong."

type Publisher struct { … }               // implements agent and project Publisher; sends each event through emit, never blocking

// events.go: the event names (Q32)
const EventDelta = "chat:delta"           // also chat:part, chat:status, project:notice, project:activity, project:export,
                                          // and app:open (a desktop notification was clicked); run:status comes with pipelines
```

Every service method starts with `defer s.guard("what", &err)` (Q26). It recovers a panic and turns the error into a `*UIError`, so errors are logged once, here.

## 10. The UI: `native` (SPIKE-048)

The UI is `internal/native`, on MyGo, for `cmd/desktop` (SPEC 5.8).

MyGo (`github.com/egoist/mygo`, pinned in `go.mod`) is the only UI library. Only `kit` imports `github.com/egoist/mygo/ui`; `TestOnlyTheKitImportsMyGoUI` checks the whole repository. `cmd/desktop` imports `github.com/egoist/mygo` for the app, the window, the tray and notifications.

```
internal/native/
  state/                the stores, plain Go with no MyGo, with their tests
    stores.go           Stores{Nav, Projects, Chats, Threads, Settings, Shell, Quotes, Actions, Toasts};
                        Apply(name, data) takes the Publisher's events; notifications for a chat that starts waiting
    doc.go              Post (run on the UI thread later; Window.Update in the app), Mailbox (keeps what is posted
                        before the window exists)
    nav.go              the place in the main area (5.12), back and forward, Ctrl+Tab
    projects.go, chats.go   the projects, each project's chat list, and *Waiting*; one goroutine reloads chat lists
    threads.go, thread.go   each open chat: the snapshot, then chat:part and chat:status; seq numbers and the missed-event reread (Q32)
    stream.go           the answer streaming; each delta applied as it comes (the agent sends at most one every 16 ms)
    settings.go         the settings view and its save queue, one edit at a time
    dev.go              Dev (not in Stores): the turns recorded, the turn picked, the runtime and a block's text for
                        the developer tools (8.4); reads repeat as the screen builds, the turn every second while it runs
    files.go, openfile.go, links.go   the bucket's folders and files read through the services (BucketAPI), paged
                        100 at a time; opening, deleting with Undo and opening with the system app; jenab:// links
                        in Markdown (MarkLinks, CodeLink) and in the user's text (SplitLinks) (4.5, 5.12)
    bar.go              the bottom bar's readings every 2 s while the window shows: memory and provider pauses
    shell.go, quote.go, actions.go   what is docked and hidden, the right sidebar's tab and whether it is hidden
                        (RightOpen, ToggleRight, TASK-063); the quote per chat; send, stop, retry, answer,
                        undo and rewind, the model, attachments (Uploader)
    statetest/          Fake: in-memory services, so screens are tested headless and measured without a provider;
                        Dev and SampleTurn for the developer tools
    hosts.go, exports.go   a project's private-network exceptions (HostProblem, one change at a time); the project
                        and chat exports: the estimate, the save dialog (Exports.Save), progress, Stop (TASK-057)
  kit/                  Jenab's components on MyGo's ui (SPEC 5.8)
    kit.go              Root (the window, left to right, tab stops), View, layout helpers, aliases of ui types
    theme.go            Tokens (Light, Dark, from the mockups' index.css), Tone and ToneColors, Theme → ui.Theme, SetThemeSource (5.11)
    titlebar.go         the window's title bar (TASK-063): one line as high as the window's buttons (barHeight; BarHeight
                        where the system keeps its own), BarButton and BarIconButton (28 DIPs), ControlsRoom (the room
                        for the window's buttons),
                        BarToggle and BarGroup (the right sidebar's tab icons), PanelHead, PanelTitle, ThemeSourceOf
                        (also the window buttons' theme in cmd/desktop)
    fonts.go, fonts/    Geist, Geist Mono and Vazirmatn as variable TTF files, RegisterFonts; versions and SHA-256 in fonts/README.md
    icons.go, icons/    the Lucide icons the screens use (ISC)
    dir.go              RightToLeft: a text's direction from its first strong character, as dir="auto"; TextInput,
                        TextArea and the composer take their text's direction from it (TASK-062)
    markdown.go         Markdown{View, Stream}: code blocks (tab stops every 2, copy), lists and tables in their own
                        direction (Options.Block), ShareSelection across a thread; links by one rule: a #heading
                        scrolls, Own takes jenab://, the rest open only if SafeLink allows (TASK-064)
    safelink.go         SafeLink: http, https and mailto only (MyGo's ui.SafeToOpen), for every link from data (TASK-064)
    frame.go            Rail, RailTile, SidePanel, HeadedSidePanel, Bar (it moves the window), Main, List (virtual),
                        NavItem, Count, Dot (5.12)
    button.go, input.go, overlay.go, sidebar.go, status.go, toast.go   Button (five variants), IconButton, TextInput,
                        TextArea, Tooltip, MenuButton, Dialog, AlertDialog, Sidebar, Badge, Spinner, Alert, Empty, Toast
    chat.go             the chat's pieces: message, bubble, marker, card, disclosure, radios, chips, the composer's input group;
                        MenuPicker (a picker whose label can shrink to its icon) and Narrower (TASK-062)
    narrow.go           the narrow window under 900 px (TASK-062): Narrow, Sheet (an overlay on the start or end edge)
    settings.go         SettingsLayout and its pieces (TASK-055): the one frame of Settings and project settings;
                        its list is 224 px wide, 176 under 900 px
    tester.go           NewTester (MyGo's ui.NewTester for the screens' tests, which can't import ui) and HasRole;
                        WindowsButtons, Pressed, UnderWindowButtons, OffTheWindowButtonsMiddle and Description for the
                        title bar's tests
    datatable.go, picker.go, lanes.go, titledcard.go, sharebar.go, linesview.go, linkbutton.go   the developer
                        tools' pieces: DataTable, Picker (a select), TimeAxis and Lane bars, TitledCard, ShareBar,
                        LinesView (a long text as a virtual list of lines), LinkButton
    tree.go, split.go, tabs.go, pathbar.go, statusbar.go, endpanel.go, picture.go, linktext.go, item.go,
    toastaction.go, clipboard.go   Tree, Split (the dock's divider), Tabs, PathBar, StatusBar, EndPanel (the right
                        sidebar), Picture, LinkText and LinkBubble, Item, ToastAction, CopyText (TASK-056)
    form.go, segmentgroup.go, progress.go, itemrow.go, path.go, textlink.go, actionbutton.go,
    dialogparts.go, navrow.go, icons_project.go   the project screens' pieces (TASK-057): Field, CheckField,
                        SegmentGroup, Progress, ItemRow, Path, TextLink, ActionButton,
                        DialogText, DialogFooter, Locked, NavRow, MenuTitle, TileSpinner; tester_pages.go: InView
  shell/                the frame (5.12): the rail, the chat list, the main area, the right sidebar and the bottom bar
    dock.go             a file in the main area with the chat in a resizable dock; the right sidebar under its title;
                        the bottom bar; the project's chats in the rail while the chat list is hidden
    titlebar.go         which bar ends at the window's end edge (barEnd, chatEnds), and the right sidebar's tab
                        icons there (TASK-063)
    narrow.go           under 900 px: the left overlay (rail and chat list), the right overlay (the right sidebar),
                        the chat drawer over a file, and a header with the menu button on pages (TASK-062); the header
                        also tops pages without a chat in a wide window, as their part of the title bar (TASK-063)
  files/                the Files tab (a Tree of one folder, with a path bar) and the file view: Markdown and text,
                        pictures, *Open with the system app* for the rest, and the versions (4.5, 5.12)
  projects/             the project screens (TASK-057): welcome, new project, project settings, the folder warning,
                        private-network exceptions, the project and chat exports, the project and chat menus
  chat/                 the chat screen: thread rows, parts, cards, the composer (5.8, 8.3, 8.8)
  dev/                  the developer tools (8.4): the turn inspector and *Runtime*, on one page the rail opens;
                        format.go: its numbers, sizes, times and labels
    logic/              its pure logic, with its tests: line diff, rewind and undo
                        texts, rows, parts, cards, notes, refresh, the composer, the provider form's choices
```

- **Threads:** a store is touched on the UI thread only. Work that waits runs in a goroutine and posts back with `Post`; a method whose caller may wait returns a channel or takes a callback.
- **Screens** import `kit`, `state` and the Go side's types (`app`, `chat`, `id`, `agent`, `store`), never MyGo. A screen is a type with a `View(c *kit.Context, …)` method, built every frame from the stores.
- **Tests:** every kit component has a headless test (light and dark, focus, label, right-to-left text). The stores and `chat/logic` are tested without a window. `shell` and `chat` are tested headless against `statetest`.
- **Coming:** `settings` (TASK-055), and pages and pipelines with their phases.

## 11. Open points

1. **Retry after text was shown.** Decided in P1-10: each try streams a new message (`Status.Streaming`), and the UI drops the deltas of a try that failed, so a retry never shows text twice.
