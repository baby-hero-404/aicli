// Package rules holds the CLI-independent output classification helpers: the generic quota and
// auth-failure patterns used for a CLI nobody wrote an adapter for, the confidence levels, the
// tail window, reset-time parsing, and the "waiting for input" check. Vendor-specific wording
// lives in the cli adapters (package cli and cli/<vendor>), not here.
package rules

import (
	"regexp"
	"strconv"
	"time"
)

// genericQuota is the fallback applied to a profile ref nobody registered an adapter for.
var genericQuota = []*regexp.Regexp{
	regexp.MustCompile(`(?i)rate.?limit`),
	regexp.MustCompile(`(?i)quota`),
	regexp.MustCompile(`(?i)try again later`),
}

// MatchAny reports whether any pattern matches s.
func MatchAny(patterns []*regexp.Regexp, s string) bool {
	for _, p := range patterns {
		if p.MatchString(s) {
			return true
		}
	}
	return false
}

// GenericQuotaExceeded reports whether combined matches the fallback quota signatures. It is
// used for refs without an adapter; it never reports a cooldown.
func GenericQuotaExceeded(combined string) bool { return MatchAny(genericQuota, combined) }

// ParseResetDuration sums hour/minute/second digit strings (any may be empty). It returns 0
// when a component does not parse (e.g. overflows), so a garbled reset time degrades to
// "no cooldown hint" rather than a wrong one.
func ParseResetDuration(h, m, sec string) time.Duration {
	var total time.Duration
	for _, part := range []struct {
		digits string
		unit   time.Duration
	}{{h, time.Hour}, {m, time.Minute}, {sec, time.Second}} {
		if part.digits == "" {
			continue
		}
		n, err := strconv.ParseInt(part.digits, 10, 32)
		if err != nil {
			return 0
		}
		total += time.Duration(n) * part.unit
	}
	return total
}

// ResetInRe matches "Resets in 17h40m33s" and yields the hour, minute and second digits.
var ResetInRe = regexp.MustCompile(`(?i)resets\s+in\s+(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?`)

// ResetAtRe matches "Resets 12:10pm (UTC)" and yields the clock time.
var ResetAtRe = regexp.MustCompile(`(?i)resets\s+(\d{1,2}:\d{2}(?:am|pm)?\s*(?:\([A-Z]+\))?)`)

// ResetInDuration parses a "resets in 1h2m3s" phrase from combined, or returns 0.
func ResetInDuration(combined string) time.Duration {
	if m := ResetInRe.FindStringSubmatch(combined); len(m) > 3 {
		return ParseResetDuration(m[1], m[2], m[3])
	}
	return 0
}

// ResetAtDuration parses a "resets 3:04pm (MST)" phrase from combined into the wait until the
// next occurrence of that clock time, or returns 0 (a best-effort guess; formats vary).
func ResetAtDuration(combined string, now time.Time) time.Duration {
	m := ResetAtRe.FindStringSubmatch(combined)
	if len(m) < 2 {
		return 0
	}
	t, err := time.Parse("3:04pm (MST)", m[1])
	if err != nil {
		return 0
	}
	now = now.UTC()
	target := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
	if target.Before(now) {
		target = target.Add(24 * time.Hour)
	}
	return target.Sub(now)
}
