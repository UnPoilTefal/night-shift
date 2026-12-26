package claude

import (
	"context"
	"errors"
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

// Le résultat et les erreurs du modèle, cités dans la raison d'un échec, sont
// bornés, et aucune borne de surplus n'y vient de l'agent.
func TestFailureBoundsWhatTheModelWrites(t *testing.T) {
	const marked = "avant \x02milieu\x03 après \x02fin"
	long := strings.Repeat("<", 4<<20-200)
	for name, res := range map[string]*event{
		"résultat": {Result: marked}, "erreurs": {Errors: []byte(marked)},
	} {
		if got := failure(nil, res, ""); got != "l'agent a échoué : avant milieu après fin" {
			t.Errorf("%s : %q", name, got)
		}
	}
	for name, res := range map[string]*event{"résultat": {Result: long}, "erreurs": {Errors: []byte(long)}} {
		dir := t.TempDir()
		r := investigation.Result{Request: "x", State: investigation.Done, Failure: failure(nil, res, "")}
		if err := investigation.WriteResult(dir, r); err != nil {
			t.Fatal(err)
		}
		if _, err := investigation.ReadResult(filepath.Join(dir, investigation.ResultFile), "x"); err != nil {
			t.Errorf("%s : %v", name, err)
		}
		if cited, _, _ := strings.Cut(r.Failure, "\x02"); len(cited) > maxDetail+50 {
			t.Errorf("%s : %d caractères cités", name, len(cited))
		}
	}
	// Le texte d'une erreur aussi : il peut citer ce que l'agent a choisi.
	if got := failure(errors.New(marked), nil, ""); got != "l'agent a échoué : avant milieu après fin" {
		t.Errorf("erreur : %q", got)
	}
	if cited, _, _ := strings.Cut(failure(errors.New(long), nil, ""), "\x02"); len(cited) > maxDetail+50 {
		t.Errorf("erreur : %d caractères cités", len(cited))
	}
	// Une cause citée loin dans un détail l'est encore dans la raison.
	if got := failure(nil, &event{Result: strings.Repeat("a", 3500) + "CAUSE"}, ""); !strings.HasSuffix(got, "aCAUSE") {
		t.Errorf("cause perdue : %.60q", got)
	}
	// Des bornes seules ne font pas un détail.
	if got := failure(nil, &event{Result: "\x02\x03"}, "la vraie raison"); got != "l'agent a échoué : la vraie raison" {
		t.Errorf("bornes seules : %q", got)
	}
}
