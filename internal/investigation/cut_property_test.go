package investigation

import (
	"encoding/base64"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// leakedRun est la plus longue suite de l'identifiant, prise n'importe où, que
// porte le texte, blancs retirés ou non.
func leakedRun(text string) int {
	best, flat := 0, stripSpaces(text)
	for from := range len(cutSecret) {
		for to := from + best + 1; to <= len(cutSecret); to++ {
			if part := cutSecret[from:to]; !strings.Contains(text, part) && !strings.Contains(flat, part) {
				break
			}
			best = to - from
		}
	}
	return best
}

// planned publie in à blanc et rend le ticket prévu ; sans ticket, le test
// échoue.
func planned(t *testing.T, in Input) (string, Outcome) {
	t.Helper()
	return plannedUnder(t, in, DefaultLabel)
}

func plannedUnder(t *testing.T, in Input, label string) (string, Outcome) {
	t.Helper()
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte(cutSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	in.Keys, in.At, in.AgentConfig = []string{"A/b/c"}, time.Now(), "x"
	out, err := Publisher{Repo: "o/r", Label: label, Journal: filepath.Join(dir, "j"), DryRun: filepath.Join(dir, "p"),
		Credentials: []Credential{{Name: "cluster", Path: secret}}}.Publish(t.Context(), in)
	if err != nil {
		t.Errorf("aucun ticket : %v", err)
		return "", out
	}
	b, err := os.ReadFile(out.File)
	if err != nil {
		t.Fatal(err)
	}
	return string(b), out
}

// noise est ce qu'un agent peut glisser autour d'une coupe et dans un
// identifiant : séquences entières, ouvertes ou fermées ailleurs, caractères
// de contrôle, bornes de surplus.
var noise = []string{
	"\x1b]", "\x1b]0;titre", "\x07", "\x1b\\", "\x1b]0;titre\x07", "\x1b]\x07",
	"\x1b[", "\x1b[1;31", "m", "\x1b[0m", "\x1b[1;38;5;196m", "\x1b",
	"\x01", "\x08", "\x7f", "\x00", "\u009b", "\u202e", "\u200b", "\x02", "\x03", "\x02bruit\x03",
	" ", "\n", "\r", "\r\n", "\u2028", "é",
}

// tail rend ce que garde de s, écrit en une fois, le tampon de stderr.
func tail(s string, limit int) string {
	b := TailBuffer{Limit: limit}
	_, _ = b.Write([]byte(s))
	return b.String()
}

// cuts sont les coupes faites à l'intérieur d'un texte. input rend ce qui est
// coupé à la position at ; un texte y est fait de before, puis de after.
var cuts = []struct {
	name  string
	at    int
	input func(before, after string) Input
}{
	{"commande", maxCommand - 1, func(b, a string) Input { return composed(Run{Report: "ok", Commands: []string{b + a, "suite"}}) }},
	{"refus", maxCommand - 1, func(b, a string) Input { return composed(Run{Report: "ok", Denials: []string{b + a}}) }},
	{"rapport", maxModelReport - 1, func(b, a string) Input { return composed(Run{Report: b + a, Commands: []string{"suite"}}) }},
	{"raison", 1999, func(b, a string) Input {
		return Input{}.WithResult(Result{Failure: "l'agent a échoué : " + Head(b+a, 2000)})
	}},
	// Coupée par le début : before est ce qui tombe.
	{"stderr", -1999, func(b, a string) Input {
		return Input{}.WithResult(Result{Failure: "l'agent a échoué : " + tail(b+a, 2000)})
	}},
	// Le tampon jette before, puis ce qui reste raccourcit : blancs de fin,
	// bornes de surplus et octets invalides ne sont pas cités.
	{"stderr, début jeté", 100, func(b, a string) Input {
		const keep = (2000 + surplus) * 4
		shrinks := []string{" ", "\n", surplusStart, surplusEnd, "\xff", "\x01", "z"}
		filler := strings.Repeat(shrinks[len(b)%len(shrinks)], max(0, keep-len(a)))
		return Input{}.WithResult(Result{Failure: "l'agent a échoué : " + tail(strings.Repeat("a", keep)+b+a+filler, 2000)})
	}},
	{"rapport du ticket", 59000, func(b, a string) Input { return Input{Report: b + a} }},
	{"alerte", maxQuotedShort - 10, func(b, a string) Input { return Input{Metadata: Metadata{Alert: b + a}, Report: "ok"} }},
}

func composed(r Run) Input { return Input{}.WithResult(Result{Report: Compose(&r, nil)}) }

// around pose l'identifiant, bruité, à cheval sur la coupe at.
func around(r *rand.Rand, at int) (before, after string) {
	pick := func(limit int) string {
		var b strings.Builder
		for range r.IntN(limit + 1) {
			b.WriteString(noise[r.IntN(len(noise))])
		}
		return b.String()
	}
	split := r.IntN(len(cutSecret) + 1)
	head, tail := cutSecret[:split], cutSecret[split:]
	// Du bruit dans l'identifiant : il le coupe là où la publication le
	// recollerait. Seuls des caractères et des séquences qu'elle retire : un
	// identifiant coupé par du texte visible est codé, hors de ce test.
	removed := []string{"\x01", "\x08", "\x7f", "\x1b[0m", "\x1b[1;31m", "\x1b]0;t\x07", "\x1b]0;t\x1b\\", "\x02", "\x03"}
	inside := func(s string) string {
		for range r.IntN(3) {
			i := r.IntN(len(s) + 1)
			s = s[:i] + removed[r.IntN(len(removed))] + s[i:]
		}
		return s
	}
	near := pick(3) + strings.Repeat("a", r.IntN(3)) + pick(2) + inside(head)
	far := inside(tail) + pick(3) + strings.Repeat("z", r.IntN(40)) + pick(3)
	fill := func(n int) string { return strings.Repeat("q", max(0, n+r.IntN(5)-2)) }
	open := pick(2)
	if at < 0 {
		// Compté depuis la fin.
		return open + fill(300) + near, far + fill(-at-len([]rune(far)))
	}
	return open + fill(at-len([]rune(open+near))) + near, far + fill(700)
}

// checkCut dit si le rapport a été retenu.
func checkCut(t *testing.T, name string, in Input) bool {
	t.Helper()
	ticket, out := planned(t, in)
	if n := leakedRun(ticket); n >= 12 {
		t.Errorf("%s : %d caractères de l'identifiant publiés\nraison %.400q\nrapport %.400q", name, n, in.Failure, in.Report)
	}
	return len(out.Held) > 0
}

// Quoi que l'agent place autour d'une coupe, aucune suite de 12 caractères de
// l'identifiant ne sort, et un ticket est toujours prévu.
func TestNoCutLetsACredentialOut(t *testing.T) {
	for _, c := range cuts {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			held := 0
			for seed := range uint64(120) {
				r := rand.New(rand.NewPCG(seed, 141)) // #nosec G404 -- tirage rejouable
				if checkCut(t, c.name, c.input(around(r, c.at))) {
					held++
				}
				if t.Failed() {
					t.Fatalf("graine %d", seed)
				}
			}
			// Les tirages posent bien un identifiant que le contrôle reconnaît.
			if held < 60 {
				t.Errorf("%d rapports retenus sur 120", held)
			}
		})
	}
	// Au-delà de 4 Mio, lu à part : peu de tirages, chacun est long.
	t.Run("rapport de plus de 4 Mio", func(t *testing.T) {
		t.Parallel()
		for seed := range uint64(3) {
			r := rand.New(rand.NewPCG(seed, 141)) // #nosec G404 -- idem
			for _, at := range []int{maxCutReport, MaxReport} {
				near, far := around(r, 100)
				// Des caractères retirés : le ticket atteint la coupe.
				report := "\x1b]"[:2*r.IntN(2)] + strings.Repeat("\x01", at-len(near)) + near + far + strings.Repeat("\x01", 2<<20)
				checkCut(t, "4 Mio", Input{Report: report[:MaxReport], Cut: true})
			}
			if t.Failed() {
				t.Fatalf("graine %d", seed)
			}
		}
	})
}

// checkLabel pose à la fin du ticket le début de l'identifiant, bruité, que le
// label termine : un ticket est prévu, quoi qu'il en soit. Le début, que
// l'agent a coupé lui-même, peut être publié.
func checkLabel(t *testing.T, r *rand.Rand) {
	t.Helper()
	split := len(cutSecret) - 1 - r.IntN(20)
	for cutSecret[split] == '-' {
		split--
	}
	text := "vu " + cutSecret[:split]
	for range r.IntN(3) {
		text += noise[r.IntN(len(noise))]
	}
	in := []Input{
		composed(Run{Report: "ok", Denials: []string{text}}),
		{Report: text},
		Input{}.WithResult(Result{Failure: text}),
		{Metadata: Metadata{Alert: text}, Report: "ok " + text},
	}[r.IntN(4)]
	plannedUnder(t, in, cutSecret[split:])
}

func TestNoLabelPreventsTheTicket(t *testing.T) {
	for seed := range uint64(200) {
		checkLabel(t, rand.New(rand.NewPCG(seed, 141))) // #nosec G404 -- tirage rejouable
		if t.Failed() {
			t.Fatalf("graine %d", seed)
		}
	}
}

func FuzzNoCutLetsACredentialOut(f *testing.F) {
	for i := range len(cuts) + 1 {
		f.Add(uint64(1), uint8(i)) // #nosec G115 -- quelques coupes
	}
	f.Fuzz(func(t *testing.T, seed uint64, which uint8) {
		r := rand.New(rand.NewPCG(seed, 0)) // #nosec G404 -- idem
		i := int(which) % (len(cuts) + 1)
		if i == len(cuts) {
			checkLabel(t, r)
			return
		}
		c := cuts[i]
		checkCut(t, c.name, c.input(around(r, c.at)))
	})
}

// Les cas de la seconde relecture : une séquence de titre ouverte avant la
// coupe et fermée dans le surplus.
func TestSequenceAcrossACutHidesNoCredential(t *testing.T) {
	pad := func(n int) string { return strings.Repeat("a", n) }
	split := cutSecret[:20] + "\x01" + cutSecret[20:]
	failed := func(s string) Input { return Input{}.WithResult(Result{Failure: "l'agent a échoué : " + s}) }
	big := func(near, far string) Input {
		report := near + strings.Repeat("\x01", maxCutReport-len(near)) + far + strings.Repeat("\x01", 2<<20)
		return Input{Report: report[:MaxReport], Cut: true}
	}
	for name, in := range map[string]Input{
		"commande, partie":       composed(Run{Report: "ok", Commands: []string{"\x1b]" + pad(maxCommand-40) + " " + split + "\x07"}}),
		"commande, jeton entier": composed(Run{Report: "ok", Commands: []string{"\x1b]" + split + pad(maxCommand) + "\x07"}}),
		"rapport, partie":        composed(Run{Report: "\x1b]" + pad(maxModelReport-40) + split + "\x07"}),
		"rapport, jeton entier":  composed(Run{Report: "\x1b]" + split + pad(maxModelReport) + "\x07"}),
		"stderr":                 failed(tail("\x1b]"+pad(1500)+split+"\x07"+pad(600), 2000)),
		"stderr, partie":         failed(tail("\x1b]"+pad(1500)+split+"\x07"+pad(1975), 2000)),
		"plus de 4 Mio":          big("\x1b]"+split, "\x07"),
		// Une borne qui viendrait tout de même de l'agent.
		"borne dans la séquence":    failed("\x1b]" + split + "\x02\x07\x03"),
		"jeton recollé par un pli":  failed(cutSecret[:20] + "\x1b]\x02\n\x03\x07" + cutSecret[20:]),
		"pli au milieu du jeton":    failed(cutSecret[:20] + "\x02bruit\x03" + cutSecret[20:]),
		"surplus trop court":        composed(Run{Report: pad(maxModelReport-31) + cutSecret[:30] + strings.Repeat("\x01", surplus+10) + cutSecret[30:]}),
		"première lettre en moins":  composed(Run{Report: "\x1b[" + split}),
		"limite de lecture, écarté": big("vu "+cutSecret[:30], cutSecret[30:]),
	} {
		t.Run(name, func(t *testing.T) { checkCut(t, name, in) })
	}
}

// Head et TailBuffer ne laissent passer aucune borne écrite par l'agent : la
// publication la prendrait pour une coupe.
func TestCutsDropTheMarksTheAgentWrites(t *testing.T) {
	const marks = surplusStart + surplusEnd
	for _, s := range []string{"a" + surplusStart + "b" + surplusEnd + "c", strings.Repeat(marks+"d", 50)} {
		want := unmarked.Replace(s)
		for name, got := range map[string]string{"Head": Head(s, 100), "TailBuffer": tail(s, 100)} {
			if got != want {
				t.Errorf("%s, sans coupe : %q", name, got)
			}
		}
		for name, got := range map[string]string{"Head": Head(s, 2), "TailBuffer": tail(s, 2)} {
			if strings.Count(got, surplusStart) != 1 || strings.Count(got, surplusEnd) != 1 || unmarked.Replace(got) != want {
				t.Errorf("%s, avec coupe : %q", name, got)
			}
		}
	}
}

// Le texte exact du ticket est contrôlé : un identifiant qui ne s'y trouve
// que par une phrase de la publication donne un ticket retenu, pas une erreur.
func TestCredentialInTheTicketItselfIsHeld(t *testing.T) {
	c := checker{names: []string{"cluster"}, forms: [][]string{{"Citation"}}}
	in := Input{Metadata: Metadata{Keys: []string{"A/b/c"}, At: time.Now(), AgentConfig: "x"}, Report: "rien"}
	got := c.screen(in)
	if len(got.held) != 1 || !strings.Contains(got.held[0], "« cluster »") || strings.Contains(got.ticket(), "Citation") {
		t.Errorf("retenu %q\n%s", got.held, got.ticket())
	}
}

// Une partie d'identifiant n'est cherchée que dans un texte que la publication
// change : telle quelle, elle est ce que l'agent a choisi d'écrire.
func TestPartOfACredentialIsHeldOnlyWhenTheTextIsChanged(t *testing.T) {
	part := "vu " + cutSecret[:20] + " ici"
	if got := screened(t, Input{Report: part}); len(got.held) != 0 {
		t.Errorf("texte inchangé : retenu %q", got.held)
	}
	got := screened(t, Input{Report: "\x1b[31m" + part + "\x1b[0m"})
	if len(got.held) != 1 || !strings.Contains(got.held[0], "une partie de l'identifiant « cluster »") {
		t.Errorf("texte changé : retenu %q", got.held)
	}
}

// Le seuil est de 12 octets, ni plus ni moins, et vaut pour toutes les formes
// cherchées : base64, %XX, et valeur coupée par des blancs.
func TestTwelveBytesOfACredentialAreHeldInEveryForm(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte(cutSecret))
	hexed := func(s string) string {
		var b strings.Builder
		for _, c := range []byte(s) {
			fmt.Fprintf(&b, "%%%02X", c)
		}
		return b.String()
	}
	for name, part := range map[string]func(n int) string{
		"en clair": func(n int) string { return cutSecret[:n] },
		"milieu":   func(n int) string { return cutSecret[20 : 20+n] },
		"base64":   func(n int) string { return encoded[8 : 8+n] },
		"%XX":      func(n int) string { return hexed(cutSecret[:n]) },
		"blancs":   func(n int) string { return strings.Join(strings.Split(cutSecret[:n], ""), " ") },
	} {
		for n, want := range map[int]int{11: 0, 12: 1} {
			// Une couleur suffit à changer le texte.
			if got := screened(t, Input{Report: "\x1b[31mvu\x1b[0m : " + part(n) + " !"}); len(got.held) != want {
				t.Errorf("%s, %d octets : retenu %q", name, n, got.held)
			}
		}
	}
}

// Ce que le tampon de stderr a jeté est une coupe, marquée, même quand ce qui
// reste tient dans la borne ; sans rien jeter ni couper, rien ne change.
func TestTailBufferNotesWhatItDropped(t *testing.T) {
	const limit = 100
	keep := (limit + surplus) * 4
	long := strings.Repeat("a", 2*keep)
	for name, c := range map[string]struct{ in, want string }{
		"court":                   {" erreur \n", "erreur"},
		"à la borne":              {strings.Repeat("b", limit), strings.Repeat("b", limit)},
		"jeté, puis blancs":       {long + "fin" + strings.Repeat(" ", keep-3), surplusStart + surplusEnd + "fin"},
		"jeté, reste à la borne":  {long + strings.Repeat("b", limit) + strings.Repeat(" ", keep-limit), surplusStart + "b" + surplusEnd + strings.Repeat("b", limit-1)},
		"jeté, rien à citer":      {long + strings.Repeat(" ", keep), ""},
		"jeté, bornes de surplus": {long + "fin" + strings.Repeat(surplusStart, keep-3), surplusStart + surplusEnd + "fin"},
	} {
		if got := tail(c.in, limit); got != c.want {
			t.Errorf("%s : %.80q", name, got)
		}
	}
}

// Une raison dont rien ne reste après le nettoyage n'est pas tue.
func TestFailureThatCleansToNothingIsStillSaid(t *testing.T) {
	got := screened(t, Input{Metadata: Metadata{Failure: "\x1b]0;titre\x07"}})
	if !strings.Contains(got.ticket(), "### Enquête non aboutie") || !strings.Contains(got.ticket(), "    "+unreadableReason) {
		t.Errorf("raison tue :\n%s", got.ticket())
	}
}

// Une séquence à cheval sur une coupe est retirée des deux côtés : ni son
// début ni sa fin ne sont cités.
func TestSequenceAcrossACutIsRemovedWhole(t *testing.T) {
	kept := func(s string) segment { return segment{text: s} }
	over := func(s string) segment { return segment{text: s, dropped: true} }
	for name, c := range map[string]struct {
		segs []segment
		want string
	}{
		"par la fin":            {[]segment{kept("avant \x1b]0;ti"), over("tre\x07surplus"), kept("\nsuite")}, "avant …\nsuite"},
		"par le début":          {[]segment{kept("raison : "), over("surplus \x1b]0;ti"), kept("tre\x07après")}, "raison : …après"},
		"par-dessus un morceau": {[]segment{over("\x1b]0;"), kept("titre"), over("t"), kept("t\x07après \x1b[0mfin")}, "……après fin"},
		"couleur coupée":        {[]segment{kept("avant\x1b[3"), over("1mrouge")}, "avant…"},
	} {
		if got := excerptOf(c.segs...); got.out != c.want || !got.changed {
			t.Errorf("%s : %q", name, got.out)
		}
	}
}

// Dans une séquence entière, que le ticket ne cite pas, un identifiant coupé
// par un caractère de contrôle est tout de même nommé.
func TestCredentialInsideAWholeSequenceIsHeld(t *testing.T) {
	got := screened(t, Input{Report: "vu \x1b]" + cutSecret[:20] + "\x01" + cutSecret[20:] + "\x07 ici"})
	if len(got.held) != 1 || !strings.Contains(got.held[0], "la valeur de l'identifiant « cluster »") {
		t.Errorf("retenu %q", got.held)
	}
}

// Rapports ordinaires : la même citation qu'avant.
func TestOrdinaryReportsAreQuoted(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[1;31mERREUR\x1b[0m : \x1b]0;titre\x07disque plein\x01": "    ERREUR : disque plein\n",
		"ligne 1\r\nligne 2\rligne 3":                                "    ligne 1\n    ligne 2\n    ligne 3\n",
		"avant \x1b[ apres":                                          "    avant [ apres\n",
	} {
		if got := screened(t, Input{Report: in}); len(got.held) != 0 || !strings.Contains(got.ticket(), want) {
			t.Errorf("%q : retenu %q\n%s", in, got.held, got.ticket())
		}
	}
}
