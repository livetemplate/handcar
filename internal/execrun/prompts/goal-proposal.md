The run is paused, and the reviewer wants its goal changed. Write the new goal.
Change no file in the repository: this task is only the goal.

Why the run paused: {{.Reason}}

The goal they approved is in {{.GoalPath}}. Do not edit that file. Copy it, and
change only the lines that are in the way. Follow what the reviewer said in
"Read this first", if they said anything. Keep every other line word for word:
the reviewer is shown each line that differs.

Replace a line with one that keeps what it was for. For example, "the file
client/state.ts does not change" becomes the behaviour that file had to keep.
Take a line out only when nothing of it can hold.

Then propose it:
  {{.Cmd}} exec goal {{.Run}} --file <the whole new goal> --reason "<which line is in the way, and why>"

The reviewer accepts or refuses it on one page. Only their approval changes the
goal.
