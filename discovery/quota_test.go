package discovery_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

// quotaRunner is a fakeRunner that can read quotas of version 1.0.0.
type quotaRunner struct {
	*fakeRunner
	unsupported bool
	read        func() (*run.QuotaResult, error)
	reads       int
}

func (r *quotaRunner) QuotaVerified(_, version string) (bool, error) {
	if r.unsupported {
		return false, cli.ErrUnsupported
	}
	return version == "1.0.0", nil
}

func (r *quotaRunner) ReadQuota(context.Context, run.ModelsRequest) (*run.QuotaResult, error) {
	r.reads++
	return r.read()
}

func TestQuota(t *testing.T) {
	full := 100.0
	limits := []cli.QuotaLimit{{Name: "all", Scope: cli.QuotaScopeLogin, UsedPercent: &full}}
	setup := func(t *testing.T) (*fixture, *quotaRunner) {
		f := newFixture(t, nil)
		q := &quotaRunner{fakeRunner: f.runner, read: func() (*run.QuotaResult, error) {
			return &run.QuotaResult{Version: "1.0.0", Limits: limits, UpdatedCredentialFiles: map[string]string{file: "t2"}}, nil
		}}
		f.restart(func(c *discovery.Config) { c.Runner = q })
		f.signIn("x", "t", account.PutCreate)
		return f, q
	}

	t.Run("read changes nothing but the login files", func(t *testing.T) {
		f, _ := setup(t)
		before := mustGet(f, "x")
		f.clock.Advance(time.Minute)
		got, err := f.svc.Quota(f.ctx, "x")
		if err != nil || len(got.Limits) != 1 || *got.Limits[0].UsedPercent != 100 || !got.At.Equal(f.clock.Now()) || got.Version != "1.0.0" {
			t.Fatalf("quota = %+v, %v", got, err)
		}
		after := mustGet(f, "x")
		if f.token("x") != "t2" || !after.CooldownUntil.IsZero() || after.AuthInvalid || !after.LastSelectedAt.Equal(before.LastSelectedAt) || after.ActiveLeases != 0 {
			t.Errorf("after = %+v", after)
		}
		if _, err := f.store.Acquire(f.ctx, account.AcquireRequest{Provider: provider}); err != nil {
			t.Errorf("a used-up limit stopped the login: %v", err)
		}
	})
	t.Run("files are stored after a failure too", func(t *testing.T) {
		f, q := setup(t)
		q.read = func() (*run.QuotaResult, error) {
			return &run.QuotaResult{UpdatedCredentialFiles: map[string]string{file: "t2"}}, cli.ModelProbeFailure(cli.ModelProbeAuth, "x")
		}
		if _, err := f.svc.Quota(f.ctx, "x"); cli.ModelProbeClassOf(err) != cli.ModelProbeAuth {
			t.Errorf("err = %v", err)
		}
		if f.token("x") != "t2" || mustGet(f, "x").AuthInvalid {
			t.Errorf("account = %+v", mustGet(f, "x"))
		}
	})
	t.Run("a process that may still run", func(t *testing.T) {
		f, q := setup(t)
		q.read = func() (*run.QuotaResult, error) { return nil, sandbox.ErrNotStopped }
		if _, err := f.svc.Quota(f.ctx, "x"); !errors.Is(err, sandbox.ErrNotStopped) || !mustGet(f, "x").Uncertain {
			t.Errorf("err = %v", err)
		}
		if _, err := f.svc.Quota(f.ctx, "x"); !errors.Is(err, discovery.ErrUnavailable) || q.reads != 1 {
			t.Errorf("uncertain login: %v, %d reads", err, q.reads)
		}
	})
	for _, tt := range []struct {
		name   string
		change func(*fixture, *quotaRunner)
		want   error
	}{
		{"in use", func(f *fixture, _ *quotaRunner) {
			if _, err := f.store.Acquire(f.ctx, account.AcquireRequest{Provider: provider}); err != nil {
				f.t.Fatal(err)
			}
		}, discovery.ErrBusy},
		{"no such reading", func(_ *fixture, q *quotaRunner) { q.unsupported = true }, cli.ErrUnsupported},
		{"unverified version", func(f *fixture, _ *quotaRunner) { f.runner.version = "1.0.1" }, cli.ErrUnsupported},
		{"unknown account", func(f *fixture, _ *quotaRunner) { _ = f.store.Remove(f.ctx, "x", false) }, account.ErrNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, q := setup(t)
			tt.change(f, q)
			if _, err := f.svc.Quota(f.ctx, "x"); !errors.Is(err, tt.want) || q.reads != 0 {
				t.Errorf("err = %v, want %v; %d reads", err, tt.want, q.reads)
			}
		})
	}
	t.Run("nothing else reads it", func(t *testing.T) {
		f, q := setup(t)
		f.due()
		if q.reads != 0 {
			t.Errorf("%d reads", q.reads)
		}
	})
}
