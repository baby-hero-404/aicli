// Package discovery finds out which models each stored login may use, keeps the answer and shows it.
//
// Service.Refresh asks a login's CLI under an exclusive lease. Service.RefreshDue does that for every
// login whose list is due and is meant for package janitor. Service.View and List only read: they
// never start or await a refresh.
//
// Only a complete list that a recorded signal proves to be the account's own (model.SourceLive)
// makes models available or takes them away. Any other answer is kept as an observation for
// diagnosis. A failure never changes or prolongs the last live list.
package discovery
