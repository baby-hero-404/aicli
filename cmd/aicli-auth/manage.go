package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/filestore"
)

// state is the state of an account for list, with everything on it that rests.
func state(a account.Account, now time.Time) string {
	switch {
	case a.Corrupt:
		return "corrupt"
	case a.Disabled:
		return "disabled"
	case a.AuthInvalid:
		return "auth_invalid"
	case a.Uncertain:
		return "uncertain"
	case now.Before(a.CooldownUntil):
		return "cooldown until " + a.CooldownUntil.UTC().Format(time.RFC3339)
	}
	// All of them: a run can be refused for a model's own rest while another group rests too.
	var cooling []string
	add := func(rests map[string]time.Time, what string) {
		for _, name := range slices.Sorted(maps.Keys(rests)) {
			if until := rests[name]; now.Before(until) {
				cooling = append(cooling, name+what+" cooling until "+until.UTC().Format(time.RFC3339))
			}
		}
	}
	add(a.GroupCooldowns, " models")
	add(a.ModelCooldowns, "")
	if len(cooling) > 0 {
		return "ok (" + strings.Join(cooling, ", ") + ")"
	}
	return "ok"
}

func (c *cmdEnv) list(args []string) error {
	fs := newFlags("list")
	provider := fs.String("provider", "", "only this provider, e.g. cli:codex")
	if err := parse(fs, args); err != nil {
		return err
	}
	s, err := c.open()
	if err != nil {
		return err
	}
	accs, err := s.List(c.ctx, account.Filter{Provider: *provider, IncludeDisabled: true})
	if err != nil {
		return fmt.Errorf("list the accounts: %w", err)
	}
	w := tabwriter.NewWriter(c.out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tPROVIDER\tPROFILE\tSTATE\tLEASES\tPRIORITY\tMODELS\tSCOPE\tOWNER\tLABEL\tREVISION")
	now := time.Now()
	for _, a := range accs {
		if a.Corrupt {
			fmt.Fprintf(w, "%s\t-\t-\tcorrupt\t-\t-\t-\t-\t-\t-\t-\n", a.ID)
			continue
		}
		models := "any"
		if len(a.Models) > 0 {
			models = strings.Join(a.Models, ",")
		}
		scope := string(a.EffectiveScope())
		if a.Scope == account.ScopeGroup {
			scope += ":" + strings.Join(a.Groups, ",")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%d\t%s\t%s\t%s\t%s\t%d\n", a.ID, a.Provider, a.Profile, state(a, now),
			a.ActiveLeases, a.Priority, models, scope, dash(a.Owner), dash(a.Label), a.Revision)
	}
	return w.Flush()
}

// update changes the metadata of one account: read, change, store with the revision it was read
// at, and again if another writer got there first.
func (c *cmdEnv) update(id string, change func(*account.Account)) error {
	s, err := c.open()
	if err != nil {
		return err
	}
	for range 3 {
		acc, _, err := s.Get(c.ctx, id)
		if errors.Is(err, account.ErrNotFound) {
			return usagef("no account %q", id)
		}
		if err != nil {
			return err
		}
		change(&acc)
		_, err = s.Put(c.ctx, acc, nil, account.PutUpdate)
		if errors.Is(err, account.ErrRevisionConflict) {
			continue
		}
		return err
	}
	return fmt.Errorf("account %q keeps changing; try again", id)
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// set changes the access, display name or priority of an account; a flag not given keeps its
// stored value.
func (c *cmdEnv) set(args []string) error {
	fs := newFlags("set")
	id := fs.String("id", "", "account ID (required)")
	priority := fs.Int("priority", 0, "lower is used first")
	var owner, scope, groups, label string
	registerAccess(fs, &owner, &scope, &groups, &label)
	if err := parse(fs, args); err != nil {
		return err
	}
	if *id == "" {
		return usagef("set: --id is required")
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if len(given) == 1 {
		return usagef("set: give at least one of --label, --scope, --groups, --owner, --priority")
	}
	var invalid error
	err := c.update(*id, func(a *account.Account) {
		if given["owner"] {
			a.Owner = owner
		}
		if given["scope"] {
			a.Scope = account.Scope(scope)
			if a.Scope != account.ScopeGroup && !given["groups"] {
				a.Groups = nil
			}
		}
		if given["groups"] {
			a.Groups = splitList(groups)
		}
		if given["label"] {
			a.Label = label
		}
		if given["priority"] {
			a.Priority = *priority
		}
		invalid = checkAccess(*a)
	})
	if invalid != nil {
		return invalid
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, "updated %s\n", *id)
	return nil
}

func idFlag(name string, args []string) (string, error) {
	fs := newFlags(name)
	id := fs.String("id", "", "account ID (required)")
	if err := parse(fs, args); err != nil {
		return "", err
	}
	if *id == "" {
		return "", usagef("%s: --id is required", name)
	}
	return *id, nil
}

func (c *cmdEnv) setDisabled(args []string, disabled bool) error {
	name := "enable"
	if disabled {
		name = "disable"
	}
	id, err := idFlag(name, args)
	if err != nil {
		return err
	}
	if err := c.update(id, func(a *account.Account) { a.Disabled = disabled }); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "%sd %s\n", name, id)
	return nil
}

func (c *cmdEnv) clearCooldown(args []string) error {
	id, err := idFlag("clear-cooldown", args)
	if err != nil {
		return err
	}
	if err := c.update(id, func(a *account.Account) {
		a.CooldownUntil, a.ModelCooldowns, a.GroupCooldowns = time.Time{}, nil, nil
	}); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "cleared the cooldowns of %s\n", id)
	return nil
}

func (c *cmdEnv) remove(args []string) error {
	fs := newFlags("remove")
	id := fs.String("id", "", "account ID (required)")
	force := fs.Bool("force", false, "remove even while a run holds a lease on it")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *id == "" {
		return usagef("remove: --id is required")
	}
	s, err := c.open()
	if err != nil {
		return err
	}
	switch err := s.Remove(c.ctx, *id, *force); {
	case errors.Is(err, account.ErrNotFound):
		return usagef("no account %q", *id)
	case errors.Is(err, account.ErrLeaseActive):
		return fmt.Errorf("account %q is in use by a run; wait for it, or pass --force to remove it anyway", *id)
	case err != nil:
		return fmt.Errorf("remove the account: %w", err)
	}
	fmt.Fprintf(c.out, "removed %s\n", *id)
	return nil
}

// encrypt rewrites every plaintext record encrypted. It needs a passphrase file, so a store
// that is not meant to be encrypted is never touched by mistake.
func (c *cmdEnv) encrypt(args []string) error {
	fs := newFlags("encrypt")
	if err := parse(fs, args); err != nil {
		return err
	}
	if c.d.getenv(filestore.PassphraseFileEnv) == "" {
		return usagef("encrypt: set %s to a file holding the passphrase (mode 0600)", filestore.PassphraseFileEnv)
	}
	c.models = "" // records change their form only
	s, err := c.open()
	if err != nil {
		return err
	}
	sealer, ok := s.(interface {
		Seal(context.Context) (int, error)
	})
	if !ok {
		return errors.New("encrypt: this store cannot encrypt")
	}
	n, err := sealer.Seal(c.ctx)
	if err != nil {
		return fmt.Errorf("encrypt: %w", err)
	}
	fmt.Fprintf(c.out, "encrypted %d record(s)\n", n)
	return nil
}
