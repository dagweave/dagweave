//go:build pg_integration

package store

import "testing"

func TestPostgresTriggerEvent(t *testing.T) { checkTriggerEvent(t, startPostgres(t)) }
