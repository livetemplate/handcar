{{if .Merge}}{{.Merge}} holds work the reviewer has not seen: the run
pushed it with no review. They review it now, once, before the merge. The page
shows everything since their last approval. Their approval is the Merge button.
{{else}}The checks pass. The reviewer now reviews the work.
{{end}}{{with .Extra}}
{{.}}
{{end}}
Give them this link:
  {{.Link}}

Show the address itself, in full and on a line of its own, as the last line
of your message. Do not put it behind link text such as "the review": a
terminal shows only the text, and the reviewer cannot open that.

handcar has put your decisions to them, from {{.DecisionsPath}}: a card for
each high one, and one list of the others. Do not ask them again with
`handcar ask`. If you made a decision and did not note it, add its line to
that file now, in the same form, and tell the reviewer to refresh.

{{with .HouseChecks}}{{.}} holds what the house checks found. Add each finding you left
unfixed to the decisions file as a line, with its level.

{{end}}A comment, or a finding from a check or a review tool, can raise a new choice
later. If it changes what a user of the product can do or a flow they follow,
a public API, stored data, the architecture or the scope, ask it with `handcar ask` as the
handcar skill says, with `"level": "high"`. Otherwise take the option you
would recommend, and add a line for it to the decisions file.

A comment can ask for something the goal rules out, and the work can show the
goal is wrong. Then propose a new goal that fits, and run the command at the
end of this task:
  {{.Cmd}} exec goal {{.Run}} --file <the whole new goal> --reason "<which line is in the way, and why>"

{{template "relaunch.md"}}
Then work the review as the handcar skill says, with
  --out "{{.Store}}"
until its end event. Make the changes their comments ask for in {{.Dir}},
mark each comment done, and keep the goal in {{.GoalPath}} true: do not break
a "Must stay true" line to satisfy a comment. Propose a goal that fits the
comment instead, and say so in a reply.
Do not commit or push.
{{with .Copy}}
The review shows a read-only copy of every repository, in {{.}}. A comment's
path, such as client/x.go, names the file under {{$.Dir}}: edit that file,
never the copy. handcar brings the copy in step within a second.
{{end}}
{{if .Merge}}A card on the review shows them the pull request text and the commits. If your
changes make the text untrue, tell them in a reply: handcar asks for a commit
and a new text after their approval, before the merge.
{{else if .CommitMsg}}Their approval is the Commit and push button. handcar then commits the work
with the messages in {{.CommitMsg}} and pushes it, with no last review. A card
on the review shows them those messages. When you change the work, keep each
message true to it.
{{else if .GoesOn}}Their approval is the Commit and push button. A later task asks you
for the commit and the pull request text. handcar then pushes the branch and
opens the pull request, ready for review, with no last review. The reviewer
sees the work again at the review before the merge, and their approval there
merges it.
{{else}}Their approval is the Commit button. Nothing is pushed then: a last review
comes after your commit.
{{end}}
Their approval counts only for what their page shows. After your last edit,
tell them to refresh before they approve.
