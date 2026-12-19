# handcar exec: fewer stops, and only the questions that matter

State: `Done: this plan's review, and Phases 1 to 3 on feat/exec-flow (#356, #372, #340 fixed; a Stop hook for #348; levels and the "Decided for you" card; kept settings, plan choices, the scope question), Phase 4 (the run goes on to one review before the merge: 1 to 4, 7, 17 to 20, 22; the pace: 32 to 39), and Phase 5 (the answer view, the summary, the scroll to the next question: 23 to 25). Phase 6 is built (the status line and the plan's progress: 26, 27), with the fixes for #374, #375 and #376 and the run across several repositories (40 to 43). The full browser suite ran on the final code. Next: the pull request, when the reviewer says to push.`

A run stops for the reviewer too often and asks too much, so the reviewer clicks through and misses the questions that matter. This plan gives every question a level, shows only the high ones, lets the run go on by itself until the pull request is ready to merge, and fixes the bugs that strand a run. It covers #354, #356, #358, #360, #361, #362, #364, #365, #372, #340 and #348.

## What the audit found

Six runs from 14 to 18 December, read from their stores in `~/.config/handcar/runs`:

| | Count |
|---|---|
| Questions and cards put to the reviewer | 286 |
| Answered with the first or recommended option | 246 of 276 |
| Time a run waited on the reviewer, against time the agent worked | 161 h against 12 h |
| Stops in run r-e1a8 for one change | 15 |

- In r-e1a8 the reviewer answered 25 questions in 4 minutes, all with the recommended option. Design questions sat among housekeeping ones, such as "A session has one saved copy of each field. Is this right?" beside "May the tag have spaces?".
- The questions matter sometimes: in r-90c7 the reviewer overruled 8 of 23, all on behaviour, API or scope.
- Each decision is asked twice: the agent asks it, and handcar adds a "The agent decided" card for the same line.
- "Try the change in a dev stack?" got "No stack" 7 times out of 8. "Update the issue?" is asked three times per run.

The prompts cause this. `prompts/build.md` says "Do not judge for the reviewer that one of them is fine to ship", and `prompts/code-review.md` says to ask each decision.

## A run before and after

Today r-e1a8 stopped 15 times. With this plan the same run stops three times: the goal and plan, one high question, and the merge.

```mermaid
flowchart LR
  G[Goal and plan review] --> B[Build and checks]
  B --> H{High question?}
  H -->|yes| Q[Stop: one question]
  Q --> B
  H -->|no| P[Push a draft pull request]
  P --> W[Wait for CI and bots to finish]
  W --> F{Something to fix?}
  F -->|yes| X[Fix round, checks pass]
  X --> H
  F -->|no| M[Stop: one review before the merge]
  M --> D[Merged]
```

## Decisions for you

These four change what a run does without asking. Each is asked as a question on this plan's review page.

1. A run pushes a draft pull request without a review, and the one review is before the merge. `--review before-push` keeps today's review before the first push.
2. Only a high question stops a run. For a medium or low one, the agent takes its recommended option and lists it for you.
3. A fix round for a person's comment on the pull request is pushed without a stop, like a bot's today, when the checks pass and no high card comes up.
4. handcar sets the lowest level a card can have, from the diff. The agent can raise a level and cannot lower it.

Two more were asked during the build, after an audit of a run across three repositories (about 15 approvals, and the same dependency question twice):

5. A run across several repositories has one review of all of them, before the first merge (40 to 42).
6. A check that fails because an earlier repository is not released yet is not asked about: the run waits for the release (43).

## Decisions

### Levels

5. Every question set and brief card has a level: `high`, `medium` or `low`. The rules are in the contract below.
6. A high card holds every approval and every push, as a high brief card holds the code review today.
7. `--ask high|medium|all` sets which levels stop a run. The default is `high`. The answer is kept per repository.
8. On a review page, the reviewer can mark a digest entry "You should have asked". The learning loop reads it, so the agent's levels improve.

### One digest, asked once

9. One "Decided for you" card per review page lists every medium and low decision and finding. "Fine as is" settles all of them.
10. The reviewer can reverse any entry of the digest until the merge: pull it out, and pick the option the agent did not build, or type another. See "Reversing a decision" below.
11. handcar makes the only card for a decision, from the decisions file. The agent no longer runs `handcar ask` for each one.
12. A card's id no longer holds its line number, so a card that moved keeps its answer.
13. A settled card comes back only when the lines under it changed. It then says what changed since the answer.
14. Each review page says how many cards are new since the last round. The "decided for you" card says what was decided in at most 50 words, the new ones first, never a count.
15. The checks, stack and ticket answers are kept per repository after the first run. Later runs show them as one line with a Change link.
16. The plan draft lists the choices the agent expects to meet, each with a level and a recommended option. The reviewer answers them with the plan.

### Fewer stops

17. The code review and the last review are one page: the change, the pull request text, the commit messages and the quiz.
18. After a push, the run waits until CI and the bots are quiet, then fixes everything in one round.
19. A stop is skipped when the tree and the card answers equal the ones the reviewer last approved. The timeline says so.
20. A merge and a release always wait for the reviewer. A release of another repository during a run is a high question.
21. When the work leaves the plan's files, the run asks once, as a high question: continue here, or split the rest into a follow-up.
22. The merge page lists everything pushed since the reviewer's last approval, with the digest.

### Pace

32. The reviewer can change what stops the run at any time, on the run page and on every review page: "Ask me: only what matters, design choices too, or everything". This is `--ask`, and it takes effect from the next question.
33. handcar reads the reviewer's own answers to sense the pace. Eight recommended answers in a row, each within 15 seconds, means fast: handcar offers to ask less.
34. Two reversed decisions in a run, or one "You should have asked", means slow: the run asks medium questions too until it ends, and says so.
35. Words in the task such as "keep it small" or "step by step" make the agent propose a setting in the settings card of the goal and plan page.
36. handcar asks more on its own and asks less only when the reviewer says yes. A choice the reviewer made is kept per repository; a slow-down handcar made lasts for the run.
37. handcar senses a run slowing down: a fourth stop, or the run has waited on the reviewer for longer than the agent has worked, and for more than an hour.
38. It then asks once per run what should count as high: the kinds of question, each with how often it stopped this run and how the reviewer answered. An unticked kind becomes medium.
39. The answer is kept per repository as the reviewer's high list, shown in the settings card. handcar's own findings stay high whatever is ticked.

### Several repositories

40. A run across several repositories pushes each one as a draft pull request with no review, and its rounds too. A high card, unchecked work or a reply still opens the code review first.
41. One review of every open repository comes before the first merge. Approving it approves each repository's merge, for the tree it showed.
42. A later merge has no page of its own while its pull request holds that tree. A push after the review brings the review back with what is new. A merge with a question of its own (a release, the ticket) keeps its page.
43. A check that fails on a later repository after an earlier one merged is not asked about. The run waits for a tag on the merged repository's remote that holds the change, then the agent requires that release.

### Answering

23. A review page has an answer view: one question on screen with its lines, the recommended option picked, high questions first.
24. "Accept the remaining recommendations" settles the rest. A summary shows every answer before anything is sent to the agent.
25. After an answer the page scrolls to the next open card. Esc pauses that, and a toolbar control shows it and turns it back on.

### The run page

26. A status line says who the run waits on (you, the agent, CI, a bot), the round, and how long the wait has lasted.
27. The run page shows how many steps of the plan's progress tracker are ticked.

### Bugs

28. A "Change it" answer on a card the agent marked done after that answer no longer sends the work back (#356).
29. While quiz questions are open, the approve button says how many are left and does not approve (#372).
30. The still-open dialog lists each open item with its file and line, and a tap opens it. A question on an HTML file shows at the head of the preview (#340).
31. A reviewer's reply on a thread marked done reaches `handcar watch` without a nudge (#348).
44. A base merge resolved to the branch's own files is still reviewed, committed and pushed (#374). The review shows it against the merge git makes.
45. `handcar exec <subcommand> --help` prints help and starts no run. A subcommand with no run id is an error (#375).
46. A quiz question on a line outside every rendered Markdown block shows with the block before it, so the approve button can be reached (#376).

## What the reviewer sees

The mockups are phone screens, drawn from `mockups/exec-flow/mockups.html` with run r-e1a8's own decisions.

### The decisions view

A review page leads with the cards that need a decision. Everything else is one "Decided for you" card.

![The decisions view: one high card, then the Decided for you card](mockups/exec-flow/decisions.png)

**Look through them** opens the whole list, grouped, with what the agent did not build under each entry.

![The Decided for you list, opened](mockups/exec-flow/digest-open.png)

### Reversing a decision

**Pull out** gives the entry a card of its own with both options and the cost to redo it.

![An entry pulled out of the list, with the built option and the other one](mockups/exec-flow/reverse.png)

- Picking the option that was built settles the entry. Nothing is redone.
- Picking another option sends the work back when the review is sent. The agent gets that answer first in its next task, rebuilds, and the checks run again.
- The next page shows only what the redo changed. The entry reads "Changed at your word", and every other answer stands (13, 19).
- A reversal after the merge is a new run: the merge page says this is the last place to reverse.

### Going faster or slower

handcar offers to ask less when the answers show it, and anyone can set it by hand.

![The offer to ask less, the Ask me setting, and the note after two reversals](mockups/exec-flow/pace.png)

### When a run slows down

handcar asks what should count as high, with the run's own numbers beside each kind.

![The question asked when a run slows down: which kinds of question should stop a run](mockups/exec-flow/slow.png)

### Answering one at a time

The answer view shows one question with its lines, high questions first.

![The answer view: question 1 of 3 with its lines and options](mockups/exec-flow/answer.png)

### The goal and plan page

Kept settings are one card, and the choices the agent expects are asked with the plan.

![The goal and plan page with kept settings and two expected choices](mockups/exec-flow/plan-page.png)

### The run page

The status line says who the run waits on. The timeline says why a stop was skipped.

![The run page while the run waits on CI and bots](mockups/exec-flow/run-page.png)

### The review before the merge

It lists what was pushed since the last approval, the digest of every round, and the pull request text.

![The review before the merge](mockups/exec-flow/merge-page.png)

While quiz questions are open, the button says so, and the still-open dialog lists each item.

![The merge button while the quiz is open, and the still-open dialog](mockups/exec-flow/quiz-gate.png)

### What the agent and the user type

What the agent writes in the decisions file, and what a user types:

```
- [high] One saved copy per session; not a copy per tab (about 1 hour to redo). docs/content/guides/sessions.md:154
- [low] Tag accepts spaces and any order; not only persist,sync. livetemplate/state.go:366
```

```sh
handcar exec "add persist,sync"                 # stops at the plan, a high question, the merge
handcar exec --ask all "add persist,sync"       # asks everything, as today
handcar exec --review before-push "add persist,sync"
```

## Guards

| Promise | What enforces it |
|---|---|
| A high card unanswered holds the push and the merge | `briefAfterApproval` in `internal/execrun/brief.go`, called before every push; `TestBrief_HighHoldsPush` |
| The agent cannot lower a level | `briefCards` takes the higher of the rule's level and the agent's; `TestBrief_AgentCannotLower` |
| CI, hook and locked files stop before a push | `botRule` and `guardedPaths` in `internal/execrun/watch.go`, now run for every round; `TestWatch_GuardedPathStops` |
| Nothing merges or releases without the reviewer | the merge stage is unchanged; `TestE2E_ExecWatch` |
| handcar never asks less on its own | only the reviewer's answer to the offer lowers `ask`; `TestExec_PaceNeverLowersItself` |
| Every decision is shown before the merge | the merge page carries the digest of all rounds; `TestE2E_ExecMergeDigest` |
| A change a user sees is labelled high | the agent. See Known gaps |

## Files

- `internal/review/question.go`: `Level` on `QuestionSet`; `ValidateQuestionSet` accepts the three values.
- `internal/review/state_queue.go`: `NextStepHold` counts open quiz items at a last review (29) and lists open items (30).
- `internal/review/state_question.go`, `templates/partials.tmpl` (`questionCard`), `templates/runheader.tmpl` (`nextStepDialog`): the digest card, the answer view, the listed dialog.
- `internal/review/controller_question.go`: pull one out, accept the remaining, "You should have asked", re-answer a done card (28).
- `internal/execrun/brief.go`: levels, the digest, ids without the line (12), settled cards (13), the done mark (28).
- `internal/execrun/ship.go`, `multi.go`, `sendround.go`, `quiz.go`: one review page (17), the push without a review (1).
- `internal/execrun/watch.go`, `basemerge.go`: rounds without a stop (3), the quiet wait (18), the skipped stop (19), the merge page's list (22).
- `internal/execrun/actions.go`, `stack.go`, `tracker.go`, `prstyle.go`: kept answers (15) in the library's `exec-repos.json`.
- `internal/execrun/build.go`: the scope question (21).
- `internal/execrun/prompts/build.md`, `code-review.md`, `fix.md`, `plan-draft.md`: the levels, no `handcar ask` per decision, the expected choices (16).
- `internal/execrun/run.go`, `timeline.go`, `internal/runpage/runpage.go`, `internal/runpage/page.html`: the status line and the plan's progress.
- `exec_cmd.go`: `--ask`, `--review`.
- `internal/assets/handcar.css`, `skill/SKILL.md`, `skill/clients/body.md`, `docs/cli.md`, `docs/usage.md`.

## Assumptions to verify before building

- The work review's store keeps its answers between rounds, so a card with a stable id shows as settled. The code map says so; no test pins it.
- A person's comment on a pull request can be told from a bot's on every host adapter (`newItems` in `watch.go`).
- The livetemplate client can scroll to a card the server names, with no custom JavaScript. If not, the primitive goes into livetemplate first.
- The cause of #348 is unknown. Phase 1's audit reads the events file and the agent's cursor of a failing session before any fix.
- `plans/PLAN-exec-m4.md` forbids a "Skip the low ones" button and `PLAN-exec-learnings.md` says a decision the reviewer has not seen is made for them. Decision 2 replaces both, and those plans get a line saying so.

## Phases

Each phase is one pull request, and a run is better after each.

### Phase 1: the bugs that strand a run (28 to 31)

- Audit: reproduce each of #356, #372, #340 and #348 in a browser test that fails.
- Implementation: the four fixes.
- Acceptance:
  - [x] `/simplify` ✅ (four review agents; the dialog's count and its list now read the same lists)
  - [x] `TestBrief_DoneCardDoesNotSendBack` passes (`go test ./internal/execrun/`) ✅
  - [x] `TestE2E_QuizHoldsApprove` ✅: a phone's bar reads "Quiz: 4 left", the ⋯ menu "4 quiz questions left", and the review stays open
  - [x] `TestE2E_StillOpenListsItems` ✅: the dialog lists a question on an HTML file, and a tap shows its card
  - [x] `TestE2E_ReplyOnDoneThread` ✅: the reply is in `handcar watch`'s next snapshot
  - [x] The full browser suite on the final code ✅ (`go test -tags browser ./...`, 1,733 s)
- Learn:
  - #355 had already fixed most of #356: an answer that sent the work back is asked again under a new id. What was left is a "Change it" the agent handles during the review.
  - The reviewer chose a Claude Code Stop hook for #348 (`handcar check --stop-hook`, `stop_hook.go`): it holds the turn once while a review hands the agent work and no watch waits. `TestE2E_StopHookHoldsTheTurn` ✅ covers it. `HANDCAR_STOP=allow` turns it off.
  - The commit's security review found two ways an agent could pass a gate by itself. A done mark now settles a "Change it" answer only when it is later than the answer (`HandledSince`), and the timeline records it. Withdrawing a quiz question no longer clears a wrong answer, and a quiz with every question withdrawn counts as no quiz (`TestQuiz_WithdrawnDoesNotPass`).
  - #348 did not reproduce in handcar. A reply on a done comment, a done and resolved comment, and a done question set each reach a blocked `handcar watch`. The stores of six runs show the agent answering such replies within 20 seconds. The reply is lost when the agent's turn has ended and nothing watches.
  - On an HTML file, a question shows under the preview block that holds its line. Only a line in no block (the head, a script) had no place; it now shows at the file head, and a quiz question does too.
  - The page and `exec next` count open quiz questions with different code. They agree on withdrawn questions now, and can still differ when two quizzes cover one file.

### Phase 2: levels and the digest (5, 6, 8 to 14)

- Audit: count the cards of r-e1a8's store by the new rules; expect 1 to 4 high. Counted: 31 decisions, 3 or 4 of them high.
- Implementation: the level field, the rules, the digest card, stable ids, settled cards, the prompts.
- Acceptance:
  - [x] `/simplify` ✅: one level field instead of two, one reader of `should-have-asked.jsonl` (`library.AskedMarks`), one jump to a question's card (`jumpToQuestionSet`)
  - [x] `TestBrief_Levels` ✅ covers every row of the contract's table
  - [x] `TestBrief_AgentCannotLower`, `TestBrief_MovedCardKeepsAnswer`, `TestBrief_ChangedLinesAskAgain` ✅, and `TestBrief_ReversedEntryGoesBackOnce`
  - [x] `TestE2E_ExecDigest` ✅: 20 decisions show as one digest card and 12 skipped tests as one high card; Fine as is settles them; a pulled-out entry gets its own card
  - [x] `TestE2E_ExecReverseDecision` ✅: picking the option that was not built sends the work back once, with the answer first in the next task, and the other answers stand
  - [x] The template signature is regenerated; the render goldens did not change (`TestTemplate.*Golden` ✅)
  - [x] The full browser suite on the final code ✅ (`go test -tags browser ./...`, 1,790 s)
- Learn:
  - Twelve skipped tests are one high card ("12 places."), not entries of the digest. A skipped test is high by the contract, so it must hold the approval. Findings of one rule share a card.
  - "The next page shows only the redone lines" is not built: no view of one round's changes exists. The card of a redone line says what the line was. Owned by Phase 4's review before the merge.
  - A new medium entry that appears during a review still opens a new digest in that review. It stops doing so when the digest moves to the review before the merge (Phase 4).
  - A card's id is made from its line's text, not its number, and a second card with the same text takes a count. `run.json` keeps what each card's line said, so a changed line can say what it was.
  - The agent no longer asks each decision with `handcar ask`: handcar reads the decisions file and makes the cards. One older test relied on a decision with no level becoming a card of its own; it now marks its decisions high.
  - `/simplify` left three things. The digest is still one of the run's cards, so loops over cards skip it by its rule. An older digest is closed by the shape of its id. Each entry's answer is read with one load of the store. Each is a larger change than this phase.

### Phase 3: ask once (15, 16, 21)

- Audit: list every question on the goal and plan page and where its answer is kept today. Found: the pull request style, the way to send, the git host, the release and the ticket's states were already kept. Only the checks, the dev stack and the ticket's Send or Skip were asked on every run.
- Implementation: kept answers, the settings line, the expected choices, the scope question.
- Acceptance:
  - [x] `/simplify` ✅: one writer for a tracker's kept answers (`updateTicket`), one card build (`cardsFor`), the plan's parts read by `planSection`, one fewer run field
  - [x] `TestE2E_ExecSecondRunAsksNoSettings` ✅: a second run on the same repository shows the settings card and no checks or stack card; `TestKept_SecondRunAsksNoSettings`, `TestKept_TicketSendSurvivesTheStates` ✅ cover the ticket and Ask me again
  - [x] `TestBuild_LeavesPlanFilesAsksOnce` ✅
  - [x] `TestE2E_ExecExpectedChoices` ✅: an answer given with the plan is not asked again at the review; `TestBuild_PlanChoicesAskedOnce` ✅
  - [x] The full browser suite on the final code ✅ (`go test -tags browser ./...`, 1,805 s)
- Learn:
  - A kept "Run them" covers only the commands the reviewer answered it for. A goal with a command they have not let run is asked about, also when the goal is edited on the page (`TestKept_GoalEditedOnThePageAsks`).
  - The kept answers are one card, not one line: a card is what the page has for a thing the reviewer can answer. Left alone, the answers stand. "Ask me again" forgets them and the page opens again.
  - A goal edited on the page so that it names other commands used to stop the run until someone ran `resume`. On the goal and plan page the review now opens again by itself.
  - The agent marks a decision that carries out a plan choice with `[choice N]`. The mark settles nothing: the list shows the plan's question and the reviewer's answer beside what the agent says it built. A second mark for one choice, a mark for a choice left open, and a mark for none are asked (`TestBuild_PlanChoicesAskedOnce`).
  - The kept answers a run uses are the ones its page showed: the card's id holds them, and answers changed since open the page again (`TestKept_ChangedWhileThePageWasOpen`).
  - The scope card is made when more than a fifth of the changed lines, and at least ten, are outside the plan's files. Ten is new: a fifth of a five-line change is one line. A binary file outside the plan always makes it. The paths come from the plan as approved, kept in `run.json`, since the agent can write the plan's file.
  - "A new repository" (the appendix's other trigger for 21) needs no rule: only the repositories the plan lists get a worktree, and the build task already says to pause for another.
  - The review of the Phase 2 commit found four gaps in how cards gate an approval. All four are closed in c7d592fa: a high decision that names no file, a placeless decision added during a review, an alternative that read as "Fine as is", and the same words in another function.
  - `/simplify` found that the first run on a tracker lost its kept Send: the states were saved over it.
  - The first full browser run failed on two tests the targeted run had passed. One read `exec-repos.json` as text only. The other tapped while the page still moved to phone width; it had passed only because a screenshot waited for the layout.
  - Left for later: the kept-answers branches in `approvePlanAndGoal` (five places), and the four `git diff` calls of one card build.

### Phase 4: the run goes on by itself (1 to 4, 7, 17 to 20, 22, 32 to 39)

- Audit: replay r-e1a8's timeline against the new rules and write down each stop that stays and why.
- Implementation: one review page, the push without a review, rounds without a stop, the quiet wait, skipped stops, `--ask` and `--review`.
- Acceptance:
  - [x] `/simplify` ✅ (four reviewers on the phase's code; fixes below under Learn; `go test ./internal/...` and the exec browser tests pass after them)
  - [x] `TestE2E_ExecStopsThreeTimes`: a run with one high question, a bot's round and a person's round stops at the goal, the question and the review before the merge ✅ (`go test -tags browser ./e2e/ -run TestE2E_ExecStopsThreeTimes`)
  - [x] `TestWatch_GuardedPathStops`, `TestBrief_HighHoldsPush` ✅ (`go test ./internal/execrun/`)
  - [x] `TestE2E_ExecReviewBeforePush`: `--review before-push` stops before the first push ✅
  - [x] `TestE2E_ExecMergeDigest`: the merge page lists both unreviewed pushes and the decisions made without the reviewer, within 390 px ✅
  - [x] `TestWatch_UnchangedStopIsSkipped`, with the timeline note ✅
  - [x] `TestWatch_WaitsUntilQuiet`, `TestWatch_QuietWaitEnds`: one round once the checks finished and two reads agree, 30 minutes at most ✅
  - [x] `TestE2E_PaceOffer`: eight quick recommended answers show the offer once; Yes changes `ask` and is kept for the repository ✅ (`go test -tags browser ./e2e/ -run 'TestE2E_PaceOffer$'`)
  - [x] `TestE2E_SlowRunAsksHighKinds`: a fourth stop shows the question once; an unticked kind's next question goes to the digest; a skipped test still stops the run ✅
  - [x] `TestExec_ReversalsRaiseAsk`: two reversals make the next medium decision a card, for this run only ✅ (`go test ./internal/execrun/ -run 'Pace|Reversals|AMark'`)
  - [x] `TestE2E_RunPageAskMe`, `TestRunPage_AskMe`: the run's page sets what stops the run with one tap at 390 px, and the run takes it up at its next step ✅
- Learn:
  - The review before the merge needed no new page. It is the code review opened at the merge stage: the diff since the last approval, a "To be merged" card and the quiz. The merge page of a run that pushed nothing unseen is unchanged.
  - A run that goes on rests on the checks, so work no command checks is never pushed unseen: the code review opens.
  - An answered high card had to be recorded as settled. Without that, every later round stopped for the same card.
  - The helper that waits for the run page after an approval polled in the page being left, and failed about once in five runs under load. It now starts the poll again in the new page.
  - Answered cards used up a review's six places, so a later round's decisions were folded into a list. An answered card now takes no place (`TestBrief_AnsweredCardsTakeNoPlace`).
  - One store serves every review of a run. An answer about the pace is counted by its card and the time it was given, not by the store.
  - A run asks one question of its own at a time, and a newer one closes the older. The pace cards stand beside the review's question (`exec-page-` ids), and a review carries one pace card at a time: the offer first.
  - A kept setting was written to the working directory when a run had no library folder. `saveLibJSON` now refuses.
  - `/simplify` found that the code review's cards were made up to three times in one step, and a second making lost "new" and "changed at your word". They are made once per step for the same work.
- Drift from the decisions:
  - 17: built for the default only. With `--review before-push` the code review and the last review are still two pages.
  - 1 to 3: a `--no-watch` run and a run sent by a team's own commands keep a review before each push. A run across several repositories did too until decisions 40 to 42.
  - 3: a person's round is pushed with no stop, like a bot's, and listed at the review before the merge. A round that posts a reply opens the code review first (`TestGoesOn_AReplyIsReviewedBeforeItIsPosted`): the security review of the first commit asked for it.
  - An answer to a card handcar made holds for the content it was found in (`TestBrief_AnswerHoldsForTheContentSeen`).
  - 7: any protected file is a high card, not only CI and hook files.
  - A draft pull request needs a host with drafts. Only the gh CLI has them; another host opens the pull request ready for review.
  - 32, 36: the "Ask me" setting is on the run's page only. A review page has no control for it.
  - 34, 37: the offer and the question about kinds are cards on the next code review, not pages of their own.
  - 35: the plan's proposal is a card on the goal and plan page. It applies to this run only.
  - 38: the kinds are `user`, `data`, `api` and `design`, written by the agent as `[high api]`. What handcar finds itself, and a high decision with no kind, always stop.
  - `/simplify` findings left for later:
    - the level and kind tables are spelled out in several places;
    - the merge stage builds its old page, and the review before the merge then replaces it;
    - `unseen` and `quickSend` are two flags for one idea in `ship.go`.
  - 20: the release question is unchanged from before this plan. No test of a merge from main in the three-stop run: the base merge is covered by the unit tests of `basemerge.go`.

### Phase 5: answering (23 to 25)

- Audit: confirm the scroll primitive (Assumptions).
- Implementation: the answer view, accept the remaining, the summary, the scroll with its pause control.
- Acceptance:
  - [x] `/simplify` ✅ (two reviewers. Applied: `questionAwaitingAnswer` as the one test of an open question, `pickOption` and `otherAnswer` shared by the card and the view, `LevelRank`, one save for Send in `markQuestionsSent`, Esc as its own action `EscapeKey`)
  - [x] `TestE2E_AnswerView` at 390 px ✅ (high first, one tap accepts and shows the next, the summary lists every answer, `lastQuestions` holds no answer before Send and three after)
  - [x] `TestE2E_AnswerViewAcceptRest` ✅ (added: "Accept the remaining 2 recommendations" leaves the question with no recommendation open)
  - [x] `TestE2E_AutoAdvancePause` ✅ (Esc stops the scroll, and the control on the ‹ › bar turns it back on)
  - [x] `TestAnswerView_HoldsUntilSend`, `TestAnswerView_LaterAndHeldCard`, `TestAnswer_AutoAdvance` ✅ (`internal/review/answerview_test.go`)
- Learn:
  - The ‹ › bar had no room at 390 px for "Answer 3" and a worded control: the bar reached 435 px. On a phone the scroll control is an arrow, named by its label.
  - Cancel buttons, the toast and the modal backdrop post `clearSelection` too. A pause tied to it would have fired on each of them, so Esc has its own action.
- Drift:
  - The view walks question sets, not single questions. A set of several questions shows its tabs in the view.
  - The scroll stays in the open file. The bar's › goes to the next file.
  - An answer held when the view closes keeps its card open, with a Submit of its own.
  - The agent's decision cards on an exec review now recommend "Fine as is", so "Accept the remaining" takes them. Handcar's own findings recommend nothing.
  - Left from `/simplify`: the option markup is written in `answerview.tmpl` and in `questionCard`; "Accept the remaining" saves once per answer; `saveAnswer` takes a `hold` flag where a record step and a send step would be cleaner.

### Phase 6: the run page and the docs (26, 27)

- Audit: list what the run page shows per stage today.
- Implementation: the status line, the plan's progress, `docs/cli.md`, `docs/usage.md`, the skill.
- Acceptance:
  - [x] `/simplify` ✅ It fixed these:
    - A merge with a question could reopen a page it had not rewritten.
    - The release wait never ended when its check passed (`TestMultiRepo_ReleaseWaitEndsWhenTheCheckPasses`).
    - The several-repositories path skipped the "work changed since the cards" check.
    - Tags were fetched and searched every 30 s.
    - The pause for a release was dead code. `approvedTrees`, `verdictIn` and `unsettledNote` are now shared.
  - [x] `TestE2E_RunPageStatus`: four states (the agent, CI and reviewers, a release, you) at 390 px, on the first screen with no sideways scroll ✅
  - [x] `TestStatus_WhoTheRunWaitsOn`, `TestPlanProgress` ✅
  - [x] 40 to 42: `TestMultiRepo_GoesOnToOneReviewBeforeTheFirstMerge`, `TestMultiRepo_APushAfterTheReviewIsReviewedBeforeItsMerge` ✅
  - [x] 43: `TestMultiRepo_CheckFailsAfterAMerge` waits with no question, pauses after the quiet limit, and goes on at a tag ✅
  - [x] 44: `TestBaseMerge_ResolvedToTheBranchsOwnFiles`, `TestBaseMerge_UnseenMergeEndsTheOldApproval`, `TestMultiRepo_BaseMergeWithNoFileChange` ✅
  - [x] 45: `TestExecCmd_HelpStartsNoRun` ✅  46: `TestQuiz_EveryLineOfRenderedMarkdownHasABlock` ✅
  - [x] `handcar check docs/cli.md` ✅ (usage.md and the skill needed no change)
  - [x] The full browser suite passes on the final code: `make e2e`, 3 shards, 414 tests, 716 s ✅ The run before it (`b219b5b8`, serial, 1930 s) passed every test but `TestE2E_EditLearnToggleOff`.
    - That test typed into the editor in the frame it was rendered again, and lost the keys once in 57 runs.
    - It now waits for the render to settle, and passes 8 of 8.
- Learn:
  - The first fix for #374 let a base merge skip the code review when its files equalled the approved ones. Such a merge drops the base's changes to those files, so the review always opens for a base merge, and an approval records which merge it saw (`SeenMerge`).
  - A paused run with no question yet said "Nothing needs you" under "Waiting on you". The line under the timeline now follows the status.
  - Guard for 41 and 42: the merge's approval is a tree (`MergeTree`), compared with the tree the pull request holds at the merge. `sent` clears it on any push the reviewer did not see and on any base merge.
  - Guard for 42: the approval holds the whole pull request text too (`mergeApproval`, `TestMergeApproval_IsForTheTreeAndTheText`), so a text changed after the review opens the merge page.
  - Guard for 40, from the security review: in the one review a path starts with its repository's name, and the CI-file rule missed it. It now reads the path inside the repository (`TestMultiRepo_CIChangeStopsARunThatGoesOn`). A page nobody reads cuts the pull request text at the reply heading, so the text cannot add a reply (`TestMultiRepo_ARoundThatGoesOnPostsNoReplyFromTheText`). "Commit and push" taken by the run is no proof that a person approved, so a reply is sent unread only when a code review's card showed it (`ReplySeen`).
  - Left from `/simplify`: `goOnAll` and `reviewAllBeforeMerge` stand beside `goOn` and `reviewBeforeMerge` where one function taking the repositories' names would do; "print the note and record it" is written out at each site.
  - The full browser suite found that the fix for #376 showed a comment past the end of a file twice: in its end-of-file block and in the last Markdown block. Such a comment or suggestion now joins no block (`TestE2E_AnchorPastEOF`, `TestE2E_SuggestionPastEOF`).
  - The review of the push found two gaps in the cards. The rules read the diff as the repository's git settings and the work's own `.gitattributes` shaped it, so a line could be hidden; they now read every file as text with those ignored (`TestBrief_RepositorySettingsHideNothing`). A card kept its id when its file changed, so the review's old "Fine as is" answered the new content; the id now carries the content (`TestBrief_AnswerHoldsForTheContentSeen`). The card for work outside the plan's files keeps one id: it is asked once.
  - CI failed `TestE2E_ExecStopsThreeTimes` and `TestE2E_ExecMergeDigest` on one tap made just after the switch to phone width. That tap now uses `tapUntil`.
  - Guard for 43: the tags are fetched into a repository of exec's own, and `landed` decides whether a tag holds the change, the same test the watch uses for the base branch.

## Constraints

- No custom JavaScript: the livetemplate client only.
- A run needs git only. A level rule may not assume a host.
- A level rule may not assume a language. Rules read paths and diff lines, as the brief rules do today.
- `exec` makes no commit. The agent commits, and exec checks the commit's tree against what was approved or checked.
- A store written by v0.47 still opens: a set with no `level` reads as `high`.

## Known gaps

- Whether a change is one a user sees is the agent's judgement. A wrong `medium` is caught only by the digest before the merge and by "You should have asked".
- No limit on how much work may rest on decisions the reviewer has not seen. The scope question (21) is the only brake.
- Not in this plan: #346 (what the agent is doing, on the page), #349 (web push), #342, #339.
- 43 assumes the failing check needs the release. A check that fails for another reason waits too, until the release or the quiet limit (three days). The run's page says what it waits for, and the agent is told to fix another cause if it finds one.
- 42: a merge that asks about a release or the ticket still opens its own page.
- An agent other than Claude Code has no Stop hook. A reply that arrives after its turn ended still waits for a nudge, and the page's stall banner says so.

## Contract

The level of a card is the highest that applies:

- **high, set by handcar from the diff:** a CI or hook file, a locked or guarded path, a skipped test, a removed assertion, a lint suppression.
- **high, set by handcar from the run:** a file outside the plan's files (21), a goal change, a release.
- **high, set by the agent:** a change to what a user of the product sees or can do, a public API, stored data, architecture, scope. These five are the kinds the reviewer ticks (38).
- **medium, set by handcar:** a new dependency, a deleted file.
- **medium, set by the agent:** a choice between two designs inside the code.
- **low, set by the agent only:** tests, wording, refactors, tooling.

```json
{"id": "d-one-copy", "level": "high", "file": "docs/content/guides/sessions.md", "from_line": 154,
 "steps": [{"id": "a", "prompt": "…", "options": [{"label": "…", "detail": "…"}], "recommended": 0}]}
```

Defaults: a run is slowing down at its fourth stop, or when it has waited on the reviewer for over an hour and longer than the agent worked. The fast signal is 8 recommended answers in a row within 15 seconds each, and the slow signal is 2 reversals or 1 "You should have asked". Also `--ask high`, `--review before-merge`, the quiet wait is two reads with nothing new (`settleReads`, as the merge uses today), at most 5 rounds (`DefaultMaxRounds`, unchanged).

## Risks

- A secret or a broken change reaches the remote before any review (decision 1). The guards above stop the cases handcar can see; `--review before-push` is the answer for a repository where that is not enough.
- The agent labels too much as high, and the run stops as often as today. Phase 2's audit counts this on a real store before the prompts ship.
- One review page with the change, the text and the quiz is long on a phone. Phase 4 checks it at 390 px.

## Appendix: rejected alternatives

**1.** Rejected: keep the review before the first push as the default. Because the reviewer asked for the run to go on until the merge, and a draft pull request can be closed.
**2.** Rejected: show every question, sorted by level. Because the audit shows the reviewer clicks through a long list and misses the high ones.
**3.** Rejected: only bot rounds go on without a stop, as today. Because a comment from a person is most often the reviewer's own.
**4.** Rejected: the agent alone sets the level. Because the agent that made a decision is the one that would call it low.
**33.** Rejected: time the reviewer spends on a page as the signal. Because a phone left open looks like careful reading.
**36.** Rejected: lower what the run asks automatically. Because asking less by mistake hides a decision, and asking more by mistake costs one tap.
**38.** Rejected: let the reviewer untick handcar's own findings. Because a skipped test or a removed assertion is how a wrong change passes its checks.
**7.** Rejected: a setting in a config file only. Because a flag is what a user types anyway.
**9.** Rejected: one card per kind of finding and one for decisions, as #358 asks. Because one digest is one tap, and each entry can still be pulled out.
**11.** Rejected: the agent asks, and handcar adds no card. Because handcar's card works when the agent forgets to ask.
**12.** Rejected: keep the line in the id and copy answers across. Because the id is the simpler place to fix it.
**15.** Rejected: ask every run, with the last answer picked. Because it is still a card to answer.
**17.** Rejected: keep two pages and skip the second when nothing changed. Because the two pages show the same change.
**21.** Rejected: stop on any file the plan did not name. Because a check often forces a small fix elsewhere; the rule is a new repository, or more than a fifth of the changed lines.
**40.** Rejected: keep a review before each push for several repositories. Because the audited run asked for about 15 approvals, and each said yes.
**41.** Rejected: one review per repository, before its merge. Because the repositories are one change, and the reviewer chose one page.
**43.** Rejected: keep asking "Update the dependency or wait". Because the reviewer picked the same answer each time. Rejected: release the repository without asking. Because a release is public and stays the reviewer's (20).
