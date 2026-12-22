package routing

import (
	"slices"
	"strings"
	"sync"
)

const maxWeight = 100

// Rotation remembers whose turn it is. The zero value starts a fresh rotation; it is safe for
// concurrent use and belongs to one client.
type Rotation struct {
	mu    sync.Mutex
	turns map[string]uint64
}

// pick returns the provider whose turn it is and moves on. Providers that take turns together have
// their own cursor, so a call between other providers does not disturb them.
func (r *Rotation) pick(group []string, d Distribution) string {
	wheel := group
	if d.Mode == Weighted {
		wheel = weighted(group, d.Weights)
	}
	key := string(d.Mode) + "\x00" + strings.Join(wheel, "\x00")
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.turns == nil {
		r.turns = map[string]uint64{}
	}
	n := r.turns[key]
	r.turns[key] = n + 1
	return wheel[n%uint64(len(wheel))]
}

// weighted returns one full cycle in which each provider has as many turns as its weight (1 when it
// has none), spread out.
func weighted(group []string, weights map[string]int) []string {
	total, left := 0, map[string]int{}
	weight := func(p string) int { return max(weights[p], 1) }
	for _, p := range group {
		total += weight(p)
	}
	out := make([]string, 0, total)
	for range total {
		for _, p := range group {
			left[p] += weight(p)
		}
		best := slices.MaxFunc(group, func(a, b string) int { return left[a] - left[b] })
		left[best] -= total
		out = append(out, best)
	}
	return out
}
