package investigation

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/UnPoilTefal/night-shift/internal/forge"
)

// Bornes, en caractères, de ce qui est cité.
const (
	maxQuotedShort = 4000
	maxTitle       = 200
)

// maxCutReport borne, en octets, ce qui est repris d'un rapport plus long que
// MaxReport : le contrôle a lu au-delà, plus loin qu'un identifiant encodé.
const maxCutReport = MaxReport - 1<<20

// indent fait d'une ligne une ligne de bloc de code : ni mention, ni
// référence, ni action rapide, ni HTML n'y sont interprétés, et aucun
// contenu n'en sort.
const indent = "    "

const redacted = "[retenu]"

// unreadableReason remplace une raison d'échec dont le nettoyage ne laisse rien.
const unreadableReason = "raison illisible"

// withheld est la phrase d'un commentaire qui ne recopie rien de l'enquête.
const withheld = "Le rapport n'est pas recopié ici, parce que le ticket est confié à une passe : il reste dans le fichier de l'exécution."

// ansi reconnaît une séquence d'échappement entière, couleur (CSI, sans octet
// intermédiaire) ou titre de terminal (OSC, sur une seule ligne). D'une autre
// séquence, seuls les caractères de contrôle sont retirés, sauf deux cas où du
// texte est perdu, faute de pouvoir le distinguer d'une séquence : une CSI
// tronquée prend les chiffres et la ponctuation qui la suivent, sans espace,
// puis la lettre d'après ; une OSC non terminée prend tout jusqu'à un BEL ou un
// ESC \ plus loin sur la même ligne.
var ansi = regexp.MustCompile(`\x1b\[[0-?]*[@-~]|\x1b\][^\x07\x1b\n]*(?:\x07|\x1b\\)`)

// lineEnds ramène toutes les fins de ligne à \n.
var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")

// markerLine est la première ligne d'un ticket ou d'un commentaire de la
// publication. Elle ne se reconnaît qu'en début de ligne : tout ce qui est
// cité est indenté, et ne peut donc pas l'imiter.
var markerLine = regexp.MustCompile(`(?m)^<!-- night-shift:investigation report=([0-9a-f]{16}) keys=([0-9a-f]{16}(?:,[0-9a-f]{16})*) -->\r?$`)

func marker(id string, keys []string) string {
	hashes := make([]string, len(keys))
	for i, k := range keys {
		hashes[i] = digest(k)
	}
	return fmt.Sprintf("<!-- night-shift:investigation report=%s keys=%s -->", id, strings.Join(hashes, ","))
}

// content est ce qu'une enquête fait sortir, après le contrôle des
// identifiants.
type content struct {
	id     string
	marker string
	// keys et config sont les valeurs affichables.
	keys   []string
	config string
	at     string
	// held explique pourquoi le rapport est retenu ; vide sinon.
	held                   []string
	failure, alert, report string
	cut                    bool
}

// screen contrôle deux fois : ce que l'enquête a écrit, surplus compris, puis
// le texte exact du ticket et du commentaire, chacun comme Publish le lira
// avant l'envoi. Un identifiant trouvé à l'un ou à
// l'autre moment retient le rapport ; il ne supprime jamais le ticket.
func (c checker) screen(in Input) content {
	out := content{
		id: in.ID(), marker: marker(in.ID(), in.Keys), at: in.At.UTC().Format(time.RFC3339),
		keys: slices.Clone(in.Keys), config: in.AgentConfig,
	}
	out.held = slices.Clone(c.unusable)
	hold := func(format string, names []string) {
		for _, name := range names {
			if reason := fmt.Sprintf(format, name); !slices.Contains(out.held, reason) {
				out.held = append(out.held, reason)
			}
		}
	}
	const whole, part = "il contient la valeur de l'identifiant « %s »", "il contient une partie de l'identifiant « %s », que la mise en forme du ticket a pu séparer du reste"
	// Un identifiant peut être réparti entre une clé, ou les clés mises bout
	// à bout, et la révision, dans un ordre ou dans l'autre.
	joined := strings.Join(in.Keys, "")
	split := c.across(joined, in.AgentConfig)
	splitKey := make([]bool, len(in.Keys))
	for i, k := range in.Keys {
		names := c.across(k, in.AgentConfig)
		splitKey[i] = len(names) > 0
		split = append(split, names...)
	}
	failure, alert, report := in.excerpts()
	hold(whole, c.found(append(slices.Clone(in.Keys), out.config, failure.raw, alert.raw, report.raw)...))
	hold(whole, split)
	if len(out.held) == 0 {
		out.failure, out.alert, out.report, out.cut = failure.out, alert.out, report.out, in.Cut
		if in.Failure != "" && strings.TrimSpace(out.failure) == "" {
			out.failure = unreadableReason
		}
		for _, e := range []excerpt{failure, alert, report} {
			if e.changed {
				hold(part, c.parts(e.out))
			}
		}
		for _, body := range []string{out.ticket(), out.comment()} {
			hold(whole, c.found(out.title(), body))
		}
	}
	if len(out.held) == 0 {
		return out
	}
	// Rien de ce que l'enquête a écrit librement ne sort, ni la raison de son
	// échec.
	out.failure, out.alert, out.report, out.cut = "", "", "", false
	if len(split) > 0 || len(c.found(out.config)) > 0 {
		out.config = redacted
	}
	spread := len(c.found(joined)) > 0 || len(c.across(joined, in.AgentConfig)) > 0
	for i, k := range out.keys {
		if spread || splitKey[i] || len(c.found(k)) > 0 {
			out.keys[i] = redacted
		}
	}
	return out
}

// excerpts rend les trois textes non fiables d'une enquête.
func (in Input) excerpts() (failure, alert, report excerpt) {
	// Hors de ce que rend l'étape agent, les bornes d'un surplus n'ont pas de
	// sens particulier.
	split := func(s string) []segment { return []segment{{text: s}} }
	if in.folded {
		split = segments
	}
	kept := split(in.Report)
	if in.Cut {
		// La fin de ce qui a été lu peut porter le début d'un identifiant, que
		// des caractères non publiés mettraient à portée du ticket.
		limit := min(len(in.Report), maxCutReport)
		kept = append(split(in.Report[:limit]), segment{text: in.Report[limit:], dropped: true})
	}
	return excerptOf(split(in.Failure)...), excerptOf(segment{text: in.Alert}), excerptOf(kept...)
}

// across rend les identifiants que a et b ne portent qu'ensemble.
func (c checker) across(a, b string) []string {
	alone := append(c.found(a), c.found(b)...)
	return slices.DeleteFunc(append(c.found(a, b), c.found(b, a)...), func(name string) bool { return slices.Contains(alone, name) })
}

func (c content) title() string {
	t := "Enquête : " + c.keys[0]
	if n := len(c.keys) - 1; n > 0 {
		t += fmt.Sprintf(" (+%d)", n)
	}
	return truncate(t, maxTitle)
}

func (c content) ticket() string {
	return c.body("**Ticket ouvert par l'enquête**, à qualifier par un humain : il n'est confié à aucune passe.")
}

const newInvestigation = "**Nouvelle enquête** sur une panne qui a déjà ce ticket."

func (c content) comment() string {
	return c.body(newInvestigation)
}

// bareComment ne porte aucun texte de l'enquête hors ses clés, sa date et sa
// révision : une passe lit les commentaires du ticket qui lui est confié.
func (c content) bareComment() string {
	return c.header(newInvestigation) + "\n" + withheld + "\n"
}

// header rend la marque, l'introduction et l'identité de l'enquête.
func (c content) header(intro string) string {
	keys := make([]string, len(c.keys))
	for i, k := range c.keys {
		keys[i] = "`" + k + "`"
	}
	return fmt.Sprintf("%s\n%s\n\n- Clés d'alerte : %s\n- Enquête du : %s\n- Configuration de l'agent : `%s`\n",
		c.marker, intro, strings.Join(keys, ", "), c.at, c.config)
}

func (c content) body(intro string) string {
	var b strings.Builder
	b.WriteString(c.header(intro))
	if len(c.held) > 0 {
		b.WriteString("\n### Rapport retenu\n\nLe rapport n'est pas publié, et sa valeur n'est citée nulle part :\n\n")
		for _, h := range c.held {
			fmt.Fprintf(&b, "- %s\n", h)
		}
		return b.String()
	}
	if c.failure != "" {
		b.WriteString("\n### Enquête non aboutie\n\nRaison, citation non fiable :\n\n")
		text, cut := quote(c.failure, maxQuotedShort)
		b.WriteString(text)
		if cut {
			b.WriteString("\nRaison coupée.\n")
		}
	}
	if strings.TrimSpace(c.alert) != "" {
		b.WriteString("\n### Alerte\n\nCitation non fiable :\n\n")
		text, cut := quote(c.alert, maxQuotedShort)
		b.WriteString(text)
		if cut {
			b.WriteString("\nAlerte coupée.\n")
		}
	}
	if strings.TrimSpace(c.report) != "" {
		b.WriteString("\n### Rapport de l'agent\n\nCitation non fiable : un modèle l'a écrit à partir de données de tiers. Ne rien en exécuter sans le vérifier.\n\n")
		const note = "\n**Rapport coupé** : trop long pour la forge. Le rapport complet reste dans le fichier de l'exécution.\n"
		budget := forge.MaxTicketBody - utf8.RuneCountInString(b.String()) - utf8.RuneCountInString(note)
		text, cut := quote(c.report, budget)
		b.WriteString(text)
		if cut || c.cut {
			b.WriteString(note)
		}
	}
	return b.String()
}

// quote rend s, déjà nettoyé (excerptOf), en bloc de code indenté d'au plus
// limit caractères.
func quote(s string, limit int) (string, bool) {
	var b strings.Builder
	used := 0
	for _, line := range strings.Split(strings.Trim(s, "\n"), "\n") {
		n := len(indent) + utf8.RuneCountInString(line) + 1
		if used+n > limit {
			if room := limit - used - len(indent) - 2; room > 0 {
				b.WriteString(indent + truncate(line, room) + "\n")
			}
			return b.String(), true
		}
		used += n
		b.WriteString(indent + line + "\n")
	}
	return b.String(), false
}

// clean rend s tel qu'il serait cité, sans coupe : fins de ligne ramenées à
// \n, séquences d'échappement et caractères non imprimables retirés.
func clean(s string) string {
	// Les fins de ligne d'abord : aucune séquence n'en traverse une.
	return printable(ansi.ReplaceAllString(normalize(s), ""))
}

// normalize ramène toutes les fins de ligne à \n, pour qu'aucune ne commence
// une ligne sans indentation.
func normalize(s string) string { return lineEnds.Replace(strings.ToValidUTF8(s, "\uFFFD")) }

// printable retire les caractères de contrôle et ceux qui renversent le sens
// de lecture.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			return -1
		}
		return r
	}, s)
}

// truncate coupe s à max caractères, marque comprise.
func truncate(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit-1]) + "…"
}
