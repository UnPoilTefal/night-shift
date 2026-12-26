package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/UnPoilTefal/night-shift/internal/confine"
)

// L'agent se relance pour se confiner : sous test, son exécutable est le
// binaire de test.
func init() {
	if len(os.Args) > 2 && os.Args[1] == "investigate" && os.Args[2] == confineCommand {
		os.Exit(Run(os.Args[1:], os.Stdout, os.Stderr))
	}
}

// FastSources raccourcit, le temps d'un test, l'attente avant de réessayer
// une source injoignable et la durée de vie minimale de l'agent.
func FastSources(t testing.TB) {
	t.Helper()
	prev, life := sourceRetry, minLife
	sourceRetry, minLife = time.Millisecond, 0
	t.Cleanup(func() { sourceRetry, minLife = prev, life })
}

// TrustAbove tient dir et ses parents pour hors de portée de l'agent, comme
// la racine d'un conteneur ; ce qui est dessous est vérifié pour de vrai.
func TrustAbove(t testing.TB, dir string) {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	prev := writable
	writable = func(path string) bool {
		below := strings.HasPrefix(path, dir+"/") || strings.HasPrefix(path, resolved+"/")
		return below && prev(path)
	}
	t.Cleanup(func() { writable = prev })
}

// WritableRoot tient, le temps d'un test, la racine pour modifiable par l'agent.
func WritableRoot(t testing.TB) {
	t.Helper()
	prev := writable
	writable = func(path string) bool { return path == "/" || prev(path) }
	t.Cleanup(func() { writable = prev })
}

// ReadOnlyMounts tient, le temps d'un test, ces dossiers et ce qu'ils portent
// pour montés en lecture seule : un test n'a pas le droit de monter. Le droit
// d'écriture, lui, reste vérifié pour de vrai.
func ReadOnlyMounts(t testing.TB, dirs ...string) {
	t.Helper()
	prev := readOnlyMount
	readOnlyMount = func(path string) bool {
		for _, dir := range dirs {
			resolved, err := filepath.EvalSymlinks(dir)
			if within(dir, path) || (err == nil && within(resolved, path)) {
				return true
			}
		}
		return prev(path)
	}
	t.Cleanup(func() { readOnlyMount = prev })
}

// Replaceable donne accès à la vérification du chemin d'une demande.
func Replaceable(path string) bool { return replaceable(path) }

// Confinement remplace le confinement de l'agent le temps d'un test. Un
// système qui n'en a pas (macOS) s'en passe, sauf si le test en décide.
func Confinement(t testing.TB, f func(string) ([]string, error)) {
	t.Helper()
	prev := confinement
	if f == nil {
		if confine.Check() == nil {
			return
		}
		f = func(string) ([]string, error) { return nil, nil }
	}
	confinement = f
	t.Cleanup(func() { confinement = prev })
}
