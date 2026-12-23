The run waits for the user's answer to this question:

{{.Prompt}}

Their options:
{{range .Options}}  - {{.Label}}: {{.Detail}}
{{end}}
1. Start this as a background command. It waits for the answer, then prints
   your next task:
     {{.Cmd}} exec next {{.Run}}
2. Ask the user the question above in the chat, word for word, with every line
   and the run's id. Use your tool for questions with options. If you have
   none, write the question and its options as plain text, and end your turn.
3. When they answer, run this with the option they picked and their own words:
     {{.Cmd}} exec answer {{.Run}} --question {{.Question}} --pick "<option>" --words "<what they wrote>"

Send only an answer that the user gave to this question. Never answer for them,
and never take something they said earlier, such as "merge it when it is
green", as the answer. If they want something changed, pick "Change something"
and put what they want in --words. If you cannot tell which option they mean,
ask them again.

If they want to drop this work, run `{{.Cmd}} exec abandon {{.Run}}`. The
background command then ends by itself.

They can also answer on the run's page. Then the background command goes on by
itself, and you do not run exec answer.
