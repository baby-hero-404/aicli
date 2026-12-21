package conversation

import (
	"context"
	"fmt"
	"slices"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/run"
)

// AccountRunner runs a turn on a leased account; *account.Pool is one.
type AccountRunner interface {
	RunWith(ctx context.Context, req run.Request, o account.RunOptions) (*run.Result, string, error)
}

var _ AccountRunner = (*account.Pool)(nil)

// Accounts makes every turn lease its login from an account pool instead of taking credentials
// from the Resolver.
type Accounts struct {
	// Pool leases and runs. Required.
	Pool AccountRunner
	// Subject says which accounts the principal may use. Required. An error fails the turn.
	Subject func(ctx context.Context, p Principal) (account.Subject, error)
	// RetryBeforeOutput reruns a turn on another account, in the same turn, when the CLI hit
	// a quota or a confirmed dead login before it printed any text or called any tool. Off by
	// default: the run may still have had effects the service cannot see.
	RetryBeforeOutput bool
}

// maxAccountRetries bounds RetryBeforeOutput.
const maxAccountRetries = 3

// ProfileOptions is what a client may choose for one allowlisted profile.
type ProfileOptions struct {
	Profile string
	// Models are the allowed model names; the CLI default ("") is always allowed.
	Models []string
	// Efforts are the CLI's effort levels; empty when the CLI has none.
	Efforts []string
}

// CreateInput is a new conversation. Model and Effort are optional defaults for its turns.
type CreateInput struct {
	Profile, Title, Model, Effort string
}

// SendInput is one message. Model and Effort, when set, override the conversation's for this
// turn only.
type SendInput struct {
	Message, ClientMessageID, Model, Effort string
}

// Options returns the choices of every allowlisted profile, in Config.Profiles order.
func (s *Service) Options() []ProfileOptions {
	out := make([]ProfileOptions, 0, len(s.cfg.Profiles))
	for _, p := range s.cfg.Profiles {
		caps, _ := s.cfg.Runner.Capabilities(p)
		o := ProfileOptions{Profile: p, Efforts: slices.Clone(caps.Efforts)}
		if caps.Model {
			o.Models = slices.Clone(s.cfg.Models[p])
		}
		out = append(out, o)
	}
	return out
}

// checkOptions applies the allowlist to a model and effort for profile.
func (s *Service) checkOptions(profileName, model, effort string) error {
	caps, _ := s.cfg.Runner.Capabilities(profileName)
	if model != "" && (!caps.Model || !slices.Contains(s.cfg.Models[profileName], model)) {
		return fmt.Errorf("%w: model %q for profile %q", ErrOptionNotAllowed, model, profileName)
	}
	if effort != "" && !slices.Contains(caps.Efforts, effort) {
		return fmt.Errorf("%w: effort %q for profile %q", ErrOptionNotAllowed, effort, profileName)
	}
	return nil
}

// preferred returns the account of the conversation's previous turn on this instance.
func (s *Service) preferred(conversationID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastAccount[conversationID]
}

func (s *Service) remember(conversationID, accountID string) {
	if accountID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastAccount[conversationID] = accountID
}
