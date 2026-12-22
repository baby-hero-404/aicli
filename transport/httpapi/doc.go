// Package httpapi exposes an aicli.Client as a REST + Server-Sent Events API that a host mounts into its
// own router:
//
//	h, err := httpapi.NewHandler(httpapi.Config{Client: client, Subject: subjectOfRequest})
//	mux.Handle("/api/aicli/", http.StripPrefix("/api/aicli", h))
//
// Clients choose a route with keys from GET /models, which are good only for the caller they were made
// for. Errors carry a routing.Kind as their code.
//
// With Service and Authenticate instead of Client and Subject it serves a conversation.Service whose
// conversations have a fixed profile.
//
// The host supplies authentication and, through the Client or the Service, authorization and storage. The
// handler never touches the host's database and never accepts anything from a client that could change how
// a CLI is executed: request bodies are decoded strictly and carry only a prompt, the name of an allowed
// profile, choice keys, a task key, a title and an idempotency key.
package httpapi
