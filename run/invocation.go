package run

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/profile"
)

// buildInvocation turns the request into the command to start: the prompt's way in, the arguments, the
// files that the CLI reads from the state directory, and the decoder of what it prints.
func (c *call) buildInvocation() error {
	input := []byte(c.req.Prompt)
	baseArgs := c.req.Args
	if c.req.PromptViaStdin {
		// A built-in invocation may need its own argv for stdin input (codex takes "-", agy's -p
		// consumes a value and only stream-json reads stdin). A setup or cleanup does not change that.
		if p := c.named; c.known && c.req.Command == p.Command && slices.Equal(c.req.Args, p.Args) {
			if sp, ok := c.namedAdapter.(cli.StdinPrompter); ok {
				var err error
				if baseArgs, input, err = sp.StdinPrompt(c.req.Profile, p, c.req.Args, c.req.Prompt); err != nil {
					return fmt.Errorf("run: encode stdin: %w", err)
				}
			}
		}
	}
	// Arguments that still name the prompt file mean that the CLI reads the file instead.
	viaStdin := c.req.PromptViaStdin && !slices.ContainsFunc(baseArgs, hasPromptFile)
	// A stdin run with nothing to script needs no shell and no prompt file: the CLI is started
	// directly and the prompt is handed over in memory.
	direct := viaStdin && c.req.Setup == "" && c.req.Cleanup == "" && len(c.req.CaptureFiles) == 0
	if !direct {
		if err := os.WriteFile(filepath.Join(c.hostState, "prompt.md"), input, 0o644); err != nil {
			return fmt.Errorf("run: write prompt file: %w", err)
		}
	}
	args, err := c.arguments(baseArgs)
	if err != nil {
		return err
	}
	if c.known {
		onEvent := c.req.OnEvent
		if c.req.OnDecodedEvent != nil {
			onEvent = c.req.OnDecodedEvent
		}
		if dec, ok := cli.DecoderFor(c.namedAdapter, args); ok {
			c.sink = &eventSink{decoder: dec, onEvent: onEvent, expected: c.req.ResumeSessionID, redactor: c.redactor, onSession: c.req.OnSession, onlyTools: c.named.OnlyTools}
		} else if c.req.OnEvent != nil {
			return errNoStreaming(c.req.Profile)
		}
	}
	if sp, ok := c.adapter.(cli.StatePreparer); ok {
		if err := sp.PrepareState(c.registered, c.prof, cli.StateRequest{Model: c.req.Model}, c.hostState); err != nil {
			return fmt.Errorf("run: prepare CLI state: %w", err)
		}
	}

	invocation := make([]string, 0, len(args)+1)
	invocation = append(invocation, shellQuote(c.req.Command))
	for _, a := range args {
		invocation = append(invocation, shellQuote(a))
	}
	if viaStdin && !direct {
		invocation = append(invocation, "<", shellQuote(c.layout.State+"/prompt.md"))
	}
	c.quoted = strings.Join(invocation, " ")
	if !direct {
		c.command = []string{"bash", "-lc", c.script()}
		return nil
	}
	c.command, c.stdin = append([]string{c.req.Command}, args...), input
	if c.stdin == nil {
		c.stdin = []byte{}
	}
	return nil
}

// arguments completes the CLI's arguments: placeholders, model, effort, schema, pictures, streaming, resuming and the
// caller's own, in this order.
func (c *call) arguments(baseArgs []string) ([]string, error) {
	args := make([]string, 0, len(baseArgs)+len(c.req.ExtraArgs)+2)
	for _, a := range baseArgs {
		a = strings.ReplaceAll(a, "{prompt_file}", c.layout.State+"/prompt.md")
		a = strings.ReplaceAll(a, "{state_dir}", c.layout.State)
		a = strings.ReplaceAll(a, "{workdir}", c.workDir)
		args = append(args, a)
	}
	if c.req.Model != "" || c.req.Effort != "" || len(c.req.OutputSchema) > 0 {
		if !c.known {
			return nil, fmt.Errorf("%w: Model, Effort and OutputSchema need a known profile, got %q", ErrInvalidRequest, c.req.Profile)
		}
		if c.req.Model != "" {
			ms, ok := c.namedAdapter.(cli.ModelSelector)
			if !ok {
				return nil, fmt.Errorf("%w: model: %w", ErrInvalidRequest, cli.ErrUnsupported)
			}
			var err error
			if args, err = ms.WithModel(args, c.req.Model); err != nil {
				return nil, fmt.Errorf("%w: model: %v", ErrInvalidRequest, err)
			}
		}
		if c.req.Effort != "" {
			es, ok := c.namedAdapter.(cli.EffortSelector)
			if !ok {
				return nil, fmt.Errorf("%w: effort: %w", ErrInvalidRequest, cli.ErrUnsupported)
			}
			var err error
			if args, err = es.WithEffort(args, c.req.Effort); err != nil {
				return nil, fmt.Errorf("%w: effort: %v", ErrInvalidRequest, err)
			}
		}
		if len(c.req.OutputSchema) > 0 && c.named.OutputSchemaFlag != "" {
			sd, ok := c.namedAdapter.(cli.SchemaDeliverer)
			if !ok {
				return nil, fmt.Errorf("%w: output schema: %w", ErrInvalidRequest, cli.ErrUnsupported)
			}
			value, err := schemaValue(c.named, c.req.OutputSchema, c.hostState, c.layout.State)
			if err != nil {
				return nil, err
			}
			if args, err = sd.WithOutputSchema(c.named, args, value); err != nil {
				return nil, fmt.Errorf("%w: output schema: %v", ErrInvalidRequest, err)
			}
			c.schemaApplied = true
		}
	}
	if len(c.req.InputImages) > 0 {
		var paths []string
		for i, b := range c.req.InputImages {
			name := fmt.Sprintf("input-%d%s", i+1, imageExt(b))
			if err := os.WriteFile(filepath.Join(c.hostState, name), b, 0o644); err != nil {
				return nil, fmt.Errorf("run: write picture: %w", err)
			}
			paths = append(paths, c.layout.State+"/"+name)
		}
		var err error
		if args, err = c.adapter.(cli.PictureTaker).WithPictures(args, paths); err != nil { // checked by validate
			return nil, fmt.Errorf("%w: pictures: %v", ErrInvalidRequest, err)
		}
	}
	if c.req.OnEvent != nil {
		st, ok := c.namedAdapter.(cli.Streamer)
		if !c.known || !ok {
			return nil, errNoStreaming(c.req.Profile)
		}
		var err error
		if args, err = st.StreamingArgs(c.named, args); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidRequest, err)
		}
	}
	if c.req.ResumeSessionID != "" {
		var err error
		if args, err = c.reg.ResumeInvocation(c.req.Profile, c.req.ResumeSessionID, args); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidRequest, err)
		}
	}
	return append(args, c.req.ExtraArgs...), nil
}

// script is the shell script of a run that needs one: setup, CLI, capture and cleanup, ending with the
// CLI's exit status.
func (c *call) script() string {
	var capture strings.Builder
	for _, rel := range c.req.CaptureFiles {
		abs := c.workDir + "/" + strings.TrimPrefix(rel, "/")
		fmt.Fprintf(&capture, " ; echo %s ; if [ -f %s ]; then base64 %s; fi ; echo %s",
			shellQuote(captureStart+rel), shellQuote(abs), shellQuote(abs), shellQuote(captureEnd))
	}
	setup := ""
	if c.req.Setup != "" {
		setup = c.req.Setup + " && "
	}
	cleanup := ""
	if c.req.Cleanup != "" {
		cleanup = c.req.Cleanup + "; "
	}
	return fmt.Sprintf("cd %s && %s%s; status=$?%s; %sexit $status",
		shellQuote(c.workDir), setup, c.quoted, capture.String(), cleanup)
}

// schemaValue returns what the profile's schema flag takes: a path to schema.json in the state
// directory ("file"), or the compact JSON ("inline", the default).
func schemaValue(p profile.Profile, schema json.RawMessage, hostState, containerState string) (string, error) {
	var compact bytes.Buffer
	if err := json.Compact(&compact, schema); err != nil {
		return "", fmt.Errorf("%w: OutputSchema: %v", ErrInvalidRequest, err)
	}
	if p.OutputSchemaMode != "file" {
		return compact.String(), nil
	}
	if err := os.WriteFile(filepath.Join(hostState, "schema.json"), compact.Bytes(), 0o644); err != nil {
		return "", fmt.Errorf("run: write output schema: %w", err)
	}
	return containerState + "/schema.json", nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func hasPromptFile(arg string) bool { return strings.Contains(arg, "{prompt_file}") }
