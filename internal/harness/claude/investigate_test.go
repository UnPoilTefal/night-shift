package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/UnPoilTefal/night-shift/internal/investigation"
)

// La raison d'un échec cite la fin de stderr ; ce qui la précède reste
// lisible au contrôle des identifiants.
func TestFailureKeepsWhatPrecedesTheTailOfStderr(t *testing.T) {
	const secret = "faux-jeton-0123456789abcdefghijklmnopqrstuvwxyz-FIN"
	bin := filepath.Join(t.TempDir(), "claude")
	// Environ 180 Ko, puis l'identifiant, à cheval sur les 2 000 derniers
	// caractères.
	script := "#!/bin/sh\nhead -c 180000 /dev/zero | tr '\\0' x >&2\nprintf ' " + secret + "' >&2\nhead -c 1970 /dev/zero | tr '\\0' z >&2\nexit 1\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil { // #nosec G306 -- doublure
		t.Fatal(err)
	}
	run := Investigator{Bin: bin, Dir: t.TempDir(), Model: "m", MaxTurns: 1, Timeout: 30 * time.Second, Env: os.Environ()}.
		Investigate(context.Background(), investigation.Question{Instructions: "i", Prompt: "p"})
	joined := strings.NewReplacer("\x02", "", "\x03", "").Replace(run.Failure)
	if !strings.HasPrefix(run.Failure, "l'agent a échoué : \x02") || !strings.Contains(joined, secret) {
		t.Errorf("l'identifiant n'est plus entier dans la raison (%d octets)", len(run.Failure))
	}
	if _, cited, _ := strings.Cut(run.Failure, "\x03"); len(cited) != maxStderr-1 {
		t.Errorf("%d caractères cités", len(cited))
	}
}
