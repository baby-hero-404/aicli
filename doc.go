// Package aicli is the root of a toolkit for driving AI coding CLIs (claude, codex, agy) from a
// service. A Client answers a prompt, or runs a job in a sandbox, with whichever of the host's CLIs,
// models and logins may serve it:
//
//	client, err := aicli.NewClient(aicli.Config{ … })
//	res, err := client.Ask(ctx, "Summarize this text: …")
//	res, err = client.Ask(ctx, prompt, aicli.WithTier(model.High), aicli.WithProvider("codex"))
//
// The parts it is made of can be used without it: run starts one CLI, account shares logins between
// workers, discovery finds the models a login has, routing chooses among them, and conversation keeps
// sessions.
package aicli
