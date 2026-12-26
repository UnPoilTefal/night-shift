package investigation

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Une coupe faite avant le contrôle des identifiants publierait le début, ou
// la fin, d'un identifiant que le contrôle ne reconnaîtrait plus. Un texte
// coupé par l'étape agent garde donc, à l'endroit de la coupe, un surplus
// entre deux caractères de contrôle : le contrôle le lit, puis la publication
// le remplace par une marque.
const (
	surplusStart = "\x02"
	surplusEnd   = "\x03"
	cutMark      = "…"
	// surplus borne ce qui est gardé, en caractères : bien plus qu'un
	// identifiant, même encodé.
	surplus = 16 << 10
)

// folds reconnaît un surplus ; la fin peut manquer, si le texte entier a été
// coupé à son tour.
var folds = regexp.MustCompile(surplusStart + "[^" + surplusEnd + "]*(?:" + surplusEnd + "|$)")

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

// Tail garde les limit derniers caractères de s, marque de coupe comprise, et
// le surplus qui précède.
func Tail(s string, limit int) string {
	r := []rune(unmarked.Replace(s))
	if len(r) <= limit {
		return string(r)
	}
	rest, kept := r[:len(r)-limit+1], r[len(r)-limit+1:]
	return surplusStart + string(rest[max(0, len(rest)-surplus):]) + surplusEnd + string(kept)
}

// TailBytes est le nombre d'octets de la fin d'un texte dont Tail a besoin
// pour en garder limit caractères et leur surplus.
func TailBytes(limit int) int { return (limit + surplus) * utf8.UTFMax }

// fold remplace chaque surplus par la marque de coupe.
func fold(s string) string { return folds.ReplaceAllString(s, cutMark) }
