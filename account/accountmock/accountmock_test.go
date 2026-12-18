package accountmock_test

import (
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/account/storetest"
)

func TestStore(t *testing.T) {
	storetest.Run(t, func(_ *testing.T, now func() time.Time) account.Store { return accountmock.New(now) })
}
