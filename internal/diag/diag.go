// Package diag carries log attributes in a context, so that every record written on behalf of one
// request can be found by the same ID. Components keep the logger that their Config gives them; there is
// no global logger and no handler for the host to install.
//
// Attributes are IDs and names from the configuration, never text of a user, a CLI or a login.
package diag

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"slices"
)

type key struct{}

// With returns a context with attrs added to the attributes of ctx, in place of those with the same key.
// They survive context.WithoutCancel, so work that outlives a request keeps them.
func With(ctx context.Context, attrs ...slog.Attr) context.Context {
	kept := slices.DeleteFunc(slices.Clone(attributes(ctx)), func(old slog.Attr) bool {
		return slices.ContainsFunc(attrs, func(a slog.Attr) bool { return a.Key == old.Key })
	})
	return context.WithValue(ctx, key{}, slices.Concat(kept, attrs))
}

// NewID returns 128 random bits in hex, for a request or a call.
func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

// EnsureID returns id, or a new one if id is not well formed: 1 to 128 letters, digits, ".", "_" or "-".
func EnsureID(id string) string {
	if id == "" || len(id) > 128 {
		return NewID()
	}
	for _, c := range []byte(id) {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '.', c == '_', c == '-':
		default:
			return NewID()
		}
	}
	return id
}

// Logger returns base with the attributes of ctx.
func Logger(ctx context.Context, base *slog.Logger) *slog.Logger {
	attrs := attributes(ctx)
	if len(attrs) == 0 {
		return base
	}
	return slog.New(base.Handler().WithAttrs(attrs))
}

// Value returns the attribute of ctx with this key, or "".
func Value(ctx context.Context, key string) string {
	for _, a := range attributes(ctx) {
		if a.Key == key {
			return a.Value.String()
		}
	}
	return ""
}

func attributes(ctx context.Context) []slog.Attr {
	attrs, _ := ctx.Value(key{}).([]slog.Attr)
	return attrs
}
