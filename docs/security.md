# Security

handcar is a local web server that you and your coding agent share while you review a change. It trusts your user account. It guards the review against other web pages in your browser, other people on your machine or network, and the files under review. This page lists who can reach a review, what handcar reads, writes, connects to and runs, and what it does not protect.

Line references are to v0.29.1.

## Short answers

- **Works offline.** Every script, stylesheet and font is built into the binary (`internal/assets/assets.go:24`). A review needs no connection.
- **Downloads nothing at startup.** Automatic updates are off unless `HANDCAR_AUTO_UPDATE=1` is set (`internal/update/update.go:224`). `handcar --update` checks once, on demand.
- **Reports nothing to us.** There is no telemetry. handcar connects to another machine only for a feature that you use, and to look up this machine's own name when you came in over SSH. At launch it also looks on this machine for a site that runs from the repo. [Network](#network) lists each connection.
- **Your text can go to Claude.** When Claude Code is installed, handcar can start it to read a document, a goal or a plan. The text then goes where your Claude Code sends it, on your account. `--as-is` stops that for a document, except when you write lines in the Outline or list the claims. See [What handcar runs](#what-handcar-runs).
- **Changes a reviewed file only on an action in the review.** That is a version you restore, a suggestion you accept or revert, or text you type in Editing mode. `handcar combine --write` also does it, when your agent runs it. A person you share the review with can accept and revert too.
- **Also writes to your agents' folders.** It keeps its skills there, a marked block in their memory files, and hooks in Claude Code's settings file. An update replaces the handcar binary, and a `handcar exec` run makes a git worktree beside your repository. See [What handcar writes](#what-handcar-writes).
- **28 Go modules are linked.** See [Dependencies](#dependencies).

## Who can reach a review

| Who | Trusted | What stands in the way |
|---|---|---|
| The browser that opened the printed link | Yes | Nothing |
| Your coding agent, and any process running as your user | Yes | Nothing. It can read the review store, `server.pid`, and wherever the agent wrote the server's output. |
| Other web pages in your browser | No | The origin check on WebSocket and HTTP actions (livetemplate v0.25.8 and later, set up at `server.go:138`), and a `SameSite=Strict` cookie (`internal/openlink/openlink.go:52`). |
| Other users on the machine, and others on your private network | No | The launch token (`token.go:80`). handcar binds to `127.0.0.1` unless your SSH session came in over a VPN (`internal/netaddr/netaddr.go:371`). |
| A person you made a share link for | Partly | They can read the files under review, comment, decide and end the review. They cannot edit files, open the Library, or change what runs on your machine. See [A shared review](#a-shared-review). |
| The files under review | No | Repo files are served with `Content-Security-Policy: sandbox` and `nosniff` (`server.go:666`). Dot files and file types off the allowlist are refused, by both the requested name and the file it resolves to (`server.go:676`, `server.go:683`). Reads stay inside the review root (`gitdiff/pathguard.go:20`). git treats every path as a literal name (`gitdiff/gitdiff.go:402`). The HTML preview runs in a sandboxed iframe with no access to handcar's origin. |
| The site behind `--external` | No | The proxy drops handcar's cookies before forwarding (`internal/proxy/proxy.go:70`), and the proxy port needs the token (`server.go:512`). |
| GitHub, for updates | Partly | The download is checked against the release's `checksums.txt` (`internal/update/update.go:468`). It is not signed. |

## The printed link

The link handcar prints carries a token: 32 random bytes, new for each launch, in `?token=` (`token.go:42`).

- **Opening the link sets a cookie.** The server answers with a 303 that sets a cookie and drops the token from the address bar (`internal/openlink/openlink.go:37`). The cookie is `HttpOnly` and `SameSite=Strict`. Its name is `handcar-` plus a hash of the token, so two reviews on one host keep separate cookies.
- **A link tapped in another app opens too.** The browser then keeps the `Strict` cookie back until a page of handcar's own starts the next request. So handcar answers with a small page that moves on by itself. Only a request that holds a second key gets that page. The right link leads to that key, and another site cannot know it.
- **Everything else needs the cookie.** A request without it gets 403. Only the built-in assets and `/_server-pid` are open (`server.go:362`). Tokens are compared in constant time.
- **The token stays out of headers, and a log that holds it is private.** The review's pages set `Referrer-Policy: same-origin` (`token.go:116`), so another site never gets their address. When the server's output goes to a file, handcar makes that file readable by you only (`token.go:128`).
- **The HTML preview uses a separate key.** The sandboxed preview iframe gets no cookie, so it loads repo files through `/_files/<key>/`, a second per-launch key that only reads repo files (`token.go:95`). A root-absolute CSS `url(/…)` inside a previewed file isn't rewritten to use the key, so it doesn't load.
- **Markdown shows raw HTML through an allowlist.** A Markdown file's raw HTML renders the way GitHub's preview does. Elements on an allowlist stay (`gitdiff/rawhtml.go:34`), and scripts, styles, iframes, forms, svg and media are dropped with their contents (`gitdiff/rawhtml.go:59`). Attributes are allowlisted too, so no `on*`, `style`, `class` or `id` gets through. A link keeps its `href` only if it is relative, http(s) or mailto, and an image only if it is a repo file.
- **The library review has its own link.** "Edit library" and a row's "Edit" start a child server with its own token and send you to it (`library_http.go:202`).
- **A restart makes a new token.** Tabs from the old server get 403 until you open the new link.

## A shared review

**Share review** makes a link for one person (`share.go`).

- **Each link has its own token.** The server ties the name you typed to that token. The browser never says who it is, so nobody can comment under another name without that person's link.
- **The server refuses what the page hides.** A guest's request to edit a file, restore a version, use the Library, change a setting or trust a command fails on the server (`internal/review/share.go`). A test lists every action, so a new one cannot be left undecided.
- **They open the files of the review, not the rest of the folder.** The server refuses a path that is not in the review's file list. One exception: a preview needs its images, styles, scripts, HTML and PDF files. So a guest who knows the path of such a file in the review's folder can load it, even if git ignores it. Dot files are always refused.
- **Accepting a suggestion still changes the file.** A guest can accept or revert an edit that your agent proposed. handcar then writes it, or your agent does.
- **A guest's approval counts.** Your agent goes on as if you approved, and in a `handcar exec` run that can mean a push or a merge. The `end` event names the guest. handcar does not keep it as your own approval of a plan.
- **A guest's comments reach your agent** like yours do, with their name. Share only with someone you would let give your agent instructions.
- **A guest can use the live site** when the review shows one, through the same proxy as you. That holds for a site that listens on your machine only, and for everything the site lets a visitor do.
- **The first link opens a port.** A review on `127.0.0.1` starts to listen on this machine's private addresses then, and does so until it stops. Every request there still needs a token.
- **The link travels over plain HTTP.** On a network you do not trust, someone who can read the traffic can take the token. Use a VPN there.
- **A link ends with the review.** You cannot cancel one link on its own. To cancel all of them, stop the review and start it again.

## Where it listens

- **Bind address.** `127.0.0.1` by default (`main.go:259`). On an SSH session, handcar reads the address of this machine that the session came in on. When that address belongs to a VPN, handcar binds it instead (`internal/netaddr/netaddr.go:371`). It tells a VPN by its interface, which is point-to-point, not by a vendor or an address range. For a LAN or a public address handcar stays on `127.0.0.1` and prints a warning that names the address to pass to `--host`. An explicit `--host` is used as given, including `0.0.0.0`.
- **Port.** A random free port unless you pass `--port`, or `--public-url` carries one (`main.go:257`).
- **Allowed origins.** Without `--public-url`, a request must come from the page's own origin. `--public-url` replaces that check with a list: the public URL, the bind address, the private-network address and name, and on a loopback bind `localhost` and `127.0.0.1` (`internal/netaddr/netaddr.go:428`).
- **Extra listeners.** The first share link opens this machine's private addresses when the review is on `127.0.0.1` ([A shared review](#a-shared-review)). `--external` opens a second listener for the proxy (`listenProxy` in `server.go`), on a random free port unless you pass `--proxy-port`. The library review is a separate handcar process on its own random port.
- **The live site's own protection.** The proxy gives a request the site's own `Origin` when the framed page itself sent it. Any other `Origin` reaches the site unchanged (`fromProxiedPage` in `internal/proxy/proxy.go`). Only this review's page and the site may show the site in a frame. A request without this review's token never reaches the site.
- **The live site's content policy.** The proxy removes the site's `X-Frame-Options` and `Content-Security-Policy`, or the page could not be shown and annotated. It keeps a `sandbox` rule. A script that the site's policy blocks therefore runs in the review, as the site. Do not open a page there whose content you do not trust.

## Network

| Connection | When | What is sent | Where |
|---|---|---|---|
| `https://api.github.com/repos/livetemplate/handcar/releases/latest` | At launch only with `HANDCAR_AUTO_UPDATE=1`, at most once an hour; or on `--update`. Never for Homebrew or Scoop installs. | A GET with no credentials | `internal/update/update.go:46` |
| The release archive and `checksums.txt`, at the URLs GitHub returns | Only when a newer release exists | GETs. The archive's sha256 must match its line in `checksums.txt`. | `internal/update/update.go:468` |
| The `--external` target | Every request to the proxy port, after the token check | The whole request, including `Authorization` and every cookie except handcar's own | `internal/proxy/proxy.go:70` |
| `http://<recorded address>/_server-pid` | `--replace`, when the pid in `server.pid` is alive | A GET with a 2-second timeout | `server_pid.go:118` |
| Your DNS resolver | At launch, when an SSH session came in over a private address. Also the first time a request, or a link for a webhook, names this machine by a hostname. | A reverse lookup of the machine's own private address, then a lookup of each name returned, to check it leads back. Each has a 2-second limit. | `internal/netaddr/netaddr.go:251` |
| Sites on this machine | A launch without `--external`, `--no-external` or a declared site | A GET to a server that already runs from the repo, to see whether it is a site | `sitefind.go` |
| The webhook that you name with `--notify` | In a `handcar exec` run, when it needs you | The run's name, its stage, one line of text, and a link when only your own machines can reach it. Never code, a comment or a check's output | `internal/execrun/notify.go` |

Other programs that handcar starts also connect:

- **`git`, in a `handcar exec` run.** It asks the remote for its branches and tags, fetches the base branch, and pushes the work. The review page itself uses `git` only on this machine.
- **`gh` or the program for your own host.** A run uses it for the issue, the pull request and its checks.
- **Claude Code**, as the reader and as the agent of a headless run.
- **A site command or a command check** can do what it was written to do.

Vale, the skill sync and the library make no network calls.

A name found by reverse DNS is only as good as the resolver that gave it. Because a resolver you do not control could answer with any name, handcar uses that name for two things only: the named link it prints, and accepting that name in a request's `Host` header. Every request still needs the launch token, whatever name it arrives under.

## What handcar runs

| Program | Purpose | When |
|---|---|---|
| `git` | Lists and diffs files: `ls-files`, `diff`, `rev-parse`, `for-each-ref`, `cat-file -e`, `status --porcelain`. Always with `--literal-pathspecs` (`gitdiff/gitdiff.go:402`). A base ref picked in the browser can't start with `-` (`gitdiff/gitdiff.go:224`). | Repo mode |
| `tailscale status --json` | Finds this machine's name on the private network. It is the one VPN client handcar knows how to ask, and its answer is tried before a reverse DNS record, because it comes from this machine and not from the resolver. A machine without it falls back to reverse DNS (`internal/netaddr/netaddr.go:152`) | With the DNS lookups above |
| `vale` | Runs the repo's own Vale config (`internal/checks/vale.go:69`) | Only after you click Trust for that repo (`internal/review/controller_checks.go:774`) |
| `claude` (reader) | Reads a goal, a plan or a document that the agent wrote before you see it, and any other document while it is open. It gets the text and no tools, and starts in an empty folder (`internal/execrun/reader.go`) | Before a goal or plan page opens, and at `handcar --agent <file>` for a document with new text: before it opens with `--draft`, else after. `--as-is` skips it. Also after a batch of edits, when a section changed that has a line of yours in the Outline (`internal/review/outlinecheck.go`), unless you turned that check off. Also when you press **List the claims**, and then after each batch that changes that document, until you press **Stop** or turn off the check **Claims** (`internal/review/claims.go`) |
| `gh api` (your comments) | Lists your own comments on pull requests of a run's repositories (`internal/execrun/learnasks.go`) | Only after you answer yes to that question on a goal and plan page |
| Command checks | Runs the `command:` of a check rule on each checked file (`internal/checks/command.go:44`) | Only rules from the built-ins or your own checks folder may run a command (`internal/checks/rule.go:283`). Rules in a reviewed repo are never loaded. |
| `handcar` (library review) | `handcar --agent --no-update` on the library folder (`library_http.go:202`) | When you click "Edit library", or "Edit" on a row, in the Library |
| `handcar` (after an update) | Re-runs the updated binary with the same arguments | Only after an automatic update at launch |
| The repo's site commands | Each `external.run` command in the repo's `.handcar.yml`, with `sh -c` in the repo. Each gets its own process group, and its output goes to `<STORE>/site.log` (`siterun.go:48`) | Only after you tap Run on the page for that repo and those exact commands (`internal/review/controller_live.go:77`). Ending the review stops them |
| `lsof` (macOS) | Finds a site already running from the repo: listening sockets and their processes' folders (`sitefind_darwin.go`). On Linux the same comes from `/proc` (`sitefind_linux.go:16`) | Any launch without `--external`, `--no-external` or a declared site |
| In a `handcar exec` run: `git`, `gh` or your host's program, and `claude` | Make the worktree, push the work, open the pull request and read its checks. `claude` is the agent of a headless run | [What is not protected](#what-is-not-protected) says what waits for your yes |
| In a `handcar exec` run: the goal's commands | Each "Done when" command, with `sh -c` (`cmd /C` on Windows) in the worktree (`internal/execrun/build.go`) | After each round of work. [What is not protected](#what-is-not-protected) says which commands can run |
| Your browser | Opens a review of a run (`exec_open.go`) | Only `handcar exec`, only when the page is on this machine, and not with `--no-open` |

A review page opens no browser. handcar runs a shell only for the site commands and the goal's commands above.

## What handcar writes

| Location | What | When |
|---|---|---|
| `<review folder>/.handcar/`, or `--out` | The review store: `comments.csv`, `server.pid` and `versions/` (snapshots of the files under review). Beside them: the agent's reply, suggestion, question, walkthrough, outline and done files; your decisions, answers and outlines; the import inbox and its ledger; your viewed marks and last looks. After you share a review: `people.jsonl` (who wrote each guest's comment) and `people/` (each guest's view settings and viewed marks). A single-file review uses `.handcar/files/<name>-<hash>/` beside the file (`store.go:273`). | At launch, and as you and the agent work |
| The reviewed files | Restore version writes the restored contents, or deletes the file if it didn't exist in that version (`internal/review/controller_versions.go:380`). The path must be a file from the review's own list, its folder must be inside the review root, and it must not be a link (`gitdiff/pathguard.go:48`). | When you click Restore |
| The reviewed files, by an edit | The text that you type in Editing mode, or the lines of a suggestion that you or a guest accepts or reverts (`internal/review/buffer.go`, `accept_write.go`). handcar changes the lines only when they still hold the text that the suggestion names. | While you type, and on Accept or Revert |
| The reviewed files, by your agent | The edits of several subagents, put together (`internal/combine/combine.go`) | When the agent runs `handcar combine --write` |
| A run's folder in the library, and a git worktree beside your repository | The goal, the plan, the run's state and its reviews. The agent does the work in the worktree. | `handcar exec` |
| The library: `$HANDCAR_LIBRARY_DIR`, else your config folder's `handcar/` (`internal/library/library.go:37`) | Learnings, sessions, shortcuts, benchmarks, generated skills, your copies of check rules, and the library's own review store. Learning jobs (`learn-jobs.jsonl`), the background learner's heartbeat (`learner.json`), and when you last saw the learnings added for you (`learn-seen.json`). Your answer about pull request comments (`pull-requests.json`) and, after a yes, your comments (`pull-requests/`). What was copied from the old `prereview` folder (`copied.json`). Each running review's printed links, token included, for `handcar links` (`running/*.json`, mode 0600 in a 0700 folder, `links.go`). | As you use the Library, and at launch to record the session. When a review queues a learning job, while a learner waits for one, and when you close the notice. A review's links from its launch until it ends. |
| `ui-prefs.json` in the same config folder, or `$HANDCAR_UI_PREFS_PATH` (`store.go:194`) | View settings, and the repos whose Vale config you trusted | When you change a view setting |
| Agent folders under `$HANDCAR_HOME`, else your home folder (`internal/skills/owned.go:22`) | handcar's own skill or command for each agent you installed: `.claude/skills/handcar/`, `.codex/skills/handcar/`, `.agents/skills/handcar/`, `.gemini/commands/`, `.config/opencode/commands/`, `.cursor/rules/`, `.config/handcar/aider/`. Generated `learned-*` skills go into the same agents' skill folders. | `--install-skill`. At every launch, files already installed are refreshed to match the binary (`main.go:408`), unless you've edited them. |
| Agent memory files under the same home: `.claude/CLAUDE.md`, `.codex/AGENTS.md`, `.gemini/GEMINI.md`, and `.config/opencode/AGENTS.md` when it exists | A block between `<!-- handcar:learned-skills -->` markers telling the agent to use the `learned-*` skills. Text outside the markers is never changed, and a block you edited is left alone. Only where the agent's folder exists. | While you have a learned skill and "Tell agents to use these skills" is on; removed otherwise |
| `.claude/settings.json` under the same home | One `PostToolUse` hook that runs `handcar check --hook`. Also a hook on the agent's questions (`--ask-hook`), one at the end of its turn (`--stop-hook`), and four that tell the page when the agent waits in its chat (`--waiting-hook`). The rest of the file keeps its values and order; the previous bytes go to `settings.json.handcar-bak`. Only when `.claude/` exists. | The first hook: same as the memory files. The others: at each launch |
| Your cache folder's `handcar/` | `update-check.json`, and a marker for the one-time "updates are off" notice | At launch and on `--update` |
| The handcar binary | Replaced by a verified download, through temporary files in the binary's folder; deleted by `--uninstall`. Neither happens for Homebrew or Scoop installs. | `--update`, an automatic update, or `--uninstall` |
| The file the server's output goes to | Made readable by you only, because the output carries the link (`token.go:128`). A pipe or terminal is left alone. | At launch |
| The system temp folder | The page templates, in a folder only you can read, removed at exit | At launch |

Two side effects come from other programs. `git status --porcelain` may refresh `.git/index`, which is git's normal behaviour. Vale and command checks can write whatever their own configuration tells them to.

## What handcar reads

- **The review root.** The files under review, through git in a repo. Every path the browser sends must resolve inside the root (`gitdiff/pathguard.go:20`). A single-file review is confined to that file's folder, not to the file.
- **Past reviews, the first time you launch.** handcar walks your home folder, six levels deep, for `.handcar` stores to offer as learnings (`internal/library/extract.go:16`, `internal/library/scan.go:25`). It skips `node_modules`, `.git`, caches, `vendor` and similar folders, and reads each store's comments, replies, suggestions and decisions. It looks again when you open that offer in the Library, and before the first plan of a run on a machine where nobody answered it. Then the agent reads up to 20 of them. `$HANDCAR_SCAN_HOME` changes where it looks.
- **The end of a Claude Code transcript.** A hook reads it while a prompt is open in the chat of an agent that works on a review or a run. It looks only for your answer (`waiting_hook.go`). For a command, it also reads the command lines of the processes that Claude Code started. It keeps none of it, and the file it writes has only a time and a process number.
- **What Claude Code gives its hooks.** Claude Code hands each hook its event. For the hooks behind the notice this includes the text of each message you send, and the command or question of each prompt, in every project. handcar reads the session, the folder and the tool from it, keeps nothing, and sends nothing. `HANDCAR_WAITS=off` makes these hooks do nothing.
- **Agent folders, at every launch.** It checks for handcar's own files in the agent folders listed above, so it can refresh them. The Library's Skills tab also reads other skills' `SKILL.md` files in those folders.
- **Its own folders.** The library, `ui-prefs.json`, and the cache.
- **Your git configuration**, through git, as git always does.

## Dependencies

handcar links these 28 modules, from `go list -deps -f '{{with .Module}}{{.Path}} {{.Version}}{{end}}' . | sort -u`, leaving out handcar itself:

```
aead.dev/minisign v0.2.0
github.com/alecthomas/chroma/v2 v2.24.1
github.com/cespare/xxhash/v2 v2.3.0
github.com/dgryski/go-rendezvous v0.0.0-20200823014737-9f7001d12a5f
github.com/dlclark/regexp2 v1.12.0
github.com/gabriel-vasile/mimetype v1.4.12
github.com/google/uuid v1.6.0
github.com/go-playground/locales v0.14.1
github.com/go-playground/universal-translator v0.18.1
github.com/go-playground/validator/v10 v10.30.1
github.com/gorilla/websocket v1.5.3
github.com/hexops/gotextdiff v1.0.3
github.com/json-iterator/go v1.1.12
github.com/leodido/go-urn v1.4.0
github.com/livetemplate/livetemplate v0.27.1
github.com/minio/selfupdate v0.6.0
github.com/modern-go/concurrent v0.0.0-20180228061459-e0a39a4cb421
github.com/modern-go/reflect2 v1.0.2
github.com/redis/go-redis/v9 v9.17.2
github.com/yuin/goldmark-emoji v1.0.6
github.com/yuin/goldmark-highlighting/v2 v2.0.0-20230729083705-37449abec8cc
github.com/yuin/goldmark v1.8.2
golang.org/x/crypto v0.47.0
golang.org/x/net v0.49.0
golang.org/x/sys v0.40.0
golang.org/x/text v0.38.0
golang.org/x/time v0.14.0
gopkg.in/yaml.v3 v3.0.1
```

Two of them are linked but never used at runtime. `minisign` comes in with `minio/selfupdate`; handcar passes no signature verifier. `go-redis` comes in with livetemplate, which only connects to Redis when an app hands it a client, and handcar never does.

## What is not protected

- **Anyone with the link can drive the review.** The token is the access check. Treat the link like a password: it works until the server stops.
- **Processes running as you are trusted.** They can read the link from the terminal or the log file it went to, and the review store.
- **`handcar exec` guards against an agent's mistakes, not against a hostile agent.** The run of a large change stops at your approval of the goal and the plan. The next item says what a small change has. The run takes only the text you approved: the review records its hash, and an edit after your approval stops the run. An approval given while the page shows an older version of the file vouches for nothing, and also stops the run. For the code, the approval is held as the exact git tree of the work: every file's content and mode, and every deletion. Approving the code commits and pushes nothing: the code review asks whether the agent may commit, with no default, and without your answer the run stops. `exec` makes no commit itself. The agent commits once you allow it. With `--review before-push`, nothing is pushed until you approve a last review, which shows the pull request text, each commit's message and the change. With the default, `--review before-merge`, there is no last review. `exec` pushes the commit you approved and opens a pull request, ready for review. You see all of it at the review before the merge, and `exec` merges only when you approve there. A person with merge rights can still merge the pull request on GitHub before that review. The commit messages and the change are shown as plain text in code blocks, so nothing the agent wrote there can be drawn as a heading or hidden. A pull request text is refused when it holds HTML or a link definition outside a code block, because a page can hide those or draw them as something else. The last review also shows the remote's name and address, and the push is sent to that address. The remote must be one the repository has, and its address must be one git sends to itself, not through a helper program. The push still runs your pre-push hook and uses the repository's SSH and proxy settings. An agent that rewrote those could redirect it, which is the hostile agent this section already says `exec` does not stop. If the name or the address changes after you approve, nothing is pushed and the review opens again. `exec` then pushes only when the branch's last commit is that tree, sent by its id, and the commits are still the ones that review showed. Every commit on the branch must leave each file it touches exactly as you approved it, so the pushed history holds nothing you did not see; a merge commit is refused. `exec` cannot tell whether the agent skipped a commit hook; the goal's checks are what it enforces. A link or a submodule in the change cannot be approved this way, and stops the run. It runs only the commands in the goal. But the agent runs as you. An agent that set out to cheat could write the approval record or the run's state itself, as it could run any command without `exec`. What limits that is your agent's own permission settings, not handcar.
- **A small change is merged on an answer the agent reports.** It opens no goal, plan or code page. The agent asks you in the chat, and sends your answer with `handcar exec answer`. handcar records that answer with your words, and nothing proves that you gave it. If the agent misreads you, handcar can merge too early. The answer counts for one commit and one pull request text, which handcar works out itself. If either changes, it asks again. If you say "ask me nothing", handcar merges with no question once the checks pass, unless the change is risky or over the limits. Any answer that is not a yes ends that, and handcar asks before the merge again. handcar counts the files, the lines and the new dependencies itself. For the number of fixes, and for changes to security, data and user behavior, it relies on the agent's word. To approve each change on a page, start the run with `--size large`.
- **A headless `handcar exec` runs an agent unattended.** Without `--agent`, `exec` starts Claude Code in `auto` permission mode for the build, the commit and the answers to your comments, in the run's worktree. The worktree limits what the agent edits, not what it runs: its own permission settings and classifier decide that. The run that reads the task, which someone else may have written, is read-only, and the build of a large change gets only the goal and plan you approved. For a small change nobody approves the goal. The agent writes it from the task, so text from an issue can reach the build. To approve the goal first, start with `--size large`. One run comes earlier than that. When you comment on the goal or the plan, the agent that answers runs in `auto` mode before you have approved. It gets your comments and the draft, not the task's text. Every agent `exec` starts can also write the run's folder, where the reviews keep their records. So a headless run has the same limit as a session: it guards against mistakes, not against a hostile agent. handcar sets no limit on its time or its cost. When a step ends, handcar prints how long it took and what it would cost at API prices (`internal/execrun/claude.go`).
- **The goal changes only with your approval.** The agent can propose a new one. The page you approve is checked again against that goal, so its summary cannot differ from what is accepted. The page compares it with the goal as you approved it, which the run keeps itself, so an edit of the goal's file shows as a change. A goal change accepts no protected file that changed, unless the new goal stops naming it, which the page says.
- **A changed protected file is committed only after you answer for it.** The code review holds your approval until you do. `exec` finds the change itself, by the file's content, so the agent cannot leave it out of the cards. When you ask for the file to be put back, the agent's mark that it did so is not enough: the file itself must be back. Your answer covers the content you saw, and nothing the agent changes after it. A protected file that git ignores is in no review, so a change to it pauses the run.
- **A run's page is one long-lived address.** It binds like a review does, to this machine or your private network, and needs its own token, kept in a private file in the run's folder. A request that changes something, or opens a socket, must also come from the page's own origin. The timeline's live updates come over that socket, so it needs the same token and the same origin. The page serves its own client under `/_run/`, so a review behind it keeps its own scripts. Each review behind it is reached under its own path, so a tab left on an earlier step is refused rather than passed to the current one.
- **Some pushes have no review.** A small change with no risk is pushed once its checks pass, and you are asked before the merge. A large change with no decision marked high is pushed the same way, and you review it before the merge. A fix that only answers a bot or a failed check is pushed too. Any account GitHub marks as a bot counts. Its text reaches an agent that can edit and commit, so a bot that quotes a stranger's words carries them in. The goal's commands and protected files bound what is pushed, and CI and hook files are always reviewed. A weakened test can still be pushed. For a small change, handcar asks before the merge when a fix skips a test, removes an assertion or a test file, or changes a lock file or what a check runs. The push is never forced, goes only to the address you approved, and is announced. The merge page shows every such commit before you approve the merge, and the merge question of a small change lists them. After "ask me nothing", there is a question only when the change is risky, over the limits, not checked, or has something left on the pull request. `--no-watch` turns the whole loop off.
- **A run can read the repositories beside yours.** While planning, the agent reads the workspace, which is the folder you run in or the one holding your repository. It changes only the repositories the plan lists, after you approve that list. A small change is made in one repository, with no list to approve. Run from a narrow folder if others there are private from the agent.
- **`handcar exec` runs commands from the goal.** Each "Done when" line that opens with a command in backticks is run on your machine, with your environment, after each round of work. The goal is drafted by the agent, possibly from an issue someone else wrote. The commands are shown on the goal when you review it, and picking **Ask me again** there lets you answer **Run nothing**, which stops them from running. Nobody approves the goal of a small change, so its commands are limited. handcar runs one only if you let it run in this repository before, or if the repository's own files hold it at the base commit. Those files are the Makefile, the CI workflows, and CLAUDE.md, AGENTS.md and README.md. It must also have the form of a check, such as `go test` or `make test`, and join no other command. A variable set before the command, such as `CGO_ENABLED=1`, must stand there in the files too. Only `GOWORK` and `CGO_ENABLED` can go before any command, with a value the files hold. That form does not prove what a script does, and the change can alter it: the check runs the changed version. handcar asks you about such a small change before the push, or before the merge when a later fix makes it. It asks when the change alters one of these: the Makefile, the scripts in `package.json`, `pyproject.toml`, a file that the check names, the settings of a common test runner or linter, or a lock file. It finds a named file by reading the command, the Makefile and `package.json`, and can miss one. It does not follow a script to the other files it runs, and it does not ask when only a test changes that no check names.
- **A previewed HTML file can read its files key.** The preview's own scripts can read the key from the page's `<base>` and send it elsewhere. With it, anyone who can reach the server's port can read the repo files handcar would serve (allowlisted types, no dot files) until the server stops. The key doesn't reach the review page, its actions or its socket.
- **Updates are checked, not signed.** The checksum guards against a corrupt download, not against a compromised release or GitHub account. Updates are off by default.
- **Site commands you trusted run as you.** Once you tap Run, the repo's `external.run` commands start with your environment on every review of that repo, until their text changes. The trust covers the text only: a command that runs the repo's own code, such as `go run ./cmd/site` or `npm run dev`, runs whatever that code is on the branch you review later. Read them before you trust them, and decline on a branch you don't trust. A command that starts a daemon outside its process group keeps running after the review.
- **`--external` forwards everything to its target.** That includes `Authorization` headers and the target's cookies, to any http or https host you name. It also strips the target's framing and CSP headers so the page can render inside the review. Point it only at a site you would open yourself.
- **Learnings can reach your skills without a click.** With "Accept automatically" on (the default), what the background learner proposes for a learning job is accepted at once and installed in every agent's `learned-*` skills. The learner reads review stores, which also hold text agents wrote, so a misleading record can become an instruction. Only a job's learnings skip the click, and only from the stores the job names; imported learnings always wait. The notice that announces them has Undo, and turning the option off makes each one wait for you.
- **handcar never answers a permission for you.** The page says that the agent waits, not for what, and has no button for it. Claude Code runs the four `--waiting-hook` entries as async hooks, and it ignores what an async hook returns. The Stop hook also reports a turn that ended. It is not async, but it can only send the agent back to the review.
- **The hooks run whatever `handcar` is first on your `PATH`.** Claude Code runs them after every Write or Edit, at each prompt and at the end of each turn, in every project. Something that can put a `handcar` ahead of yours on `PATH` already runs as you.
- **Command checks run with your environment** on every file they check. Only rules you or handcar wrote can run one.
- **A LAN address is never bound by default.** A LAN is private but shared: everyone on an office or a cafe network reaches the same address. The connection is plain HTTP, so someone who can read that network's traffic can read the launch token. When your SSH session came in over a LAN, handcar stays on `127.0.0.1` and the warning names the address. You can bind it with `--host`, or keep `127.0.0.1` and forward the port over SSH:

  ```sh
  handcar --port 4799
  ssh -L 4799:127.0.0.1:4799 you@remote-box   # on your own machine, then open http://127.0.0.1:4799
  ```
- **There is no TLS.** A VPN encrypts the connection itself. On a LAN, or anywhere else, it is plain HTTP, and the cookie has no `Secure` flag. `--host 0.0.0.0` puts the review on every network the machine is on.
- **Older versions are exposed.** Before v0.29.0, any web page could run a review action over HTTP, because only the WebSocket checked the origin. Before v0.29.1, a link inside the repo with an allowed name could serve a file that would otherwise be refused. Upgrade to v0.29.1 or later.
