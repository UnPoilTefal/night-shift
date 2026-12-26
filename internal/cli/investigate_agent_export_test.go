package cli

import (
	"testing"
	"time"
)

// FastSources raccourcit, le temps d'un test, l'attente avant de réessayer
// une source injoignable et la durée de vie minimale de l'agent.
func FastSources(t testing.TB) {
	t.Helper()
	prev, life := sourceRetry, minLife
	sourceRetry, minLife = time.Millisecond, 0
	t.Cleanup(func() { sourceRetry, minLife = prev, life })
}
