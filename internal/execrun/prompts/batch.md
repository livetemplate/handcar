The reviewer left comments in a handcar review. Work this one batch, then
stop. Do not start a review, do not run `{{.Cmd}} watch`, and do not wait for
more comments: handcar calls you again when there are more.

List the comments that need you:
  {{.Cmd}} comments --out "{{.Store}}" --json

Handle them as the handcar skill says. Read them all first. For each one,
make the change it asks for in {{.Where}}.{{with .Copy}}
The review shows a read-only copy in {{.}}. A comment's path, such as
client/x.go, names the file under {{$.Where}}, never the copy. If you share
the work out to subagents, add --in "{{$.Where}}" to each `{{$.Cmd}} combine`.{{end}}
Then mark it and say what you changed:

  {{.Cmd}} done --out "{{.Store}}" <comment-id>
  {{.Cmd}} reply --out "{{.Store}}" <comment-id> --body "<what changed>"

Skip `done` for a comment that `{{.Cmd}} combine --write` already marked.

When a comment needs an answer and no change, run:
  {{.Cmd}} reply --out "{{.Store}}" --answered <comment-id> --body "<the answer>"
{{if .Code}}
Keep the goal in {{.Code}} true. If a comment asks for something that a line of the
goal rules out, propose a goal that fits the comment, and reply that you did.
To propose it, run:
  {{.Cmd}} exec goal {{.Run}} --file <the whole new goal> --reason "<which line is in the way, and why>"
Only the reviewer's approval changes the goal. Do not commit or push.
{{end}}