package investigation

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// MinCredential est la longueur, en octets, sous laquelle un identifiant ne
// peut pas être contrôlé : sa valeur se trouverait dans un rapport innocent.
const MinCredential = 6

var credentialName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// Credential est un identifiant connu de l'exécution, lu dans un fichier.
type Credential struct {
	Name, Path string
}

// ParseCredential lit la forme NOM=fichier.
func ParseCredential(s string) (Credential, error) {
	name, path, ok := strings.Cut(s, "=")
	if !ok || path == "" || !credentialName.MatchString(name) {
		// La valeur donnée n'est pas recopiée : on a pu y coller le secret.
		return Credential{}, fmt.Errorf("identifiant à donner sous la forme NOM=fichier (NOM : lettres, chiffres et . _ -)")
	}
	return Credential{Name: name, Path: path}, nil
}

// checker cherche les identifiants de l'exécution dans ce qui doit sortir.
type checker struct {
	names []string
	forms [][]string
	// unusable explique, identifiant par identifiant, pourquoi le contrôle
	// est impossible.
	unusable []string
}

func newChecker(creds []Credential) checker {
	var c checker
	for _, cr := range creds {
		raw, cut, err := readBounded(cr.Path, 64<<10)
		if err != nil || cut {
			c.unusable = append(c.unusable, fmt.Sprintf("identifiant « %s » illisible, contrôle impossible", cr.Name))
			continue
		}
		value := stripSpaces(string(raw))
		if len(value) < MinCredential {
			c.unusable = append(c.unusable, fmt.Sprintf("identifiant « %s » absent ou trop court, contrôle impossible", cr.Name))
			continue
		}
		c.names = append(c.names, cr.Name)
		forms := encodings(value)
		if trimmed := strings.TrimSpace(string(raw)); trimmed != value {
			forms = append(forms, encodings(trimmed)...)
		}
		c.forms = append(c.forms, forms)
	}
	return c
}

// found rend les noms des identifiants présents dans l'un des textes, ou à
// cheval sur plusieurs : tel quel, sans espaces ni retours à la ligne, en
// base64 ou base64url aux trois décalages, ou en %XX. Il les cherche dans le
// texte brut, dans le texte tel qu'il serait publié (clean), et dans le texte
// sans ses seuls caractères de contrôle, où une séquence ne cache rien.
func (c checker) found(texts ...string) []string {
	all := strings.Join(texts, "\n")
	views := slices.Concat(readings(all), readings(clean(all)), readings(printable(all)))
	var out []string
	for i, forms := range c.forms {
		if slices.ContainsFunc(forms, func(form string) bool {
			return slices.ContainsFunc(views, func(v string) bool { return strings.Contains(v, form) })
		}) && !slices.Contains(out, c.names[i]) {
			out = append(out, c.names[i])
		}
	}
	return out
}

// readings sont les lectures d'un texte où un identifiant est cherché.
func readings(text string) []string {
	decoded, flat := percentDecode(text), stripSpaces(text)
	// flat puis décodage : un %XX coupé par un retour à la ligne.
	return []string{text, decoded, flat, stripSpaces(decoded), percentDecode(flat)}
}

// minPart est la longueur, en octets, à partir de laquelle une partie d'un
// identifiant est retenue ; plus courte, elle se trouverait dans un rapport
// innocent.
const minPart = 12

// parts rend les noms des identifiants dont le texte porte au moins minPart
// octets de suite. Elle sert aux textes que la publication a coupés ou
// nettoyés : ce qu'elle en retire peut séparer un identifiant de son reste.
func (c checker) parts(text string) []string {
	owners := map[string][]int{}
	for i, forms := range c.forms {
		for _, form := range forms {
			for at := 0; at+minPart <= len(form); at++ {
				if w := form[at : at+minPart]; !slices.Contains(owners[w], i) {
					owners[w] = append(owners[w], i)
				}
			}
		}
	}
	var out []string
	if len(owners) == 0 {
		return out
	}
	for _, view := range readings(text) {
		for at := 0; at+minPart <= len(view); at++ {
			for _, i := range owners[view[at:at+minPart]] {
				if !slices.Contains(out, c.names[i]) {
					out = append(out, c.names[i])
				}
			}
		}
	}
	return out
}

// encodings rend la valeur et ce qui reste d'elle dans tout base64 d'un
// texte qui la contient : selon sa position (trois décalages), les
// caractères qui ne dépendent que d'elle.
func encodings(value string) []string {
	out := []string{value}
	for offset := range 3 {
		encoded := base64.StdEncoding.EncodeToString(append(make([]byte, offset), value...))
		core := encoded[(offset*8+5)/6 : (offset+len(value))*8/6]
		out = append(out, core, strings.NewReplacer("+", "-", "/", "_").Replace(core))
	}
	return out
}

var percent = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)

func percentDecode(s string) string {
	return percent.ReplaceAllStringFunc(s, func(m string) string {
		b, err := strconv.ParseUint(m[1:], 16, 8)
		if err != nil {
			return m
		}
		return string([]byte{byte(b)})
	})
}

// stripSpaces retire les espaces, les retours à la ligne et les caractères
// invisibles.
func stripSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) || r == 0 {
			return -1
		}
		return r
	}, s)
}
