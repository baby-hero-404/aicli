package codexmodels

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/internal/modelstest"
)

func playQuota(output []byte) ([]string, []cli.QuotaLimit, error) {
	d := NewQuota(version)
	sent := []string{string(d.Open())}
	for line := range bytes.Lines(output) {
		reply, done, err := d.Line(line)
		if err != nil {
			return sent, nil, err
		}
		if len(reply) > 0 {
			sent = append(sent, string(reply))
		}
		if done {
			break
		}
	}
	l, err := d.Limits()
	return sent, l, err
}

// The recording is the pinned codex in a container with no network and no login.
func TestRecordedSignedOutQuota(t *testing.T) {
	sent, _, err := playQuota(modelstest.File(t, "testdata/quota-signedout-0.177.3.jsonl"))
	if cli.ModelProbeClassOf(err) != cli.ModelProbeAuth {
		t.Errorf("err = %v", err)
	}
	if len(sent) != 2 || !strings.Contains(sent[1], `"method":"account/rateLimits/read"`) {
		t.Errorf("sent = %v", sent)
	}
}

// The answers follow the schema that codex 0.177.3 generates; none was recorded with a login.
func TestQuota(t *testing.T) {
	percent := func(v float64) *float64 { return &v }
	reset := time.Unix(1_800_000_000, 0).UTC()
	for _, tt := range []struct {
		name, answer string
		want         []cli.QuotaLimit
		class        cli.ModelProbeClass
	}{
		{"one bucket", `{"id":2,"result":{"rateLimits":{"limitId":"codex","primary":{"usedPercent":25,"windowDurationMins":300,"resetsAt":1800000000},"secondary":{"usedPercent":100}}}}`,
			[]cli.QuotaLimit{
				{Name: "codex", Scope: cli.QuotaScopeLogin, UsedPercent: percent(25), Window: 5 * time.Hour, ResetsAt: reset},
				{Name: "codex", Scope: cli.QuotaScopeLogin, UsedPercent: percent(100)},
			}, ""},
		{"several buckets", `{"id":2,"result":{"rateLimits":{"limitId":"codex","primary":{"usedPercent":1}},"rateLimitsByLimitId":{
			"other":{"primary":{"usedPercent":3}},"codex":{"primary":{"usedPercent":1}},"m":{"limitName":"Model M","normalModelSlug":"model-m","primary":{"usedPercent":2}}}}}`,
			[]cli.QuotaLimit{
				{Name: "codex", Scope: cli.QuotaScopeLogin, UsedPercent: percent(1)},
				{Name: "Model M", Scope: cli.QuotaScopeModel, Model: "model-m", UsedPercent: percent(2)},
				{Name: "other", Scope: cli.QuotaScopeUnknown, UsedPercent: percent(3)},
			}, ""},
		{"unknown is not zero", `{"id":2,"result":{"rateLimits":{"primary":{"windowDurationMins":300}}}}`,
			[]cli.QuotaLimit{{Scope: cli.QuotaScopeUnknown, Window: 5 * time.Hour}}, ""},
		{"no answer", `{"method":"x"}`, nil, cli.ModelProbeIncomplete},
		{"no buckets", `{"id":2,"result":{}}`, nil, cli.ModelProbeMalformed},
		{"asks for tokens", `{"id":7,"method":"account/chatgptAuthTokens/refresh"}`, nil, cli.ModelProbeAuth},
		{"other error", `{"id":2,"error":{"code":1,"message":"x"}}`, nil, cli.ModelProbeFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, got, err := playQuota([]byte(hello + strings.ReplaceAll(tt.answer, "\n", "") + "\n"))
			if (tt.class != "" || err != nil) && cli.ModelProbeClassOf(err) != tt.class {
				t.Fatalf("err = %v, want %q", err, tt.class)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("limits = %+v", got)
			}
			for i, w := range tt.want {
				g := got[i]
				if (g.UsedPercent == nil) != (w.UsedPercent == nil) || (g.UsedPercent != nil && *g.UsedPercent != *w.UsedPercent) {
					t.Errorf("limit %d: used %v, want %v", i, g.UsedPercent, w.UsedPercent)
				}
				g.UsedPercent, w.UsedPercent = nil, nil
				if g != w {
					t.Errorf("limit %d = %+v, want %+v", i, g, w)
				}
			}
		})
	}
}
