# See what the agent is doing, from the page

Done: all steps, the check with real sessions and the full suites. Next: the pull request.

Issues: #346, and one part of #347: slow commands run in the background. Several agents at once are not in this plan.

## What is wrong today

When the agent asks you something in its chat, the handcar page still says that the agent works. You wait on the page while the agent waits for you.

During long work, a comment says "queued" until the final reply. You cannot tell slow work from stopped work.

## What you will see

![A notice: the agent waits for you, answer in its chat](mockups/agent-visible/waiting.png)

![A comment with the newest progress note](mockups/agent-visible/progress.png)

![A finished comment: the reply, with the notes folded under it](mockups/agent-visible/finished.png)

## Decisions

1. When something in the chat blocks the agent, the page shows one notice: "The agent waits for you. Answer in its chat."
2. handcar answers nothing in the chat, and it does not show or store what the agent asked.
3. The page of a `handcar exec` run shows the same notice, because no review is open while the agent builds.
4. The notice goes away by itself when you answer in the chat.
5. The agent sends short notes while it works on a comment. The page shows the newest one, and folds them away when the final reply comes.
6. A note is not a reply, and it changes no count.
7. The instructions tell the agent to run slow commands in the background, but only those that edit no file. You can type in a file while a background command runs.

These block the agent, and each one shows the notice:

- a permission
- a question with options
- a plan that waits for your approval
- a form from a connected tool (an MCP server)
- a turn that ended, for example with a question in plain text

A question with options already gets a card on an open review. That stays as it is.

```mermaid
flowchart TD
  A[Something blocks the agent] --> C[It waits in the chat]
  A --> H[handcar is told]
  H --> P[Notice on the page]
  C -->|you answer here| G[The notice goes away]
```

## How you will know it works

- A browser test blocks the agent in each of these ways. The page shows the notice.
- The test then answers in the chat. The notice goes away within three seconds.
- I repeat both with a real Claude Code session before the pull request.

## Risks

- Only Claude Code reports that it waits. With another agent, you see only the notes.
- handcar cannot tell a question in plain text from a finished turn. The notice shows for both, because in both the agent does nothing until you write.
- After Esc or No, the notice goes, although the agent then waits for your next message. Claude Code tells handcar nothing at that moment.
- On Windows, the notice for a command that a sub-agent asked for, or that another hook changed, stays until that command ends.
- Nothing forces the agent to send notes, or to keep file edits out of the background. Its instructions ask for both.

## For the agent

### Evidence, from real sessions of Claude Code 2.1.357 and 2.1.358

| Moment | What was seen |
|---|---|
| A permission, `AskUserQuestion` or `ExitPlanMode` opens | `PermissionRequest` fires within 0.1 s for all three. `Notification` (`permission_prompt`) comes 6 s later |
| The hook has `"async": true` | it runs while the prompt is open, and the prompt works as before. The hook reference says that an async hook cannot block or control anything |
| Yes in the chat | the transcript gets a `call-started` line with the call's id at once, for every tool |
| No or Esc in the chat | an async hook gets no signal. The transcript gets a rejected `tool_result` at once. The line of the call itself can come only then. `Stop` does not fire |
| A sub-agent asks | the input has `agent_id`. The call is in `<session>/subagents/agent-<id>.jsonl`, which gets no `call-started` line |
| Another hook changes the command | the prompt shows the changed one. The transcript keeps the first one, and ties the two only when the command ends. The shell runs the changed one at once |
| A form opens, and is answered | `Elicitation`, then `ElicitationResult`, at once |
| The turn ends with a question in plain text | `Stop` fires. It carries `background_tasks` and `session_crons` |
| Auto mode allows the call | `PermissionRequest` does not fire |

Each kind was then answered in a real session with the built hook. The notice went within 1.4 s, also while the allowed command still ran.

Two facts changed the design:

- Hooks and commands carry `CLAUDE_CODE_SESSION_ID`. The review and the run record it, so another session in the same folder causes no notice.
- The review's server is a background task, and so is the learner. Neither wakes the agent, so the Stop hook does not count them.

### Contract

```
<store>/waiting/<kind>-<session>.json  mode 0600. kind: prompt, subagent, form or turn
  {"at","pid"}                         pid: the process the wait ends with. No tool name, no question, no path

handcar check --waiting-hook           async, for PermissionRequest, Elicitation, ElicitationResult, UserPromptSubmit
handcar check --stop-hook              as today, and it writes the file when it lets the turn end

<store>/progress.jsonl                 appended by the CLI
  {"target_id","body","at"}
handcar status --out <store> --for <comment-id> "Updating the callers. The tests are left."
```

| Event | What the hook does |
|---|---|
| `PermissionRequest` | writes the file, waits for the answer, removes the file. It covers a permission, a question with options and a plan |
| `Elicitation` | writes the file |
| `Stop`, with no background task and no scheduled wake-up | writes the file |
| `ElicitationResult`, `UserPromptSubmit` | removes the file. The prompt of a sub-agent stays, because a background task that ends also fires `UserPromptSubmit` |

`HANDCAR_WAITS=off` turns the notice off.

### Files

- `waiting_hook.go` new: find the review or the run of `cwd` as `ask_hook.go` does (`reviewFor`, `buildingRunFor`), then do what the table says.
- `stop_hook.go`: write the file when the turn ends.
- `check_cmd.go`, `usage.go`: the flag.
- `internal/skills/claudehook.go`: one `hookSpec` for each of the four events, `Always`, with a new `Async` field. `PermissionRequest` has a timeout of one day. The others keep 30 s.
- `internal/review/agentwaits.go` new: read the files, and drop one whose process is gone. An attached `handcar watch` hides the notice of a turn that ended, not of an open prompt. The run page uses it too.
- `internal/review/controller_status.go`: the wait joins `AgentPresence`, so the watcher pushes a change once.
- `internal/review/state_queue.go`: phase `waiting`, before `paused` and `watching`.
- `docs/security.md`: handcar sees that the agent waits, not for what, and never answers.
- `internal/review/progress.go` new, `status_cmd.go`: notes for a comment. `--for` checks the id as `reply` does.
- `internal/review/thread.go` stays as it is: a note never enters a thread, so `threadActionable` cannot count it.
- `templates/banners.tmpl`, `templates/partials.tmpl`, `templates/external.tmpl`, `internal/assets/handcar.css`: the notice, the line, the fold.
- `internal/runpage/runpage.go`, `page.html`, `internal/execrun/status.go`: the notice on the run page.
- `store.go`: clear `waiting/` at launch.
- `skill/SKILL.md`, `skill/clients/body.md`, `plugin/`, `docs/cli.md`.

### Steps

1. The hook, its file and each event in the table.
2. The notice on the review.
3. The notice on the run page.
4. The notes: command, line, fold.
5. The agent's instructions and the docs. A note goes out at each step of a long fix. A background command edits no file, because the editor unlocks when `watch` runs again.
6. The check with a real session, then the full suites.

### Guards

| Promise | What enforces it |
|---|---|
| handcar never answers a prompt | the hook is async, so Claude Code ignores what it returns. Test: the installed entry has `"async": true`, and the hook prints nothing |
| What the agent asked stays private | the file has a time and a process number. Test: a command with a marker text, then search the store and the page for it |
| A dead session leaves no notice | the reader checks the process. The folder is cleared at launch |
| Nothing is approved in the middle of a batch | an open prompt does not unlock the next-step button. Test in `TestAgentPhase_Waiting` |
| The notice does not show while the agent works by itself | `Stop` with a background task or a scheduled wake-up writes no file. Test for each |
| Notes are sent, and a background command edits no file | the agent only. This is a known gap |

### Acceptance

- `/simplify` on the diff.
- `go test ./...` with `TestWaitingHook_*`, `TestStopHook_*`, `TestProgress_*`, `TestClaudeHook_*`.
- `make e2e` with `TestE2E_WaitingNotice`, `TestE2E_RunPageWaitingNotice`, `TestE2E_ProgressNotes`, each at phone and desktop width.
- `make tmpl-check`, with the goldens regenerated and read.
- A real session: each way to block the agent, answered with yes, no and Esc. The notice goes away each time.

### Constraints

- No custom JavaScript.
- With no review and no run of the session, the hook ends at once and prints nothing.
- An older handcar rejects the flag with exit 1, and the prompt works as before.
- The transcript format is not documented. If a version changes it, the notice stays until your next message or until the session ends.

### Appendix: rejected alternatives

- **1.** The `Notification` hook. It comes 6 s late, and 60 s after a turn ends.
- **1.** A different text for each kind. You must go to the chat in each case, and the chat shows what it is.
- **1.** Show a plain-text question only when the text has a question mark. A guess would hide a real question.
- **2.** Allow and Deny on the page, with or without a setting. The agent holds the review link, so it could answer its own prompt. You decided that handcar stays out of permissions.
- **2.** The command on the page, with no buttons. A command can hold a secret, and a guest can see the page.
- **4.** Clear the notice when the tool finishes. A long command that you allowed keeps saying "waits".
- **4.** Look only for the call's result. An allowed command writes it when it ends, so the notice would stay for the whole test run.
- **5.** A list of notes that stays open. It pushes the code away on a phone.
- **6.** Notes as replies (`handcar reply --progress`). A reply hands the turn to the reviewer and settles the comment.
- **7.** Several subagents that edit at once. Two of them can edit the same lines.
