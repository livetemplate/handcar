{{if .Small}}The work passed what handcar checks and can be committed. This is a small
change: the user saw it only if handcar asked them about the push. Commit it and
write the pull request's text. Change no file in the worktree: a change now
sends the work back.{{else}}The reviewer approved the work and allowed it to be committed. Commit it and
write the pull request's text. Change no file in the worktree: a change now
would need their review again.{{end}}

Commit the work in {{.Dir}}, on the branch it is on: every changed file as it
is now, in one commit or several, and nothing else. Leave out any .handcar
folder; it is a review's store, not the work. Let the repository's commit
hooks run: do not skip them. If a hook changes a file, the work goes back
{{if .Small}}to the check of what is pushed{{else}}to the reviewer{{end}}.
{{with .Merge}}
{{.}}
{{end}}
Then write {{.Output}}. Its first line is the pull request's title. After a
blank line comes the description: what changed and why, and how it was checked.
Write it as plain Markdown. Put any HTML tag in backticks, and write each link
in place as `[text](address)`. A text with HTML or a link definition outside
a code block is not taken. A page can hide those from the reviewer.
The goal is in {{.GoalPath}} and the task in {{.InputPath}}.
{{with .Guide}}
{{.}}
{{end}}{{with .SendRules}}
The {{if $.Small}}user{{else}}reviewer{{end}} approved these house rules for the change request. Follow them in
the title and the description:
{{.}}
{{end}}
{{template "writing.md" .}}
{{if .Small}}handcar makes no commit itself. It checks that the last commit holds exactly
the work it took, then pushes the branch and opens the pull request ready for
review. The question before the merge shows the user the title of this text, and
the rest is on the pull request. Their yes merges it. Do not push or open a pull
request yourself.{{else if .GoesOn}}handcar makes no commit itself. It checks that the last commit holds exactly
what the reviewer approved, then pushes the branch and opens the pull request
ready for review, with no last review. The reviewer reads your commits and this
text at the review before the merge, and their approval there merges it. Do
not push or open a pull request yourself.{{else}}handcar makes no commit itself. It checks that the last commit holds exactly
what the reviewer approved, then shows the reviewer your commits and this text
in a last review. Only their approval there pushes the branch and opens the
pull request. Do not push or open a pull request yourself.{{end}}
