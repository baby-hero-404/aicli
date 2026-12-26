package aicli

import (
	"context"
	"testing"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/routing"
)

// A CLI version that is recorded for jobs and not for continuing a session is offered
// for jobs only: a page that lists it for a conversation offers what the conversation then refuses.
func TestChoicesOfAConversationCanContinue(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		allow bool
		chat  routing.Kind
	}{{"recorded only", false, routing.KindUnsupportedCapability}, {"unverified jobs allowed", true, ""}} {
		t.Run(tt.name, func(t *testing.T) {
			c := newChat(t, func(cfg *Config, c *chat) {
				cfg.AllowUnverifiedJobs = tt.allow
				known := c.runner.evidence
				c.runner.evidence = func(ref string) cli.Evidence {
					e := known(ref)
					e.Resume = false
					return e
				}
			})
			for op, want := range map[routing.Operation]routing.Kind{routing.OpAsk: "", routing.OpJob: "", routing.OpChat: tt.chat} {
				list, err := c.client.ChoiceList(t.Context(), op)
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range list.Providers {
					if p.Unavailable != want || (len(p.Models) == 0) != (want != "") {
						t.Errorf("%s for %s: unavailable %q with %d models, want %q", p.Name, op, p.Unavailable, len(p.Models), want)
					}
				}
			}
			_, err := c.client.NewConversation(t.Context(), ConversationSettings{Task: "repo"})
			kind(t, err, tt.chat)
		})
	}
}

func TestChoicesOfAnUnknownOperation(t *testing.T) {
	f := newFixture(t, nil)
	_, err := f.client.Catalog(t.Context(), "")
	kind(t, err, routing.KindInvalidRequest)
	_, err = f.client.ChoiceList(t.Context(), "everything")
	kind(t, err, routing.KindInvalidRequest)
}

// countingStore counts how often the accounts are listed.
type countingStore struct {
	account.Store
	lists int
}

func (s *countingStore) List(ctx context.Context, f account.Filter) ([]account.Account, error) {
	s.lists++
	return s.Store.List(ctx, f)
}

// One call decides on one view: two reads could disagree about a list that is refreshed meanwhile.
func TestACallReadsTheListsOnce(t *testing.T) {
	var own *countingStore
	f := newFixture(t, func(c *Config, _ *fixture) {
		own = &countingStore{Store: c.Accounts}
		c.Accounts = own
	})
	list, err := f.client.ChoiceList(t.Context(), routing.OpAsk)
	if err != nil || own.lists != 1 {
		t.Errorf("a list of choices read the accounts %d times, %v", own.lists, err)
	}
	own.lists = 0
	if _, err := f.ask(WithChoices(list.Tiers[0].Key)); err != nil {
		t.Fatal(err)
	}
	if own.lists != 1 {
		t.Errorf("a prompt with a key read the accounts %d times", own.lists)
	}
}

// NoTools is a proof and the role a purpose: a text profile without the proof serves nothing, least of all
// jobs.
func TestBuiltinRoles(t *testing.T) {
	for ref, want := range map[string]profile.Role{
		"claude_code": profile.RoleAgent, "openai_codex": profile.RoleAgent, "antigravity": profile.RoleAgent,
		"claude_code_notools": profile.RoleText, "openai_codex_notools": profile.RoleText, "antigravity_notools": profile.RoleText,
		"openai_codex_image": profile.RoleImage,
	} {
		if p, ok := profileset.Lookup(ref); !ok || p.Role != want {
			t.Errorf("%s: role %q, want %q", ref, p.Role, want)
		}
	}
}
