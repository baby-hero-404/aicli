// Package agyprofile holds the built-in profiles of Antigravity's agy CLI. It is plain data with no
// dependency on the adapter, so that sandbox can check a run against it.
package agyprofile

import "github.com/baby-hero-404/aicli/profile"

// All returns the profiles by ref. The result is built anew on every call, so a caller may keep
// and change it.
func All() map[string]profile.Profile {
	return map[string]profile.Profile{
		"antigravity": {
			CLI:         "agy",
			DisplayName: "Antigravity",
			Role:        profile.RoleAgent,
			Command:     "agy",
			// agy's flag parser is Go stdlib `flag` (its --help text is the
			// literal flag.PrintDefaults() format), where -p/--print/--prompt is
			// a value flag: whatever token immediately follows -p becomes its
			// value (the prompt), not the next positional. With
			// {"-p", "--dangerously-skip-permissions", instruction} the CLI
			// literally used "--dangerously-skip-permissions" as the prompt —
			// confirmed from a real run's captured output, which was agy
			// explaining that flag instead of analyzing the repo (the
			// requested output file was never written). -p's value must be the
			// very next arg, so boolean flags go first. The real binary is
			// `agy` (not `antigravity`) and `-p` must sit immediately before the prompt.
			// --output-format json appended last, same rationale/placement as
			// claude_code above.
			Args: []string{"--dangerously-skip-permissions", "-p", profile.PromptFileInstruction, "--output-format", "json"},
			// "agy models" needs a signed-in account: logged out it exits 1 with "Please sign in"
			// (verified against the real binary). "agy --version" always succeeds, so it would let a
			// logged-out credential through, after which a run blocks waiting for an auth code.
			AuthCheckCommand:   "agy models",
			TimeoutMinutes:     profile.DefaultTimeoutMinutes,
			CredentialProvider: "cli:antigravity",
			StateDirs:          []string{".gemini"},
			StreamArgs:         streamArgs(),
			// Recorded 2026-12-19 from a login inside a container (agy 1.6.1): the OAuth token is a file.
			CredentialFiles:   []string{loginFile},
			CredentialAliases: loginAliases(),
			CredentialMarkers: loginMarkers(),
			// Prints the link and takes the code back in the terminal (agy 1.6.1 --help).
			RemoteLoginCommand: []string{"agy", "login", "--no-browser"},
			SignInHosts:        []string{"accounts.google.com"},
		},
		"antigravity_notools": {
			CLI:         "agy",
			DisplayName: "Antigravity",
			Role:        profile.RoleText,
			Command:     "agy",
			// NoTools stays false until a pinned agy binary is shown, with canary files, to run no
			// tool and load no MCP server from the workspace (docs/openspecs/aicli-v0.4). NoTools
			// lets sandbox/host run a profile with no container, so it must not be claimed unproven.
			NoTools:            false,
			Args:               []string{"--disable-slash-commands", "--output-format", "json", "-p", profile.PromptFileInstruction},
			AuthCheckCommand:   "agy models",
			TimeoutMinutes:     profile.DefaultTimeoutMinutes,
			CredentialProvider: "cli:antigravity",
			StateDirs:          []string{".gemini"},
			StreamArgs:         streamArgs(),
			// Recorded 2026-12-19 from a login inside a container (agy 1.6.1): the OAuth token is a file.
			CredentialFiles:   []string{loginFile},
			CredentialAliases: loginAliases(),
			CredentialMarkers: loginMarkers(),
			// Prints the link and takes the code back in the terminal (agy 1.6.1 --help).
			RemoteLoginCommand: []string{"agy", "login", "--no-browser"},
			SignInHosts:        []string{"accounts.google.com"},
			// Verified against the real binary (2026-10-31): agy prints {"event":"init",…} as soon
			// as it is ready, before any stdin data — run.Session.Ready() waits for that line. A
			// turn on an already-ready process measured ~2.7-3.2s vs ~11s cold spawn-to-ready, so
			// this is the profile the warm pool actually targets.
			SessionArgs: []string{"--sandbox", "--disable-slash-commands", "--input-format", "stream-json", "--output-format", "stream-json", "-p", ""},
		},
	}
}

const loginFile = ".gemini/antigravity-cli/antigravity-oauth-token"

// loginAliases names the file a login of agy 1.6.1 writes (recorded 2026-12-23). That binary
// still signs in from the CredentialFiles name alone, so the login is staged under it.
func loginAliases() map[string]string {
	return map[string]string{loginFile: loginFile + "-unified"}
}

// loginMarkers names the empty file agy leaves once it has refreshed a login. With it there, agy reads
// the "-unified" name alone and calls anyone else signed out (recorded on 1.6.1 and 1.6.3).
func loginMarkers() map[string]string {
	return map[string]string{loginFile: loginFile + "-unified-session"}
}

// streamArgs makes agy print NDJSON events instead of one summary object. Replaces
// "--output-format json".
func streamArgs() []string { return []string{"--output-format", "stream-json"} }
