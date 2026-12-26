//go:build !linux

package confine

// Check dit si le système sait confiner un programme.
func Check() error { return ErrUnavailable }

// Exec remplace le processus courant par argv, confiné ; il ne rend la main
// qu'en cas d'échec.
func Exec(string, []string) error { return ErrUnavailable }
