# Expected behavior: Each rule in one place

Status: pending approval

## Scenario: A conversation is offered only what it can use
**When:** a CLI version is recorded for jobs with live output, but not for continuing a session
**Then:** its models are in the list for `jobs`, and not in the list for `chat`, which gives `unsupported_capability` as the reason. Starting a conversation says the same.

## Scenario: Each kind of call has one set of needs
**When:** `routing.Operation.Needs` is asked
**Then:** `ask` needs a tool-free answer; `jobs` a job with live output; `chat` that and continuing a session. A schema is added to what the call needs.

## Scenario: The role of a profile is declared
**When:** a profile is a text profile without proof that it runs no tool (agy's)
**Then:** it is not offered for an ask, not taken for a job profile, and cannot continue a session.

## Scenario: One call reads the model lists once
**When:** a caller asks for the choices, or sends a choice key with a prompt
**Then:** settings, model lists and accounts are read once for that call. Identity and permission are asked again right before the CLI starts.

## Scenario: The server runs the login
**When:** a page opens the login terminal with a ticket
**Then:** the login command of the ticket's profile runs by itself, with the environment of that profile. The page sends no command.

## Failure scenario: The login command fails
**When:** the command ends with an error, for example because the one-time code ran out
**Then:** the terminal says so and waits. A line sent by the page starts the command again. Nothing is stored.

## Failure scenario: An unknown kind of call
**When:** `for` is something else than `ask`, `jobs` or `chat`
**Then:** the answer is `invalid_request`, and no list is made.

## Failure scenario: The server changes a field the page reads
**When:** a field of an example response is renamed in Go only
**Then:** the Go test of the examples fails. When the example is changed too, the TypeScript check fails and names the field. A field that is added in Go and in no example fails the Go test.

## Failure scenario: A login cannot be stored
**When:** the store refuses the new login files after a run
**Then:** `Pool` and `UseLease` both release the lease with the write-back failure recorded and report `ErrCredentialWriteBack`.
