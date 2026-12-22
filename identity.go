package aicli

import (
	"context"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/routing"
)

type subjectKey struct{}

// ContextWithSubject returns a context for SubjectFromContext.
func ContextWithSubject(ctx context.Context, s account.Subject) context.Context {
	return context.WithValue(ctx, subjectKey{}, s)
}

// SubjectFromContext is a Config.Identity for hosts that authenticate elsewhere, such as in
// transport/httpapi, and put the caller into the context. Without one the call is refused.
func SubjectFromContext(ctx context.Context) (account.Subject, error) {
	s, ok := ctx.Value(subjectKey{}).(account.Subject)
	if !ok {
		return account.Subject{}, routing.Fail(routing.KindUnauthenticated, "nobody is signed in")
	}
	return s, nil
}
