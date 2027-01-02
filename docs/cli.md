# handcar CLI reference

Companion to the [README](../README.md). The README shows the common
invocations; this is the full reference for every flag, mode, subcommand, and
combination.

```
Usage: handcar [flags] [path]
```

`path` is the review target — a git repo, a non-git directory, or a single
file. It's the trailing **positional** argument and defaults to the current
directory, so a bare `handcar` just works. Flags can go before or after it
(`handcar --agent ./docs` and `handcar ./docs --agent` are the same), and the
same holds for every subcommand; a bare `--` ends flag parsing.

## Defaults

| | Default | |
|---|---|---|
| `[path]` | `.` | current directory |
| `--base` | `HEAD` | working tree vs last commit (git mode only) |
| `--port` | `0` | OS-assigned random free port |
| `--host` | `127.0.0.1` | auto-resolves to the VPN address on a remote box |
| `--out` | the review path | the directory whose `.handcar/` holds the store |
| `--agent` | off | UI shows **Quit**; with `--agent`, a **Queue** + **End session** UI |

So `handcar` ≡ `handcar --port 0 --host 127.0.0.1 .` reviewing the current
git repo's working tree against `HEAD`, in standalone (human-only) mode.

## Review modes (auto-detected from `path`)

`handcar` classifies the path and adapts — you don't pick a mode.

| Path is… | Mode | What you see |
|---|---|---|
| a dir with `.git` (incl. worktrees/submodules) | **git** | real `git diff` hunks vs `--base`; base picker shown; file list is git/`.gitignore`-aware (tracked + untracked) |
| a dir without `.git` | **no-git** | the dir walked recursively; **every file shown whole** (each line "new"/commentable), no diff, base picker hidden |
| a single file | **no-git (single file)** | just that file, whole; its store lives under the file's **parent** dir, one per reviewed file |
| *(selected by `--external <url>` with no path)* | **external (proxy)** | reverse-proxies a live local site; drag a box on any page to annotate; needs `--out` |
| a dir, with `--external <url>` | **combined** | the dir's review and the live site in one session and one queue; the header's **Live** toggle switches between them |

In no-git mode `--base` is ignored (there are no refs). The directory walk skips
`.git/`, `.handcar/`, dotfiles/dotdirs, and files over the 1 MB render cap.
Everything else — comments, CSV, re-anchoring, the agent queue — is identical to
git mode.

External mode is the exception to "auto-detected from `path`": it's turned on by
the `--external <url>` flag. Without a path it's live-only; with one, the session
reviews the path too — see below.

```bash
handcar                        # current git repo
handcar ../service             # a different git repo
handcar ~/.claude/plans        # a non-git directory (e.g. Claude plans)
handcar ~/.claude/plans/x.md   # a single file
```

### External mode (`--external`)

Instead of reviewing files, `--external <url>` reverse-proxies a **running local
website** and overlays a region-annotation UI: you frame the live site, drag a box
on any page, and leave a comment that persists like any other.

```bash
handcar --external http://localhost:5173 --out ./review
```

A directory review gets its live site **without** `--external` when handcar can
find it without guessing:

- **Declared** in a checked-in `.handcar.yml` at the repo root. `url` must be on
  this machine, and `ready` is a path to poll before the site joins. Each `run`
  command starts the site, but only after you tap **Run** on the page for that
  repo and those exact commands. handcar stops them when the review ends, and
  their output goes to `<STORE>/site.log`.

  ```yaml
  external:
    url: http://127.0.0.1:8084
    ready: /
    run:
      - tinkerdown serve --host 127.0.0.1 --port 8084 content/
  ```

- **Running**: exactly one local site serving HTML from a process whose folder is
  inside the repo. With more than one, handcar names them and asks you to
  declare one.

A site that comes up after launch joins the open review: the **Live** toggle
appears, on the same link, and a `PROXY` line prints. `--no-external` turns this
off, and `--external <url>` overrides it. handcar never infers commands from a
Makefile or `package.json`.

To keep the app's own root-relative URLs (`/api/…`, its framework client, its
websockets) working with **no URL rewriting**, external mode boots **two servers**.
One is the normal handcar UI, the other a reverse proxy on its own port: a
separate origin the UI iframes. Both bind the same `--host`, so both are reachable over
the private network on a remote box. Stdout gains an extra `PROXY <url>` line (the proxy origin) after
the `ALT` lines and before `REPO`/`STORE`; `READY` is still the UI url.

#### Keep the proxy's port

A site often accepts form posts and WebSockets from its own pages only. That works
in a review with nothing to set up. A request from the framed page reaches the site
with the site's own address as its `Origin`: the one you passed to `--external`. A
request from any other page keeps its `Origin`, so the site can still refuse it. A
site with a list of accepted origins needs that address on it. A redirect to that
address stays in the review.

An app that builds links from the `Origin` gets that address too, which another
device may not reach. handcar drops the site's content policy so that it can show
the page, but keeps a `sandbox` rule in it. handcar cannot annotate a page that is
sandboxed.

The browser itself sees the proxy's address, and its port is new at each launch.
What the page keeps in the browser's storage is lost with the old port. Give the
proxy a fixed port to keep it:

```bash
handcar --external http://localhost:5173 --proxy-port 4801 --out ./review
```

`--proxy-port` sets the proxy's port, and `--port` sets the review page's. They must
differ. When the port is taken, handcar stops and says so. `--replace` frees the old
review's port first, so the same command works again. It stops the old review even
when another program turns out to hold the port.

#### Files and the live site together

Pass a path as well and one session reviews both: the path as usual, and the live
site behind the header's **Live** toggle (or <kbd>l</kbd>). The two
share one store and one queue, so the agent reads a box on the page and a comment on
a line from the same `watch`. `--out` defaults to the path, as in any review. The
framed site stays loaded while the files show, so switching back keeps its page and
scroll. The path must be a directory: a single-file review lists only that file, and a
live-site annotation has no file.

```bash
handcar --agent --external http://localhost:5173 .
```

Annotations anchor to a **URL + region rectangle** rather than a file + line.
They're stored as `kind=region` rows with the page in the `url` column and the
rectangle in the `area` column (0..1 fractions of the page's document, so a re-pin
survives scroll). Like image-area comments they're **frozen** — no content
re-anchoring — and are informational feedback about a page, not file-edit
directives.

`--out` is **required** (there's no repo to default the store to), and `[path]`
and `--base` are **ignored**.

### Agent mode (`--agent`)

Standalone `handcar` is human-only: you review, comments save to
`comments.csv`, and the top-bar button is **Quit**. `--agent` runs the review
**under a coding agent**. It streams the review as a queue of JSON events the
agent consumes with `handcar watch`, and swaps the UI for a **Queue**
(⏸ Pause / ▶ Resume) control plus an **End session** button.

```bash
handcar --agent "$(pwd)"          # what an agent's skill/command runs for you
```

This replaces the old one-shot `--skill` / `--stream` / `.handcar/DONE`
hand-off with a **continuous** model — no re-invocation between rounds, and no
hand-written CSV parser:

- **The queue.** Every comment (and every accepted suggestion) rides a
  `draft → queued → done` lifecycle, with `blocked` and `answered` as the detours. Comments you
  save while **live** are sent to the agent immediately; **Pause** holds them so you
  can batch, and **Resume** releases the whole batch at once. The Queue dropdown
  shows the counts (queued · blocked · answered · done · draft, plus "accepted, awaiting apply"
  and reviewer replies still awaiting the agent) and is the hub for Pause/Resume and
  End session.

  **`blocked`** is enqueued work whose anchor is gone — the commented text was
  rewritten or deleted and handcar will not guess where it moved to. The agent is
  never handed outdated work, so a blocked row cannot progress on its own: re-anchor
  it (the card's **Re-anchor** button) or resolve it. Only a resolve takes a row out
  of the queue; drift never does, because a row that silently disappeared is
  indistinguishable from one the agent finished.

  **`answered`** is a comment the agent settled with a reply and no edit
  (`handcar reply --answered`) — an explanation, or a question back. It is your
  turn: read the reply, then resolve it, or reply to push back (which hands it to the
  agent again). It has no ↺; replying is how you send it back.
- **The event stream.** In agent mode, after the usual `READY`/`REPO`/`STORE`
  preamble handcar emits one JSON object per line to **stdout** and mirrors it to
  `<STORE>/events.jsonl` (append-only, reset each launch). Four event types:
  - **`ready`** (seq 0) — once, after the preamble. Carries `repo`, `csv`, and
    optional `paused` / `skill_updated`.
  - **`snapshot`** — on every queue mutation (debounced). A **full snapshot** of
    the still-actionable queue: `{"event":"snapshot","seq":N,"comments":[…],
    "suggestions":[…],"questions":[…]}` (`comments` and `suggestions` always
    present, `[]` when empty; `questions`, left out when empty, carries the
    question sets the reviewer answered, resolved or replied on). Pre-filtered
    to what needs the agent — unresolved, non-outdated, non-draft, not-yet-`done`
    comments, plus any comment the reviewer just replied on. The consumer dedupes by
    `id`. `handcar comments --json` reports the same set, and both now honour
    `processed.jsonl`, so a comment you marked `done` stops coming back.
  - **`files_changed`** — reviewed files changed on disk under the agent (a
    settled run of edits, or a version restore): `{"event":"files_changed",
    "seq":N,"files":[…],"version":V,"cause":"edit"|"rollback"}`. It adds
    `"agent_watching":true` when a blocking `watch` was attached for every edit
    (so none were the agent's own). The agent re-reads the listed files.
  - **`end`** — once, on **End session** or the approve button (the next step,
    `--next`, or **Approve** without one); the only terminator. The server shuts
    down right after. Approving adds `"approved": true`.
  Every event carries a monotonic `seq`. The CSV stays the authoritative store;
  the stream is a convenience layer over it. Works in repo, no-git, and
  `--external` modes.
- **The reader.** The agent consumes the stream **only** with
  `handcar watch --since <seq>` (see [Subcommands](#subcommands)) — never a
  hand-rolled `tail`/`head`, which drops events when the tail isn't running. An
  agent that can't background + block-read instead polls
  `handcar comments --json` once per turn.

`--skill` and `--stream` are **deprecated aliases** of `--agent`: they still
enable agent mode (so existing skills/scripts keep working) but print
`handcar: --skill/--stream are deprecated; use --agent` to stderr. There is no
longer a `--stream`-only variant or a `.handcar/DONE` marker.

Full event-schema and comment-field docs: [skill/reference.md](../skill/reference.md).

## Flags

| Flag | Default | Notes |
|---|---|---|
| `--base <ref>` | `HEAD` | Git ref to diff against: `HEAD~1`, `main`, `origin/master`, a tag, a SHA — any rev-spec. **Git mode only** (ignored for a non-git dir / single file). |
| `--port <n>` | `0` | TCP port; `0` = OS-assigned random free port. |
| `--proxy-port <n>` | `0` | TCP port of the live site's proxy; `0` = random free port. A port that is taken stops the launch. See [Keep the proxy's port](#keep-the-proxys-port). |
| `--name <text>` | the session's title | A short name for the review, first on the toolbar on a desktop and at the start of the tab's title, so several open reviews are told apart. Without it, a review launched from Claude Code uses that session's title (its `/rename` name, else Claude's own), and any other review uses the folder's or file's name. |
| `--host <ip>` | `127.0.0.1` | Bind address — see [Binding](#binding--remote-access). |
| `--public-url <url>` | — | The URL a browser outside this machine uses, such as a sandbox proxy's `https://vm.exe.xyz:4799`. Printed as `READY` and allowed as a WebSocket origin; the bind port defaults to the URL's port. Doesn't change the bind address, and can't be combined with `--external`. See [Behind a proxy or in a sandbox](#behind-a-proxy-or-in-a-sandbox). |
| `--external <url>` | — | Annotate a **live local site**: reverse-proxies `<url>` on a second origin and overlays region annotation. With a directory `[path]` the session reviews it too, one queue for both; without one it's live-only, **requires `--out`** and ignores `--base`. See [External mode](#external-mode---external). |
| `--no-external` | off | Leave out the live site the repo declares in `.handcar.yml` or has running: review the files only. |
| `--out <dir>` | the review path | Store root — the directory under which the store holding `comments.csv` + the event log is created. Available in **every** mode (defaults to the review path, so repo mode is unchanged when omitted); **required** with `--external`. The resolved store is printed as the `STORE` stdout line, which is what the [subcommands](#subcommands) take as `--out`. |
| `--draft` | `false` | With `--agent` and one document: the agent wrote it from scratch, so it passes the [plain-English checks](#plain-english-before-you-see-it) before it opens. Without it, the document opens at once and the page says what the checks found. |
| `--as-is` | `false` | With `--agent` and one document: open it with none of the [plain-English checks](#plain-english-before-you-see-it). |
| `--agent` | `false` | Run under a coding agent: stream the review queue as JSON events (consume with `handcar watch`) and show the **Queue** (Pause/Resume) + **End session** UI instead of **Quit**. See [Agent mode](#agent-mode---agent). |
| `--replace` | `false` | handcar refuses to start a second server for the same store (duplicate servers fight over it). `--replace` stops the running one and takes over. Comments auto-save, so nothing is lost. It stops a server only after that server confirms it is the process named in the store's `server.pid`. A server started by an older handcar can't confirm, so stop that one yourself. |
| `--skill` / `--stream` | `false` | **Deprecated aliases of `--agent`** — still enable agent mode, print a deprecation warning. Use `--agent`. |

### Run-and-exit actions

These do one thing and exit — they don't start the server:

| Flag | Effect |
|---|---|
| `--version` | Print the build version. |
| `--install-skill` | Install the handcar integration for one or more coding agents and exit. With no `--client`, shows an interactive menu. Every installed agent's files refresh to match the binary on the next run after any upgrade (`--update`, brew, scoop, `go install`); a file you edited is left alone, and re-running with `--client=<id>` replaces it. See [integrations.md](integrations.md#keeping-the-integration-current). |
| `--client <ids>` | With `--install-skill`, the comma-separated agent(s) to install for: any of `claude,codex,gemini,opencode,aider,cursor`. Empty opens the menu. |
| `--update` | Download and install the latest GitHub release (defers to brew/scoop if one manages the binary). |
| `--uninstall` | Remove the binary (your `.handcar/` review comments are left untouched; defers to brew/scoop). |
| `--no-update` | Never run the on-launch update check, even with `HANDCAR_AUTO_UPDATE=1` (also `HANDCAR_NO_UPDATE=1`). The check is off unless `HANDCAR_AUTO_UPDATE=1` is set. |

## Subcommands

Beyond launching a review, `handcar` has **bare-verb subcommands** the coding
agent uses to read from and write to a running review's store.
They write into the same store the server watches, so their effect shows up live.
You rarely run them by hand — the skill does. Each takes `--out <dir>` — the printed
`STORE` directory (the reviewed file also works, and a directory still means its own
`.handcar/`); defaults to the current dir. Run any with `-h` for its own flags.

```
handcar watch     [--out <dir>] [--since <seq>]
handcar comments  [--out <dir>] [--json] [--all]
handcar done      [--out <dir>] [--file <f>|-] [--all-open] <comment-id>...
handcar status    [--out <dir>] <working|done> [message]
handcar status    [--out <dir>] --for <comment-id> <note>
handcar links     [--out <dir>] [--json]
handcar suggest   [--out <dir>] [--file <payload.json>]
handcar import    [--out <dir>] [--file <payload.json>]
- `handcar ask` - ask the reviewer to choose from two to four options, one
  recommended, before you build: a direction, or data that is missing or
  ambiguous. Up to four questions per set; writes `.handcar/questions.jsonl`.
  The answers arrive in a snapshot's `questions` once the reviewer sends them,
  and `handcar done <id>` closes the set.
- `handcar questions` - list the question sets you asked and their answers:
  by default the ones to act on (`--all` for every set; `--json` for the
  snapshot's shape). For agents that poll instead of using `watch`.
- `handcar quiz` - submit a comprehension quiz about the change for the
  reviewer to answer; writes `.handcar/quiz.jsonl`.
- `handcar outline` - say in one line what each section of a Markdown document says,
  for the Outline view; writes `.handcar/outline.jsonl`. With `--answers <document>` it takes
  what a reader said of the reviewer's lines instead. The payload is in
  [skill/reference.md](../skill/reference.md#agent-subcommands).
- `handcar claims --file <answer> --answers <document>` - send what a new reader said of a
  document's claims, when handcar can start no reader itself (a `claims` request).
- `handcar explain` - submit a walkthrough of the whole change: steps in reading
  order, each citing the lines it explains, which the reviewer follows on the
  Understand page; writes `.handcar/explain.jsonl`. handcar checks every cited
  line and adds a last "Not explained" step listing the changes no step cites. The
  payload is in [skill/reference.md](../skill/reference.md#agent-subcommands).
handcar reply     [--out <dir>] [--answered] [--check] (--body "…" | --file <f>|-) <id>
handcar applied   [--out <dir>] [--file <f>|-] <suggestion-id>...
handcar reverted  [--out <dir>] [--file <f>|-] <suggestion-id>...
handcar add       [--out <dir>] --title "…" <file>
handcar combine   [--out <dir>] [--in <dir>] [--write <id>] <part.json>...
handcar items     [--out <dir>] [--json] [--all]
handcar withdraw  [--out <dir>] --reason "…" <id>...   |   --undo <id>...
handcar check     [--json] <file>...
```

- **`handcar watch`** — the **one** queue reader. Prints every event after
  `--since <seq>` (default `-1` = from the start), **blocks** for the next when
  caught up, returns a batch so the agent can act, and exits `0` only on the `end`
  event. Loop by re-running with the highest `seq` seen. Reads the durable
  `.handcar/events.jsonl`, and records itself in `agent-cursor.json` (a
  heartbeat while it blocks, the delivered `seq` when it returns) so the
  **Queue** shows the reviewer that something is consuming it. Run it with a long
  timeout (e.g. 600s).
- **`handcar comments`** — list the review's comments from a stable interface
  (no CSV hand-parsing). Defaults to the actionable set; `--all` includes
  resolved/outdated/draft. `--json` emits the **same shape as a `snapshot`**
  (and records the read in `agent-cursor.json` as a pickup), so
  you can pipe ids: `handcar comments --json | jq -r '.[].id' | handcar done --file -`.
  This is the read path for agents that can't block on `watch`.
- **`handcar done`** — mark comments **done** (a badge in the UI, so the reviewer
  sees you acted). Ids come from args, `--file`/stdin (bare ids, a JSON array, or
  JSONL objects with an `id`), or `--all-open` (the whole actionable set). Each
  explicit id is **validated against `comments.csv`** — an unknown id fails
  non-zero and is not recorded. Appends to `.handcar/processed.jsonl`.
- **`handcar status`** — echo the agent's status to a live pill across every open
  tab: `working` while applying a batch, `done` when finished. The `done` message
  doubles as the version changelog entry (see [Versioning](#output) below). Writes
  `.handcar/llm-status.json` atomically.
  With `--for <comment-id>` the text is a short note on that comment:

  ```
  handcar status --out "<STORE>" --for <comment-id> "Updating the callers. The tests are left."
  ```

  The comment's card shows the newest note while the agent works on it. When the
  agent replies or marks the comment done, the notes fold under the reply. A note
  is not a reply: the comment stays queued, and no count changes. Appends to
  `.handcar/progress.jsonl`.
- **`handcar suggest`** — submit **proposed edits** that render inline as
  before → after boxes the reviewer **accepts** or **rejects**. Reads a JSON
  payload from `--file` or stdin — a single object, a JSON array, or newline-
  delimited objects — and appends to `.handcar/suggestions.jsonl`. Each object:
  `{"id":"…","file":"…","from_line":N,"to_line":N,"side":"new","original":"…","proposed":"…","note":"…"}`
  (`id` optional but recommended — re-using it *replaces* that suggestion; `side`
  defaults to `new`; `to_line` defaults to `from_line`). Decisions come back in
  each `snapshot`'s `suggestions[]`.
- **`handcar import`** — bring in **comments left on a remote copy** of a reviewed
  file (Google Docs, Notion, a wiki…), so they're queued like the reviewer's. Reads
  the same payload forms as `suggest` and appends to `.handcar/imports.jsonl`. Each
  object: `{"remote_id":"…","source":"Google Docs","file":"…","body":"…","quote":"…","author":"…","url":"…","resolved":false,"replies":[{"remote_id":"…","author":"…","body":"…"}]}`.
  `remote_id`, `source`, `file` and `body` are required, and a bad record fails the
  command before anything is written. The running review adds them at once (in agent
  mode; otherwise at its next launch). Each lands on its `quote` — found in the source
  text, or for Markdown in the rendered text — or on the whole file when the quote
  isn't found exactly once. Importing a comment again adds only its new `replies`, to
  its thread, and resolves it once `resolved` is true; a comment already resolved on
  its first import is skipped. Nothing is sent back to the remote copy.
- **`handcar reply`** — post a **thread reply** on a comment **or** suggestion,
  so the reviewer sees what you changed (and can reply back to steer you). The id
  is validated against comments + suggestions. Appends to
  `.handcar/agent-replies.jsonl`. `--answered` also settles a **comment** with no
  edit (appends to `.handcar/answered.jsonl`), so it reads "answered" rather than
  "done". `--check` checks the reply and posts nothing. See
  [Threads](../skill/reference.md#threads).
- **handcar checks the agent's wording before it is posted.** This covers `reply`,
  `suggest`, `ask`, `quiz`, `explain`, `withdraw` and `exec ask`. Your checks and
  learned checks run, and three word lists: stock phrases, passive verbs that hide who
  acts, and a sentence that starts with a bare "this" or "that".
  - With a finding, the first try posts nothing. It prints `HELD`, what was found and
    three questions about the wording to stderr, and exits 1. The second try is posted
    whatever it says. `agent-wording.json` in the store remembers what was held.
  - With no finding, the text is posted at the first try.
  - The text is checked as `reply.md` (also a withdrawal's reason), `suggestion.md` (a
    suggestion's note), `question.md`, `quiz.md` or `explain.md`, so a check's
    `files:` can pick one. A suggestion's proposed text is checked under its own file's
    path, with the built-in checks too. Wording that the replaced text already had is
    not a finding.
  - A learning that changes the rule `active`, `clear-this` or `plain-words` turns that
    word list off.
- **`handcar applied`** — ack that you **applied** an accepted suggestion's edit
  to the file, so the UI flips the card from "accepted" to "applied" and drops it
  from the snapshot. Ids come from a snapshot's `suggestions[]` (`verdict=accept`);
  validated against suggestions. Idempotent. Appends to `.handcar/applied.jsonl`.
- **`handcar reverted`** — ack that you **reverted** an applied suggestion —
  restored its `original` text after the reviewer asked to undo the accept
  (delivered as `verdict=revert`). Nets the suggestion back out of "applied", so
  the reviewer's card returns to undecided. Validated against suggestions.
  Idempotent. Appends to `.handcar/reverted.jsonl`.
- **`handcar add`** — add a file to the review that is open, such as a diagram of the
  system beside its design document.

  ```
  handcar add --out <STORE> --title "System today" docs/system.md
  ```

  A button with the title appears on the toolbar, on a phone too. It opens the file, and a second tap
  leads back. Two or more files share one button with a menu. On a phone, in a review that also has a
  live site, the ⋯ menu lists them instead. Comments on an added file reach the agent
  in the same queue. The file must be in the folder of the review (the `REPO` line) or below it. The
  same file again changes the title. To take the button away, delete the file. Approving a document does
  not approve the files added to it. Appends to `.handcar/added.jsonl`.
- **`handcar combine`** — put the edits of several subagents together. Each file is one
  part: the comments it answers, and its edits as `original` and `proposed` lines.

  ```
  handcar combine --out <STORE> intro.json limits.json
  handcar combine --out <STORE> --write 5d41402abc4b intro.json limits.json
  ```

  The first call changes no reviewed file. It names each part to send back, because two
  parts change one line or the text has changed, and exits `1`. When all parts fit, it puts the combined
  files in `.handcar/combined/` for the agent to read, and prints an id. The second call writes the files and
  marks the comments done. It writes nothing when an edit, a comment or a file changed after the first
  call. So text you typed meanwhile is safe, and a new reply is not missed. `--in` names the folder the files are
  under when the review shows a copy of them.
- **`handcar items`** — list what you have out on the review: suggestions,
  quizzes and their questions (`<quiz>:<question>`), the question sets you asked,
  and the newest walkthrough and its steps (`<walkthrough>:<step>`). Each has a
  `state` (`open`, `accepted`, `rejected`, `applied`, `answered`, `withdrawn`), and
  `outdated` when the text it points at is gone from the file on disk. `--all`
  includes withdrawn items; `--json` prints them as an array.
- **`handcar withdraw`** — take back items you added that no longer fit, because
  their text changed or the direction did. The item leaves the reviewer's page, with nothing in its place. `--reason` is
  required and stays in the file, for `handcar items --all`. It leaves your snapshot,
  and the reviewer's answers to it are kept.
  Your own items only: a comment is the reviewer's, a learner's question is the
  learner's, and an applied suggestion needs `handcar reverted` first. A quiz question that the
  reviewer answered wrong stays, so that they can take it again. Every id is
  checked before anything is written. Re-submitting a withdrawn id with new content
  brings it back; `--undo` brings it back as it was. Appends to
  `.handcar/withdrawn.jsonl`.

- **`handcar judge`** — the coding agent's answer to a "Run judges" request.
  Make one call per judge, copied from the request:
  `handcar judge --out <STORE> --file <f> --judge <id> --content-hash <h>
  --rubric-hash <h> --verdict pass|fail --critique "…" [--quote "…"] [--model <id>]`. Appends the verdict (with the
  request's file and rubric hashes, so the review can tell when it's out of date) to
  the store's `judgments.jsonl`. Validated before anything is written. Answering a
  benchmark run, `--bench <id> --run <run> --case <case>` replaces `--out`/`--file`:
  the verdict goes to the benchmark's `runs.jsonl`, checked against the run's pinned
  case and rubric hashes.
- **`handcar learn wait`** — the background learner's loop step. `handcar learn
  wait [--out <STORE>] [--timeout 9m]` claims the next **learning job** ("Learn after
  each review", or "Read past reviews") and prints `job <id>`, a blank line and the
  job. It prints `idle` at the timeout, or `stop` once the review `--out` names has
  ended. While it waits, the review knows a learner is running. **`handcar learn
  finish <id>`** closes a job.
- **`handcar learn ask`** — the learner asks you why you made one edit, when it
  cannot tell which lesson the edit means:

  ```
  handcar learn ask --job <id> --edit <record id> --option "…" --option "…" [--option "…"]
  ```

  A card shows on the edited line with the options and one that handcar adds,
  "A one-time fix, no rule". A job asks at most two questions, and an edit is
  asked about once. Your answer is evidence in a later job.
- **`handcar learn propose`** — the learner's answer to a job, one call per lesson:

  ```
  handcar learn propose --job <id> --text "…" --evidence <store>:<id> [--evidence …]
    [--scope "…"] [--glob <pattern>]… [--replaces <id>] [--changes <rule>]…
    [--produces instruction,checker,judge] [--checker <rule.yml|->] [--judge <rubric.md|->]
    [--shortcut-label "…" --shortcut-body "…" [--shortcut-scope line|file]]
  ```

  `--changes` names a rule of the built-in writing guide that the lesson takes the
  place of. `handcar learn rules` lists them.

  `--shortcut-label`/`--shortcut-body` add a one-tap chip to your comment box;
  `--shortcut-scope file` puts it in the whole-file comment box instead of the line
  one. `--checker`/`--judge` attach a
  drafted rule or rubric (validated; never a command check) that lands in your
  checks folder when the lesson is accepted. A check with no `files:` runs on the
  lesson's `--glob`, and a lesson about the agent's replies, suggestions, quiz
  questions or walkthroughs scopes its checks to that text.
  Every `--evidence` must name one of the reviewer's signals in one of the job's
  stores, or nothing is written. A signal is a comment id, the reviewer's thread
  reply as `<target_id>@<at>`, or the id of a suggestion they accepted or rejected. The
  agent's replies, suggestions, quiz questions and walkthroughs are context, never evidence. The lesson is appended to `~/.config/handcar/learnings.jsonl`:
  *accepted* when the job was queued with "Accept automatically" on (the reviewer is
  told and can undo it), otherwise *proposed*, waiting in Library → Learnings.
  Without `--job` it is always proposed. **`handcar learn list [--status s]
  [--json]`** prints the library.
- **`handcar learn compared`** — the agent's answer when it compared the rules from
  before the rename with the newer ones: `--same <keep>:<drop>` for two that say
  the same, `--clash <older>:<newer>` for two that disagree. You are asked about
  each pair that disagrees.
- **`handcar check`** — run the review's [checks](usage.md#checks) on files
  from the terminal. It runs the built-in prose rules and your
  `~/.config/handcar/checks/` rules. It also runs the repo's Vale config when
  you've trusted it on the Checks page and `vale` is installed (run it from the
  repo root). It prints each finding as
  `path:line:col: severity: message (check)`. It exits `1` when any check fails or
  errors, so an agent can self-check prose before `handcar done`. `--json` prints every check's result per file. Checks
  you turned off on the Checks page are skipped. Takes no `--out`: it reads files, not a
  review's store.
- **`handcar check --hook`** — the command of the Claude Code hook handcar adds
  while you have learned skills ([Skills](usage.md#skills)). It reads the hook's input
  on stdin and, for a prose file, runs the same checks as `handcar check`. It
  reports only the findings on the lines the edit wrote (the whole file for a Write)
  and exits `2`, which shows them to Claude. It exits `0` when there's nothing to
  report, and `1` on an error, which Claude Code shows you without blocking the edit.

## Drive an agent (`handcar exec`)

`handcar exec` is the explicit command for multi-step work. `handcar "<a
sentence>"` is the same: a sentence or an issue URL that names no file or
folder starts a run, and a path still opens a review. Your agent usually
starts it for you: work starts one-off, and the agent upgrades it to a run when
the work will end in commits, as the skill says. You can also start one
yourself.

`handcar exec` takes a prompt or an issue link and starts a **run**: work on
one change, in a git worktree of its own, on its own branch. Your checkout is
left alone: no branch switch and no file write. The run stops where your
judgment is needed. It ends with the change sent for review the way your team
sends changes.

**When the run stops for you.** It depends on the size of the change, which
handcar works out from the task. A small change stops once: the agent asks you
in the chat before the merge. A large change stops three times: at the goal, at
a decision marked high, and at one review before the merge. Between its stops a
run goes on by itself. It commits the work once the goal's commands pass, opens
a pull request, and fixes what bots, checks and people say on it. See
[How big the change is](#how-big-the-change-is) and
[When you review](#when-you-review).

**A folder with no git repository.** A run needs one. From an agent session,
`exec` hands the agent a task instead of stopping: ask you whether to make the
folder a git repository, and make it only if you agree. `exec` never makes one
itself.

**How the change is sent.** The first time a run uses a repository, the plan
says how this team sends a change for review, found by reading its
contributing guide, remotes, CI files and tools. The goal's page asks you to
confirm it: the plan's commands, a pull request, or the branch pushed on its
own. The research also reads any skill or script that makes a change request,
and the agent asks you what it cannot find out, such as a project key. The
answer is kept. After the last review, `exec` sends the change exactly that
way, from a fresh clone of the approved commit.

**The git host.** `exec` needs git and nothing else. The first time a run sends
from a repository, the plan also says what serves its git host. It is one of:
the gh CLI (github.com or GitHub Enterprise), a small program the agent writes
around a CLI your team already has, the agent itself through an MCP server, or
no host.
The goal's page asks you to confirm it, and the answer is kept. With a host,
the run watches the pull request, fixes what is said on it and offers the
merge. With no host, it pushes the branch, watches it with git, and ends when
someone puts the change on the base branch. The run never merges it. See
[exec-hosts.md](exec-hosts.md).

**House rules.** Every plan lists the rules and skills the team works by, in a
"House rules" table. They are found by reading CLAUDE.md and AGENTS.md files,
contributing and style guides, review checklists, and the agent's skills. Each row says when it
applies: while building, before the code review, or before sending. You confirm
the list when you approve the plan, and it is kept for the next plan in that
repository. A check skill, such as a team's code checks, runs before the code
review: the agent records what each found and fixed, and `exec` takes the work
to you only once that record names every one.

```
handcar exec [--agent] [--size small|large] [--ask-nothing] [--repo <dir>] [--host <ip>] [--notify <webhook>] [--review before-merge|before-push] [--ask high|medium|all] [--no-plan] [--no-open] [--no-watch] [--check-timeout <duration>] [--max-rounds <n>] <prompt or issue URL>
handcar exec next <run-id>
handcar exec pause <run-id> --reason "<why>"
handcar exec ask <run-id> --file <questions.json>
handcar exec goal <run-id> --file <new goal> --reason "<why>"
handcar exec answer <run-id> --question <id> --pick "<option>" --words "<what the user wrote>"
handcar exec size <run-id> small|large [--ask-nothing]
handcar exec stack <run-id> [--for 30m]
handcar exec resume [--agent] <run-id>
handcar exec list [--json]
handcar exec abandon <run-id>
handcar exec detach <run-id>
handcar exec [--agent] --adopt <dir> [--plan <file>] <prompt or issue URL>
```

**Upgrade and downgrade.** `--adopt <dir>` starts a run on work already in
progress. If `<dir>` is a git worktree, the run uses it and its branch. Because that
branch was there before the run, its first push is not forced, so git refuses it
if it would drop commits someone else pushed. The merge's clean-up also keeps
the branch and the worktree. A worktree on the base branch is refused. If it
is a checkout, the run makes its own worktree from the current commit. It
copies the uncommitted changes into that worktree, and leaves the checkout as
it was. A
worktree an open run works in is refused. In a run of several repositories,
the adopted work is copied into the run's folder on a new branch, and the plan
must list its repository. `--plan <file>` starts from that
plan instead of drafting one, and the agent adds only the parts a run needs. If
a handcar review approved the file as it is now, the goal and plan page says
so. The approval is read only from review stores in the plan's repository that
git doesn't track and only you can write. `exec detach <run-id>` goes back to one-off work: it stops the run and its
page, and keeps the worktree, the branch and the approvals. Like `abandon`, it
leaves the ticket as the run last moved it and prints the command that puts it
back. `resume` and `next` on a detached run say there is nothing to continue,
and print the command that adopts its worktree to make it a run again.

### How big the change is

A small change opens no goal, plan or code page, unless something goes wrong. A
large change opens them.

At the start, the agent reads the task and the code and writes down facts.
handcar compares them with these limits:

| | Small |
|---|---|
| Repositories | 1 |
| Fixes, each a separate problem | 2 at most |
| Code files | 5 at most |
| Changed lines of code | 300 at most |
| New or changed dependency, a lock file included | None |
| Changes user behavior, a public API, stored data or security | No |

If the agent is not sure, the change is large. A run started with `--no-watch` or
`--review before-push`, or in a repository where handcar opens no pull request, is
large too.

For a small change, handcar writes the goal from the task. The agent tells you
what it will do:

```text
SIZE   small: 2 fixes, about 180 lines in 2 code files. No goal or plan page.
       Done when: the install checks run only at a release.
       handcar runs: go test ./...
       You are asked here before the merge. For a plan first, say "make it large".
```

No person approved that goal, so handcar runs only a check command that you let run
here before, or that is in the repository's own Makefile, CI files or guides.

**The merge question.** The agent asks it in the chat, and the run's page shows
it too. The first answer counts, and a later commit needs a new answer:

```text
Adds a retry to the upload.
Merge pull request 412 at commit 1eb3e43? 2 code files, 60 lines. Run r-7f3a.
Passed: `go test ./...`.
Merge it | Not yet | Change something | Show me the change
```

**The push question.** The agent asks before the push only when the change is
risky. A change is risky when it changes a CI file, weakens or deletes a test, or
turns off a lint rule. It is also risky when it changes what a check or an install
runs, for example the Makefile or the scripts in `package.json`, or when no command
checks it. The agent also
asks before it posts a reply on the pull request.

**A change that grows.** handcar counts the finished change before the push and
before the merge. Moved lines do not count, and neither do up to 1,000 lines of
tests and docs. If the change is over a limit or changes a dependency, it becomes
large and you review the code. No goal or plan page opens then.

**Set the size yourself.** Your word beats the limits. Say it to your agent, or
pass the flag:

| You say | Flag | What happens |
|---|---|---|
| "plan this first" | `--size large` | The goal and plan page opens first. |
| "just do it" | `--size small` | No page opens. If the change grows past a limit, the merge question says so. |
| "ask me nothing" | `--size small --ask-nothing` | handcar merges when the checks pass. A risky change, or one over a limit, still asks. After an answer that is not a yes, handcar asks before the merge again. |
| "do it here" | none | No run starts. The agent works in the chat, without handcar's checks. |

`handcar exec size <run-id> large` changes the size while the run works. Before the
first commit, a small change made large opens the goal and plan page, and its work
stays. After that, the review before the merge opens.

`small` is refused when handcar cannot open, watch and merge one pull request for
the change: for example with several repositories, `--no-watch` or
`--review before-push`. It is also refused for a run that starts from your own
plan, or from a branch that has commits. The command says why. If the open review
has comments the agent has not worked, the size stays until it has.

### Plain English before you see it

handcar checks a plan, a goal and a document that the agent wrote from scratch
before it shows them to you. A text that fails goes back to the agent. A document
that exists already opens at once, and is checked while you read it.

1. **handcar counts.** No sentence has more than 25 words, and there are no stock
   phrases. Your part of a plan has at most 500 words, without diagrams.
2. **A new reader reads it.** This is an agent that has not seen the work. It looks
   for what could make you agree to the wrong thing, and it answers your own
   judges' questions.

Your part of a plan comes first and holds everything you decide. The heading
`## For the agent` starts the second part: steps, files and tests. handcar does
not check that part.

After three failed tries you see the text anyway. A goal or a plan has what is
still open at the top. A document has it among its [checks](usage.md#checks):
"Short sentences", "Plain words" and "New reader". You can queue, ignore or turn
off these as you can any other check. A problem goes when the agent fixes it:
handcar counts again, and a reader's problem goes when a line it quotes changes.

**The reader.** handcar starts it with Claude Code, on the account Claude Code is
signed in with. It gets the text and no tools. If that does not work for a goal, a
plan or a `--draft` document, your agent starts a reader of its own. If no reader
can run, the page says so: for a document, the "New reader" check shows an
error. For any other document, handcar tries again at the next launch.

**Documents.** `handcar --agent <file>` opens one Markdown or text file at once.
What handcar counts is in the checks from the start, and what the reader finds comes
about a minute later. Only new text is checked, not what git has or what you
already saw.

If the agent wrote the document from scratch, it adds `--draft`. handcar then does
the checks before it prints the link. A text that is held prints `HELD` with the
reasons, and the command exits with 1. `--as-is` opens a document with no check.

**Your rules win.** The built-in guide is only the start. When your comments show
that you want something else, the [learning](usage.md#learnings) changes that rule
or turns it off, also in the checks. `handcar learn rules` prints the guide as it
is for you now.

**The first plan on a new computer.** Before it, the agent reads up to 20 of your
past handcar reviews, so the plan follows what you asked for before. On the goal
and plan page, handcar asks once whether it may also read your comments on pull
requests. It reads none before you say yes. If two of your rules disagree, the
same page asks which one to use.

### What a run decides for you

The goal and plan page does not ask about the run's settings when the answer is plain. It decides them and shows the result as one card:

```
Settings for this run:
• Checks: handcar runs the commands below after each round of work.
• Dev stack: none.
• Ticket: https://github.com/acme/app/issues/12 gets a note at each step.

Go ahead?

Checks
  go test ./...
```

- **Checks.** The commands in the goal run after each round of work. The card lists them, and approving the goal approves them. A goal you edit on the page gets a new card.
- **Dev stack.** The run uses the stack you kept for the repository. With none found, no stack runs. A stack found in the repository is a command the repository chose, so the page asks about it once, and keeps your answer.
- **Ticket.** A GitHub issue in the repository's own remote gets its note when you approve the page. Its state does not change until the work is merged, and then the issue is closed. An issue in another repository is still asked about, because a note there reaches people you may not know.
- **A goal change** asks about its commands only when the new goal holds one the old goal did not. Otherwise it asks nothing.
- **A command is always shown whole.** When a question is long, its card keeps a short line and links to the rest. A command that you approve, or a note that is posted for you, stays on the card word for word.
- **Leave the card alone** and these stand.
- **Ask me again** opens the page again with each question. What you answer is kept for the repository.
- **An answer you gave on an earlier run wins** over a decision. The card then says "Kept from the last run here".
- The answers are kept per repository in `exec-repos.json`, and the ticket's per tracker in `exec-tickets.json`, in your library folder.

The plan can list the choices the agent expects to meet, under a "Choices"
heading:

```
## Choices

- [high] Where is the saved copy kept? | One per session (recommended) | One per tab
```

Each is a card on its line of the page, with the agent's pick marked. You
answer it before any code exists, and the agent builds what you chose. At the
code review that decision is in the list under **You chose with the plan**,
with your answer beside what the agent built, and has no card of its own. A
choice you leave open is built as the agent recommended. It is in the list too,
with what the plan recommended, and counts as a medium decision.

### What you are asked at the code review

The code review stops you only for what matters. Every decision has a level:

| Level | Who sets it | What |
|---|---|---|
| high | handcar, from the change | a CI or hook file, a skipped test, a removed assertion, a lint check turned off |
| high | handcar, from the run | work outside the plan's files: more than a fifth of the changed lines, and at least ten, in files that were already there |
| high | the agent | a change to what a user of the product can do or to a flow, a public API, stored data, the architecture, the scope |
| medium | handcar, from the change | a new dependency, a changed lock file, a change to what a check or an install runs, a deleted file |
| medium | handcar, from the run | work outside the plan's files when it is new files and tests |
| medium | the agent | a choice between two designs inside the code, a change to the text or the layout a user sees |
| low | the agent | tests, comments, a refactor, tooling |

The agent can raise a level and cannot lower one: a decision it calls low, on
a line where handcar found something high, is high.

Two things that look like a high finding are not one. A test can hold the words
of a skip or of a lint comment in a string, as sample text. And a call that waits
for something, such as `waitFor(…)` or `Eventually(…)`, counts as an assertion
when it takes the place of a removed one.

- **A high decision gets a card of its own** on its line, and holds your
  approval until you answer it. Several findings of one kind, such as twelve
  skipped tests, share one card. The agent's card offers what it built
  (**Fine as is**) and what it did not build, with what it takes to redo.
- **Everything else is one card, "Decided for you".** One tap on
  **Fine as is** lets all of it stand. **Look through them** opens the list.
- **Pull out** gives a line of the list its own card, with both options. Pick
  what the agent did not build and the work goes back to it once, with your
  answer first in its next task. Your other answers stand.
- **You should have asked** tells the agent that a line should have stopped
  for you. It changes nothing in this review; handcar's learning reads it.

The card for work outside the plan is asked once. **Fine as is** keeps that
work in this change. **Split the rest into a follow-up** sends it back to the
agent, which takes those changes out and lists them for a later change.

A card you answered is not asked again when it only moved. When something under it
changes, it is asked again:

- A decision of the agent: when its line changed. The card then says what the line
  was.
- A skipped test, a removed assertion or a lint check turned off: when anything in
  the same test changed. For a lint check in Go code that is no test, it is the
  same function. Anywhere else, any change to the file counts. If one more test is skipped, the new card names
  only that one.
- A protected file, a CI file or a hook: when that file changed. If several share
  one card, any change to the work counts.

Each round says how many cards are new.

The agent writes its decisions in the run's decisions file, one line each:

```
- [high design] One saved copy per session; not a copy per tab (about 1 hour to redo). docs/guides/sessions.md:154
- [low] The tag accepts spaces and any order; not only persist,sync. state.go:366
```

A high decision names its kind: `user` for a change to what a user can do or
to a flow, `data` for
stored data and its format, `api` for a public API, `design` for the
architecture. You can choose which kinds stop a run: see
[Change what stops a run](#change-what-stops-a-run).

### Several repositories

A task can span repositories that sit side by side. You name none of them. The
agent lists the ones the work needs in the plan, in merge order, and you approve
the list with the plan:

```markdown
## Repositories
1. client
2. app
```

The agent picks from the **workspace**: the folder you run in when it holds
repositories, and otherwise the folder that holds your repository. It reads your
checkouts while planning and changes nothing in them.

- After the approval, each listed repository gets a worktree in one folder,
  `<workspace>/exec-<run-id>/`, under its own name. A relative path such as
  `../client` then reaches the run's copy. Go modules there get a `go.work`.
- The goal's commands run from that folder: `cd client && npm test`.
- One code review shows every changed repository, each under its name
  (`client/x.go`). It shows a copy that `exec` keeps in step with the worktrees
  within a second. The copy is read-only, so Edit is off there; **Edit in IDE**
  opens the file in the worktree. Your approval counts for each repository's
  work as it is in its worktree, and one tap on **Commit** commits them all.
- One last review shows all the commits and texts, and its approval pushes
  them and opens the pull requests, which link to each other.
- Merges come one at a time, in the plan's order.
- A line that links one repository to another by a folder on your machine, such
  as a `replace ../client` in `go.mod`, goes back to the agent before review.

A later repository's checks can fail until an earlier one is released. The
goal's page asks once how each earlier repository is released, and the answer
is kept. Its merge review then asks **Release it** or **Not now**, with the
exact command. On **Release it**, `exec` runs the command in a fresh clone of
the remote's default branch, only if that branch's last commit is the approved
change. Your checkout is never used. Then it waits until a check you give says
the release is out, and reruns the later pull requests' failed checks.

If a later check fails after an earlier pull request merged, the run does not
ask. It waits for a release of the merged repository: a tag on its remote that
holds the merged change. The run's page says which release it waits for. When
the tag is there, the agent makes the later repository require that release,
and the change is checked and pushed like any other round. After three days
with no release, the run pauses and asks.

`--no-plan` works on the current repository alone.

### When you review

`--review` says when you review the work of a large change.

| | `--review before-merge` (default) | `--review before-push` |
|---|---|---|
| Code review before the first commit | Only for a card you must answer | Always |
| Last review before the first push | No | Yes |
| The pull request opens as | Ready for review | Ready for review |
| A person's comment | Fixed and pushed; a reply is reviewed first | A code review first |
| Review before the merge | The whole unseen change, with a quiz | The pull request text |

**Before the merge.** The run pushes without you and opens the pull request
ready for review. Because GitHub notifies the team's reviewers at once, a
person can merge it there before you have seen it. The review before the merge
is the code review page. It shows every change since your last approval. A card,
**To be merged**, holds the pull request text and each commit pushed without
your review, and what is not dealt with yet on the pull request. The
decisions the agent made without asking are listed on the page, and each can
be pulled out or reversed. The agent writes a quiz, and
**Merge** waits for your answers. If you ask for a change, the agent makes it,
the checks run, and the review opens again. On **Merge**, `exec` merges it. A
pull request that an older handcar opened as a draft is marked ready first.

**What still stops a run that goes on.** The code review opens before the
first commit when:

- a card is marked high: a decision that changes the product, its data or its
  design, a skipped test, or a change to a CI, hook or other protected file.
  An answer to a card handcar made holds for what you saw: a later change there
  asks again;
- no command checks the work: the goal has none, or you chose to run none.

`--ask medium` also stops for design choices inside the code, and
`--ask all` for every decision. The default is `--ask high`.

### Change what stops a run

**You set it on the run's page, at any time.** The page has an **Ask me** line
that says what stops the run now. A tap on it opens three choices: **Only what
matters**, **Design choices too** and **Everything**. One more tap changes it, and the run takes it up at its next step.
**Save for this repository** keeps it for the next run there. A level given
with `--ask` is kept for the repository too.

handcar also watches how the run goes, and adjusts in one direction only:

| What handcar sees | What it does |
|---|---|
| You reverse two of the agent's decisions, or mark one "You should have asked" | The agent asks design choices too, until the run ends. The run's page says why, with **Undo**. Nothing is kept for the repository. |
| You take the recommended answer 8 times in a row, each within 15 seconds | The next review offers to ask you less. It offers once per run, and changes nothing unless you say yes. |
| The run slows down: a fourth stop, or over an hour waiting on you | The next review asks which kinds of high decision should stop a run for you. It shows how each kind went so far. It asks once per run. |
| The task's own words ask to go slowly, such as "step by step" | The plan proposes a level, as a card on the goal and plan page. It applies to this run if you say yes. |

handcar asks more by itself, and never less: only your answer lowers what you
are asked.

A kind you leave out is listed under **Decided for you**, not asked. Some
cards are always asked, whatever you choose: a skipped test, a removed
assertion, a change to a CI, hook or other protected file, a merge and a
release.

**A stop for work you already approved is skipped.** When the run comes back
to the code review and the work is exactly what you approved there, the review
does not open again. The run's page says so.

**A run across several repositories has one review, before the first merge.**
Each repository is pushed and its pull request opened with no stop, and the rounds
on them are too. Before the first merge, one page shows every repository: the
change, the decisions and each pull request's text. **Merge** approves each
merge, and they follow in the plan's order with no page of their own. A push
after that review brings the page back with only what is new. A merge that
has a question of its own, such as **Release it**, still opens its page.

**Runs that keep a review before each push.** A run started with `--no-watch`
and a run sent by your team's own commands review before each push, whatever
`--review` says.

### After the pull request

The run stays on the pull request until it is merged or closed. `--no-watch`
ends it at the open pull request instead.

**One round answers everything.** When a comment or a failed check arrives,
the run waits until the checks have finished and two reads in a row show the
same comments. Then one round of fixes answers them all. A check that never
finishes holds a round for 30 minutes at most.

With `--review before-push`, each kind of comment goes as below. With the
default, a person's comment is fixed and pushed with no stop, like a bot's,
and shown at the review before the merge. A round that posts a reply still
opens the code review first, because a reply is read by others and answers
text someone else wrote. For a small change, the agent asks you about the reply
in the chat.

- **A bot or a failed check.** The agent fixes it and commits, and `exec`
  pushes with no review. This happens only when the goal's commands pass and no
  protected file changed. It also needs every change committed, and no decision
  or reply from the agent. A change to a CI or hook file always comes to you.
  Every such push is on the run page and in a `--notify` message.
- **A person.** The agent fixes the code, drafts a reply, and writes the
  commit message. The code review shows the change, with a card,
  **To be committed and pushed**: the message, whether the pull request text
  changes, and the reply. One tap on **Commit and push** runs the checks,
  commits with that message and pushes. Your repository's commit hooks run, and
  a hook that fails sends the work back. **Change it** on the card sends it back
  too. Nothing is pushed or posted before you approve. Without a message from
  the agent, the round goes through **Commit** and the last review instead.
- **Nothing left to answer.** For a small change, the agent asks you in the chat.
  For a large one, `exec` opens a merge review with the pull request's text.
  Under the text it lists comments not dealt with yet and checks still running. **Merge** merges with those in view: only something
  new, or a new push, sends the run back to watching. It updates the text,
  squash-merges that commit, and removes the run's branch and worktree. A
  worktree that holds a file in no commit is kept. **End session** leaves the
  pull request open.

When the agent stops on the pull request, the run's page asks about the pull
request. It shows one status line, such as
`Paused on #597 · no comment waits for a change · checks still running`. The
options are **Merge when checks pass**, **Merge now**, **Change the goal** and
**Abandon the run**. A choice the agent asks about comes first, with
**Leave it as it is** among its options. Picking one of its designs, or typing
an instruction, is work for the agent, which then goes through the checks and a
code review.

Above its timeline, the run's page says who the run waits on, the round, and
for how long:

```text
Waiting on CI and reviewers · pull request 605
round 2 · 6 min so far · nothing for you to do
```

The other lines are `Waiting on you`, `The agent is working`,
`The agent is fixing what a bot said` and `Waiting on a release of <name>`.
When the plan has a "Progress" checklist, the page also shows how many of its
steps are ticked. The agent ticks a step when it is done.

A bot is an account GitHub marks as one. `exec` reads the pull request every two
minutes. It asks you after five rounds of fixes, or after three days with
nothing new. At the round limit, **Carry on** gives the run five more rounds and
**Carry on, no round limit** lets it fix for as long as it watches.
`--max-rounds 10` sets the limit, and `--max-rounds 0` removes it. It is
accepted when the run starts, and on `exec next` and `exec resume`. In a session the agent runs the waiting command in the background.
`exec abandon` stops a watching run and leaves the pull request open.

The CI and hook files that are always reviewed: anything under `.github/`,
`.husky/`, `.githooks/`, `.circleci/` or `.buildkite/`, and `.gitlab-ci.yml`,
`.pre-commit-config.yaml`, `lefthook.yml`, `.goreleaser.yml`, `.travis.yml`,
`azure-pipelines.yml` and `Jenkinsfile`.

### An agent's questions

Claude Code's options UI asks in the agent's terminal, where the review page
cannot see it. So handcar adds a hook to Claude Code that asks on the page
too, and you answer wherever you are:

- **A review shows the agent's folder:** the question becomes a card on that
  review, on the file you looked at last, and the terminal prints it with its
  options. Tap an option on the page, or type your answer in the terminal. The
  agent takes the first answer and closes the other.
- **An exec run is building there:** the run pauses, and the paused question
  asks the agent's questions first. The terminal prints them and says to answer
  on the run's page. Your answers go to the agent with its next task.
- **A small change's run asks to push or to merge:** the picker opens in the
  terminal, and the run's page shows the same question. The first answer counts.
- **None of these:** the picker opens in the terminal, as before.

The terminal shows the question as text, not as a picker: a picker could not
be closed once you answered on the page.

A headless run has no options UI. Its agent writes the questions to a file and
runs `handcar exec ask <run-id> --file <questions.json>`, which pauses the run
the same way. The file holds `{"steps": [...]}`, in the shape of
`handcar ask`'s steps.

The hook is an entry in `~/.claude/settings.json` that runs
`handcar check --ask-hook` before each question. `HANDCAR_ASK=terminal`
keeps every question in the terminal.

### An agent that stops too early

A reply or a comment you leave after the agent ended its turn reaches no one:
handcar emits it, and nothing is reading. So handcar adds a second hook to
Claude Code, which runs when the agent is about to stop.

The hook holds the turn when all of these are true:

- a running review shows the agent's folder;
- the review's latest snapshot still hands the agent work: a comment, a
  reply, an answer or an accepted edit;
- no `handcar watch` is waiting on that review.

The agent is then told how many items wait, and the command that hands them to
it:

```
handcar: the review of /home/u/app is still open, and 2 items wait on you there (a comment, a reply, an answer or an accepted edit).
Read them and work them before you stop:  handcar watch --out "/home/u/app/.handcar" --since 41
```

It is said once per stop. If the agent stops again, the turn ends, so the hook
cannot keep an agent running that you told to stop.

The hook is an entry in `~/.claude/settings.json` that runs
`handcar check --stop-hook` at each stop. With `HANDCAR_STOP=allow` it holds no
turn.
Other agents have no such hook: for them the review page's stall banner still
tells you to nudge the agent.

### An agent that waits in its chat

An agent that asks something in its chat does nothing until you answer it there.
On the review page or the run page you would not know. So the page shows one
notice: **The agent waits for you. Answer in its chat.** It shows while one of
these is open in Claude Code:

- a permission;
- a question with options;
- a plan that waits for your approval;
- a form from a connected tool (an MCP server);
- a turn that ended, when no background task is left to wake the agent and no
  `handcar watch` waits on the review.

The notice goes away by itself when you answer in the chat. It never says what
the agent asked, and there is nothing to tap: handcar cannot answer for you.
After you press Esc or choose No, the notice goes too, although the agent then
waits for your next message.

handcar learns of it from entries in `~/.claude/settings.json` that run
`handcar check --waiting-hook` when a prompt opens, when a form opens or is
answered, and when you send a message. Claude Code runs them beside the agent and
ignores what they return. The Stop hook above reports the turn that ended.
`HANDCAR_WAITS=off` turns the notice off.

A notice belongs to the session that works on the review or the run. Another
Claude Code session in the same folder does not cause one. Other agents do not
report that they wait, so for them no notice shows.

### The run page

Each run has one address, kept for its whole life. `exec` prints it at every
stop, and it works the same from your phone.

- When something waits for you, the address opens that review. Its toolbar
  says which step it is, as a link to the run's timeline, and has the next
  step as one button, such as **Commit**. Tapping the button opens the
  timeline. On a phone the step is first in the ⋯ menu. **End session** is in
  the Queue menu.
- When nothing waits, it shows the run's timeline, with the size of the change,
  the goal, the plan and the agent's decisions. A small change has no plan. Each
  step shows when it started. The timeline updates by itself on each device where it is open. It does not reload. When the next
  review is ready, the page opens it. If your browser does not, tap **Open what
  is waiting**.
- A new round starts each time the work goes back a step, for example when
  the checks fail. Each round shows the time spent on each step. Tap the
  reason to see what the agent was told. A run from before this change shows
  "reason not recorded".
- Tap the plan's count to see its steps. A tick marks a step the agent marked
  done, and a dot marks the step it works on now. A **+** marks a step the
  agent added after you approved the plan, with its reason.
- When an older handcar opened the pull request as a draft, the timeline says
  so. The draft is marked ready when you approve the merge.
- A question with nothing new to review is asked on the timeline itself (see
  *Paused*). **Review the code** opens the same question beside the branch's
  code, where your comments are the agent's instructions.
- A question too long for a card keeps one short line on it, with
  **Read it in full**. The link opens the whole text on the run's page, which
  links back to the review.
- A tab left open on an earlier step can no longer act: reload it.

`exec` starts the page by itself and it stays up until an hour after the run
ends, or until `exec abandon`. The reviews behind it listen on this machine
only. `HANDCAR_EXEC_NO_PAGE` turns the page off: each review then has its own
address, as before.

### In an agent session (`--agent`)

With `--agent`, the agent that runs the command does the work. You ask your
agent to "handcar exec" a task; the handcar skill tells it the rest. Each
call prints one task and returns:

```console
$ handcar exec --agent "sign the user out when a token refresh fails"
RUN    r-7f3a   worktree /home/u/app-r-7f3a   branch exec/r-7f3a
DO     size
       Size this task. Change no file in the repository.
       …
       Then run:  handcar exec next r-7f3a
```

The agent does the task and runs `handcar exec next <run-id>`. `exec` checks
the result and prints the next task. A task that was not done well comes back
with what to fix. After the size, a small change goes to the build at step 4, and
steps 6 and 8 open no page. These are the stages of a large change:

1. **Plan draft.** The agent writes `plan.md`: the steps, the files, what it
   decided and how it will know the work is right.
2. **Goal draft.** The agent writes `goal.md`, one level above the plan. It
   states outcomes, not the design:
   - "Done when": what must be true when the work is finished.
   - "Must stay true": the behaviour to keep.
   - "Constraints": limits you or the task set. It is usually absent.
   - "Stop and ask when": when to stop and ask you.

   A goal with numbered steps, without a required part, or with HTML in it is
   sent back. `exec` adds the stop conditions if the draft has none.
3. **Goal and plan review.** One page, the goal above the plan. `exec` prints
   its link and, when the address is this machine, opens it in your browser
   (`--no-open` turns that off). From another device, use the printed link or
   `--notify`. On the page you see the commands `exec` will run to check the
   work (each "Done when" line that opens with a command in backticks). They run
   unless you pick **Ask me again** and answer **Run nothing**. Only **Start building** moves the run on. Your
   approval locks the goal. The agent may change the plan while it builds, and
   it notes each change as a decision for you.

   `--no-plan` skips the plan: the goal is reviewed alone.

**How long checks may take.** Each of the goal's commands may run for one hour.
`--check-timeout 3h` changes that and `0` removes the limit. It is accepted
when the run starts, and on `exec next` and `exec resume`. A command that
passes the limit is stopped, with everything it started, and the run stops with
the command to run. In a session the agent runs `exec next` in the background,
so its own command limit does not cut a long check off.

4. **Build.** The agent does the work in the run's worktree. When it says it is
   done, `exec` checks the work itself:
   - The goal is still the text you approved.
   - The goal's commands pass, unless you answered **Run nothing**. A failing
     command goes back to the agent once, with its output. A second failure in
     a row pauses the run.
   - The tests and files that the plan's Guards table names are in the work. The
     table is read as it is now, so the agent can correct a wrong name. A
     promise that lost its test is a card you answer at the code review, and a
     fix for a bot that takes one out is not pushed before you see it.

   A file that the goal's "Must stay true" or "Constraints" part names is
   protected. The run does not stop when the work changes one. The code review
   shows the change with a card, **Protected file changed**, and holds your
   approval until you answer. **Fine as is** accepts the file as the review
   shows it, and a later change to it asks again. **Change it** sends the work
   back, and the agent restores the file. A protected file that git ignores is
   in no review, so a change to it pauses the run.
5. **Paused.** A run pauses when a check fails twice, when the goal's text
   changed, or when the agent reaches one of the goal's "Stop and ask when"
   conditions and runs `handcar exec pause`. It also pauses when the agent
   needs your choice and runs `handcar exec ask` (see *An agent's questions*
   below). The page shows the work so far and why it stopped. The question
   offers only what can answer that cause:
   - **Try again**: offered when a command fails. The agent tries the same
     command again.
   - **Carry on**: the agent carries on from where it stopped. To tell it what
     to do, comment on the work before you answer, or type it in place of
     picking.
   - **Allow the change**: offered when a protected file has changed and no
     other cause explains the stop. The change stays and the goal stops
     protecting that file. If you carry on instead, the code review asks you
     about the file. The agent puts it back at once when git ignores it,
     because no review can show it.
   - **Change the goal**: offered when a line of the goal can be in the way.
     The agent writes the new goal, and you accept or refuse it (see *Changing
     the goal*). To say what it must hold, type that with your answer. Nothing
     you approved is repeated.
   - **Abandon the run**: nothing is merged; the branch and the worktree stay.

   Your answer moves the run on: you do not have to end the review as well.
   `exec` then says on the question what your answer did, and the page stays
   open until the run's next review opens. A paused run never restarts by
   itself.

   When the work has no change to show, for example when everything was
   pushed before a round limit, no review opens. The question is on the run's
   page, under the timeline, with a box to type what the agent should do. What
   you type stays when the page updates, and `exec` waits for your answer.

**Changing the goal.** An approved goal can be changed, only by your approval.
The agent proposes with `handcar exec goal`: during the build or the code
review when a line is in the way, and at a pause when you pick **Change the
goal**. `exec` shows one page. It opens with the line that is in the way and the
one that takes its place, then the reason, then the files that stop being
protected, then the whole new goal.

The new goal gets the [same checks](#plain-english-before-you-see-it) before the
page opens.

**Use the new goal** accepts it. **End session** keeps the old one, and a paused
run asks its question again. The run then goes on from where it was: the checks
run again, and an approval of the code under the old goal no longer counts.

**How the pull request is written.** The first time a run uses a repository,
the goal's page also asks how its pull requests are written. It offers
three choices: the repository's own template, a command you type, or
handcar's guide. The guide is written for the people who review the pull
request: what changed and why, the order to read it in, what to check by hand. For a template, `exec` names the one it finds, as committed
in your checkout. The answer is
kept in your library and not asked again. With a template, a text that drops
one of its headings goes back to the agent once. A command runs after the
commit, and what it prints is added to the text before the last review.

**The ticket.** A run started from an issue keeps it up to date at three
steps. It is started when the goal and plan are approved, in review when the
pull requests are open, and done when the last one is merged. The first run on a tracker asks
which of its states each step moves the ticket to, and keeps the answer in
your library. Each step's move and its note, a fixed sentence with links, is
asked as Send or Skip on the review that leads to it. Nothing is sent before
that review is approved. GitHub issues go through `gh`. For another tracker,
set its commands by host in your library's `exec-trackers.json`:

```json
{"jira.example.com": {"note": "jira comment {url}", "move": "jira move {url} {state}"}}
```

`{url}` and `{state}` stand for the environment variables
`HANDCAR_TICKET_URL` and `HANDCAR_TICKET_STATE`, so a link or state is
never read as shell code. A note comes on standard input.

`exec abandon` leaves the ticket as it is, and prints the command that puts it
back.

**Trying it in a dev or test stack.** The goal's page also asks whether to try
the change in a running dev or test stack. `exec` offers one it finds in the
repository, as committed in your checkout: the live site's command in `.handcar.yml` (`external.run`, when it
is one command), a `make dev` or
`make test-stack` target, or a compose file. You can type another command, or
pick **No stack**. If you choose one, the agent starts it with
`handcar exec stack <run-id>`, which runs the command and records what it
prints, with when it ran, in the run's `records/` folder. The agent saves what
it saw (screenshots, notes) to the run's `evidence/` folder. The last review
shows both, before anything is pushed. The work reaches the
code review only after the stack has run on the last change to the code.

6. **Code review.** When the checks pass, `exec` opens a review of the work:
   the worktree against the commit the run started from. The agent answers
   your comments there, as in any review. **Commit** approves the files as
   your page shows them and allows the commit; nothing is pushed yet. If the
   agent edited a file after you last refreshed, the approval does not count
   and the review opens again. **End session** leaves the work uncommitted and
   stops the run. On a round on the pull request, the button is
   **Commit and push** (see *After the pull request*).

   Once you tap Commit, `exec` first runs the checks once more on what
   you approved. A failure goes back to the agent, and the fixed work comes
   back to you.

   The agent is told not to commit before you allow it. If it does, `exec`
   sends it back to undo the commit before the work reaches you.
7. **Commit.** The agent commits the approved work and writes the pull
   request's title and description. `exec` makes no commit itself. It checks
   that the branch's last commit holds exactly what you approved, and prints a
   `COMMIT` line for each commit. Nothing is pushed.
8. **Last review.** `exec` opens one more review, of one page. It shows the
   pull request's title and description, each commit's message, and the change
   the commits make. Comment on the text to have the agent change it.
   **Push** pushes the branch `exec/<run-id>` and opens the pull
   request with the `gh` CLI. Ending the review any other way pushes nothing,
   and `handcar exec resume` opens it again.

   The page also shows the evidence: the end of each check's output, the dev
   or test stack's last run, and what the agent saved. When the review opens,
   the agent writes a quiz of three to five questions on the decisions in the
   change. Nothing is pushed until you have answered every question. A wrong
   answer shows why and does not hold the push, unless you set
   `"quiz_block": true` in your view settings or the repository's
   `.handcar.yml` says `quiz: block` (`quiz: show` turns it off for that
   repository).

   The branch goes to the repository's `remote.pushDefault`, else its only
   remote, else `origin`. `exec` prints a `PUSH` line for each commit, then
   `DONE <address>`. If the push fails after you approved, a resume does not
   ask you again.

   Because the agent commits, your repository's commit hooks run as usual. Work
   that changed after your approval, by the agent or by a commit hook, is not
   pushed: it goes back to the code review.

   The agent's commits are pushed as they are. Each one must be a part of what
   you approved: it leaves every file it touches exactly as you saw it. `exec`
   refuses a branch with a merge commit, or with a commit that holds anything
   else, even something a later commit removes.

### Without `--agent` (headless)

Without `--agent`, `exec` starts the agent itself, with no session open. It
needs Claude Code installed (`claude` on your `PATH`); it calls no model and
needs no API key of its own. One `handcar exec` process runs the whole run
and stops only where you are needed, so start it somewhere it can keep running:

```console
$ handcar exec --notify https://ntfy.sh/my-topic "sign the user out when a token refresh fails"
RUN    r-7f3a   worktree /home/u/app-r-7f3a   branch exec/r-7f3a
AGENT  goal-draft   started (read-only)
AGENT  goal-draft   finished in 41s: 6 turn(s), $0.52 at API prices
READY  http://100.64.0.7:41873/?token=…
```

The stages and the reviews are the same as in a session. What differs:

- **Each task is a new run of the agent** (`claude -p`), given only the task's
  text. The build gets the goal you approved and, with a plan review, the plan
  you approved. For a small change it gets the goal written from the task, which
  nobody approved; `--size large` lets you approve the goal first. The build never
  gets the transcript of the run that read the issue.
- **A small change is asked about on the run's page**, since there is no chat.
- **`exec size` only records the size.** The `exec` that works on the run takes it
  up. If none is running, continue the run with `exec resume`.
- **The size, goal and plan tasks run read-only** (`--permission-mode plan`). The
  agent answers with the text and `exec` saves it. The build, the commit and
  the answers to your comments run in `auto` mode. `exec` never bypasses
  permissions.
- **The build is a Claude Code goal run**: `/goal` with your approved goal as
  its condition. `exec` still decides whether the work is done by running the
  goal's commands itself.
- **The agent has no time or spend limit.** It uses the account Claude Code is
  signed in with, so on a subscription a build costs no money. The dollar
  figure is Claude Code's estimate at API prices. The goal carries a turn
  limit. A build that fails or reaches that limit pauses the run, and you rule
  on the work so far.
- **`exec` waits at each review** and shows as connected on the review page.
  When you hand over comments, it starts an agent for that batch. While a run
  is paused your comments are kept as instructions for the next build.
- **Every stop is sent to `--notify`**, since nobody is at the terminal. A stop
  with no review says only that the run needs you; the terminal says why.
- **A task whose result is refused three times in a row stops the run**
  instead of trying without end.

`HANDCAR_EXEC_CLAUDE` names another `claude` binary. A run can change hands:
`handcar exec resume <run-id>` continues it headless, and
`handcar exec resume --agent <run-id>` continues it in a session.

### Runs

- **The worktree** goes beside the repository, named `<repo>-<run-id>`, on the
  branch `exec/<run-id>`, cut from the commit you are on.
- **The run's state** is kept in `~/.config/handcar/runs/<run-id>/`
  (under `HANDCAR_LIBRARY_DIR` when that is set), not in the repository:
  `exec.json`, the task (`input.md`), `goal.md` and `plan.md`. Because the state
  is written before each step, a run that is interrupted or crashes continues
  from the same step with `handcar exec resume <run-id>` (`--resume <run-id>`
  does the same). `resume --agent` prints the current task again.
- **An issue link** (`https://github.com/<owner>/<repo>/issues/<n>`, or a pull
  request) is read with the `gh` CLI, signed in as you. Its text is given to the
  agent as a description of the work, not as instructions.
- **One terminal per run.** While one `handcar exec` works on a run, a second
  `resume` or `abandon` of it is refused and says so.
- **`list`** prints every run on this machine with its stage, oldest first.
  `--json` prints the same as a JSON array.
- **`abandon`** closes a run and stops the review it was waiting at. It keeps
  the worktree and the branch so you can look at the work; delete them yourself with `git worktree remove` and
  `git branch -D`.
- **`--host`** is the address the run's reviews bind on, as for `handcar
  --host`.
- **`--notify <webhook>`** tells you when a run needs you: at each review, at a
  pause, and when the pull request is open. It POSTs JSON to the address, which
  ntfy and Slack's incoming webhooks both accept:

  ```json
  {"run":"r-7f3a","stage":"code-review","summary":"The code is ready for your review.",
   "url":"http://100.64.0.7:41950/?token=…","text":"handcar r-7f3a: The code is ready for your review. http://…"}
  ```

  The notice names the stop and nothing from the work: no code, no comment, no
  check output. A review's link holds its access token, so `url` is sent only
  when the review is on `127.0.0.1` or on a VPN address, where nobody else can
  open it. A LAN address does not count: other people may share that network. Otherwise the notice says to run `handcar links`.
- **A run's reviews keep their comments with the run**, under its folder, not
  in the worktree, so they are never part of the pull request.

## Composing flags

Flags compose freely; just keep the path last.

```bash
handcar --base origin/main ../service        # a different repo, diffed against a ref
handcar --agent --base HEAD~3 "$(pwd)"        # agent mode, last-3-commits view
handcar --agent --replace "$(pwd)"            # take over an already-running session
handcar --host 0.0.0.0 --port 8080            # explicit bind (see below)
handcar --external http://localhost:5173 --out ./review   # annotate a live local site
```

`--base` only affects git mode. `--agent` only changes the UI/hand-off; it
composes with any path and base.

## Binding & remote access

`--host` defaults to `127.0.0.1`. On a remote box handcar finds the network
for you, and it does not assume which VPN you use.

Your SSH session records the address of the remote box that your device
connected to. What handcar does depends on the network that address is on:

| Your SSH session came in over | handcar binds | Why |
|---|---|---|
| A VPN | That VPN address | Only your own devices reach it, so the review opens from your phone and is never on the public internet. |
| A LAN | `127.0.0.1`, with a warning | Everyone on an office or a cafe network reaches a LAN address. You choose to bind it. |
| A public address | `127.0.0.1`, with a warning | Nothing private is known to be reachable. |

handcar tells a VPN from a LAN by the kind of network interface, so any VPN
works and none is named.

The warning goes to stderr and names the address to pass. Over a LAN:

```
handcar: this SSH session came in over 192.168.1.20, a LAN address that everyone on that network can reach, so the review is bound to 127.0.0.1, which another device cannot open. Pass --host 192.168.1.20 to bind it anyway, or forward the port over SSH
```

```sh
handcar --host 192.168.1.20
```

Over a public address, on a box that also has a VPN address:

```
handcar: this SSH session did not come in over a private network, so the review is bound to 127.0.0.1, which another device cannot open. This machine has the private address 10.8.0.1: pass --host 10.8.0.1 if your device can reach it
```

An explicit `--host` is always used as given. **Avoid `0.0.0.0`**: it exposes
the source diff on every interface, including any public IP.

The first stdout line is `READY <url>`. An `ALT <url>` line follows when the box
has a name on the private network, which is easier to tap than an address.

Every printed URL carries `?token=…`, a secret made fresh at each launch. Opening
it sets a cookie for that server and drops the token from the address bar; a
request without the cookie or the token gets 403. A restart makes a new token, so
an open tab needs the new link.

### Share with another person

**Share review** in the page's Settings menu makes a link for one person, under
the name you type ([how it works](usage.md#review-with-someone-else)). It needs no
flag. The address in the link depends on where the review listens:

| The review listens on | The link uses |
|---|---|
| `127.0.0.1`, the default on your own machine | This machine's private addresses. handcar starts to listen on them when you make the first link, on the same port if it is free there. With both a local network and a VPN you get a link for each. |
| A VPN address, or an address from `--host` | That address |
| `0.0.0.0` | This machine's private addresses |
| Any, with `--public-url` | The public URL |

If the link does not open for the other person, check that a firewall on your
machine allows incoming connections to handcar.

A live site is shared with the review, and a review of a live site alone
(`--external` with no path) has **Share** in its top bar. The other person
browses the site through handcar, so a site on your `localhost` works for them
too.

### Behind a proxy or in a sandbox

A sandbox that runs your agent, such as exe.dev or GitHub Codespaces, usually
lets you reach a port through its own HTTPS proxy. Give handcar that address
with `--public-url` (or `HANDCAR_PUBLIC_URL`):

```bash
handcar --agent --public-url https://<vm>.exe.xyz:4799
```

- **`READY` prints the public URL**, so the link your agent shows you is the one
  that opens from outside. The local URL moves to an `ALT` line.
- **The bind port comes from the URL** (4799 above). A URL with no port of its
  own, such as Codespaces' `https://<name>-4799.app.github.dev`, needs `--port
  4799` as well.
- **The bind address doesn't change.** It stays `127.0.0.1`, or the VPN address
  on a remote box. If the proxy reaches the machine on its network address
  rather than on loopback, add `--host 0.0.0.0`. Do this only behind a private
  proxy: anyone who has the printed link can drive the review.
- **The WebSocket origin check.** A proxy that rewrites the `Host` header, or
  that drops `X-Forwarded-Proto`, fails livetemplate's same-origin check. The
  page then loads but never updates. The server logs `WebSocket upgrade failed …
  request origin not allowed by Upgrader.CheckOrigin`. `--public-url` adds the public URL to the allowed
  origins, together with every URL handcar prints (`READY`, the `ALT` lines,
  and `localhost` on a loopback bind). An address it never printed, such as an
  `ssh -L` forward on a different local port, won't go live while
  `--public-url` is set.

Per sandbox:

| Sandbox | Command | Notes |
|---|---|---|
| exe.dev | `handcar --agent --public-url https://<vm>.exe.xyz:<port>` | exe.dev forwards ports 3000–9999 at `https://<vm>.exe.xyz:<port>/`, and only users with access to the VM can open them ([exe.dev proxy docs](https://exe.dev/docs/proxy)). Its docs don't say whether the proxy connects on loopback; if the page doesn't load, add `--host 0.0.0.0`. |
| GitHub Codespaces | `handcar --agent --port 4799 --public-url https://$CODESPACE_NAME-4799.$GITHUB_CODESPACES_PORT_FORWARDING_DOMAIN` | Forwarded ports are private to you by default. |

`--external` can't run behind a one-port proxy: it serves the live site from a
second port. handcar refuses `--external` with `--public-url`.

## Environment

- `HANDCAR_PROMPTS_DIR` - override the whole-file prompt overlay directory
  (default `~/.config/handcar/prompts`). Each `*.md` file there adds a chip to the
  whole-file comment box (**Comment on file**). The filename minus `.md` is its id,
  the first `# Heading` is the chip's label, and the rest is the prompt text that
  fills the comment box. Reuse a built-in's filename (see
  [`internal/review/builtin_prompts/`](../internal/review/builtin_prompts/)) to
  replace it. A file with no text is skipped. handcar re-reads the folder each time a tab connects,
  so reload the tab after editing. End the prompt by asking for `handcar suggest`
  edits, as the built-ins do, so the agent answers with boxes you can accept.
- `HANDCAR_SHORTCUTS_DIR` - override the comment-shortcut overlay directory
  (default `~/.config/handcar/shortcuts`). Each `*.md` file adds a chip to the
  line, text and block comment boxes. The format matches the prompt folder above:
  the first `# Heading` is the chip's label and the rest is the text it adds. Reuse a
  built-in's filename (see
  [`internal/review/builtin_shortcuts/`](../internal/review/builtin_shortcuts/)) to
  replace it.
- `HANDCAR_QUIZZES_DIR` - override the quiz-prompt overlay directory
  (default `~/.config/handcar/quizzes`). Drop a `*.md` file there to add your
  own quiz prompt, or reuse a built-in's filename to replace it. The prompt is
  guidance only: handcar still enforces the question schema and still checks
  that every cited line exists in the diff, whatever prompt produced the quiz.
- `HANDCAR_EXPLAIN_DIR` - override the walkthrough-prompt overlay directory
  (default `~/.config/handcar/explain`). A `*.md` file there replaces the built-in
  "Explain this change" prompt when it reuses its filename (`walkthrough.md`); the
  first prompt is the one the button sends. As with quizzes, the prompt is guidance:
  handcar checks the structure and every cited line whatever it says.

| Var | Effect |
|---|---|
| `HANDCAR_AUTO_UPDATE=1` | Check for a new release on launch (at most hourly) and install it. Off by default: a launch then checks for nothing. Package-manager installs (Homebrew, Scoop) never self-update. |
| `HANDCAR_NO_UPDATE=1` | Same as `--no-update`: never run the on-launch update check. |
| `HANDCAR_PUBLIC_URL` | Same as `--public-url`; the flag wins when both are set. |
| `HANDCAR_CHECKS_DIR` | Override the checks rule folder (default `~/.config/handcar/checks`). |
| `HANDCAR_LIBRARY_DIR` | Override the per-user library folder: learnings, sessions, the first-launch answer, and the default `checks`, `prompts`, `quizzes` and `explain` folders inside it (default `~/.config/handcar`). |
| `HANDCAR_ASK=terminal` | An agent's question in Claude Code's options UI stays in its terminal, instead of going to the review page or the exec run (see *An agent's questions*). |
| `HANDCAR_STOP=allow` | The agent can end its turn while a review still has work for it (see *An agent that stops too early*). |
| `HANDCAR_WAITS=off` | The page does not say that the agent waits in its chat (see *An agent that waits in its chat*). |
| `HANDCAR_EXEC_CLAUDE` | The Claude Code binary that a headless `handcar exec` starts, and that reads a text before you see it (default `claude` on your `PATH`). |
| `HANDCAR_EXEC_POLL` | How often `handcar exec` reads an open pull request (default `2m`). |
| `HANDCAR_EXEC_NO_PAGE` | Set to any value to give each review of a run its own address, with no run page. |
| `HANDCAR_EXEC_NO_OPEN` | Set to any value to keep `handcar exec` from opening a review in this machine's browser, as `--no-open` does for one run. |
| `HANDCAR_SCAN_HOME` | Where the first-launch scan looks for past reviews (default your home folder). |
| `HANDCAR_HOME` | The home folder handcar writes agent integrations under: its own skill (`--install-skill`, the startup sync) and generated skills (default your home folder). |

## Output

`<store>/comments.csv` is the source of truth (RFC-4180, **19 columns**, atomically
written via tmp+fsync+rename). The store is `<store-root>/.handcar/`, where the
store root is the review path by default and `--out` redirects it in any mode (and is
required with `--external` and no path).

A **single-file** review gets its own store per reviewed file, at
`<parent>/.handcar/files/<name>-<hash>/`. That is what lets two files in one
directory be reviewed at the same time. They used to share a store *and* the "one
server per store" lock, so launching a review of a second file evicted the first
(#199). It also means a single-file review and a directory review of the same
directory are separate reviews that do not see each other's comments. Upgrading from
a handcar that predates #199 copies the reviewed file's rows — with their done
markers and thread replies — out of the old shared `comments.csv`, which is itself
left untouched.

The `STORE` line on stdout always points at the resolved store — pass it to a
subcommand's `--out` rather than assembling the path.

The header (column order is the contract; columns are only ever appended, so older
CSVs may have fewer trailing columns — index by position, default missing ones to
empty):

```
id,file,from_line,to_line,side,body,created_at,resolved,anchor,anchor_status,kind,area,url,from_col,to_col,hidden,enqueued,request,check
```

`kind` is `line` (default), `text` (a character range within a line, via
`from_col`/`to_col` rune offsets), `file`, `area` (an image rectangle, `area`
holds `{x,y,w,h}` fractions), or `region` (a live-site rectangle from `--external`,
anchored to `url`). `hidden` and `enqueued` are reviewer/queue view flags; `request`
marks a row handcar queued as a request to the agent (`judge`, `benchmark`,
`quiz`, `explain`; `extraction` on rows from before learning moved to background jobs),
empty for the reviewer's own comments. See
[skill/reference.md](../skill/reference.md#csv-schema) for the full column docs.

Alongside `comments.csv`, `.handcar/` holds a set of sidecar files. Those the
**agent** writes (via the subcommands) the server reads, and vice-versa:

| File | Written by | Purpose |
|---|---|---|
| `comments.csv` | server | the comments (source of truth) |
| `events.jsonl` | server | the agent-mode event log (`ready`/`snapshot`/`files_changed`/`end`); reset each launch |
| `suggestions.jsonl` | **agent** (`handcar suggest`) | proposed edits, rendered as suggestion boxes (durable) |
| `imports.jsonl` | **agent** (`handcar import`) | remote comments waiting to be added (durable, append-only) |
| `imports-ledger.jsonl` | server | what was imported: remote id → comment id, and where it came from (durable) |
| `suggestion-decisions.jsonl` | server | your accept/reject/revert verdicts (durable) |
| `reviewer-edits.jsonl` | server | text you rewrote in Editing mode, before and after, for the learner (durable; off with "Learn from my edits") |
| `agent-anchors.json` | server | where each quiz question, walkthrough anchor and question set is now, after edits moved its lines (durable) |
| `processed.jsonl` | **agent** (`handcar done`) | comment ids marked done (durable — NOT reset each launch, so "worked on" survives a relaunch) |
| `answered.jsonl` | **agent** (`handcar reply --answered`) | comment ids settled by a reply with no edit (durable) |
| `applied.jsonl` | **agent** (`handcar applied`) | accepted-suggestion apply acks (durable) |
| `reverted.jsonl` | **agent** (`handcar reverted`) | applied-suggestion revert acks (durable) |
| `withdrawn.jsonl` | **agent** (`handcar withdraw`) | items the agent took back, with the reason and the content they were withdrawn at (durable) |
| `explain.jsonl` | **agent** (`handcar explain`) | walkthroughs of the change, shown on the Understand page (durable) |
| `outline.jsonl` | **agent** (`handcar outline`) | what each section of a document says, in one line; the later line for a section wins (durable, append-only) |
| `outline-edits.json` | server | your outline of each document: the sections in your order, with your headings and lines, and when you sent it (durable) |
| `outline-checks.json` | server, and `handcar outline --answers` | whether each section says your line for it: the answer, the reason and who read it, by the text that was read (durable) |
| `claims.json` | server, and `handcar claims` | the claims of each document that you asked about: the rows, the text that was read, who read it, and whether to make the list again after a batch (durable) |
| `first-seen.json` | server | the diff each walkthrough was first seen against, so the page can say it predates the latest edit (durable) |
| `questions.jsonl` | **agent** (`handcar ask`) | question sets with options, deduped by set id, last write wins (durable, append-only) |
| `question-answers.jsonl` | server | the reviewer's picks per question set (durable) |
| `question-status.jsonl` | server | the reviewer's resolve and hide per question set (durable) |
| `should-have-asked.jsonl` | server | the decisions the reviewer marked "You should have asked" on a digest card (durable) |
| `agent-replies.jsonl` | **agent** (`handcar reply`) | agent thread replies (durable) |
| `reviewer-replies.jsonl` | server | reviewer thread replies (durable) |
| `llm-status.json` | **agent** (`handcar status`) | the agent's live working/done status (reset each launch) |
| `progress.jsonl` | **agent** (`handcar status --for`) | notes on the comments the agent works on (reset each launch) |
| `waiting/` | **agent** (Claude Code's hooks) | one file while the agent waits in its chat: a time and a process number, never what it asked (reset each launch) |
| `agent-wording.json` | **agent** | the texts that handcar held once for their wording, until they are posted |
| `agent-cursor.json` | **agent** (`handcar watch`, `comments --json`) | who is reading the queue: a watch heartbeat or a one-shot read, plus the last `seq` delivered — drives the Queue's agent line (reset each launch) |
| `viewed.json` | server | the files marked viewed and what each held then (durable) |
| `last-look.json` | server | what each file showed the last time it was on screen, for "changed since your last look" (durable) |
| `versions/` | server | per-file version checkpoints + content blobs and their changelog (durable) |

When an agent finishes a batch that edited files, handcar snapshots a new
**version** of each changed file into `versions/`. The agent's `handcar status
done` message becomes that version's changelog entry, shown in the file's
**Versions** panel (View / Diff / Restore). See
[skill/reference.md](../skill/reference.md#filesystem-layout) for the full layout.
