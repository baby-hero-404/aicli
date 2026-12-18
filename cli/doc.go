// Package cli is the boundary between aicli's core and the vendor CLIs it drives. Everything
// that differs per CLI sits behind Adapter: how its output is decoded, how its argv is built for
// streaming, a model, an output schema, a resumed session or a prompt on stdin, how a warm
// session turn is framed, which files it needs in its state directory, how its version and its
// quota and login failures read, and how it is installed. The core (run, rules, account,
// toolchain) never names a CLI, which an architecture test enforces.
//
// Built-in adapters live in cli/codex, cli/claude and cli/agy and are registered by
// cli/builtin. A caller can add a CLI by writing an Adapter (embedding Base for the defaults)
// and a profile.Profile and passing both to NewRegistry; no aicli file changes. aicli cannot
// verify a CLI it does not ship, so a caller-supplied profile's NoTools claim is never trusted
// by sandbox/host.
package cli
