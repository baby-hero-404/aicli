package account

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/baby-hero-404/aicli/internal/diag"
)

// ending is how a lease ended, as the store was told.
type ending struct {
	lease   *Lease
	model   string // whose cooldown it is; "" means the whole login's
	outcome Outcome
	files   map[string]string // login files the CLI rewrote, HOME-relative path -> content
	lost    bool              // the lease, while the CLI ran
	running bool              // the CLI's process may still run
	// saveErr and relErr are set by finish.
	saveErr, relErr error
}

// logState tells what a run changed about its login: one record per change, and none for a run that
// changed nothing. The errors in it are the store's.
func logState(ctx context.Context, base *slog.Logger, e ending) {
	log := leaseLogger(ctx, base, e.lease)
	tell := func(level slog.Level, state string, attrs ...slog.Attr) {
		log.LogAttrs(ctx, level, "account: state", append([]slog.Attr{slog.String("state", state)}, attrs...)...)
	}
	why := func(reason string) slog.Attr { return slog.String("reason", reason) }
	switch {
	case e.saveErr != nil:
		tell(slog.LevelError, "uncertain", why("refresh_not_stored"), slog.Any("err", errors.Join(e.saveErr, e.relErr)))
	case e.outcome.Uncertain && len(e.lease.Creds.Files) > 0:
		reason := "not_stopped"
		if e.lost {
			reason = "lease_lost"
		}
		tell(slog.LevelWarn, "uncertain", why(reason))
	case e.relErr != nil:
		tell(slog.LevelError, "unknown", why("not_released"), slog.Any("err", e.relErr))
	case len(e.files) > 0:
		tell(slog.LevelInfo, "refreshed")
	}
	if e.relErr != nil {
		return // the store has not recorded the rest
	}
	if e.outcome.QuotaExceeded {
		attrs := []slog.Attr{slog.String("scope", "login")}
		if e.model != "" {
			attrs = []slog.Attr{slog.String("scope", "model"), slog.String("model", e.model)}
			if g := e.outcome.QuotaGroup; g != "" {
				attrs = []slog.Attr{slog.String("scope", "group"), slog.String("model", e.model), slog.String("group", g)}
			}
		}
		if until := e.outcome.CooldownUntil; !until.IsZero() {
			attrs = append(attrs, slog.Time("until", until))
		}
		tell(slog.LevelWarn, "cooldown", attrs...)
	}
	if e.outcome.AuthInvalidConfirmed {
		tell(slog.LevelWarn, "quarantined", why("auth_invalid"))
	}
}

// logWait tells how long a call waited for a login. lease is nil if it got none.
func logWait(ctx context.Context, base *slog.Logger, lease *Lease, waited time.Duration) {
	leaseLogger(ctx, base, lease).LogAttrs(ctx, slog.LevelInfo, "account: waited",
		slog.Bool("leased", lease != nil), slog.Int64("lease_wait_ms", waited.Milliseconds()))
}

// leaseLogger returns base, or a silent logger, with the IDs of ctx and of lease, if any.
func leaseLogger(ctx context.Context, base *slog.Logger, lease *Lease) *slog.Logger {
	if base == nil {
		return slog.New(slog.DiscardHandler)
	}
	if lease != nil {
		ctx = diag.With(ctx, slog.String("account_id", lease.Account.ID),
			slog.String("provider", lease.Account.Provider), slog.String("lease_id", lease.ID))
	}
	return diag.Logger(ctx, base)
}
