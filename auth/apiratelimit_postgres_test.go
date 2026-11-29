//go:build pg_integration

// The shared budget against a real Postgres. Memory does the same arithmetic in Go
// under one mutex, which tests the rules and not the statement: the reset test, the
// increment and the read live inside one INSERT ... ON CONFLICT DO UPDATE, and a
// version that read the row first would pass every sequential test and still hand
// out one budget per instance when two of them charge the same caller at once.
package auth

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestPostgresAPIRateContractIntegration(t *testing.T) {
	apiRateContract(t, startPostgres(t))
}

// One budget, however many instances are spending it. The goroutines share a pool
// and so hold separate connections, which is what two app instances are as far as
// the row lock is concerned.
func TestPostgresAPIRateIsOneBudgetIntegration(t *testing.T) {
	p := startPostgres(t)
	ctx := context.Background()
	now := time.Now().UTC()

	const limit = 50
	const instances = 8
	const each = 20

	var mu sync.Mutex
	var wg sync.WaitGroup
	inside := 0
	for i := 0; i < instances; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < each; j++ {
				got, err := p.ChargeAPIRate(ctx, []string{"team:shared"}, time.Minute, now)
				if err != nil {
					t.Errorf("charge: %v", err)
					return
				}
				if got["team:shared"].Requests <= limit {
					mu.Lock()
					inside++
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()

	if inside != limit {
		t.Fatalf("%d of %d concurrent charges came back inside a budget of %d, want exactly %d; "+
			"the counter is losing increments, which is one budget per instance under another name",
			inside, instances*each, limit, limit)
	}
}
