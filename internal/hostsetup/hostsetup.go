// Package hostsetup opens the file stores of an aicli.Client. The programs of this repository that keep
// their state in one directory share it, so that they agree on where each part is.
//
// Who the caller is, what they may use, which workspaces there are and where CLI sessions live belong to
// each program. A host outside this module opens the three stores itself: each is one call.
package hostsetup

import (
	"fmt"
	"path/filepath"

	"github.com/baby-hero-404/aicli/conversation"
	convstore "github.com/baby-hero-404/aicli/conversation/filestore"
	"github.com/baby-hero-404/aicli/discovery"
	modelstore "github.com/baby-hero-404/aicli/discovery/filestore"
	"github.com/baby-hero-404/aicli/routing"
	policystore "github.com/baby-hero-404/aicli/routing/filestore"
)

const (
	models        = "models"
	policy        = "routing"
	conversations = "conversations"
)

// Parts returns the names of the directories that Files makes.
func Parts() []string { return []string{models, policy, conversations} }

// Stores are what an aicli.Client remembers, besides its accounts.
type Stores struct {
	Models        discovery.ModelCacheStore
	Policy        routing.PolicyStore
	Conversations conversation.RoutingStore
}

// Files opens the stores under dir, each in a directory of its own.
func Files(dir string) (Stores, error) {
	m, err := modelstore.New(filepath.Join(dir, models))
	if err != nil {
		return Stores{}, fmt.Errorf("open the model lists: %w", err)
	}
	p, err := policystore.New(filepath.Join(dir, policy))
	if err != nil {
		return Stores{}, fmt.Errorf("open the routing settings: %w", err)
	}
	c, err := convstore.New(filepath.Join(dir, conversations))
	if err != nil {
		return Stores{}, fmt.Errorf("open the conversations: %w", err)
	}
	return Stores{Models: m, Policy: p, Conversations: c}, nil
}
