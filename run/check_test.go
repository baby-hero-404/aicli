package run

import (
	"context"
	"errors"
	"testing"

	"github.com/baby-hero-404/aicli/sandbox"
)

func TestCheck_ReportsTheLoginState(t *testing.T) {
	ok := &sandbox.CommandResult{}
	tests := []struct {
		name                                          string
		results                                       []*sandbox.CommandResult
		wantOK, wantChecked, wantInvalid, wantConfirm bool
		wantExit                                      int
	}{
		{"logged in", []*sandbox.CommandResult{ok, {Stdout: `{"loggedIn": true}`}}, true, true, false, false, 0},
		{"confirmed logout", []*sandbox.CommandResult{ok, {Stdout: `{"loggedIn": false}`}}, false, true, true, true, 0},
		{"check could not tell", []*sandbox.CommandResult{ok, {ExitCode: 3, Stderr: "boom"}}, false, false, false, false, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := baseReq(t)
			req.AuthCheckCommand = "claude auth status"
			runner, _ := newRunner(tt.results...)
			res, err := runner.Check(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if res.OK() != tt.wantOK || res.Checked != tt.wantChecked || res.AuthInvalid != tt.wantInvalid || res.AuthInvalidConfirmed != tt.wantConfirm || res.ExitCode != tt.wantExit {
				t.Errorf("res = %+v", res)
			}
		})
	}
}

// Checking a login can refresh it; the new file must reach the caller.
func TestCheck_ReturnsRefreshedFilesAndPassesCredentialEnv(t *testing.T) {
	req := baseReq(t)
	req.AuthCheckCommand = "claude auth status"
	req.CredentialEnv = map[string]string{"ANTHROPIC_API_KEY": "sk-key"}
	runner, rt := newRunner(&sandbox.CommandResult{}, &sandbox.CommandResult{
		Stdout:                 `{"loggedIn": true}`,
		UpdatedCredentialFiles: map[string]string{"/home/agent/.claude/.credentials.json": "fresh"},
	})
	res, err := runner.Check(context.Background(), req)
	if err != nil || !res.OK() {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if res.UpdatedCredentialFiles[".claude/.credentials.json"] != "fresh" {
		t.Errorf("UpdatedCredentialFiles = %v", res.UpdatedCredentialFiles)
	}
	for i, r := range rt.reqs {
		if r.CredentialEnv["ANTHROPIC_API_KEY"] != "sk-key" {
			t.Errorf("request %d did not carry the credential variable: %+v", i, r.CredentialEnv)
		}
	}
}

func TestCheck_RejectsAForeignCredentialVariable(t *testing.T) {
	req := baseReq(t)
	req.CredentialEnv = map[string]string{"PATH": "x"}
	runner, _ := newRunner()
	if _, err := runner.Check(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("err = %v, want ErrInvalidRequest", err)
	}
}

// A check that exits non-zero is read for one thing only: the vendor's own word that the login is
// dead. Anything less stays inconclusive, so a network fault never quarantines an account.
func TestCheck_NonZeroExit(t *testing.T) {
	// What `agy models` printed on agy 1.6.1 for a login the server refuses.
	const refused = "Fetching available models...\n" +
		`Error: Eligibility check failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist": oauth2: "invalid_grant" "Bad Request"`
	tests := []struct {
		name   string
		stderr string
		dead   bool
	}{
		{"login refused by the server", refused, true},
		{"signed out", "Error: Please sign in to view available models.", true},
		{"generic 401 only suggests it", "request failed: 401 unauthorized", false},
		{"network fault", `Error: Post "https://example.invalid": dial tcp: lookup example.invalid: no such host`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := baseReq(t)
			req.Profile, req.Command, req.AuthCheckCommand = "antigravity", "agy", "agy models"
			runner, _ := newRunner(&sandbox.CommandResult{}, &sandbox.CommandResult{ExitCode: 1, Stderr: tt.stderr})
			res, err := runner.Check(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if res.OK() || res.Checked || res.ExitCode != 1 || res.AuthInvalid != tt.dead || res.AuthInvalidConfirmed != tt.dead {
				t.Errorf("res = %+v, want dead = %v", res, tt.dead)
			}
		})
	}
}

// `codex login status` does not look at CODEX_API_KEY: with a key and no auth.json it prints
// "Not logged in" and exits 1 (measured on 0.177.3). That says nothing about the key.
func TestCheck_NonZeroExitSaysNothingAboutAnAPIKey(t *testing.T) {
	req := baseReq(t)
	req.Profile, req.Command, req.AuthCheckCommand = "openai_codex", "codex", "codex login status"
	req.CredentialEnv = map[string]string{"CODEX_API_KEY": "k"}
	req.NetworkMode = sandbox.NetworkModeBridge
	runner, _ := newRunner(&sandbox.CommandResult{}, &sandbox.CommandResult{ExitCode: 1, Stderr: "Not logged in"})
	res, err := runner.Check(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.OK() || res.AuthInvalid || res.AuthInvalidConfirmed {
		t.Errorf("res = %+v, want inconclusive", res)
	}
}
