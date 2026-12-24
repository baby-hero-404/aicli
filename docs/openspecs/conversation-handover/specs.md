# Expected behavior: Handing a conversation over

Status: pending approval

## Sending the history

### Scenario: A short conversation is sent as it is
**When:** a conversation of seven turns, together smaller than the limit, goes to another provider
**Then:** the first prompt there quotes all seven, word for word, oldest first. No summary is asked for. The end of the turn says `history: complete`.

### Scenario: Only the overflow is summarized
**When:** the messages do not fit into the limit
**Then:** the oldest ones are summarized once by the provider that is left. The prompt holds that summary and the latest messages word for word, and is not larger than the limit. The end of the turn says `history: summary`.

### Scenario: The summary is ready before the switch
**When:** a turn ends and the messages no longer fit
**Then:** a summary of the older ones is made in the background. The next turn does not wait for it. Another one is made only when the messages after it no longer fit. Below the limit none is made.

### Scenario: A turn that was not finished
**When:** a turn failed or was cancelled, and the conversation is then switched
**Then:** its question and what was answered so far are in the history, marked as not finished.

### Scenario: Tools
**When:** the host set `IncludeTools`
**Then:** each use is one line with the tool's name, what it was used on and a shortened result. Without it no trace of a tool is sent.

### Failure scenario: No summary can be had
**When:** the messages do not fit and the summary fails, or the CLI has no mode without tools (agy)
**Then:** the latest messages that fit are sent. The prompt says that older ones are missing, the end of the turn says `history: partial`, and the page and the terminal tell the person. With `NeedSummary` the message fails with `summary_unavailable` instead, and the conversation stays where it was.

### Failure scenario: One message is larger than the limit
**When:** no summary can be had and even the latest exchange does not fit
**Then:** its texts are cut in the middle, and each cut says how much is missing.

### Failure scenario: A secret can no longer be recognized
**When:** a login of the conversation was refreshed or deleted, and it held a value in a format that its CLI does not declare
**Then:** nothing is sent and the message fails with `transfer_refused`. With declared formats the switch works, and the old and the new token are both removed from the text.

## Another login of the same provider

### Scenario: A person asks for another login
**When:** `SwitchLogin` is called between two turns, and another login of the provider can take the conversation
**Then:** the next message runs there in a new session, with the history as above and the same model and effort. Later messages continue that session. The provider and the choices the conversation was created with stay.

### Scenario: One login is named
**When:** the caller of the Go function or the terminal names an account
**Then:** exactly that login is used, or the call fails.

### Scenario: The page asks
**When:** the page asks for another login
**Then:** the server picks one. No answer, event or error names an account.

### Scenario: The same account signed in again
**When:** the login of the conversation was replaced by a new sign-in under the same ID
**Then:** that new login counts as another one.

### Failure scenario: It cannot be done
**When:** the host does not allow it, there is no other login, the others have reached their limit, no message was sent yet, or a turn is running
**Then:** the call fails at once with `forbidden`, `login_unavailable`, `quota_exhausted`, `selection_conflict` or `conflict`. Nothing changes.

### Failure scenario: The new login fails on the first message
**When:** the CLI says that the turn failed before it used a tool
**Then:** the conversation goes back to its old login and session.

### Failure scenario: A limit is reached
**When:** the login of a conversation reaches its limit and nobody asked for another one
**Then:** the message fails with `quota_exhausted`, as today, also when another login is free.

## Effort

### Scenario: Choosing and changing the effort
**When:** a message to Codex 0.180.0 or Claude Code 2.1.357 names an effort from low to max that its model has
**Then:** the CLI is started with that level, also when it continues a session. The next message without one uses the effort of the conversation again.

### Failure scenario: Another version
**When:** the CLI has another version than the recorded one
**Then:** changing the effort of an open conversation fails with `unsupported_capability`, as today.
