package watch

import (
	"bytes"
	"fmt"
	"sync"
)

// Capture collects a process's output stream in memory, under two independent limits:
//
//   - keep bounds what is held: the first and last keep/2 bytes survive and the middle is
//     replaced by a marker, so both a stream's opening events and its final result stay
//     available. Zero keeps everything.
//   - max is a hard limit on the total: the first write that takes the total past it calls
//     onExceed once (a runtime kills the process there). Zero means no limit.
//
// Write never fails, so a process that is being killed is not given a broken pipe to react to.
type Capture struct {
	mu       sync.Mutex
	head     []byte
	tail     []byte
	keepHead int64
	keepTail int64
	unbound  bool
	total    int64
	max      int64
	exceeded bool
	onExceed func()
}

// NewCapture returns a Capture holding at most keep bytes (0 = all) that calls onExceed when the
// stream passes max bytes (0 = never).
func NewCapture(keep, max int64, onExceed func()) *Capture {
	c := &Capture{max: max, onExceed: onExceed, unbound: keep <= 0}
	c.keepHead = keep / 2
	c.keepTail = keep - c.keepHead
	return c
}

// Write implements io.Writer.
func (c *Capture) Write(p []byte) (int, error) {
	c.mu.Lock()
	written := len(p)
	fire := false
	if c.max > 0 && int64(written) > c.max-c.total {
		// Continue draining the pipe during teardown without retaining any
		// bytes past the hard limit.
		p = p[:c.max-c.total]
		fire = !c.exceeded
		c.exceeded = true
	}
	c.total += int64(len(p))
	rest := p
	if c.unbound {
		c.head = append(c.head, rest...)
		rest = nil
	} else if room := c.keepHead - int64(len(c.head)); room > 0 {
		n := min(int64(len(rest)), room)
		c.head = append(c.head, rest[:n]...)
		rest = rest[n:]
	}
	if len(rest) > 0 {
		c.tail = append(c.tail, rest...)
		if int64(len(c.tail)) > 2*c.keepTail {
			c.tail = append([]byte(nil), c.tail[int64(len(c.tail))-c.keepTail:]...)
		}
	}
	c.mu.Unlock()
	if fire && c.onExceed != nil {
		c.onExceed()
	}
	return written, nil
}

// String returns what was kept, with a marker where bytes were dropped.
func (c *Capture) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	tail := c.tail
	if !c.unbound && int64(len(tail)) > c.keepTail {
		tail = tail[int64(len(tail))-c.keepTail:]
	}
	dropped := c.total - int64(len(c.head)) - int64(len(tail))
	if dropped <= 0 {
		return string(c.head) + string(tail)
	}
	var b bytes.Buffer
	b.Write(c.head)
	fmt.Fprintf(&b, "\n[... %d bytes omitted ...]\n", dropped)
	b.Write(tail)
	return b.String()
}

// Truncated reports whether any byte was dropped from what String returns.
func (c *Capture) Truncated() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.exceeded {
		return true
	}
	if c.unbound {
		return false
	}
	return c.total > c.keepHead+c.keepTail
}

// Exceeded reports whether the stream passed the hard limit.
func (c *Capture) Exceeded() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exceeded
}
