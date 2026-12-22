// Package cli is the boundary between aicli's core and the vendor CLIs it drives. Everything
// that differs per CLI sits behind Adapter: how its output is decoded, how its argv is built for
// streaming, a model, an output schema, a resumed session or a prompt on stdin, how a warm
// session turn is framed, which files it needs in its state directory, how its version and its
// quota and login failures read, and how it is installed. The core (run, rules, account,
// toolchain) never names a CLI, which an architecture test enforces.
//
// Adapter is the small mandatory part; model selection, effort, streaming, resume and the rest are
// optional interfaces a consumer asks for, so an adapter never pretends to support something.
//
// The set of CLIs is closed: cli/{codex,claude,agy} hold the adapters, each with its profiles and
// decoder beside it, and cli/builtin assembles them. There is no registration from outside. Adding
// a CLI means adding its package and listing it in cli/builtin and cli/profileset.
package cli
