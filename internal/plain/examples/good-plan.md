# The library app tells you when a book you reserved is ready

## What is wrong today

A reader who reserves a book must come back and look. Last month 41 of 120
reserved books went back on the shelf because nobody collected them.

## What will happen

```mermaid
flowchart LR
  A[A book comes back] --> B{Is it reserved}
  B -- yes --> C[The app emails the first reader in line]
  C -- not collected in 3 days --> D[The next reader gets the email]
  B -- no --> E[The book goes on the shelf]
```

The reader gets one email, with the desk's opening hours in it.

## What I decided

1. The app sends email only. Most readers gave no phone number.
2. A reader has three days to collect. The desk keeps books that long today.
3. A reader can turn the email off. The book is still kept for them.

## Choices

- [high] What happens when the last reader in line does not come? | Put the book on the shelf (recommended) | Ask them once more

## How you will know it works

Return a reserved book on the test site. The email arrives within a minute, and
the book shows as kept.

## Risk

An old address gets an email that nobody reads. The book then waits three days
for nothing, as it does today.

## For the agent

### Progress

- [ ] Send the email when a reserved book comes back
- [ ] Move to the next reader after three days
- [ ] Add the setting to turn the email off

### Files

- `internal/desk/returns.go`: the place that knows a book came back.
- `internal/mail`: the new message, with the opening hours.
