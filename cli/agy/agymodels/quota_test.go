package agymodels

import (
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/cli"
)

func readLimits(t *testing.T, output string) ([]cli.QuotaLimit, error) {
	t.Helper()
	d := NewQuota()
	if d.Open() != nil {
		t.Error("agy usage is asked nothing on stdin")
	}
	for _, line := range strings.SplitAfter(output, "\n") {
		if line = strings.TrimSuffix(line, "\n"); line == "" {
			continue
		}
		if _, _, err := d.Line([]byte(line)); err != nil {
			return nil, err
		}
	}
	return d.Limits()
}

// Recorded from a signed-in account on agy 1.6.1.
func TestQuotaRecorded(t *testing.T) {
	b, err := os.ReadFile("testdata/agy-1.6.1-usage.json")
	if err != nil {
		t.Fatal(err)
	}
	limits, err := readLimits(t, string(b))
	if err != nil || len(limits) != 2 {
		t.Fatalf("limits = %+v, %v", limits, err)
	}
	want := []struct {
		window time.Duration
		used   float64
		resets string
	}{
		{7 * 24 * time.Hour, 35.58, "2026-12-28T02:23:33Z"},
		{5 * time.Hour, 0, "2026-12-23T15:55:35Z"},
	}
	for i, w := range want {
		l := limits[i]
		if l.Name != "Gemini Models" || l.Scope != cli.QuotaScopeUnknown || l.Window != w.window || l.ResetsAt.Format(time.RFC3339) != w.resets {
			t.Errorf("limit %d = %+v", i, l)
		}
		if l.UsedPercent == nil || math.Abs(*l.UsedPercent-w.used) > 0.01 {
			t.Errorf("limit %d: used = %v, want %v", i, l.UsedPercent, w.used)
		}
	}
}

func TestQuotaAnswers(t *testing.T) {
	bucket := func(fields string) string {
		return `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{` + fields + `}]}]}}}`
	}
	tests := []struct {
		name, output string
		class        cli.ModelProbeClass // empty: one limit, which says nothing that agy did not
	}{
		{"what agy leaves out is unknown", bucket(`"id":"x"`), ""},
		{"a window with no known length", bucket(`"id":"x","window":"lunar"`), ""},
		{"more left than there is", bucket(`"remaining_fraction":1.5`), cli.ModelProbeMalformed},
		{"less than nothing left", bucket(`"remaining_fraction":-0.1`), cli.ModelProbeMalformed},
		{"a reset that is no time", bucket(`"reset_time":"soon"`), cli.ModelProbeMalformed},
		{"not JSON", "Weekly limit: 64%", cli.ModelProbeMalformed},
		{"a failure", `{"status":"ERROR","command":{"name":"usage"}}`, cli.ModelProbeMalformed},
		{"another command's answer", `{"status":"SUCCESS","command":{"name":"help"}}`, cli.ModelProbeMalformed},
		{"no limits", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`, cli.ModelProbeEmpty},
		{"nothing", "", cli.ModelProbeIncomplete},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			limits, err := readLimits(t, tt.output)
			if tt.class != "" {
				if err == nil || cli.ModelProbeClassOf(err) != tt.class {
					t.Fatalf("limits = %+v, err = %v, want class %s", limits, err, tt.class)
				}
				return
			}
			if err != nil || len(limits) != 1 || limits[0].UsedPercent != nil || limits[0].Window != 0 || !limits[0].ResetsAt.IsZero() {
				t.Errorf("limits = %+v, %v", limits, err)
			}
		})
	}
}
