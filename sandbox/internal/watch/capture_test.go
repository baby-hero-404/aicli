package watch

import (
	"strings"
	"sync/atomic"
	"testing"
)

func TestCapture(t *testing.T) {
	t.Run("unbounded keeps everything", func(t *testing.T) {
		c := NewCapture(0, 0, nil)
		c.Write([]byte("abc"))
		c.Write([]byte("def"))
		if c.String() != "abcdef" || c.Truncated() || c.Exceeded() {
			t.Errorf("%q truncated=%v exceeded=%v", c.String(), c.Truncated(), c.Exceeded())
		}
	})
	t.Run("under the cap is verbatim", func(t *testing.T) {
		c := NewCapture(10, 0, nil)
		c.Write([]byte("0123456789"))
		if c.String() != "0123456789" || c.Truncated() {
			t.Errorf("%q truncated=%v", c.String(), c.Truncated())
		}
	})
	t.Run("keeps head and tail across many writes", func(t *testing.T) {
		c := NewCapture(10, 0, nil)
		var all strings.Builder
		for i := 0; i < 100; i++ {
			s := string(rune('a' + i%26))
			all.WriteString(s)
			c.Write([]byte(s))
		}
		got := c.String()
		full := all.String()
		if !c.Truncated() || !strings.HasPrefix(got, full[:5]) || !strings.HasSuffix(got, full[len(full)-5:]) ||
			!strings.Contains(got, "[... 90 bytes omitted ...]") {
			t.Errorf("got %q", got)
		}
	})
	t.Run("one big write is split the same way", func(t *testing.T) {
		c := NewCapture(8, 0, nil)
		c.Write([]byte(strings.Repeat("x", 1000)))
		if got := c.String(); !strings.Contains(got, "[... 992 bytes omitted ...]") || !c.Truncated() {
			t.Errorf("got %q", got)
		}
	})
	t.Run("hard limit fires once, one byte past", func(t *testing.T) {
		var fired atomic.Int32
		c := NewCapture(0, 10, func() { fired.Add(1) })
		c.Write([]byte("0123456789"))
		if c.Exceeded() || fired.Load() != 0 {
			t.Fatal("fired at exactly the limit")
		}
		c.Write([]byte("x"))
		c.Write([]byte("more"))
		if !c.Exceeded() || fired.Load() != 1 {
			t.Errorf("exceeded=%v fired=%d", c.Exceeded(), fired.Load())
		}
		if got := c.String(); got != "0123456789" || !c.Truncated() {
			t.Errorf("hard cap retained %q, truncated=%v", got, c.Truncated())
		}
	})
}
