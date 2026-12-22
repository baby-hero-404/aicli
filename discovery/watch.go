package discovery

import (
	"context"

	"github.com/baby-hero-404/aicli/account"
)

// Watch returns store with SignedIn and Removed called for every new login and removal made through
// it, whichever way the user signed in. Give the result to everything that stores accounts. A failure
// to update the model cache is logged; the login is stored all the same.
func (s *Service) Watch(store account.Store) account.Store { return &watched{Store: store, s: s} }

type watched struct {
	account.Store
	s *Service
}

func (w *watched) Put(ctx context.Context, acc account.Account, creds *account.Credentials, mode account.PutMode) (uint64, error) {
	rev, err := w.Store.Put(ctx, acc, creds, mode)
	if err == nil && mode != account.PutUpdate {
		w.note(ctx, acc.ID, w.s.SignedIn)
	}
	return rev, err
}

func (w *watched) Remove(ctx context.Context, id string, force bool) error {
	err := w.Store.Remove(ctx, id, force)
	if err == nil {
		w.note(ctx, id, w.s.Removed)
	}
	return err
}

func (w *watched) note(ctx context.Context, id string, f func(context.Context, string) error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	if err := f(ctx, id); err != nil {
		w.s.cfg.Logger.Warn("discovery: the model cache was not updated for a changed account", "account_id", id, "err", err)
	}
}
