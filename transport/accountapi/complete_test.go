package accountapi_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/capture"
	"github.com/baby-hero-404/aicli/capture/ticket"
	"github.com/baby-hero-404/aicli/transport/accountapi"
)

var errDisk = errors.New("disk full")

// putFails is a store that cannot write.
type putFails struct{ account.Store }

func (putFails) Put(context.Context, account.Account, *account.Credentials, account.PutMode) (uint64, error) {
	return 0, errDisk
}

// CompleteLogin says at which stage it failed and for which account, for the terminal's record.
func TestCompleteLoginSaysWhereItFailed(t *testing.T) {
	const file = ".gemini/antigravity-cli/antigravity-oauth-token"
	login := map[string]string{file: secret}
	for name, tt := range map[string]struct {
		files map[string]string
		value string
		stage string
		cause error
	}{
		"no login files":  {files: map[string]string{".bashrc": "x"}, stage: capture.StageValidate},
		"a broken ticket": {files: login, value: "{", stage: capture.StageValidate},
		"store":           {files: login, stage: capture.StageStore, cause: errDisk},
	} {
		t.Run(name, func(t *testing.T) {
			tickets := ticket.NewMemory(time.Minute)
			e := newEnv(t, func(c *accountapi.Config) {
				c.PTYLogin, c.Tickets, c.Store = true, tickets, putFails{c.Store}
			})
			var tk struct{ Ticket, AccountID string }
			e.do(alice, "POST", "/login/ticket", `{"profile":"antigravity","label":"Laptop"}`).decode(t, &tk)
			got, _, _ := tickets.Consume(context.Background(), tk.Ticket, accountapi.TicketScope)
			want := tk.AccountID
			if tt.value != "" {
				got.Value, want = tt.value, ""
			}
			err := e.h.CompleteLogin(got, capture.Result{Files: tt.files})
			var ce *capture.CompleteError
			if !errors.As(err, &ce) || ce.Stage != tt.stage || ce.AccountID != want {
				t.Fatalf("err %#v", err)
			}
			if tt.cause != nil && !errors.Is(err, tt.cause) {
				t.Errorf("err %v, want %v", err, tt.cause)
			}
		})
	}
}
