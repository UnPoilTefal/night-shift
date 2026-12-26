package investigation

import (
	"strings"
	"unicode/utf8"
)

// Une coupe faite avant le contrôle des identifiants publierait le début, ou
// la fin, d'un identifiant que le contrôle ne reconnaîtrait plus. Un texte
// coupé par l'étape agent garde donc, à l'endroit de la coupe, un surplus
// entre deux caractères de contrôle : le contrôle le lit, puis la publication
// le remplace par une marque (excerptOf).
const (
	surplusStart = "\x02"
	surplusEnd   = "\x03"
	cutMark      = "…"
	// surplus borne ce qui est gardé, en caractères : bien plus qu'un
	// identifiant, même encodé.
	surplus = 16 << 10
)

var unmarked = strings.NewReplacer(surplusStart, "", surplusEnd, "")

// Head garde les limit premiers caractères de s, marque de coupe comprise, et
// le surplus qui suit.
func Head(s string, limit int) string {
	r := []rune(unmarked.Replace(s))
	if len(r) <= limit {
		return string(r)
	}
	kept, rest := r[:limit-1], r[limit-1:]
	return string(kept) + surplusStart + string(rest[:min(len(rest), surplus)]) + surplusEnd
}

// TailBuffer garde la fin de ce qu'on lui écrit : les Limit derniers
// caractères, marque de coupe comprise, et le surplus qui précède.
type TailBuffer struct {
	Limit int
	b     []byte
	// dropped dit que le début a été jeté : c'est une coupe, même si ce qui
	// reste raccourcit ensuite sous Limit.
	dropped bool
}

// Write implémente io.Writer.
func (t *TailBuffer) Write(p []byte) (int, error) {
	keep := (t.Limit + surplus) * utf8.UTFMax
	t.b = append(t.b, p...)
	if len(t.b) > 2*keep {
		t.b, t.dropped = append(t.b[:0], t.b[len(t.b)-keep:]...), true
	}
	return len(p), nil
}

// String rend la fin du texte, sans ses blancs de début et de fin ; vide s'il
// n'en reste rien à citer.
func (t *TailBuffer) String() string {
	r := []rune(strings.TrimSpace(unmarked.Replace(strings.ToValidUTF8(string(t.b), "\uFFFD"))))
	if len(r) == 0 || (len(r) <= t.Limit && !t.dropped) {
		return string(r)
	}
	at := max(0, len(r)-t.Limit+1)
	return surplusStart + string(r[max(0, at-surplus):at]) + surplusEnd + string(r[at:])
}

// segment est un morceau d'un texte non fiable, publié ou non.
type segment struct {
	text string
	// dropped : le contrôle des identifiants le lit, le ticket ne le cite pas.
	dropped bool
}

// segments sépare d'un texte rendu par l'étape agent ses surplus ; la fin du
// dernier peut manquer, si le texte entier a été coupé à son tour.
func segments(s string) []segment {
	var out []segment
	for {
		kept, rest, cut := strings.Cut(s, surplusStart)
		out = append(out, segment{text: kept})
		if !cut {
			return out
		}
		over, after, _ := strings.Cut(rest, surplusEnd)
		out = append(out, segment{text: over, dropped: true})
		s = after
	}
}

// excerpt est un texte non fiable : tel qu'il a été lu, et tel qu'il est cité.
type excerpt struct {
	// raw est le texte entier, surplus compris, sans ses bornes.
	raw string
	// out est ce qui en est cité, coupes et nettoyage faits.
	out string
	// changed dit qu'il en a été coupé ou retiré quelque chose.
	changed bool
}

// excerptOf nettoie et coupe d'un même geste. Les séquences d'échappement sont
// cherchées dans le texte entier, surplus compris : cherchées après la coupe,
// celle qui la traverse ne serait plus reconnue, et ce qu'elle cachait au
// contrôle serait publié.
func excerptOf(segs ...segment) excerpt {
	var raw, all, out strings.Builder
	texts := make([]string, len(segs))
	for i, s := range segs {
		texts[i] = normalize(s.text)
		raw.WriteString(s.text)
		all.WriteString(texts[i])
	}
	whole := all.String()
	seqs := ansi.FindAllStringIndex(whole, -1)
	at := 0
	for i, s := range segs {
		end := at + len(texts[i])
		if s.dropped {
			out.WriteString(cutMark)
			at = end
			continue
		}
		for len(seqs) > 0 && seqs[0][0] < end {
			// Commencée dans un morceau précédent, elle peut finir ici, ou
			// au-delà.
			from, to := max(at, seqs[0][0]), max(at, min(end, seqs[0][1]))
			out.WriteString(printable(whole[at:from]))
			at = to
			if seqs[0][1] > end {
				break
			}
			seqs = seqs[1:]
		}
		out.WriteString(printable(whole[at:end]))
		at = end
	}
	e := excerpt{raw: raw.String(), out: out.String()}
	e.changed = e.out != whole
	return e
}
