package account

import (
	"errors"
	"fmt"
	"slices"
	"unicode"
	"unicode/utf8"
)

// Scope says who may lease an account.
type Scope string

// Scopes. The empty Scope is ScopeGlobal.
const (
	// ScopePrivate: only the owner.
	ScopePrivate Scope = "private"
	// ScopeGroup: members of any of the account's Groups.
	ScopeGroup Scope = "group"
	// ScopeGlobal: everyone.
	ScopeGlobal Scope = "global"
)

// EffectiveScope returns the account's scope, ScopeGlobal when unset.
func (a Account) EffectiveScope() Scope {
	if a.Scope == "" {
		return ScopeGlobal
	}
	return a.Scope
}

// ErrForbidden is a change the Policy does not allow the Subject to make.
var ErrForbidden = errors.New("account: forbidden")

// Subject is who asks, as the host's own authentication established it. aicli keeps no user
// or group records: it compares these strings with Account.Owner and Account.Groups.
type Subject struct {
	UserID  string
	Groups  []string
	IsAdmin bool
}

// CanUse reports whether s may lease a: a global account, a group account of one of s's
// groups, or s's own private account. IsAdmin does not widen it: an administrator manages
// every account but does not spend other users' private quota.
func (s Subject) CanUse(a Account) bool {
	switch a.EffectiveScope() {
	case ScopeGlobal:
		return true
	case ScopeGroup:
		return slices.ContainsFunc(a.Groups, func(g string) bool { return slices.Contains(s.Groups, g) })
	case ScopePrivate:
		return s.UserID != "" && a.Owner == s.UserID
	}
	return false
}

// CanManage reports whether s may change, re-login, check or remove a: an administrator, or
// the owner.
func (s Subject) CanManage(a Account) bool {
	return s.IsAdmin || (s.UserID != "" && a.Owner == s.UserID)
}

// Tier is a's rank for s under RoutingTiered: 0 for s's own private account, 1 for a group
// account, 2 for a global one (and for anything else).
func (s Subject) Tier(a Account) int {
	switch a.EffectiveScope() {
	case ScopePrivate:
		return 0
	case ScopeGroup:
		return 1
	}
	return 2
}

// Routing orders the eligible accounts of a request with a Subject.
type Routing int

// Values of Routing.
const (
	// RoutingTiered spends the subject's own private accounts first, then group ones, then
	// global ones; Priority orders within a tier.
	RoutingTiered Routing = iota
	// RoutingFlat orders every eligible account by Priority alone.
	RoutingFlat
)

// Policy is what the host lets non-administrators do with access settings.
type Policy struct {
	// AllowUserPublish lets a user move their own account to ScopeGroup (groups they are in)
	// or ScopeGlobal. When false only an administrator publishes.
	AllowUserPublish bool
}

// CheckChange reports whether s may store next, replacing cur (nil for a new account). It
// checks rights and access settings only; ValidateForPut checks the values.
func (p Policy) CheckChange(s Subject, cur *Account, next Account) error {
	if s.IsAdmin {
		return nil
	}
	if s.UserID == "" {
		return fmt.Errorf("%w: no user", ErrForbidden)
	}
	if cur != nil && !s.CanManage(*cur) {
		return fmt.Errorf("%w: not the owner", ErrForbidden)
	}
	if next.Owner != s.UserID {
		return fmt.Errorf("%w: a user's account must stay owned by that user", ErrForbidden)
	}
	switch next.EffectiveScope() {
	case ScopePrivate:
		return nil
	case ScopeGroup:
		if !p.AllowUserPublish {
			return fmt.Errorf("%w: only an administrator shares accounts", ErrForbidden)
		}
		for _, g := range next.Groups {
			if !slices.Contains(s.Groups, g) {
				return fmt.Errorf("%w: not a member of group %q", ErrForbidden, g)
			}
		}
		return nil
	default:
		if !p.AllowUserPublish {
			return fmt.Errorf("%w: only an administrator shares accounts", ErrForbidden)
		}
		return nil
	}
}

// ValidGroup reports whether g is acceptable as a group name (the account ID pattern).
func ValidGroup(g string) bool { return idRe.MatchString(g) }

func validateAccess(acc Account) error {
	switch acc.Scope {
	case "", ScopeGlobal, ScopePrivate, ScopeGroup:
	default:
		return fmt.Errorf("%w: unknown scope %q", ErrInvalidAccount, acc.Scope)
	}
	if acc.Scope == ScopePrivate && acc.Owner == "" {
		return fmt.Errorf("%w: a private account needs an owner", ErrInvalidAccount)
	}
	if acc.Scope == ScopeGroup && len(acc.Groups) == 0 {
		return fmt.Errorf("%w: a group account needs at least one group", ErrInvalidAccount)
	}
	if acc.Scope != ScopeGroup && len(acc.Groups) > 0 {
		return fmt.Errorf("%w: groups are only for a group account", ErrInvalidAccount)
	}
	if len(acc.Groups) > MaxGroups {
		return fmt.Errorf("%w: more than %d groups", ErrInvalidAccount, MaxGroups)
	}
	for _, g := range acc.Groups {
		if !ValidGroup(g) {
			return fmt.Errorf("%w: group %q", ErrInvalidAccount, g)
		}
	}
	if len(acc.Owner) > MaxOwnerBytes || !printable(acc.Owner) {
		return fmt.Errorf("%w: owner must be at most %d bytes of printable text", ErrInvalidAccount, MaxOwnerBytes)
	}
	if utf8.RuneCountInString(acc.Label) > MaxLabelRunes || !printable(acc.Label) {
		return fmt.Errorf("%w: label must be at most %d printable characters", ErrInvalidAccount, MaxLabelRunes)
	}
	return nil
}

func printable(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
