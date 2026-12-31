# mankit

What the `-man` dashboards share: [gitman](https://github.com/nayweelabs/gitman),
[dcman](https://github.com/nayweelabs/dcman) and
[checkman](https://github.com/nayweelabs/checkman). A change here reaches all
three, instead of being made three times.

| Package | What it is |
|---|---|
| `desktop` | Copy to and paste from the clipboard (OSC 52, tmux, WSL `clip.exe`, system tools), open a URL in the browser, `IsWSL` |
| `textinput` | bubbles' text input, with paste through `desktop` |
| `selection` | Drag with the mouse to select text on the screen and copy it |
| `light` | The header's traffic light: 🟢 focused, 🟡 refreshing in the background, 🔴 not updating, and 🔵 busy while work runs: a spinner and a clue (`fetching`, `pushing +1`). `Busy(label)` marks a job and returns its `Job` and the spinner's first tick, `Idle(job)` ends it on success or error; hand messages to `Update` and return `Next()`. Busy wins over green and yellow, red wins over everything; with `NO_MOTION` set the spinner stands still and the clue stays |
| `notice` | The status line's latest message, put first for a few seconds so "copied 2 lines" shows even over a search or a running action |
| `search` | Search the pane: every hit marked, `n`/`N` between them, the status line |
| `theme` | The shared colours: five palettes (`default`, `nord`, `gruvbox`, `solarized`, `high-contrast`), each with a dark- and a light-terminal variant, plus `mono`. `theme.Resolve(app, flag, set)` picks one from `--theme`, then `NO_COLOR`, then `theme:` and `background:` (auto, dark, light) in `<app folder>/config.yaml` (see [Where the files are](#where-the-files-are)). An app's theme embeds `theme.Base` and builds its own colours from the chosen `Colors` |
| `header` | Pieces of the top line: `Location` shortens a path from the left |
| `palette` | The command palette (`:` or `ctrl+p`) over the app's own command type, and the footer's favorites. `palette.Settings(rows)` makes a command of every setting (`setting:<key>`, labelled `key: value`, found by its help with `SettingHelp`); running one opens the Settings view on that row (`SettingKey`), and a setting is never starred: `Favorites.Toggle` answers `palette.ErrSetting` ("settings can't be starred"), a notice to show, not a failure |
| `confirm` | Asking before acting: `y` or `enter` says yes, any other key cancels |
| `list` | The left-hand list: the highlighted row wraps to show its whole text, with scrolling and mouse clicks that account for it |
| `split` | The border between the list and the pane: `[` widens the pane, `]` the list, `=` resets, or drag the border; the list keeps its width when the window grows, saved in `<app folder>/split` |
| `settings` | Every key of `config.yaml` to see and change: mankit's `theme`, `background` and `commands`, then the app's own, each read flag first, then `NW_<APP>_<KEY>` (`settings.Variable`), then the file, then the default (G-STACK-19), by one reader (`settings.LoadFor`) that `theme.Resolve` uses too; an app key the app reads only through `settings.Load` says so (`Key.Loaded`), and only those, with mankit's colours, are named in the help. `settings/cli` adds `<app> config list`, which says where each value came from, `<app> config set <key> <value>`, `<app> config check`, which says what `config migrate` would ask or move, or `settings up to date`, and `<app> config migrate`, which does it |
| `usercmd` | Your own commands from `<app folder>/config.yaml` (an old `commands.yaml` is moved in on first load): palette entry, optional key, a line with the selection filled in, run without a shell (each value one argument) unless the command says `shell: true`. In `shell: true` commands values arrive as data in the environment, as `"${NW_MANKIT_V_name}"` (prefix `usercmd.ValuePrefix`; the old `MANKIT_V_name`, `usercmd.EnvPrefix`, now deprecated, is set too for one release); don't hand them to `eval`, `sh -c` or arithmetic. `usercmd/cli` is `<app> command path`, `create`, `check` and `edit`. The file's form, mankit's keys and a command's fields are contracts mankit/v3 app-config |
| `helpout` | The one layout for `<app> help`, `<app> --help`, `<app> <thing> help` and a usage mistake: what the app is, how to start it, its commands, its flags (`--diagnose` among them), the environment variables that work (`NW_ACTOR`, and each writable setting's `NW_<APP>_<KEY>`, by name only), the repository |
| `diagnose` | `--diagnose` on every command, added by `helpout.Execute`: the command runs as usual and also writes a report, the document `DiagnosticsReport` (contracts mankit/v5 diagnostics-report, the one home of its fields), safe to share (no file contents, tokens, license keys or a URL's user and password; home as `~`), to `diagnostics/` in the app's data folder, the last 10 kept and this user's alone, naming its path on stderr, also on failure. In human output a failing command's error ends with "run again with --diagnose to make a report"; with `-o json` nothing changes. An app says who it is with `diagnose.Use(diagnose.App{ID, Version, Keys, Project})`, times its work with `end := diagnose.Step(name)` and `end(err)`, adds what only it knows, a JSON object written under its product id beside the form it names, with `diagnose.Facts(form, func() any)`, and marks a command's arguments secret, such as a license key, with `diagnose.SecretArgs(cmd)` |
| `build` | Whether the running binary is a release or a dev build: `build.Released()`, set only by the release tag stamped at build, and the product line it is sold as: `build.Line()` (see [Release or dev build](#release-or-dev-build)) |
| `envname` | How an app's environment variable is named, the one home of the rule: `envname.Name(id, key)` is `NW_<APP>_<KEY>`, which `settings.Variable` and `actor.SourceVariable` give. For a renamed environment variable: `envname.Lookup(newName, oldName)` reads the new name, else the old one with a one-line notice on stderr (G-STACK-20); new wins when both are set. A product uses it for one release, then drops the old name |
| `home` | Where the org's apps keep their files: the org's config and data folders and a folder per product, `<product id>-dev` in a dev build; it names paths and writes nothing |
| `ask` | Asking before a CLI verb changes anything, in the style the user picked for that type of change (`name`, `yes-no`, `never`); refused without `--yes` when there is no terminal |
| `prefs` | What every app adds beside `settings/cli`: `<app> confirm list`, `<app> location list`, `config set confirm.<type>`, and `prefs.Asker`, which asks in the app's styles and saves a remembered answer |
| `serve` | The server every app shares: the token guard, the contract, answers in the contracts envelope, asking before a change over HTTP, and `serve [--detach]`, `server list`, `server stop`, `server link`, `server logs`, `server events`, `server token renew`, `mcp` (see [Serve](#serve)) |
| `actor` | Who does a thing (G-STACK-20): `actor.Who()`, who runs the process, read once: `NW_ACTOR` when the shell sets it (an agent sets its name once), else git's `user.name`, else the system's user; `actor.With`/`Of`, the actor a request carries, from the `NW-Actor` header of a signed-in request (`header`); a tool call over `/mcp` with that header runs its command with `NW_ACTOR` set to it, its source still `header` (the app's `NW_{APP}_ACTOR_SOURCE=header`, `actor.SourceVariable`, which only ever lowers trust). A name with a control or format character is passed over, from the header, `NW_ACTOR` or git alike (`actor.Name`). The actor is attribution, not authentication: every client of a server holds the same token, so a name is a claim of who did a thing, never a check of who may. Every log record (`actor` and `actorsource`), every store change (`.changes.json`) and, with `events.Config.Actor`, every event carry it |
| `features` | An app's list of switchable features: each starts on or off, names the values it needs and has a tier, free, pro or enterprise; what closes each, named in the order `List.States` says; it knows no app; `features/cli` is the thing `feature` (see [Features](#features)) |
| `licenses` | What unlocks an app's pro and enterprise features: Ed25519-signed license files, checked offline against the keys the app's build trusts; a closer for the feature list; `licenses/cli` is the thing `license` (see [Licenses](#licenses)) |
| `events` | Live events: CloudEvents 1.0 checked against the app's catalog, sent on `GET /api/events` as Server-Sent Events through `serve`; its feature `streaming-events`, free, gates the stream (see [Events](#events)); `events.Tell` (a handler's, by its request) and `events.TellContext` (work with no request, by its context) send an event no change route causes while the stream is on; `events.TellEvent` tells one the same way and answers the event built, sent or not, such as a notice shown, with no list too; `events.WithThing(ctx, thing)` names the thing told events from that context are about when `Found.Thing` is empty, and `events.ThingOf(list, r)` is the thing `Config.ThingFor` reads from a request, for a handler that tells through another package |
| `noticehub` | The bell's server parts, the notices a page shows, apart from `notice` so a server links no terminal library. `Notices.Show(ctx, sender, note)` shows a page a sender's message as the `notify.*` settings say (`noticehub.Keys`, their defaults read from the schema `configdoc.MankitSchema` names; a meaning they do not map, or map to no kind, takes `notify.as.fallback`'s display, and the event's `shownAs` names the fallback meaning shown, always a meaning and never a display kind, the sender's word kept in `meaning` and the Technical details; a note that does not fall back carries no `shownAs`; a display of kind question, through the fallback, a `notify.as.<word>.show` or `notify.arrange.undo.kind`, for a note that carries no question is standard, at standard's place, `shownAs` kept, its one log line saying why; `notify.as.fallback: undo` is read as `warning`, each note's own log line saying why, at warn, as `undo` is the offer to undo and never a fallback; the Go `Note` takes an empty meaning (`""`) as none given, as rule-kit/v2's left-out `as`, and `Show` fills in the fallback meaning in effect before the contract's checks, so the shown event always carries a word of the contract's form; a meaning given that is not of its form is refused; `noticehub.Check`, in the app's config door check, refuses a fallback that is not one of the five meanings nor `undo` and that no `notify.as.<word>.show` maps), sends `<product>.notice.shown`, its source `/<product>/<thing>` with the thing the context names (`events.WithThing`, else the events' `Config.Thing`), and writes it as one log line under the context's trace; `Notices.ShowUndo(ctx, sender, text)` shows a message of meaning `undo` (`noticehub.MeaningUndo`), the offer to undo Arrange, Tidy or a group, as `notify.arrange.undo.*` say (`Notices.Undo`), never through `notify.as.undo.show`: it serves the page's undo notice, whose Undo button the page draws itself, and the server and CLI send none; `noticehub.History` and `Notices.Route` (`GET /api/notices`, `NoticeList`) read the bell's history back from the log, which only a server logging to a file, a detached one, has: a foreground server has no history; `Notices.RouteLogged` is the same route for an app whose logger comes from `serve.Site.Logged`, its warning logged by that logger, as `Send` reads it; `Notices.Send(log)` (contracts `mankit/v5/notice-send`, the body a page sends to its app's notice route: `POST /api/notices` by default, or the app's own route, still a POST under `/api/`, set as the `Pattern` of the route `Send` answers), which reads the app's logger from `log` on each request (a nil `log`, or a nil logger, takes `Notices.Log`; see `serve.Site.Logged`), takes the page's own message from sender `page` under the request's traceparent, its event about the thing the events' `Config.ThingFor` reads from the request (`events.ThingOf`), as a change of it is: a notice is shown as `Show` shows it, an undo notice as `ShowUndo` does, a page question with its own choices is told as `<product>.notice.asked` (each app lists it in its catalog); `settings.Duration` and `settings.Word` are the contracts' duration and word forms |
| `store/queue` | Shows the change queue and sets its waits: the tickets in a line, `queue.wait` and `queue.limit`, `<app> queue show`, `set` and `unset`. The turns are the store's own (see [Change queue](#change-queue)) |
| `redact` | The one list of rules that keeps secrets out of the `--diagnose` report, every log record and every event: a name holding a secret word marks its value secret (`redact.Name`; `redact.Rule` says the words, and the report's left-out line is built from it), in a `name=value` pair in a text too; credential headers, bearer tokens, a URL's user and password, and every value known secret (`redact.Keep`): the server's token, the license key, the values of `Secret` settings and the arguments `SecretArgs` marks |
| `trace` | The W3C trace context a thing is done under (ADR-E6), the one home of a traceparent's check (`trace.Valid`), of a new one (`trace.New`) and of the trace a context carries (`trace.Carry`/`Get`, `trace.With`/`Of`): `serve.WithTrace`, `serve.TraceOf` and `serve.Trace` give a request serve serves its trace through it, and every log record written in a context carries that context's traceparent, the one `serve.TraceOf` answers; a context with no trace logs none |
| `retention` | Which whole files of a stream go, by age and then by size, oldest first, never the open one (ADR-E10): `retention.Doomed` and `retention.Clean`; each stream lists its files and deletes them its own way |
| `logs` | What every app logs: records in OpenTelemetry's log shape through `log/slog`, a detached server's rotated file in the logs folder, and the telemetry feature that sends them over OTLP (see [Logs](#logs)) |
| `problem` | A Problem (contracts problem/v2) and its types, below everything that makes one: the store and serve say what went wrong the same way |
| `store` | The one storage port (ADR-S22): a scope names its things by keys, reading never waits, every change takes the thing's turn and is made all or nothing, then read back; `store.Migrate` and `store.CopyOnce` bring old files along; `store/cli` is `<app> store unfinished`; `store/storetest` is the conformance suite every adapter passes (see [Store](#store)) |
| `github` | The one GitHub port: small area interfaces over one REST adapter, its rules in the package's doc comment; `github/githubtest` is the fake, a GitHub emulator and the suite both pass |
| `runner` | The one port for starting processes: `Runner.Start(ctx, Spec)` gives a `Process` (Pid, Wait, Stop); its rules in the package's doc comment. `runner.Local` starts real processes (a Spec's Mode: own group, the caller's terminal, or own session without a terminal; a stop is SIGINT then SIGKILL); `runner/runnertest.Fake` records each Spec and answers from a script without a process. `usercmd`'s `Command.RunSpec` builds a command's Spec |

## Settings

`config.yaml` is the one file of each app a person edits: a Resource, contracts
mankit/v3 app-config; a bare one is moved into `spec` once (`configdoc.Wrap`).
`settings` lists its keys, with the value in the file or the default, and
changes one key at a time: a value the key does not allow is refused, naming the
allowed ones, and an empty value puts the key back to its default. The file is
read through contracts' shared reader (`reader`, contracts v2.48.0), so a key it
does not set reads as contracts mankit/config/v1's default, the one home of
mankit's defaults (`internal/configdoc`). An app names its `<app>/config/vN`
schema in its door's `Schema`, and mankit's shared keys come from
mankit/config/v1. A set (`settings.Set`, `ask.Set`,
`ask.Remember`, and through `Door.Edit` the features store and the prefs confirm
set) changes that key's line; through a door that names the app's own app-config
`Schema`, it writes the file in full (`internal/configwrite`): each key that
schema takes and the file does not hold is added at its end with its default,
once, never beside the same key in the nested form, such as `queue: {wait: 30s}`
(G-CODE-9); every other byte stays as it was. A set that names no schema of the
app's (`settings.Set`, `ask.Set`, `ask.Remember`, a door with no `Schema`)
writes its key alone: each app closes `spec` with its own keys, so a key of
mankit's is not known to be one it takes (Designer refuses `theme`). A key
written twice reads as its first. On a file whose keys are in `{braces}`, whose
`spec` is not last, that ends in `...`, or whose top mapping is indented, or any
file where a default cannot be written, a set changes only its key, and the
defaults come with a later write that can hold them (D480). A set to what the
key already reads as writes nothing, save, with no `Schema`, a set to a default
the file does not write, which writes the key. A whole-file write
(`config apply`, the editor's `PUT`) keeps the user's text as written; only a
set writes in full. A value a set cannot change in place (a block, a list, an
anchor, a key written twice or nested, a second document) is refused, to be
changed by hand.

Every write of mankit's own goes through the store (ADR-S22), like every app's:
`config.yaml` (`settings.Set`, `ask.Set`, `usercmd`), the split's width, the
palette's favorites, `store.Migrate`'s mark and `store.CopyOnce`, and serve's
records and token. A package handed a path opens its folder with
`store.Own(app, dir)`, which changes nothing it did not make: a folder that is
there keeps its mode and what is in it, one it makes is 0700, and each file it
writes is this user's alone. `store.EditFile(path, edit)` reads, changes and
writes one file in that folder's turn; called inside a change that already
holds that turn (an app's change of its config folder calling `settings.Set`),
it joins that change instead of waiting for it, and a folder another scope's
change holds is refused at once. `store.PutExec` puts a file that may be run,
so `store.CopyOnce` keeps a script runnable. A `config.yaml` that is a link, to a dotfiles repository say, is read as
it is but refused on a write (`refused`, `outside`): nothing follows a link
out, and the link is never replaced. Change the file it leads to instead.

```go
keys := settings.Keys("hubman", settings.Key{Name: "github", Default: "https", Values: []string{"https", "ssh"}, Help: "how to reach GitHub"})
cli.AddTo(root, app, keys, func() string { return settings.Path("hubman", "") }) // app: the serve.App its answers go through
```

```sh
hubman config list            # KEY VALUE SOURCE HELP; -o json or -o yaml: ConfigList (contracts mankit/v3 config-list)
hubman config set theme nord
hubman config set theme ""   # back to the default
hubman config check           # "settings up to date", or each changed default, moved and dropped key; -o json: ConfigCheck (contracts mankit/v5 config-check, mankit/v7 on envelope/v4); writes nothing
hubman config migrate         # moves config.yaml to this release: per changed default, keep old, take new, keep old for all or take new for all
```

`config check` prints the migrate plan (`configdoc.Plan`, the facts migrate
uses too) and computes none of its own: exit 0 whether the settings are up to
date or migrate has something to do, the answer says which; a file a newer
release of the app moved is refused, "update the app first" (exit 1). A build
that is no release still lists the plan and says it cannot migrate. A secret's
value shows as `<hidden>`.

`settings.Keys` gives every app mankit's keys: `theme`, `background`,
`commands`, the app's own, then `retention.events.days` (whole days, 1 to
3650, 30 by default), `retention.events.size-mb` (whole megabytes, 10 to
100000, 200 by default), `retention.logs.days` (1 to 3650, 90) and
`retention.logs.size-mb` (10 to 100000, 500), whose `Check` refuses any other
value (contracts mankit/v5 app-config).

`settings.Path(app, dir)` is `<dir>/<app>/config.yaml`, the app folder
(`home.File(app, "config.yaml")`) when `dir` is empty; `theme.ResolveIn(path, flag, set)` reads the colours from
any path, and `usercmd/cli.CommandAt` serves `<app> command` for any path.
`cli.AddToE` reports a clash with an existing `config` command or `-o` flag
instead of working around it. `settings.Next` is the value after the current one, for a dashboard
that changes a key with `enter`.

### The config door

`settings.Door` is the one way to write `config.yaml` whole, for both doors:
`GET` and `PUT /api/config` (`settings/cli.Routes(door)`, added to the Site's
routes) and the app's own `config apply <file>`, which calls
`door.Write(ctx, text, settings.AnyVersion)` after it asks. mankit reads,
checks and writes the file; the app plugs in what only it knows:

- `Keys`: a key with `Secret: true` is shown as `settings.Hidden`, in
  `config list` too; sent back as it is, the value is kept.
- `Check(path, text)`: the app's reading of a whole config, on the text as it
  would be written. mankit first checks it is YAML with keys at the top.
- `Apply(ctx, text, write)`: the app's `config apply`, which makes what the
  text lists and calls `write`, mankit's one writer, last. Nil writes the text.

The same routes add `GET /api/config/values`, read only: the `config list`
answer (contracts mankit/v5 config-list), each value with where it came from;
on a mankit v6 contract each row names its group, in the grouped order
(contracts mankit/v6 config-list).
On a mankit v6 or v7 contract each row also says `isDefault`: true when the key is
not in the file or holds the default of the file's version (the schema's, or
the one its default history gives that version), even after a full write put
it there; false when the file holds another value, so the key is set by you.
`set` still says only that the file holds the key. `config migrate`
keeps the old value only of a key set by you; a key held at its old default is
asked about like one never set. When a page answers one question per POST, each
key is asked once per run: the run's saved reports (report.json, mankit's own
file) mark it open until the last answer stamps the file, and the next POST
skips the keys it answered.

`PUT` or `DELETE /api/config/values/{key}` puts one key back to its default,
the same as `config set <key> ""`: it asks first, as a change to the system
itself, refuses a key the config does not have (404) or a read-only one, and
answers with that key's row as `GET /api/config/values` gives it:

```sh
curl -X DELETE "http://127.0.0.1:7480/api/config/values/theme?confirm=<id>"   # after the 428 question
# {"kind":"ConfigList","data":{"file":".../app/config.yaml","rows":[{"key":"theme","value":"default","source":"default","set":false,"isDefault":true,...}]}}
```

`config list` and the root help's Environment group keys by name
(`settings.Group`): `retention.events.days` under Retention › Events, a key
with no dot under General.

`GET` answers a `ConfigFile` (contracts mankit/v3 config-file): the text with
secrets hidden and its `version`, the sum of that shown text, so it gives no
secret away. A config takes no key written twice in a section, and no anchor,
alias or merge key, which could carry a secret past the key that hides it: a
file holding one is not shown (a failure naming its line, to be put right with
`config apply <file>`), and a write of one is refused at its line. `PUT` takes `{"text", "version"}`. A refusal
is answered before anything is asked, and nothing is written: 400 at its line
(`at[].line`) for text the check refuses, 409 with reason `changed` when the
file is no longer at `version`, so a page offers to reload. Every other `PUT`
asks as a change to the system itself: the user's `never` does not silence it
and the answer is never remembered, because the config holds those styles
itself. The file is replaced in one step, in the config folder's turn
(ADR-S14), only if it is still at `version` then, and each hidden secret takes
the value the file holds in that turn. No refusal shows a secret value, and a
refusal's place names the file as `config.yaml`, never its machine path, which
problem/v2 takes nowhere; its detail names the path.

```go
door := settings.Door{Path: func() string { return settings.Path("hubman", "") }, Keys: keys, Check: check, Apply: apply}
site.Routes = append(site.Routes, cli.Routes(door)...)
```

While the server runs, `door.Watch(changed)`, set as `serve.Site.Running`,
calls `changed` once per change of the config.yaml: a `config set` or
`config apply`, a hand edit or the server's own write, and a file created or
removed. A burst of writes is told once, 250 ms after its last write
(`settings.WatchQuiet`) or 2 s after its first (`settings.WatchLongest`),
whichever comes sooner. mankit names no event: the app picks the one
`changed` sends. The path is read on each look, so a moved file, or a config
folder that appears late, is followed and told as a change. A watch that
cannot start says so once in the server's log and keeps looking quietly (a
door with no `Path` at all stops there, as it can never get one); a panic in
`changed` is logged with its stack and the watch goes on; the server runs on.

```go
site.Running = door.Watch(sendConfigChanged) // the app's own, which sends hubman.config.changed
```

`settings/report` keeps what each `config migrate` did, the one record the
command and the Settings page both show. `report.Write(ctx, app, r, before)`
saves a `report.Report` in a new folder of the app's data folder,
`migrate/<time>-<from>-<to>/` (`<time>` in UTC, so names sort oldest first;
`<from>` is `none` for a file with no `metadata.contracts`), with
`report.json`, `report.txt` (the same Report in plain words, `Report.Text`)
and `config.yaml.before`, in one change of the store. A Report lists the keys
moved, the changed defaults kept or taken, the keys kept because you set them,
the values changed for you to check, and what was refused with what to do
next. A Report with none of these but keys you set writes nothing. Two in the
same instant never share a folder. `config.yaml.before` holds the file exactly
as it was, secrets included: it stays in the app's private data folder and is
never served by `report.Read`, `report.List` or the web. In the Report itself
the caller (`config migrate`) gives a `Secret` key's value as
`settings.Hidden`; `Write` does not check it. `report.List(id)` and
`report.Read(id, name)` read the reports back; a name is one folder, and a
report whose `report.json` cannot be read is listed with its `Problem`, the
others as usual. contracts has no form for the report,
so `report.json` is the Report's own small shape.

## Where the files are

Every app of the org keeps its files in one place, the same on Linux and macOS
but for its logs (G-STACK-8):

| What | Where | `home` |
|---|---|---|
| the org's config folder | `$XDG_CONFIG_HOME/naywee`, else `~/.config/naywee` | `home.Dir()` |
| the org's own files (the org's licenses and its queue) | the org's config folder; in a dev build `naywee-dev` beside it | `home.OrgDir()` |
| one app's config (the app folder) | `<config folder>/<product id>/`, `<product id>-dev/` in a dev build | `home.Product(id)` |
| the org's data folder | `$XDG_DATA_HOME/naywee`, else `~/.local/share/naywee` | `home.Data()` |
| one app's data | `<data folder>/<product id>/`, `<product id>-dev/` in a dev build | `home.ProductData(id)` |
| the org's logs folder | Linux: `$XDG_STATE_HOME/naywee`, else `~/.local/state/naywee`; macOS: `~/Library/Logs/naywee` | `home.Logs()` |
| one app's logs | `<logs folder>/<product id>/` | `home.ProductLogs(id)` |

The folder name is the one constant `home.Org`, so the org's rename changes one
line. A relative `XDG_*` value is ignored, as the XDG rules say.
`home.Folder(id)` is the name of an app's config and data folders: the product
ID in a release, `<product id>-dev` in a dev build (ADR-L5), so a dev build
never reads or writes a release's config and data. The org's own files, the
org's licenses among them, are in `home.OrgDir()`: the org's config folder in a
release, `naywee-dev` beside it in a dev build. The logs folders are the
same in both. mankit's own files are in naywee forms (contracts mankit/v4,
`internal/forms` says what is read and what is rewritten); each is read
through contracts' shared reader with its mankit/v7 schema (`configdoc.Fill`),
so a default contracts adds to one needs no new mankit code.

Up to mankit v4 the folders were named `elderlygate` (`home.OldOrg`); the
first ask for an app's folders moves them once (`store.MoveOld`,
`home.Renamed`).

`home.File(id, name)` is `<app folder>/<name>`, a path and nothing more: it
never copies or makes a file, so a read-only verb changes nothing.
`home.Config(id, dir)` is `<dir>/<home.Folder(id)>/config.yaml`, the app folder's
`config.yaml` when `dir` is empty.

`store.Migrate(id, names...)` brings each named file the app kept before in the
system's config folder (`~/.config/<app>/` on Linux,
`~/Library/Application Support/<app>/` on macOS) into the app folder. The app
calls it in one explicit step before its first write: in a verb that changes
something, or when its TUI starts; a read-only verb never calls it, so it
changes nothing. mankit's own files are
`config.yaml`, `split` and `favorites`, so gitman, dcman, checkman and hubman
keep their settings. The old file stays as it was, so an older build of the
app still finds it. Each copy runs once: when it is done, Migrate leaves a mark
in `<config folder>/.migrated/<home.Folder(app)>/`, so a file the user deletes afterwards
never comes back. A name with no old file, or a copy that fails, leaves no
mark and is tried again next time. Both live in `store`, since they write, and
`home` only names paths.

```go
if err := store.Migrate("gitman", "config.yaml", "split", "favorites"); err != nil {
	fmt.Fprintln(os.Stderr, "warning: old settings not copied:", err)
}
```

Until then a read finds the old file where it is: `home.Current(id, name)` is
`home.File(id, name)`, or the old file while the new one is missing, Migrate has
not copied it and the old one exists. It never touches a file, so a read-only
verb shows the value in use before the first change.

`store.CopyOnce(from, to)` does the same for anything else: when `to` is missing
and `from` exists, it copies the file or the whole folder, leaves `from` as it
was, and reports whether it copied; the store's own `.queue` and `.store`
folders inside `from` are not copied. A folder appears whole or not at all, and a `to` another process
made while the copy ran is kept: the copy is placed only where nothing is.

```go
dir, _ := home.ProductData("control-room")
h, _ := os.UserHomeDir()
old := filepath.Join(h, ".local", "share", "control-room", "github.json")
if _, err := store.CopyOnce(old, filepath.Join(dir, "github.json")); err != nil {
	return err
}
```

## Help

Every app answers `<app> help` and `<app> --help` in one layout. The app says
what it is, how to start it and where its repository is; the commands and
their one-line help come from cobra, hidden and deprecated ones left out. A
`Flags:` section lists the root's own flags, when it has any. A thing, a
command with commands of its own (G-STACK-5), answers `<app> <thing> help`,
`<app> <thing> --help` and `<app> help <thing>` in the same layout: its own
short line first, then its verbs and its own things, its flags and `More:`.
`Apply` gives every thing its `help` verb. `<app> help <verb>` and
`<app> <verb> --help` keep cobra's full help.

`<app> help -o json` (or `-o yaml`) prints the same commands and flags as
data: contracts mankit/v1 `Help`, whose `old` is always an empty list.
`<app> help <thing> -o json` and `<app> <thing> help -o json` hold only that
thing, the same answer. It is the app's answer, in
the app's envelope, so the app hands helpout its printer:

```go
helpout.Apply(root, helpout.Info{
	What:   "a live visual board",
	Answer: func(c *cobra.Command) helpout.Answerer { return app.Printer(c) },
})
```

An app that sets no `Answer` refuses `help -o json` with a plain error, never
text.

```go
helpout.Apply(root, helpout.Info{
	What:  "a git dashboard for the terminal",
	Start: []string{"gitman", "run it inside a git repository"},
	More:  "https://github.com/nayweelabs/gitman",
})
```

```
gitman: a git dashboard for the terminal

Start:
  gitman
  run it inside a git repository

Commands:
  help      Help about any command
  version   Print the version

Flags:
      --theme string   the colours: default, nord, gruvbox, solarized, high-contrast, mono

More: https://github.com/nayweelabs/gitman
```

A usage mistake prints `error: <msg>`, then the layout, both to stderr, and
exits 2: an unknown flag, an unknown verb, `<app> help <unknown topic>` and a
wrong number of arguments. A mistake on a verb shows that verb's usage instead
of the layout. A command with verbs and no `Args`, the root or a group, takes
no other word (`<app> remote nope` is a mistake on `remote`); an app that wants
positional arguments sets `Args`. A command with verbs and no `Run` gets one
that shows its help, so its `PersistentPreRun` hooks run first. A run-time error (whatever a `RunE`
returns) never shows the layout: it comes back untouched, for the app to print
with its own message and exit code. `Execute` owns the root's flag error func
and silences cobra's own error and usage printing.

```go
code, err := helpout.Execute(ctx, root) // 0, 2 after a mistake, 1 with err
if err != nil {
	code = report(os.Stderr, err) // the app's own message and exit code
}
os.Exit(code)
```

## Ask before a change

Reading never asks; a verb that changes something asks first and shows what it
will change. How it asks is the user's choice, per type of change.

Every change has one **type**: `create`, `edit`, `move`, `focus`, `archive`,
`close`, `delete`, `settings`, `connect` or `run` (`ask.Create` … `ask.Run`).
Each type has a **style**:

| Style | In a terminal |
|---|---|
| `name` | `Type <name> to go ahead (add ! to stop asking for <type>): `: the exact name says yes |
| `yes-no` | `Proceed? [y/N/a] `: `y` or `yes` says yes, `a` or `always` says yes and stop asking |
| `never` | no question |

The style lives in the app's own config only, as `confirm: {delete: name, move: never}`.
`ask.Load(path)` reads it, `ask.Set(path, type, style)` writes one type (`""`
puts it back to its default) and `ask.Remember(path, type)` saves `never` after
"Remember my answer" (`prefs.Asker.Remember` saves it through the app's config
door instead); each keeps the rest of the file and writes the style alone, as a
set that names no schema does. `<app> config set
confirm.delete never` does the same from the command line and refuses a style
that is not one of the three.

By default every type asks `yes-no`, `delete` included. A change to the system
itself (uninstalling, removing a token, dropping data, deleting a board) asks
for the name instead: the app marks those verbs with `System: true` on their
`ask.Action`, and the user can still pick another style for the type
(`ask.Default`): a stored `name` or `yes-no` holds for it. A `never` does not:
"Remember my answer" stops the type's everyday questions, but a change to the
system still asks for the name, and only `--yes` skips it. So its question
offers no way to stop asking: `Type <name> to go ahead: ` or `Proceed? [y/N] `,
and `<name>!` or `a` there says no.

`ask.Resolve(action, product)` gives the style in use for the action and where
it comes from, to show beside it: `product` or `default`. A settings page asks
it per type with `ask.Action{Type: t}`. `ask.ValidType`
and `ask.ParseStyle` check what a config holds, and `ask.Types` lists the
types for a settings page.

`ask.Flag` adds `--yes`, the same help text in every app. `ask.Change` does the
rest:

- with `--yes` the change goes ahead without a question;
- with no terminal on stdin and stderr (a script, a pipe, an agent) the change is
  refused, whatever the style: `refused: <what>; pass --yes to make the change`;
- otherwise it asks in the style. Any other answer, an empty line or the end
  of input says no: `refused: <what>`.

A refusal wraps `ask.ErrRefused`, and `helpout.Execute` exits 3 on it, so a
caller can tell a refusal from a failure (1). When the answer has `Remember`,
the user asked to stop asking for that type: the app saves `never` for it in
its own config. `ask.Change`
writes no file.

```go
archive := &cobra.Command{
	Use:  "archive <card>",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		action := ask.Action{Type: ask.Archive, What: "archive card " + args[0], Name: args[0]}
		path := settings.Path("app", "")
		styles, err := ask.Load(path)
		if err != nil {
			return err
		}
		style, _ := ask.Resolve(action, styles)
		answer, err := ask.Change(cmd, action, style)
		if err != nil {
			return err
		}
		made := board.Archive(args[0])
		if err := ask.Keep(action, answer.Remember, made == nil, func(t ask.Type) error { return ask.Remember(path, t) }); err != nil {
			fmt.Fprintln(cmd.ErrOrStderr(), "warning: archive will still ask:", err)
		}
		return made
	},
}
ask.Flag(archive)
```

An empty or unknown style is `ask.Default(action)`, and `name` with no `Name`
asks yes-no.

```sh
app archive 7          # archive card 7
                       # Proceed? [y/N/a]
app archive 7 --yes    # no question
app archive 7 < /dev/null; echo $?   # refused: archive card 7; pass --yes to make the change
                                     # 3
```

### Choose one option

Some changes ask the person to pick one of several answers rather than say
yes, such as `config migrate` asking per key "keep the old default or take the
new one". `ask.Choice` is that question: the change (`Action`), the settings
`Key` the options decide, the `Options` (`ask.Option{ID, Label}`) and the
`Suggested` option. `ask.ChooseFlags` adds `--yes`, `--confirm` and
`--choice`, and `ask.Choose(cmd, choice)` gives the option picked:

- with `--yes` it takes the suggested option without a question;
- in a terminal it lists the options by number, and Enter takes the suggested
  one; a number or an option's id picks one, anything else says no
  (`refused: <what>`);
- with no terminal it is an `*ask.Asked`, a refusal (exit 3) carrying the
  Question (contracts question/v2, style `choose`, with `key`, `options` and
  `suggested`): `refused: <what>; answer with --confirm <id> --choice
  <keep|take>, or pass --yes for take`. `serve.Printer.Asked(w, err)` prints
  that Question with `-o json` or `yaml`, the same answer serve's 428 carries;
- `--confirm <id> --choice <option>` answers it. A command keeps nothing
  between runs, so the id is a sum of the command, its arguments and flags
  (not `-o` and `--contract`, which say only how it answers) and the question:
  the same request asked the same question gets the same id.

It asks whatever style the user picked for the type, since a remembered yes
picks no option. A choice without a key or options, with an option twice or
a suggested one not among them is the app's error, never a question
(`Choice.Check`, the one check `ask.Choose`, `ask.Questions.Choose` and serve
run). Only question/v2 has the style `choose`: in a contract before
envelope/v3 it is refused `unsupported_contract`, naming the contract to ask
with (406 on the web, the Problem from `Printer.Asked` on the CLI).

```go
choice := ask.Choice{
	Action:    ask.Action{Type: ask.Settings, What: "serve.port: the default changed from 5173 to 5174"},
	Key:       "serve.port",
	Options:   []ask.Option{{ID: "keep", Label: "Keep 5173"}, {ID: "take", Label: "Take 5174"}},
	Suggested: "take",
}
picked, err := ask.Choose(cmd, choice)
if err != nil {
	return printer.Asked(cmd.OutOrStdout(), err)
}
```

```sh
app config migrate                    # serve.port: the default changed from 5173 to 5174
                                      #   1) Keep 5173
                                      #   2) Take 5174
                                      # Choose 1-2 [Enter = 2]:
app config migrate < /dev/null        # refused: ...; answer with --confirm <id> --choice <keep|take>, or pass --yes for take (exit 3)
app config migrate --confirm <id> --choice keep
```

### prefs: the same asking in every app

`prefs.Asker` is the example above, done once: it resolves the style from the
app's config, asks with `ask.Change`, and its `done` saves `never` only once
the app's change worked (`AskDone` and `ask.Keep`, their doc comments; serve
keeps it at the same moment). `asker.Remember(type)` is that save on its own,
through the asker's `Door`, so a config its schema refuses is refused and
nothing is written; give it to serve as `Site.Remember`. `prefs.AddTo` (after `settings/cli`) adds `confirm list` (each
type's style and whether it is the app's or the default), `location list`
(the app's config, its data, its `events` history and its `logs`, then the
app's `Extra` places; in mankit v5 or v6 `events` and `logs` carry sizes,
which contracts mankit/v5 location-list describes) and makes
`config set` ask first and take `confirm.<type>` (`default` puts the type
back). Each answers through the app's Printer (`Options.App`, a `serve.App`):
`-o json` is `ConfirmList` or `LocationList` in the app's envelope, contracts
mankit/v3 confirm-list and mankit/v5 location-list (mankit/v3's before it);
`config set` answers `ConfigList`.

`prefs.Routes(o)` is the same over HTTP (its doc comment).

```go
read := func() string { p, _ := home.Current("gitman", "config.yaml"); return p }
asker := prefs.Asker{Config: configFile, Read: read, Migrate: migrate, Door: settings.Door{Schema: "mankit/v3/app-config.schema.json"}}
o := prefs.Options{App: app, Config: configFile, Types: confirmTypes, Asker: asker}
err := prefs.AddTo(root, o)
site.Routes = append(site.Routes, prefs.Routes(o)...)
// in a verb:
done, err := asker.AskDone(cmd, ask.Action{Type: ask.Delete, What: "delete branch x", Name: "x"})
if err != nil {
	return err
}
err = deleteBranch("x")
done(err) // keeps "never ask again" only if the change worked
return err
```

## Serve

`serve` is the HTTP door every app shares, so no app writes its own guard,
contract or server commands. The app gives its routes; serve adds the rest.
`<app> mcp` is the third door, the Model Context Protocol on standard input and
output, built from the same commands; `<app> mcp --help` says how to use it.
`serve` gives the same door at `/mcp`, behind its token, for a remote assistant:
`<app> mcp --help` has the steps.
A flag that reads a file or `-` for standard input, such as `apply -f`, marked
`serve.TextFlag`, gives its tool a `text` input on both doors: the command
reads it on standard input, as `-f -` does. A call giving `text` and the flag
together is refused with `wrong_args`. `schema check -f` is marked so.

```go
app := serve.App{ID: "designer", Command: "e-designer", Version: version, Contracts: []serve.Contract{{Version: "v1", Org: "elderlygate"}}, Addr: "127.0.0.1:7480"}
open := func(cmd *cobra.Command) (serve.Site, error) {
	return serve.Site{
		Name: "shop",
		Routes: []serve.Route{
			{Pattern: "GET /api/blocks", Handler: listBlocks},
			{Pattern: "POST /api/blocks", Action: ask.Action{Type: ask.Create}, Handler: addBlock},
		},
		UI:     page,
		Styles:   func() (map[ask.Type]ask.Style, error) { return ask.Load(configFile()) },
		Remember: asker.Remember, // prefs.Asker: through the app's config door
	}, nil
}
cmds, err := app.Commands(open, asker.Ask)
if err != nil {
	return err
}
root.AddCommand(cmds...)
```

A handler answers with `serve.Write(w, r, status, kind, data)` or
`serve.WriteError(w, r, status, err)`. Every answer is the contracts envelope:
`apiVersion` (`<org>/<app>/app/<contract>`), `kind`, `source` (where the answer
comes from; contracts envelope/v3 describes its fields), `data` and `errors`.
The CLI builds the same answer with `app.Answer` or `app.Failure` and writes it
with `serve.Encode`, so both doors give the same bytes.

Each error is a Problem (contracts problem/v2), from the package `problem`,
which sits below everything that makes one: `problem.Fail(type, reason,
detail)` makes one, with a few general types (`problem.TypeRefused`,
`TypeFailed`, `TypeNotFound`, `TypeUnsupportedContract` …) and a reason when a
program needs more (`serve.ReasonToken` …); a program decides by type and
reason, never by detail. An error that is not a `*problem.Problem` is type
`failed`. A failed answer's kind is `Error` in both envelopes.

A person's browser gets a refusal as a short readable page instead: what went
wrong (the Problem's detail), why, and what to do, for each reason a person
meets (a host the server does not answer to, the token, the origin, a contract
it does not serve, a body that is not JSON or too large, settings it cannot
read), with the same status. A browser is a navigation, or an Accept that
ranks `text/html` above `application/json`, as a browser's does; a program,
such as the app's own page fetching `/api/`, `curl`, a health check or the
CLI, asks with `*/*`, for JSON or with no Accept, and keeps the envelope on
every path. The page is built from the
Problem and the app's command alone, never from the request, so the token a
link carries never reaches it; it is not kept (`no-store`) and sends no
referrer. `serve.WriteError` gives it too.

Each of `App.Contracts` is a `serve.Contract`, oldest first, the last the
default; its doc comment says how its Org names its answers, which
envelope it is answered in and which mankit set its mankit answers meet
(`Mankit`). v6 is allowed: mankit/v6 holds only ConfigList, and the other
answers are v5's. A contract on envelope/v4 answers with each Problem as
problem/v3; mankit's own answers (set v6), the version and the question stay
on envelope/v3. A
contract on envelope/v1 is written as mankit v2 wrote it, byte for byte: `ran`,
and error/v1 items with the code each refusal had before Problems
(`token_refused` …) and `supported` for `unsupported_contract`. A reader
decoding `serve.Envelope` reads any of them. `Handler`, `Commands` and a
`Printer` refuse an App whose contracts are not as `serve.Contract` says.

One server may serve many things, such as one per project: it names each
answer's thing with `serve.WriteNamed` / `serve.WriteErrorNamed`; an empty name,
`Write`, `WriteError` and every refusal serve gives itself use `Site.Name`.
Contracts `envelope/v2` says what `source` and each of its fields are for. The
server's record names the server, `Site.Name`, never each thing it serves.

What serve does for every app:

- answers only on this machine's own address, or a name given with `--host`;
- opens the page only from its link (`?token=`), which it swaps for the cookie
  `<app>-token-<port>` (Strict, HttpOnly); an API request carries the token as
  `Authorization: Bearer <token>` or in that cookie, comes from the page itself,
  and sends JSON; a refusal (`refused` with reason `host`, `origin`, `token` or
  `not_json`) is in the contract the reader asked for when the app answers it;
- answers the contract asked for in `Accept-Contract`, else 406
  `unsupported_contract`; `GET /api/version` is never refused a contract: it is
  the one version answer (`VersionAPIVersion`),
  listing the contracts the app answers in `data.supportedContracts`, in the
  contract asked for when served, else the newest;
- answers a change (POST, PUT, PATCH, DELETE) that asks with 428 and a
  Question answer (`QuestionAPIVersion`), unless the user picked `never` for its type. The Question holds a
  one-time id bound to the request (method, path, query, body and type), the
  change's type, whether it changes the system itself, how it asks
  (`type_name` or `yes_no`) and what will change. A person's yes on the page
  sends the same request with `confirm=<id>`: it runs once, within five
  minutes, and any other id asks again (`ask.Questions` keeps them, one per
  server). `confirm=<id>&remember=yes` also stops asking for the type
  (`Site.Remember`). A program's yes in one call is `confirm=yes` with its token
  in `Authorization: Bearer`, as a script or `curl` sends it, HTTP's `--yes`;
  from the page's cookie it is no yes, and the change is asked. An app that
  reads `confirm` on a route of its own asks `serve.YesInOneCall(r)`, never the
  query alone.
  The guard already refuses a request from another page (`Origin`,
  `Sec-Fetch-Site`); the id is defence in depth, and makes a person's yes count
  for exactly the change they were shown. Every change route names its action type; `Handler`
  refuses one that does not. `Route.ActionFor`, when set, says what one
  request changes and whether it asks at all: a request that only follows a
  yes already given, rehearses, or changes nothing the person is asked about
  goes through unasked, and one may ask as the type it says. ActionFor reads a
  copy of the body, read once within the size cap (413 `refused`, reason
  `too_large`, past it), so the handler still gets it whole; a request that
  does not ask remembers nothing; an ActionFor that
  fails is logged and answered 500 `failed`. A change to the system itself
  always asks. The question is for the person, never a guard:
  the token is the guard.
- asks a choose question on a route with `Route.ChoiceFor` instead of
  ActionFor (see [Choose one option](#choose-one-option)): 428 with a Question
  of style `choose` whatever style the user picked, answered with
  `confirm=<id>&choice=<option>`, once; a wrong option or a used id asks again,
  a program's yes in one call takes the suggested option, and `remember=yes`
  remembers nothing. The handler reads the option with `serve.Chosen(r)`. A
  ChoiceFor whose question `ask.Choice.Check` refuses is logged and answered
  500 `failed`, as a failing ActionFor is, before any answer is taken.
- reaches a switchable module only through `Site.Features`: the `serve.Part`
  attached to a feature adds its routes, answered 404 `not_found` while the
  feature is off and 503 `failed`, reason `feature_needs_values`, while it is on but misses a
  value it needs, and hears of each change answered well (`Route.Changes` says
  the thing it changes), or that it missed one while off or broken, so no
  handler calls the module (see [Events](#events)). `serve` writes one line
  at start for each broken feature, naming each missing value and its purpose;
- refuses to start, with `failed`, reason `core_needs_values`, naming each missing value and its
  purpose, while a value the app's core cannot run without is not set
  (`Site.Needs`, found by `Site.Lookup`): a core part is not a feature and has
  no switch.

Each error has a code (`serve.Code…`); a program decides by the code, never by
the message. `<app> serve --help` and `<app> server help` are the reference
for the commands. Every server, detached or in the foreground, leaves a record
in `<data folder>/<folder>/servers/`, in the shape of contracts `mankit/v1`;
`server list` lists them and says which is detached. The link that carries the
token is printed only when asked for: by `serve` (to a terminal only, since a
running server's output may be its log), `serve --detach`, `server link` and
`server token renew`; never into a server's log.

A server logs records (see [Logs](#logs)): to stdout in the foreground, and
detached to `<logs folder>/<folder>/<address>.log`, which its record names and
`server list` shows.

Two commands watch a running server from another terminal. Without an
address each reads the only server running, and with several it names them
and reads none; Ctrl+C stops only the watching, never the server.

- `server logs [addr] [--follow] [--since 10m] [--level warn]` prints a
  detached server's log, the rotated files first, and with `--follow` each new
  line across rotations; `-o json` gives each record as written.
- `server events [addr] [--follow] [--actor <name>] [--type <type>]` reads
  `GET /api/events` with the machine's token, as `server link` signs in
  (without `--follow` it stops at the replayed comment, or after 2 seconds
  with no line, for an older server): the
  events the server keeps, then with `--follow` each new one, one line each
  (time, actor, type, subject); `-o json` gives each CloudEvent as sent.

The page reads the same two, for its console (Events and Logs): `GET
/api/events?replay=<n>`, and `GET /api/logs`, a detached server's own log as
Server-Sent Events, read as `server logs` reads it. Each frame is one record
(contracts mankit/v5 `log-record`) with its place in the log as its id
(`<generation>:<offset>`, so a page resumes exactly across a rotation),
scrubbed of secrets; a line that is no record, such as a crash's, is never sent. It sends
the newest `?replay=<n>` records (500 without it, at most 2000) from
`?since=` on, of `?level=` and above, then the replayed comment, then each new
record; with `Last-Event-ID`, every record after it, at most 2000; when more
came after it, or no kept file holds that place, first a WARN record of the
server's own (`serve.LogGapBody`, `lastKnown` the place, no id), then the
newest 2000, or the newest `?replay` when the place is gone.
At most 64 log streams are open at once; one more gets 503 `refused`, reason
`too_many_streams`.

Each stream is a free feature of its own, on every tier and on until switched
off (ADR-E9): `GET /api/events` is `streaming-events` (`events.Feature`), and
`GET /api/logs` is `streaming-logs` (`features.StreamingLogs`), mankit's own
in every app's list beside `mcp`, gated by `serve` itself. Off, by the owner's
switch or by `NW_<PRODUCT>_FEATURE_STREAMING_EVENTS_OFF=true` or
`NW_<PRODUCT>_FEATURE_STREAMING_LOGS_OFF=true`, its stream answers 404
`not_found`, an open one ends at its next heartbeat, and the events broker is
not fed; a free feature is never locked by a license. Closed by the variable,
the answer's reason is `feature_env_off` and its detail names the feature and
the variable, and `server events` prints that one line. `server logs` reads the
log file, not the stream. The feature `serve.Console`, pro (a pro or
enterprise license, or the trial, opens it), gates only the page's console,
which reads it from the feature list; an app adds it once its contract answers
mankit v5 or v6 (`mankitset.HasV5`).

`<folder>` is `App.ID`: since v5 an app's folders are named by its product ID
(an old folder of another name moves there by itself, `home.Renamed`).

The token is the machine's, one per app, in `<data folder>/<folder>/servers/token`
(only the user's, 0600), and it stays there: `Handler` reads it itself, an app
never holds or stores one, and every page and client gets in through the link
`server link` prints. `server token renew` replaces it whole; every running
server checks the file on each request and refuses the old token from the next
one on, with no restart. A token file that cannot be read, is empty, or is open
to other users lets nobody in.

The tests check the real answers against the schemas in
[contracts](https://github.com/nayweelabs/contracts).

### CLI only on one machine

Any command can be made CLI only on a machine (ADR-S04): its HTTP route
refuses, and the CLI still runs it. Each `serve.Route` names the thing-first
command it runs in `Route.Command`; a route naming none is never CLI only.
A route that runs one of several commands, picked from each request, names
them in `Route.Commands` and picks with `Route.CommandFor`, which reads a copy
of the body: each command has its own variable, which refuses only the requests
that run it; while any is CLI only, a request whose command `CommandFor`
cannot tell is refused too. `App.CLIOnlyVariable(command)` builds the variable
from it, so no app keeps a list; its doc comment says how the name is made.
`Handler` refuses at start two commands that give the same variable.
`Route.NoTool` keeps a route's commands off MCP, such as a change no command
undoes: no tool over `/mcp` nor `mcp` runs them, and each is still served,
listed and can be made CLI only.

`Handler` reads each variable once, when the server starts, so a change needs
a restart. A CLI-only route answers 403 `refused`, reason `cli_only`, before
anything is asked, and the detail names the variable. The CLI never reads
these variables, and they are not in `config.yaml`, so the config page cannot
switch them off. `GET /api/commands`, which serve answers for every app, lists
the app's command, the one the refusal names, and every command its routes
name, each saying whether it is CLI only, so a page knows what it can run and
shows a CLI-only action before a click: contracts mankit/v3 commands says what
it holds. It is a read no command names, so it is never CLI only itself, and
an app cannot give a route there.

## Logs

`logs` is what every app logs: records in OpenTelemetry's log data model, one
JSON object a line, through `log/slog` (`logs.New(w, id, version)`):
`timestamp`, `severityText` and `severityNumber` (DEBUG 5, INFO 9, WARN 13,
ERROR 17), `body`, `attributes` (flat, a group's keys joined by dots) and
`resource` (`service.name`, `service.version`). A Problem in a record is an
attribute in its own shape (contracts problem/v2), so a reader of the log
decides by its type and reason as a reader of an answer does.

- A foreground `serve` logs to stdout, every other command to stderr (the
  store's and the queue's notices are records there unless `store.App.Log`
  says otherwise), and a detached server to its file.
- `serve.Site.Started`, when set, is called once as serve starts, after its
  start warnings and before it serves, with the server's own logger, so an
  app's start warning is a record in the same log. serve waits for it before
  it serves, so it must return quickly.
- `serve.Site.Logged`, when set, is called once just before `Started`, with
  the same logger and the path of the file serve logs to, the one the
  server's record names: a detached server's file, named for the address it
  bound, so the app reads its own log back, such as the bell's history
  (`Notices.RouteLogged`). A server in the foreground logs to stdout and gets
  `""`: there is no file, so there is nothing to read back. The logger and
  the path are known only after the routes are built, so a route reads them
  on each request, as the page's notices (`Notices.Send`) and the bell's
  history do:

  ```go
  var log *slog.Logger
  var logPath string
  site.Logged = func(l *slog.Logger, p string) { log, logPath = l, p }
  logged := func() *slog.Logger { return log }
  site.Routes = append(site.Routes,
      n.Send(logged),
      n.RouteLogged(func() string { return logPath }, logged))
  ```
- `serve.Site.Running`, when set, runs beside the server on its own
  goroutine, just after `Started`, with the same logger and a context that
  ends when the server stops; serve waits for it to return before it exits.
  The settings watch (`settings.Door.Watch`) is one.
- An app that wired the bell's history as `n.Route(func() string { return logPath })` beside
  `n.Send(logged)` logs the history's skip warning to `Notices.Log`, which
  serve's logger never reaches, so the warning is lost. Move it to
  `n.RouteLogged(func() string { return logPath }, logged)`, with the same
  `logged` as `Send`.
- A person at a terminal reads each record as one plain line,
  `designer: serving on 127.0.0.1:5174`, warnings and errors marked and a
  Problem's detail after it; JSON lines go to anything else: a pipe, a file,
  a container's log.
- `logs.Open(path)` is a log file, this user's alone, rotated at 10 MB to a
  file named by the UTC time it closed, `<name>.<YYYYMMDDTHHMMSSZ>` such as
  `127.0.0.1-5174.log.20261230T101500Z`, so a rotation is one rename
  (G-STACK-8). `logs.Files(path)` lists them oldest first, the files named
  `<name>.1`..`<name>.<n>` before that first. Logs are the one thing an app
  writes outside the store (ADR-S22).
- A detached server keeps its logs folder within `retention.logs.days` (90)
  and `retention.logs.size-mb` (500), all its servers' files together
  (ADR-E10): at its start, after each rotation and once an hour, `logs.Clean`
  deletes whole files, oldest first by modification time, first those past
  the age, then until under the size, never a `<name>.log` a live server's
  record names; one left by a server gone goes like the rest. A size under
  20 MB keeps no rotated file. A value the key refuses stops the server from
  starting. Only a detached server keeps logs on disk and cleans them.
- Every record carries the attribute `actor` (`logs.ActorKey`): who runs the
  process (`actor.Who()`, `NW_ACTOR` first), read when the logger is made, so
  no record waits for git.
- A record logged with a `…Context` call (`InfoContext`, `WarnContext`,
  `ErrorContext`, `Log`) carries the attribute `traceparent`
  (`logs.TraceParentKey`) when its context carries one
  (`trace.With`, `serve.WithTrace`, or the request serve serves: the one
  `serve.TraceOf` answers), so a reader finds every line of a trace its
  events carry. A record logged without a context (`Info`) or under an
  untraced one carries none: none is made up. So a caller that has a context
  logs with the `…Context` calls. The key is reserved: on a traced record a
  caller's own top-level `traceparent` is dropped, so the key is there once
  and the context's value wins.
- No record holds a secret (`redact`): every logger `logs.New` makes, the
  telemetry feature's handler too, writes an attribute named like a secret or a
  credential header as `[redacted]`, and takes out of the message and every
  value the server's token, the license key in `NW_LICENSE_KEY`, the values of
  the app's `Secret` settings and the arguments `SecretArgs` marks
  (`helpout.Execute` keeps them), every credential header's value and bearer
  token, and a URL's user and password. A value is handed on as its scrubbed
  JSON, and a secret known later is still taken out of what `With` gave. An
  event's data is scrubbed the same way before it is sent and kept. A detached
  server's stdout and stderr reach its log a line at a time, scrubbed, and
  `server logs` scrubs a crash's report as it reads it.
- `logs.Files(path)` is a log and the files rotated from it, oldest first, for a
  reader of the whole log (`server logs`).
- `logs.Writer(logger, level)` logs each line written to it, for what reports
  through a writer, such as `serve.Site.Log`.
- `logs.Telemetry` is the telemetry feature for the app's list (ADR-E5, E9):
  off by default; on, every record is also sent over OTLP to
  `OTEL_EXPORTER_OTLP_ENDPOINT` with the other standard `OTEL_*` variables.
  Sending lives in `logs/otlp`, the one package that links OpenTelemetry's
  modules: an app that offers telemetry sets
  `serve.Site.Telemetry = otlp.For(list, id, version)`, and an app that does
  not links none of them.
  On without the endpoint sends nothing, and the list says so as
  `feature_needs_values`, which the app's License and features section shows
  and the server logs at start.

## Features

A part of an app that can be switched off lives in one module and is reached
only through the app's feature list. `features` is that list; the
app hands in its features, where the owner's switches are kept and how a value
is found. A part the app cannot run without is not a feature and is not on the
list.

```go
list := features.New(
	[]features.Feature{{ID: "telemetry", Title: "Telemetry", Covers: "traces", StartsOff: true,
		Needs: []features.Value{{Name: "OTEL_EXPORTER_OTLP_ENDPOINT", Purpose: "where traces go"}}}},
	features.Store{Off: readOff, Keep: keepOff, On: readOn},
	features.Closer{By: "public", Closed: publicClosed},
).WithLookup(func(name string) bool { return os.Getenv(name) != "" })
states, err := list.States() // each feature on, off and what keeps it off, or on and broken
err = list.Set("telemetry", true)
broken, err := list.Broken() // for the start log
```

A feature is on or off by its own switch, never because a value is set. It
starts on unless it says `StartsOff`; a lockable feature
(`Feature.Lockable()`: pro or enterprise) starts on whatever `StartsOff` says,
as the license keeps it off while locked and the trial or a license opens it
at once (ADR-E9). A feature that starts off is on only
while the owner's on is kept, so a list holding one needs `Store.On`, and its
`Keep(id, false)` keeps the id there as well as taking it out of `Off`;
`Keep(id, true)` takes it out of `On`. `State.By` names the strongest of what
closes a feature, in the order `List.States` says; `features.EnvOff` is the
closer of a machine's off variables. A closer only closes: switching a feature back on
never opens what another closer closed. A list with a feature that needs values
needs `WithLookup`, and one with a feature that starts off needs `Store.On`;
`Attach` refuses a list without them, so a wrong wiring shows at start.
Each feature has a `Tier`, `features.Free` (the zero value), `features.Pro`
or `features.Enterprise`, answered as `tier`; their order and what each opens
are contracts mankit/v5 `license-payload`'s `tier`, and `Tier.AtLeast` follows
it. `Feature.TierOrFree()` names an empty tier free, so no app restates it.
Only a lockable feature can be locked (ADR-L2, L9): a closer
`By: features.License` never closes a free one. A tier the list does not know
is a wrong wiring too, and so is a pro feature while no contract of the app
answers mankit v5 or v6 (`mankitset.HasV5`, `serve.App.CheckFeatures`,
`Contract.Mankit`). A contract on a set before v5 answers `feature list` and `license show` without the pro
features, their counts too, as those sets have no pro tier; the license gates
the feature whatever contract a reader asks for.
`events.Feature` (`streaming-events`) and mankit's own `features.StreamingLogs`
(`streaming-logs`), which `features.WithBuiltIn` adds beside `features.MCP`,
are free (ADR-E9).
`WithLookup` and `Attach` come before serving; the store's funcs, the lookup
and the closers are called on every request and must be safe for concurrent
use.

Switching a feature on without every value it needs is refused with
`features.NeedsValues`, reason `feature_needs_values`, naming each missing value
and its purpose; nothing is kept. A feature that is on but finds a value gone
is broken by itself: `State.Missing` names the values, `On` answers
`NeedsValues`, `Broken` lists it for the app to log at start, and the rest of
the app runs. A program acts on the reason `feature_needs_values` and reads the
missing names from the feature listing (`missing`), never from the message,
which is for people. `Set` refuses an id the list does not hold, naming the ones it
does, and a store that cannot be read is an error, never an empty list.

`features/cli` is the thing `feature` every app mounts, and the same over HTTP:

```go
root.AddCommand(featurecli.Command(app, list, asker.Ask))
site.Routes = append(site.Routes, featurecli.Routes(app, list)...)
```

`feature list` answers `FeatureList` (contracts mankit/v3 `feature-list`);
`feature enable <id>` and `feature disable <id>` ask first, switch the
feature in the app's config and answer the list again. `Routes` gives
GET `/api/features` (the CLI's `-o json`, byte for byte) and POST
`/api/features/<id>/enable` and `/disable`, one pair per feature on the
list, asking the CLI's question through serve's gate. An unknown id is
not_found; switching on a feature a license keeps closed (`List.Locked`) is
refused, reason `feature_locked`, before anything is asked, as is one a
machine's variable keeps off (`List.OffByEnv`).

The switches and the license routes are `serve.Route.Gated`: serve's
question is their only one, so serve asks them by `Site.UserStyles`, the
user's real styles, and never by `Site.Styles`. An app whose `Styles` say
never because each of its own routes asks itself may keep them so: a Gated
route still asks. Without `UserStyles` a Gated route asks in every default
style, so forgetting the field asks more, never less; an app hands the
user's styles to `UserStyles` so their own never is kept.

## Release or dev build

A goreleaser release from a tag is a release; every other build is dev
(ADR-L5). `build.Released()` says which, and nothing at run time can change
it: no flag, setting or environment variable. Each app stamps its release tag
at build, beside its own version stamp:

```yaml
ldflags:
  - -X go.naywee.com/mankit/v5/build.version=v{{.Version}}
  - -X go.naywee.com/mankit/v5/build.line=1
```

A product with lines (V-10) stamps its line too, the one constitution
`product-lines.yaml` gives the release; `build.Line()` reads it, 0 for a
build stamped with none. Only a stamp of the form `vX.Y.Z` makes a release. A build without it, such as
`go build`, `go install` or `go test`, is dev, so an app that moves to this
mankit adds the line in the same change, or its releases keep their files in
the `-dev` folders. A dev build keeps its config and data in
`<product id>-dev/` (`home.Folder`), the org's licenses in `naywee-dev/`
(`home.OrgDir`), and takes licenses signed by a dev key only.

## Licenses

A lockable feature (`Feature.Lockable()`, see [Features](#features)) is locked
until a license or the trial opens it. `licenses` checks them for every app; nw-license signs them.
What a license is, that an app holds many with one active, and that the trial
is a rule and not a license are the constitution's ADR-L1 to L10 (L8 and L9
above all). A license names, per product, a tier, features or both; what each
field means and what a tier opens is contracts mankit/v5 `license-payload`,
whose `tier` orders the tiers (see [Features](#features)), and mankit/v3's for
the `…/license/v3` and `…/license/v2` files `Verify` reads, which name no tier;
mankit/v3 `license-show` and `trial-started`, and mankit/v5 `license-file`
(`Sign` writes `licenses.FileForm`, `…/license/v4`).

```go
trust, err := licenses.Trusted() // the org's keys for this build
c, err := licenses.New(licenses.Config{ID: "designer", Trust: trust})
list := features.New(all, store, c.Closer(all))
root.AddCommand(cli.Command(app, c, list, asker.Ask))
site.Routes = append(site.Routes, cli.Routes(c, list)...) // the same thing over HTTP
c.StartTrial(ctx, exe) // at start, with os.Executable()'s path
```

An app builds its Checker with `licenses/cli.Checker(app, trust)`, so its title
comes from its `serve.App` and its line from the build stamp (`build.Line()`).

The files, in a release (a dev build uses `naywee-dev/` and
`<product id>-dev/`, ADR-L5):

```text
~/.config/naywee/                 home.OrgDir()
  licenses/<id>.license           org licenses, shared by every app they name
~/.config/naywee/<product id>/    home.Product(id)
  licenses/<id>.license           the app's own licenses
  license-active                  the id license use or add chose in this app
  trial                           the trial note
```

mankit v4's old single files, `home.OrgDir()/license` and the app's `license`,
are moved into their place's `licenses/<id>.license` once by `Checker.Read`,
through the store, named by their `metadata.id`; the move is said on
`Config.Said` (stderr by default). One that cannot move stays, refused, its
detail naming `license add`. A file of the old form `…/license/v1` is refused,
saying to ask for a new license file.

- `licenses.License` is the one Go type of a license, its `Products` the
  feature ids and its `Tiers` the tier it names per product; `licenses.Sign(l,
  signer)` writes a file, `licenses.Verify(raw, trust)` reads one,
  `License.Check` refuses what `Sign` refuses, without a signer, and
  `License.Opens(product, feature)` is whether it opens a feature, the
  feature's tier taken from the app's list.
- A file it cannot read or verify is refused with its file and a Problem
  reason (`licenses.Reason…`, meanings in contracts problem/v2), never taken
  for no license. A link is followed, as fleet puts the files in.
- `Checker.Read` reads the licenses, the choice and the trial anew on every
  call; `Found.Active` is the active license, `Found.Has` and `Found.From`
  say whether and from where a feature is open, and `Checker.Closer` is the
  license closer of the feature list.
- `Checker.Show` is the `license show` answer (`LicenseShow`), the same for a
  Settings page and the top bar's badge; it works out the state and warn once
  and gives the active license. `Checker.List` is `license list`
  (`LicenseList`): every license and every refused file. `Checker.License(id)`
  is `license show <id>` (`License`), not_found for an id with no license. All
  three take a license's row from one place; it names the license's products
  only on a contract on mankit v5 or v6 (`mankitset.HasV5`).
- `Checker.Add`, `Checker.Use` and `Checker.Removing`/`Remove` are `license
  add <file> [--org]`, `license use <id>` and `license remove <id>`.
- `cli.Routes(c, list)` is the thing over HTTP: GET `cli.Path` is `license
  show`; under the one root `cli.ListPath` (`/api/licenses`) GET is `license
  list`, GET `{id}` is `license show <id>`, POST (`?org=true`) is `license
  add`, POST `{id}/use` and DELETE `{id}` are use and remove, asking the CLI's
  questions; each GET is the CLI's `-o json` byte for byte.
- `Checker.StartTrial(ctx, binary)` is the one call an app makes at
  start, with its executable's path (`os.Executable()` as it is: StartTrial
  resolves links itself). What it
  does is ADR-L9's and its Go doc's; it returns a `TrialStart` for the start
  log and never stops the app.

### Trusted keys

`licenses/trusted.json` is the one home of the public keys every app trusts,
prod and dev (ADR-L6): a list of `{"id", "publicKey", "build"}`, the key in
base64 and the build `prod` or `dev`. It is built into mankit, so a key is
added by a pull request that changes the file, and apps get it with the mankit
release that follows. An app takes the keys only through `licenses.Trusted()`:
a release takes the prod keys only, every other build the dev keys only
(`build.Released()`, ADR-L5). It refuses a file that is not a list of keys, an
id listed twice, or one id as both prod and dev, with `licenses.ErrTrustedKeys`.
An app never builds its own list, which would skip ADR-L5; only a test hands
`Config.Trust` its own.

## Events

`events` tells the app's page, and any other reader, what changed as it
happens. Every event is a CloudEvent 1.0 in structured JSON, in the shape of
contracts `event/v1`. It is a feature of its own, reached only through the
app's feature list: a handler sends an event only when it calls
`events.Tell`, and the routes say nothing about events. A change route says
the thing it changes (`serve.Change`); serve tells the module attached to the
list of each change answered well with `serve.Write`, and events sends the
event its config names for that route.

```go
list := features.New([]features.Feature{events.Feature}, store) // store keeps On: events starts off
err := events.Attach(list, events.Config{
	Product: "designer",
	Thing:   "shop", // the source is /designer/shop
	Catalog: []string{"designer.resource.applied"},
	Causes:  map[string]events.Cause{"POST /api/resources": {Type: "designer.resource.applied"}},
})
site := serve.Site{Features: list, Routes: []serve.Route{{
	Pattern: "POST /api/resources",
	Action:  ask.Action{Type: ask.Create},
	Changes: serve.Change{Thing: "resource", ID: func(data any) string { return data.(Resource).ID }},
	Handler: apply,
}}}
```

One server serving many things names each event's thing in its source, as
`source.name` does for answers (ADR-S08): `Config.ThingFor` reads it from the
change's routed request, such as `func(r *http.Request) string { return
r.PathValue("project") }`, and the source is `/designer/<project>`. Nil, or
an empty answer, keeps `Thing`. A thing longer than 64 characters, made only of
dots, or one that would break the event names keeps `Thing` too, and so does a
ThingFor that panics; each such answer is said in the log once, cut to 64
characters. ThingFor runs before an event is built, never under its lock.

A change no route answers, such as a file another program changed, comes from
`Config.Source`: a function the broker runs while at least one stream is open
and stops, by its context, when the last one ends, so
an app looks for changes only while somebody listens. It gives each change it
finds to `send` as an `events.Found` (type, thing, subject, data) and never
writes to a stream itself: the broker checks the type against the catalog,
names the thing in the source as ThingFor does, numbers the event, keeps it
for `Last-Event-ID` and sends it, with a trace of its own. A type outside the
catalog, or a thing that would break the event names, is said once in the log
and not sent. The Source must return promptly once its context ends; runs never
overlap, and a send from a stopped run is dropped. What changes while nobody
listens is not looked for: when the last stream ends the broker starts a new
run of event ids, so a stream that comes back gets the gapped event and reads
everything again. A Source that panics is said once and starts again with the
next stream.

```go
Source: func(ctx context.Context, send func(events.Found)) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			for _, c := range changedSinceLastLook() {
				send(events.Found{Type: "designer.board.changed", Thing: c.Project, Subject: c.Design, Data: c})
			}
		}
	}
},
```

A handler whose change is more than its route's one event, such as one event
per step of an upgrade, of more than one type, calls `events.Tell(list, r,
found)` while it answers `r`, once per event. The broker sends it as a
change's event: checked against the catalog (`events.ErrNotInCatalog`),
numbered, kept, sent to every open stream, its data redacted, and a gapped
event in its place when it cannot be built, which Tell answers as an error. It
is not tied to a route's cause, so its thing need not be the route's. Its
source is `Found.Thing`'s, else the context's (`events.WithThing`), else
ThingFor's, else `Thing`'s, and a thing that
would break the event names is refused (`events.ErrNotAThing`); its actor is
the request's, unless `Found.Actor` names one. While the feature is off it
sends nothing and answers nil, and a stream that comes back gets the gapped
event, as after a change skipped. A list events was not attached to answers
`events.ErrNotAttached`. A told event is sent when Tell is called, whatever
the handler answers after: a handler that then fails leaves its told events
sent, and only its change's own event unsent. A nil `r` is work without a
request: its event has a trace of its own and `Config.Actor`'s actor.

```go
for _, s := range steps {
	if err := events.Tell(list, r, events.Found{Type: "designer.upgrade.stepped", Thing: project, Subject: s.ID, Data: s}); err != nil {
		return err
	}
}
```

Work with no request, such as a start that shows a waiting upgrade report,
calls `events.TellContext(ctx, list, found)`, and never makes up a request to
call Tell. Its trace is `serve.TraceOf(ctx)`'s, else one new trace for that
call alone: work that sends several events gives `ctx` its trace first with
`serve.WithTrace`, so they share it. Its actor is `Found.Actor`, else ctx's
(`actor.Of`, who runs the server when ctx names nobody). Its source is
`Found.Thing`'s, else the thing `events.WithThing(ctx, thing)` put on ctx,
checked as `Found.Thing` is; with neither it is `Config.Thing`'s, as a Source's
is: there is no request for ThingFor to read. Off, not attached and a bad thing
answer as Tell does, and a nil `ctx` has a trace of its own. `events.Tell` is
TellContext on `r`'s context with `r`'s trace, its Thing filled by ThingFor.
A handler that tells through another package, such as noticehub, puts
`events.ThingOf(list, r)`, the thing `Config.ThingFor` reads from `r`, on the
context with `WithThing`.

```go
ctx = serve.WithTrace(ctx, traceparent, tracestate)
if err := events.TellContext(ctx, list, events.Found{Type: "designer.upgrade.waited", Thing: project, Subject: report.ID, Data: report}); err != nil {
	return err
}
```

Which to use: `Config.Causes` when each answered change is one event of one
type about the thing its route changes; `events.Tell` when a handler sends
several events, or of another thing, while it answers; `events.TellContext`
for such events from work with no request; `events.TellEvent` when the caller
keeps the event it told, sent or not, as noticehub does; `Config.Source` for a
change no request made, such as a file another program wrote.

`events.Feature` is `streaming-events`, free on every tier and on until
switched off (ADR-E9): serve serves `GET /api/events` and tells the module of a
change only while it is on, so off there is no stream and nothing is kept.
Sending events out to other systems is not built. Taking events out is taking out `events.Feature` and the `Attach`
call: the routes stay as they are, and `GET /api/events` answers 404.

- `type` is `<product>.<thing>.<verb>`, the verb in the past. `Attach` refuses
  a type of another product and a cause not in the catalog
  (`events.ErrNotInCatalog`); serve refuses at start a cause whose route does
  not exist or does not change the thing its type names. The subject is the
  route's `Changes.ID`; `Cause.Data` shapes the event's data from the answer's,
  and without it the data is the answer's.
- With `Config.Actor`, every event names who made the change it reports, as
  contracts `event/v2` says, in `actor` and `actorsource` (`env`, `git`, `os`
  or `header`): a route's event the actor of its request, the `NW-Actor`
  header of a request past the token guard, else who runs the server; a
  `Source`'s event `Found.Actor`, which the app reads from the store's
  change log (`Scope.WhoLeft`), and no actor at all when it names none, such
  as an edit made outside the store (event/v2 lets the pair be left out);
  the server's own events, the gapped one, who runs the server (`NW_ACTOR`, else git's `user.name`, else the system's
  user; `actor.Who()`). Without it the event is `event/v1`, which takes no
  field beyond its own: an app turns it on once its own contract's events are
  on `event/v2`. Its gapped event is then contracts `mankit/v5`'s.
- Every event carries `traceparent`: the request's `traceparent` and
  `tracestate` headers, or a new trace when there is none or it is not valid.
  serve makes that new trace once per request (`serve.Trace`), so every
  `Tell` in one request and its change's own event share one trace; a
  `Source`'s event has a trace of its own. `serve.TraceOf(ctx)` answers the
  trace of the work a context belongs to, the same as `serve.Trace(r)` for a
  served request, and ok false for a context that never went through serve
  and has no `serve.WithTrace`. Work with no request of its own, such as a
  start that carries a CLI run's `traceparent`, gives its context that trace
  with `serve.WithTrace(ctx, traceparent, tracestate)`; every `Tell` on a
  request with that context, and its change's own event, then share it. An
  invalid traceparent is ignored with its tracestate, and a new trace is made
  once on first use instead. Header first: a request's own valid `traceparent`
  header comes before its context's trace, for `serve.Trace` and, on a served
  request, for `serve.TraceOf` and every event too.
- `GET /api/events` is `text/event-stream`: `id:` is the event's id and `data:`
  the event. An idle stream gets a `: heartbeat` comment. A stream that comes
  back with `Last-Event-ID` gets the events after that one, from the last
  `Keep` kept in memory. A new stream gets only new events, unless it asks with
  `?replay=<n>` (`events.Replay`) for the newest n kept ones first (at most
  `Keep`; `Last-Event-ID` wins over it; anything but a count of 0 or more is 400
  `refused`, reason `bad_replay`). Once what it replays is sent, every stream
  gets the comment `: replayed` (`events.Replayed`), so a reader that wants only
  what is kept knows where it ends. A server with a `Source` keeps nothing while
  nobody listens. At most `Streams` (64) are open at once; one more
  gets 503 `refused`, reason `too_many_streams`. A stream that cannot keep up is ended and comes
  back with `Last-Event-ID`.
- A client that missed events gets `<product>.stream.gapped`, subject
  `stream`, with data `{"lastKnown": "<id>", "oldestKept": "<id>"}` (contracts
  `mankit/v1`), and reloads its state. A stream gets it first when what came
  after its `Last-Event-ID` is no longer kept: too old, or from another server
  or run (`lastKnown` is empty when the id is not
  this server's, `oldestKept` left out when nothing is kept); coming back with
  the gap's id is no gap. An event that cannot be built after a change is said
  on stderr (its type and route, never its data) and the gapped event takes
  its place. Each app lists `<product>.stream.gapped` in its AsyncAPI file.
- A server keeps its events on disk too (ADR-E10), never a CLI process: events
  is a `serve.Recorder`, which `serve` starts with the app's data folder through
  the store. Segments are `events/<UTC day>/<run>-<first seq>.jsonl`, written
  whole about once a second or every 256 events, each a store change of its
  own: a header line (`first`, `last`, `count`, `time`, `server`, `prev`, the
  run before on this server), then one CloudEvent a line. Each run also writes
  an open mark, `<run>-0-open.jsonl`, as it starts, and a closed mark,
  `<run>-<last seq>-closed.jsonl`, once everything is written as it stops, with
  any hole still open. These writes are left out of the data folder's change
  log (`store.App.Unlogged`). A `Last-Event-ID` older than what is kept in
  memory is looked up there, through this server's runs since by `prev`, a
  restart included, and what was missed comes with no gap while it is kept, up
  to 2000 events. A run is crossed only through a closed mark that ends where
  its disk ends, so after a crash the stream gets the gapped event. Where events were not
  made (a `Source` with nobody listening, the feature off, a change skipped) or
  a segment could not be written, the history holds a gapped event before the
  next one, and a resume across it gets the gapped event as today. A segment
  that cannot be written is said once; the streams go on. Segments are cleaned
  as logs are (`retention`), by `retention.events.days` then
  `retention.events.size-mb`, all the app's servers together, never the one
  written last, at the start, after each segment and hourly.
- serve's guard stands in front of the stream: no stream without the token.
  The browser's `EventSource` sends the page's cookie.
- The feature off, by the owner or a license, neither ends a stream nor stops
  the events: the stream is fed as before.
- Streams end when the client leaves or the server stops (`serve.Stopping`), so
  no stream holds the server open. An app that runs its own `http.Server`
  calls `serve.StopOnShutdown(srv)` once before serving.

## Change queue

The change queue keeps every change to one served thing in one line (ADR-S14), so CLI
runs, servers, page clicks and other apps never change it at once. The line is
kept in `<served folder>/<app folder>/.queue/`, which only this user may enter
and which ignores itself in git. It holds tickets, never commands: each
process runs its own change, and nothing in the folder is ever executed. The
rules every app sharing a queue follows on disk are fixed in contracts
`mankit/v1`. One process may hold the queues of many served things at once:
each folder has its own line, so a change in one never waits for another.

The queue is the store's own (ADR-S22): a change takes its turn through
`store.Scope.Change`, and no app takes a turn itself. The package `store/queue`
shows the line and sets its waits; the turns live in `store/internal/queue`,
which Go keeps every package outside the store from.

```go
rowWait, rowLimit, err := queue.Waits(configPath) // the app's rows queue.wait and queue.limit
if err != nil {
	return err
}
wait, limit, err := queue.Settings(rowWait, rowLimit)
if err != nil {
	return err
}
s, err := store.Served(store.App{ID: "designer", Version: version, Wait: wait, Limit: limit}, root, line)
```

Every app adds `queue.WaitKey` and `queue.LimitKey` to its settings keys, so a
user sets `queue.wait` (30s) and `queue.limit` (2m) the same way in each.
`queue.Settings` refuses a value that is not a duration of at least a second in whole
seconds, naming the row; `queue.Duration` is that one rule, the one contracts
mankit/v1 queue-settings states, and `d.String()` (`45s`, `2m0s`) is the form
written and shown. So `queue.wait` takes `1000ms`, which `notify.toast.time`,
checked by `settings.Duration` alone, refuses. Each bounds only this process's own waiting and holding, so apps
sharing a queue may set them apart. `queue.Waits(path)` reads the two rows for
`queue.Settings`: the variable `NW_<APP>_QUEUE_WAIT` or `NW_<APP>_QUEUE_LIMIT`
first, then the app's config.yaml, then the default (G-STACK-19).

`queue.Command(app, path, confirm)` is the thing `<app> queue`, which each app
mounts at its root: `queue show` shows both rows with the value in effect, the
default and whether the config sets it (`-o json` answers contracts mankit/v1
`QueueSettings`), `queue set wait 45s` or `queue set limit 3m` sets one after
the app's confirm asks, written as `d.String()` gives it, and `queue unset wait`
puts the default back. An argument the queue would refuse is refused with
ADR-S21's reasons (`refused` with `wrong_type`, `out_of_range`, `empty` or
`unknown_key`). A value edited by hand into the file, or a variable the queue
would refuse, is reported as `config_unreadable`, naming the key. Under a
variable, set and unset still write the file and show the variable's value, the
one in use. An app with a queue of its own adds its verbs, such as
`list`, to the thing. It prints through
`serve.App.Printer`, which another package's command uses to answer as serve's
own commands do.

An app passes `Change` a context that ends on Ctrl-C (`signal.NotifyContext`), so the
ticket leaves the line before the process does.

- A change writes a ticket at the end of the line, waits until it is first and
  holds the turn, makes its writes, then reads them back: it is done only once
  read back. The ticket leaves the line whether the change ran or not. Past
  `Limit` (2 minutes) the change stops before its next write and fails with
  `change_too_long`; a change that was made and read back is done, even past
  the limit.
- The turn is a lock on a file (`github.com/gofrs/flock`), so it holds across
  processes; within one process a lock in memory keeps changes apart as well.
  Locks sit on lock files beside what others read (`<id>.lock` beside each
  ticket, `turn.lock` beside `turn`), since a lock on Windows keeps others from
  reading what it covers. A ticket's lock file stays locked by its process
  while it waits and runs: when the process dies
  the system gives the lock back, and the next reader removes the ticket and
  says so. A ticket whose lock is held but whose file was not touched for 30s
  (touched every 5s), or one that cannot be read or understood, is moved to
  `.queue/bad/`, said on stderr with the file and why, and skipped. A change
  still running when its ticket is set aside keeps the turn.
- `.queue/backend`, when present, names how every writer of the folder takes
  turns (contracts `mankit/v1/queue-backend`): `files`, as above, is the only
  one this build runs, and the one without a marker. A marker naming another
  backend, such as `lock-service`, or one that cannot be read, makes a change
  and `queue.List` refuse with `queue_backend_unsupported`; they never fall back to
  files. The marker never holds an address or a token.
- Errors are Problems of type `failed`, with a reason (`queue.Reason…`): `queue_timeout` when the turn did not
  come within `Wait` (30s), `not_read_back` when the change ran but could not
  be read back, `ticket_lost` when another process set the waiting ticket
  aside, `queue_unusable` when the folder cannot be made, read or written,
  `queue_backend_unsupported` for a marker this build does not run,
  `change_too_long` past `Limit`. `queue_timeout` names the change that
  holds the turn: its ticket, pid, host and how long it has held it.
- `queue.List(ctx, folder, app, version)` is what `<app> queue` shows: the tickets in order, which one's
  change runs now and since when, and the files in `bad/`. Answered as kind
  `queue.ListKind` it meets contracts `mankit/v1/queue-list`; every ticket meets
  `mankit/v1/queue-ticket` (apiVersion `elderlygate/mankit/queue/v1`, kind `QueueTicket`, whose header
  never changes, ADR-S15).

What it holds for:

- Local disks only, never a network file system: their locks cannot be trusted.
- Every process sharing one served folder runs on one kernel: on one machine,
  or all inside the same container. A lock does not cross from a container to
  its host.
- `git clean -fdX` while changes run is not safe: it removes the queue.
- An app writes whole files (G-CODE-5): a process that dies mid-write gives
  the turn back, and the next change must not find half a file.
- 0700 keeps the folder to this user on Linux and macOS; Windows has no such
  mode.

## Store

`store` is the one port every app keeps what it writes through (ADR-S22). An
app opens a scope once and names a thing by a key, a slash path inside it,
never a machine path:

```go
app := store.App{ID: "designer", Version: version, Features: list}
s, err := store.Served(app, filepath.Join(repo, ".designer"), func(thing store.Key) string {
	if thing == "" {
		return filepath.Join(repo, ".designer", ".queue", "root") // the folder's own turn
	}
	return filepath.Join(repo, ".designer", ".queue", "design", string(thing))
})
cfg, err := store.Config(app) // ~/.config/naywee/<app>, made private; store.Data likewise
defer s.Close()

item, there, err := s.Get(key)              // never waits; Item{Body, Sum "sha256:…"}
err = s.Change(ctx, "shop", "design apply", func(tx store.Tx) error {
	return tx.Put(key, body, store.Holds(item.Sum)) // or store.Absent(), store.Anything()
})
```

- `ParseKey` gives a key in its one form (contracts `mankit/v1` `storeKey`); a
  `..` step, a backslash, a machine path's start are refused as `outside`, and
  so is a step named `.queue` or `.store`, the store's own folders: stricter
  than `storeKey`, which allows them.
- A thing is a key's first step. `Change(ctx, thing, what, fn)` takes the
  thing's turn in the change queue (ADR-S14), and the folder's own turn first
  when the thing is not there yet; `Change(ctx, "", …)` is a change to the
  scope itself, which takes the folder's turn and the turn of each thing it
  writes as it writes it. `Config` and `Data` have one turn, in `<scope>/.queue/`.
  There is no separate lock.
- `fn` stages `Put`, `Remove` and `Move`; nothing is written unless it returns
  nil. `Tx.Get` reads the change as it stands: what was there, with what `fn`
  has staged on top; `store.ListIn(tx, prefix)` lists it the same way, in the
  order `List` gives. Each write's `Want` is checked as it is staged, against
  that, and again at commit against the disk, for a writer outside the store;
  either refuses with `changed`. `fn` must not call `Change` on the same scope:
  it would wait for ever for the turn its own change holds.
- One write alone is whole by itself. More are all or nothing: the change's
  mark goes into the `.queue/` of every turn it holds, its journal into this
  user's data folder (`<data>/<app>/.store/<machine>/`, 0700, one per machine),
  then the writes, the read-back, the journal removed, the marks last. The
  shapes and their lifetime are contracts `mankit/v1` `store-journal`,
  `store-journal-change` and `store-unfinished`.
- Who makes each change is kept in the `.queue/` of every turn it holds,
  added before the change is written and taken out again when it is not
  made, so a reader that sees the new bytes always finds their writer: `.changes.json`
  (contracts `mankit/v5` `store-changes`), the last 32 changes, each with its
  actor, time and the sum of what it leaves at each key, worked out from the
  change's own bytes (empty where it takes the key away). The actor is the one `ctx` carries (`actor.With`, as serve
  puts a signed-in request's `NW-Actor` header there), else who runs the
  process (`actor.Who()`). `s.WhoLeft(thing, key, sum)` is who made the newest
  change that left exactly `sum` at `key` (an `Item.Sum` as the reader finds
  it, empty for a key that is gone), so a server's events `Source` names who
  made a change it did not make itself, such as a file a CLI wrote
  (`events.Found.Actor`). Two writers close together, even of one key, are
  never taken for each other; bytes no kept change left, a writer outside
  the store's, name nobody, and the event names no actor. The file
  sits in `.queue/`, whose `.gitignore` (`*`) keeps it out of `git status` in
  a project git tracks. A scope opened with `App.Unlogged` writes no entry, so
  a writer as frequent as a server's event history never pushes the folder's
  other changes out of the file; `WhoLeft` names nobody for its writes.
- `s.Head(key, n)` is a thing's first `n` bytes, its size and when it was last
  written, so a reader weighs a big thing, such as an event history segment
  whose header is its first line, without reading it whole.
- Putting a change back removes the core's temporary files, named
  `.<file>.~disk-<random>`, beside each file it puts back and inside each
  folder it takes away.
- The change queue's folders are private by user id, so users who share a
  served folder share it as one uid (as workspace containers do); the store
  tells them apart by user name and machine.
- Past the queue's limit (`App.Limit`) a change stops before its next write,
  is put back and fails with `change_too_long`; one already made and read back
  when the limit passes is done, and that it overran is said on the app's log.
- A change cut short is put back by the next change of the same user on the
  same machine, once its writer no longer runs: its process id no longer runs
  there (a pid reused by another process meanwhile counts as running; where
  the system cannot be asked, outside Linux and macOS, it always does). A cut
  short change of another thing that cannot be put back is said and does not
  stop this one. Another user's change to a key a mark holds is refused with
  `unfinished_change`, naming the user, the machine and `<app> store unfinished
  clear <thing>`; `Unfinished` lists the marks, with this user's journal file,
  and this user's journals whose marks are gone (`Left`), and `ClearShown`
  removes only the marks a person was shown, for that command, which asks first.
- `cli.UnfinishedCommand(app, open)` (package `store/cli`, above the store, so
  the store imports neither serve nor ask) is that command, which each app with a
  store scope mounts under its own `store`, and `cli.UnfinishedRoutes(open)` serves it: the app adds them to
  its `Site.Routes`. `store unfinished list [<thing>]` and `GET
  /api/store/unfinished[?thing=]` show every user's marks in the scope `open`
  opens (the folder's own turn, every thing's, and those the folder's marks and
  this user's journals name; a mark only in the turn of a thing that is gone
  shows with `list <thing>`, as the refusal names the thing), with this
  user's journal file, and this user's left journals (contracts mankit/v1
  `StoreUnfinishedList`). `store unfinished remove <thing>` shows each change
  holding the thing (user, machine, mark, journal, keys and, for this user's
  journal, what each write was to do, or that the journal cannot be read) and
  asks for the thing's name, a change to the system itself whatever the app's
  config says for `delete` (G-STACK-6): refused without `--yes` when there is
  no terminal. `DELETE /api/store/unfinished/<thing>?id=<mark>…` is serve's
  change door for the same, asked first in the same way. Both remove only the
  marks shown that still hold the thing once their turns are taken
  (`Scope.ClearShown`): nothing is put back, the journal stays
  (`StoreUnfinishedCleared`), and none left to remove is `not_found`. The
  refusal and the command name the app's CLI as `App.Command`, else its ID.
- A machine is known by its host name, so a product's container needs a fixed
  `--hostname` (such as `<product>-<project>`): a container made anew under
  another name would never find its own journals to put back.
- The safety rules live once, in `store/internal/disk`, which the queue writes
  through too, and which Go keeps every package outside the store from: every call inside one open folder (`os.Root`), regular files
  only, opened without waiting on a pipe, written whole. No link is followed,
  one leading inside the scope included: a key with a link on its way is
  refused as `outside`. The app's own scopes and the journals are private:
  when the folder itself is open to others, it is made 0700 and what this user
  owns inside it loses what others may do, each said on the app's log, and
  what another user owns inside is said and left as it is; a private folder is
  not walked. An own folder that is another user's, or is itself a link (as a
  dotfiles manager such as stow makes), is refused as `not_owned`, as every
  link is. A served file keeps the mode of the file it
  replaces, a moved file its own, and a new one gets 0644 whatever the umask
  says. Putting a change back in the process that made it gives a removed
  file its mode back. After a crash, a removed file is put back 0644 in a
  served folder and 0600 in the own scopes, as the journal holds no mode; the
  mode comes with the next store contract version.
- `Revision` moves whenever a thing changes; a reader polls it, or a server's
  live events watch it (ADR-E3).
- The adapter is picked in one place, through the app's feature list
  (G-CODE-7): files, always on, unless an enterprise adapter's feature is on
  (ADR-E9); a feature that is on but cannot run refuses the scope and never
  falls back to files. No other adapter is built yet.
- Problems are ADR-S21's, with `at[].file` the key: `outside`, `changed`,
  `not_owned`, `unfinished_change` (`store.Reason…`), and the queue's reasons.

`storetest.Run(t, harness)` is the conformance suite any adapter runs, with a
crash after each write of every kind of change. `store/testdata/twouser.sh`
runs two users on two machines (containers) sharing one served folder.

## Why textinput is vendored

`github.com/atotto/clipboard`, which bubbles' text input imports, searches
`PATH` for clipboard tools in `init`. Under WSL `PATH` holds the Windows
directories on `/mnt/c`, where each lookup is slow: every start lost one to
four seconds before the first frame. Here the tools are looked up only when
copying or pasting. Keep atotto out of the Linux build:

```sh
go list -deps ./... | grep atotto   # prints nothing on Linux
```

## Develop alongside the apps

A `go.work` in the folder above the four repos points the apps at this
checkout, so a change here shows in them without a release:

```sh
go work init ./mankit ./gitman ./dcman ./checkman
```

A merge to `main` releases mankit: the pipeline tags the next version. Then in
each app `go get go.naywee.com/mankit/v5@vX.Y.Z && go mod tidy`. The module
path is `go.naywee.com/mankit/v5` (V-11); go.naywee.com sends `go get` to the
repository, `github.com/nayweelabs/mankit`.

CI runs [gorelease](https://pkg.go.dev/golang.org/x/exp/cmd/gorelease) on every
pull request: a change that breaks the public API fails it, unless the module
path itself moves to the next major (`/v5`), which is how a major is declared.

## License

Elastic License 2.0 (ELv2), see [LICENSE](LICENSE).
You may use, copy and change this code. You may not offer it as a hosted or managed service,
and you may not remove or get around its license keys.

Versions released before this license was added were under the MIT licence.
