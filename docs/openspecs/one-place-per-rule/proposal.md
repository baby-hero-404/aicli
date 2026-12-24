# Proposal: Write each rule about a CLI in one place

Status: pending approval (the refactoring was requested on 2026-12-24; this text was not reviewed yet)

**Problem:** Several rules are written more than once. The list of models for a conversation is made with the rule for jobs, so a page can offer a model that a conversation then refuses. What a profile is for is guessed from the end of its name. The page types the login command into a terminal itself.
**Proposal:** Write what an ask, a job and a conversation need in one table that every layer uses. Declare the role of a profile. Let the server run the login. Split the longest function of `run` into its phases, and check the JSON between server and page with shared examples.
**Decision needed:** approve or reject. Nothing here changes stored data.

## Already chosen

- Only the built-in CLIs, no plugins, no new dependency, no code generator.
- `cli/builtin` and `cli/profileset` stay separate, and so do `routing` and `internal/dispatch`.
- The order: rules about features first, then login, then the internal splits.

## Proposed

| Part | Change | Rejected |
| --- | --- | --- |
| Features | `routing.Operation` (`ask`, `jobs`, `chat`) says what each kind of call needs. The model list, the choice keys, the planner, `aicli-run`, HTTP and the page name the operation. | Passing one more `bool` next to `jobs`. |
| Profile role | `profile.Role` is `agent` or `text`. `NoTools` remains the proof that a profile is safe. | Deriving the role from `NoTools`: agy's text profile has no proof. |
| Reading once | One call reads the settings, model lists and accounts once and decides on that. Right before a CLI starts, identity and permission are asked again, as today. | A cache between calls: a withdrawn permission would live on. |
| Login | The server starts the login command and sets the environment, both from the profile in the ticket. The page shows the link and the code. | Sending the command to the page and back. |
| Runner | `Runner.Run` becomes a short list of phases in files of their own. No public name changes. | New packages. |
| Lease | One function stores the login files and releases the lease, for `Pool` and `UseLease`. Renewal and recovery stay where they are. | Merging `Pool` and `UseLease`. |
| JSON | Example files in `transport/testdata/contract`: Go must produce them, TypeScript must read them. | A generator. |
| Host set-up | The file stores of a client are opened by one internal function. | Sharing identity, permissions or workspace rules, which belong to each host. |

## Risks

- **A login file is lost when a run ends.** The order of reading back, removing and storing login files does not change, and the existing tests of that order are not edited.
- **A job runs twice.** `internal/dispatch` is not touched.
- **An older page asks for `for=jobs`.** That still works and still means jobs.

## Details

Expected behavior: [specs.md](specs.md). Work order and checks: [tasks.md](tasks.md).
