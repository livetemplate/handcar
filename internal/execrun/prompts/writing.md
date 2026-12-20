Write it in plain English, so a reader outside this code understands it on one
read. The reviewer decides from this text alone.

{{.Writing}}

{{with .Skills}}Load these skills before you write, and follow them: {{.}}. They are the
reviewer's preferences, learned from their reviews, and they come before the
rules above. {{with $.SkillFiles}}If your client does not list one, read it here: {{.}}.{{end}}

{{end}}{{if .Checked}}handcar checks the text when you are done. It counts the words and the
sentences, and then a reader who has not seen the work reads it. The text comes
back to you when the reader could agree to the wrong thing: expect one result
and get another, or miss that they had a choice. So read it once more yourself
first, as someone who knows nothing about this work, and ask:

- What will I see in each case, also when something fails? Does the text say it?
- Is there a result I would not expect, or a limit? Is it said plainly, and not
  only in passing?
- Did the writer choose something that I would want to choose? Is it a question?
- Do the decisions, the picture, the tests and the goal say the same thing?

Then count the words in each of your longest sentences, a list item included.
Split every one that has more than 18.

{{end}}