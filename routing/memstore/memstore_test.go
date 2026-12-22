package memstore_test

import (
	"testing"

	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/routing/memstore"
	"github.com/baby-hero-404/aicli/routing/storetest"
)

func TestStore(t *testing.T) {
	storetest.Run(t, func(*testing.T) routing.PolicyStore { return memstore.New() }, nil)
}
