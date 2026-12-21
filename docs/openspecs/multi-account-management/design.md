# Design: Multi-account management, model and effort choices

## Dependency direction

```
web/ (TS)            examples/go-server ──► transport/accountapi ──► account, capture, capture/ticket, cli/builtin, profile
                                        └─► transport/httpapi ─────► conversation
conversation ──► account ──► run ──► cli ──► profile
```

- `conversation` may import `account` (down); `account` never imports `conversation`.
- `transport/accountapi` does not import `capture/wsgorilla` (gorilla is a vendor adapter): the host
  mounts `wsgorilla.Handler` and sets `OnComplete: api.CompleteLogin`.
- The origin check shared by both HTTP packages moves to `transport/internal/httpx` (with the JSON body decoder).

## Phase 0: capabilities

```go
// cli
type Capabilities struct {
    Model   bool     // WithModel works for the profile's arguments
    Efforts []string // accepted effort levels; nil: no effort setting
}
Adapter.Capabilities() Capabilities
Adapter.WithEffort(args []string, effort string) ([]string, error)
func (r *Registry) Capabilities(ref string) (Capabilities, bool)
```

agy insertion uses a helper `insertBeforePrompt(args, flag, value)` that places the pair before
`-p` (or appends when there is no `-p`), and replaces an existing pair in place. claude uses
`cli.ReplaceFlagPair`. codex inserts after `exec`.

`run` applies `WithEffort` right after `WithModel`, under the same "known profile" rule, and checks
the level against `Capabilities().Efforts` first, so a typo never reaches the CLI.

## Phase 1: account core

```go
type Scope string
const (ScopePrivate Scope = "private"; ScopeGroup = "group"; ScopeGlobal = "global")
func (a Account) EffectiveScope() Scope            // "" → global

type Subject struct { UserID string; Groups []string; IsAdmin bool }
func (s Subject) CanUse(a Account) bool
func (s Subject) CanManage(a Account) bool
func (s Subject) Tier(a Account) int               // 0 own private, 1 group, 2 global

type Policy struct { AllowUserPublish bool }
func (p Policy) CheckChange(s Subject, cur *Account, next Account) error   // ErrForbidden

type Routing int
const (RoutingTiered Routing = iota; RoutingFlat)

AcquireRequest{..., Subject *Subject, Routing Routing, Prefer string}
```

`ledger.matches` adds the visibility test; `ledger.Rank(recs, req)` takes the request. Stores
filter the "all" list through `ledger.Visible` before the pinned-ID check, so a pinned invisible
account is `ErrNotFound`. Account JSON in records has no tags today; the new fields serialize as
`Owner`, `Scope`, `Groups`, `Label` and are absent in old records.

## Phase 2: pool and conversation

```go
type RunOptions struct { AccountID, Prefer string; Subject *Subject }
func (p *Pool) RunWith(ctx, req run.Request, o RunOptions) (*run.Result, string, error)

type Checker interface { Check(ctx context.Context, req run.Request) (*run.CheckResult, error) }
type CheckRequest struct { AccountID, Profile string; Base run.Request; BusyWait time.Duration }
type CheckStatus string // ok, auth_invalid, error, busy, disabled
func Check(ctx, s Store, c Checker, req CheckRequest) (CheckStatus, error)
```

`conversation`:

```go
type AccountRunner interface {
    RunWith(ctx context.Context, req run.Request, o account.RunOptions) (*run.Result, string, error)
}
type Accounts struct {
    Pool    AccountRunner
    Subject func(ctx context.Context, p Principal) (account.Subject, error)
    RetryBeforeOutput bool
}
Config{..., Models map[string][]string, Accounts *Accounts}
```

The sticky preference is an in-memory map conversation ID → last account ID, written when a turn
ends. Losing it (restart, another instance) only loses the preference. The executor wraps the event
forwarder with a counter of `assistant.text` and `tool.use` events for the retry rule.

`Store` keeps its method set; implementations persist the new `Conversation` and `Turn` fields
(memstore and storetest updated; host stores add columns: docs/migration note).

## Phase 3: account API

```go
type Config struct {
    Store        account.Store
    Authenticate func(*http.Request) (account.Subject, error)
    Policy       account.Policy
    Profiles     []string             // profiles offered for adding accounts
    Models       map[string][]string  // same map as conversation.Config.Models
    Checker      account.Checker      // nil: /check answers 501
    CheckBase    func() (run.Request, func(), error) // workspace etc. for a check
    PTYLogin     bool                 // host mounted wsgorilla with OnComplete: CompleteLogin
    Tickets      ticket.Store         // default ticket.NewMemory(0)
    AllowedOrigins []string; AllowNoOrigin bool
    MaxBodyBytes int64; Logger *slog.Logger; Now func() time.Time
}
func NewHandler(cfg Config) (*Handler, error)
func (h *Handler) ServeHTTP(w, r)
func (h *Handler) CompleteLogin(t ticket.Ticket, res capture.Result) error
const TicketScope = "aicli-account-login"
```

The ticket `Value` holds JSON `{profile, accountId, id, label, scope, groups, admin, groupsOfSubject}`
fixed at mint time, after the policy check; `CompleteLogin` checks again against the stored account
(it may have changed hands during the login).

View states: `corrupt`, `disabled`, `auth_invalid`, `cooldown` (account-wide cooldown in the future),
`busy` (`MaxConcurrent > 0 && ActiveLeases >= MaxConcurrent`), `ok`. Model cooldowns are listed
separately in the full view.

## Phase 4: UI

- `web/src/client/accounts.ts`: `createAccountsClient(options)` reusing `ClientOptions`, `readError`.
- `web/src/react/AccountManager.tsx` takes `client: AccountsClient` as a prop (it does not need
  the conversation provider) and `onStartLogin?(req): void`; the terminal stays in the host (xterm
  or similar is a host choice and a dependency we do not add).
- `ConversationList` loads `client.profiles.list()` once; on failure it falls back to profile only.
- The example keeps its `LoginModal` and points it at `/api/accounts/login/ticket` and
  `/api/accounts/login/ws` when an account store is active.

## Rejected

- Storing the sticky account in `conversation.Store`: changes every host store for a hint.
- Model discovery through `agy models` at request time: needs a lease and a container per call.
- Drag-and-drop ordering: needs a dependency or a large accessible implementation.
- Admins leasing every private account: drains other users' quota without them knowing.
