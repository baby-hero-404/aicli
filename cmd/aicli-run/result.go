package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// resultFile is run.json. It never holds credential content, only the names of the files read.
type resultFile struct {
	Profile              string            `json:"profile"`
	Command              string            `json:"command,omitempty"`
	ExitCode             int               `json:"exit_code"`
	Success              bool              `json:"success"`
	Error                string            `json:"error,omitempty"`
	QuotaExceeded        bool              `json:"quota_exceeded"`
	AuthInvalid          bool              `json:"auth_invalid"`
	AuthInvalidConfirmed bool              `json:"auth_invalid_confirmed"`
	IdleTimeout          bool              `json:"idle_timeout"`
	LoopKilled           bool              `json:"loop_killed"`
	AwaitingInput        bool              `json:"awaiting_input"`
	DurationMS           int64             `json:"duration_ms"`
	ToolVersions         map[string]string `json:"tool_versions"`
	CredentialFiles      []string          `json:"credential_files"`
	WroteBack            string            `json:"wrote_back"`
	AICLICommit          commitInfo        `json:"aicli_commit"`
	SessionDir           string            `json:"session_dir,omitempty"`
}

func writeResult(path string, r resultFile) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// finishTrace turns the raw log the runtime streamed during the run (kept even when the run is
// killed) into trace.log with secrets removed, then deletes the raw file. When the runtime wrote
// nothing, fallback (the redacted output the runner returned) is used.
func finishTrace(outDir, rawPath, fallback string, s *scrubber) error {
	raw, err := os.ReadFile(rawPath)
	if err != nil {
		return err
	}
	text := string(raw)
	if text == "" {
		text = fallback
	}
	if err := os.WriteFile(filepath.Join(outDir, traceName), []byte(s.Scrub(text)), 0o600); err != nil {
		return err
	}
	return os.Remove(rawPath)
}
