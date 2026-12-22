// Package routing decides which CLI, model and effort serve a call. It resolves layers of settings,
// checks a selection against what the host permits and the logins offer, and returns the candidates in
// the order in which they may be tried.
//
// It runs nothing: a Plan is a list, not a reservation. It never sees a prompt or a credential, and it
// never guesses: a name that matches nothing is an error, not a similar name.
package routing
