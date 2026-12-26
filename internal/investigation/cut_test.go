package investigation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const cutSecret = "faux-jeton-0123456789abcdefghijklmnopqrstuvwxyz-FIN"

// leakedPart est la plus longue partie de l'identifiant, d'un bout ou de
// l'autre, que porte le texte.
func leakedPart(text string) int {
	for n := len(cutSecret); n > 0; n-- {
		if strings.Contains(text, cutSecret[:n]) || strings.Contains(text, cutSecret[len(cutSecret)-n:]) {
			return n
		}
	}
	return 0
}

func screened(t *testing.T, in Input) content {
	t.Helper()
	p := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(p, []byte(cutSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	in.Metadata = Metadata{Keys: []string{"A/b/c"}, At: time.Now(), AgentConfig: "x", Failure: in.Failure}
	return newChecker([]Credential{{Name: "cluster", Path: p}}).screen(in)
}

// Un identifiant à cheval sur une coupe est retenu et nommé, comme entier.
func TestCredentialAcrossACutIsHeld(t *testing.T) {
	pad := func(n int) string { return strings.Repeat("a", n) }
	compose := func(r Run) Input { return Input{}.WithResult(Result{Report: Compose(&r, nil)}) }
	for name, in := range map[string]Input{
		"commande":           compose(Run{Report: "ok", Commands: []string{pad(maxCommand-20) + " " + cutSecret + " suite"}}),
		"commande, 1 lettre": compose(Run{Report: "ok", Commands: []string{pad(maxCommand-2) + cutSecret}}),
		"refus":              compose(Run{Report: "ok", Denials: []string{pad(maxCommand-20) + " " + cutSecret + " suite"}}),
		"rapport":            compose(Run{Report: pad(maxModelReport-20) + "\n" + cutSecret + " suite"}),
		"fin d'erreur":       Input{}.WithResult(Result{Failure: "échec : " + Tail("début "+cutSecret+pad(1980), 2000)}),
	} {
		got := screened(t, in)
		if len(got.held) != 1 || !strings.Contains(got.held[0], "« cluster »") {
			t.Errorf("%s : retenu %q", name, got.held)
		}
		if n := leakedPart(got.ticket()); n > 5 {
			t.Errorf("%s : %d caractères de l'identifiant publiés", name, n)
		}
	}
}

// Sans identifiant, un texte long est publié comme avant, coupé à sa borne.
func TestLongTextWithoutCredentialIsCutAndPublished(t *testing.T) {
	run := Run{Report: strings.Repeat("b", 50000), Commands: []string{strings.Repeat("c", 400)}}
	got := screened(t, Input{}.WithResult(Result{Report: Compose(&run, nil), Failure: Tail(strings.Repeat("d", 3000), 2000)}))
	if len(got.held) > 0 {
		t.Fatalf("retenu : %q", got.held)
	}
	ticket := got.ticket()
	for _, want := range []string{
		" " + strings.Repeat("b", maxModelReport-1) + "…\n", "- " + strings.Repeat("c", maxCommand-1) + "…\n", " …" + strings.Repeat("d", 1999) + "\n",
	} {
		if !strings.Contains(ticket, want) {
			t.Errorf("coupe attendue absente : %.40q…", want)
		}
	}
	if strings.ContainsAny(ticket, surplusStart+surplusEnd) {
		t.Error("une borne de surplus est publiée")
	}
}

// Un rapport reçu d'ailleurs, plus long que ce qui est lu : la fin de la
// lecture ne doit pas porter la moitié d'un identifiant dans le ticket.
func TestCredentialAcrossTheReadLimitIsNotPublished(t *testing.T) {
	for _, inside := range []int{20, 10} {
		report := strings.Repeat("\x01", MaxReport-inside) + cutSecret
		got := screened(t, Input{Report: report[:MaxReport], Cut: true})
		if n := leakedPart(got.ticket()); n > 5 {
			t.Errorf("%d caractères lus, %d publiés", inside, n)
		}
	}
	// Ces deux caractères n'ont de sens que dans ce que rend l'étape agent.
	if got := screened(t, Input{Report: "avant \x02milieu\x03 après"}); !strings.Contains(got.ticket(), "avant milieu après") {
		t.Errorf("un rapport reçu d'ailleurs perd du texte :\n%s", got.ticket())
	}
}
