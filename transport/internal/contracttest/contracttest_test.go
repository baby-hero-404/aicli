package contracttest_test

import (
	"slices"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/transport/internal/contracttest"
)

func TestUnset(t *testing.T) {
	type leaf struct {
		A string `json:"a"`
		B bool   `json:"b"`
	}
	type root struct {
		leaf
		At    time.Time `json:"at"`
		Next  *leaf     `json:"next"`
		List  []leaf    `json:"list"`
		Notes string    `json:"-"`
	}
	for _, c := range []struct {
		name string
		in   any
		want []string
	}{
		{"full", root{leaf: leaf{"x", true}, At: time.Unix(1, 0), Next: &leaf{}, List: []leaf{{}}}, nil},
		{"set in different places", root{leaf: leaf{A: "x"}, At: time.Unix(1, 0), Next: &leaf{B: true}, List: []leaf{{}}}, nil},
		{"never set", root{leaf: leaf{A: "x"}, At: time.Unix(1, 0)}, []string{"leaf.B", "root.List", "root.Next"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := contracttest.Unset(c.in); !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}
