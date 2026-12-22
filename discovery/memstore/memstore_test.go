package memstore_test

import (
	"testing"

	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/discovery/memstore"
	"github.com/baby-hero-404/aicli/discovery/storetest"
)

func TestStore(t *testing.T) {
	storetest.Run(t, func(*testing.T) discovery.ModelCacheStore { return memstore.New() }, nil)
	if memstore.New().Persistent() {
		t.Error("a memory store does not survive a restart")
	}
}
