package cli_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/UnPoilTefal/night-shift/internal/cli"
	"github.com/UnPoilTefal/night-shift/internal/forge"
	"github.com/UnPoilTefal/night-shift/internal/forge/memforge"
	"github.com/UnPoilTefal/night-shift/internal/investigation"
	"github.com/UnPoilTefal/night-shift/internal/verdict"
)

const (
	invRepo  = "o/tickets"
	invLabel = investigation.DefaultLabel
	// Identifiants factices.
	invToken  = "faux-jeton-de-publication-0001"
	invSecret = "faux+secret/de-lecture?42>x"
)

const invReport = `## Cause
Le pod redémarre.

## Preuve
` + "```" + `
kubectl describe pod api
` + "```" + `

## Non prouvé
Rien

## Accès manquant
Aucun
`

// bench est une publication d'enquête branchée sur une forge en mémoire.
type bench struct {
	t         *testing.T
	f         *memforge.Forge
	dir       string
	token     string
	journal   string
	published int
	// forge est le nom sous lequel f est au registre.
	forge string
}

var benches atomic.Int64

func newBench(t *testing.T) *bench {
	b := &bench{t: t, f: memforge.New(), dir: t.TempDir()}
	b.forge = fmt.Sprintf("memoire-%d", benches.Add(1))
	cli.AddForge(t, b.forge, "NIGHT_SHIFT_TEST_TOKEN", "http://memoire", "http://memoire",
		func(_, _, token string) cli.Forge {
			if token != invToken {
				t.Errorf("jeton = %q", token)
			}
			return b.f
		})
	b.token = b.file("token", invToken+"\n")
	b.journal = filepath.Join(b.dir, "journal")
	return b
}

func (b *bench) file(name, content string) string {
	b.t.Helper()
	p := filepath.Join(b.dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		b.t.Fatal(err)
	}
	return p
}

type meta map[string]any

func baseMeta(keys ...string) meta {
	return meta{"alertKeys": keys, "investigatedAt": "2026-12-25T10:00:00Z", "agentConfig": "o/config@abc123"}
}

// publish lance la commande ; report vide ne donne pas de --report.
func (b *bench) publish(m meta, report string, extra ...string) (int, string, string) {
	b.t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		b.t.Fatal(err)
	}
	b.published++
	args := []string{"investigate", "publish", "--forge", b.forge, "--repo", invRepo,
		"--metadata", b.file(fmt.Sprintf("meta-%d.json", b.published), string(raw)),
		"--journal", b.journal, "--token-file", b.token}
	if report != "" {
		args = append(args, "--report", b.file(fmt.Sprintf("report-%d.md", b.published), report))
	}
	return run(append(args, extra...)...)
}

func (b *bench) ok(m meta, report string, extra ...string) string {
	b.t.Helper()
	code, stdout, stderr := b.publish(m, report, extra...)
	if code != 0 {
		b.t.Fatalf("code = %d\n%s%s", code, stdout, stderr)
	}
	return stdout + stderr
}

func (b *bench) tickets() []memforge.Issue { return b.f.CreatedIssues(invRepo) }

func (b *bench) one() memforge.Issue {
	b.t.Helper()
	ts := b.tickets()
	if len(ts) != 1 {
		b.t.Fatalf("tickets = %+v, attendu un seul", ts)
	}
	return ts[0]
}

// verdicts relit tout le journal.
func (b *bench) verdicts() []verdict.Verdict {
	b.t.Helper()
	entries, err := os.ReadDir(b.journal)
	if err != nil {
		b.t.Fatal(err)
	}
	var out []verdict.Verdict
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		vs, err := verdict.Read(b.journal, e.Name())
		if err != nil {
			b.t.Fatal(err)
		}
		out = append(out, vs...)
	}
	return out
}

func contains(t *testing.T, s string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(s, w) {
			t.Errorf("attendu %q dans :\n%s", w, s)
		}
	}
}

// Critère 1.
func TestInvestigatePublishOpensALabelledTicket(t *testing.T) {
	b := newBench(t)
	out := b.ok(baseMeta("KubePodCrashLooping/shop/api"), invReport)

	got := b.one()
	if !slices.Equal(got.Labels, []string{invLabel}) {
		t.Fatalf("labels = %q", got.Labels)
	}
	contains(t, got.Title, "KubePodCrashLooping/shop/api")
	contains(t, got.Body, "`KubePodCrashLooping/shop/api`", "2026-12-25T10:00:00Z", "`o/config@abc123`", "    Le pod redémarre.", "    ## Accès manquant")
	contains(t, out, "o/tickets#1")

}

// Critère 1 : le label est configurable.
func TestInvestigatePublishUsesTheConfiguredLabel(t *testing.T) {
	b := newBench(t)
	b.ok(baseMeta("k"), invReport, "--label", "ouvert par l'enquête")
	if got := b.one().Labels; !slices.Equal(got, []string{"ouvert par l'enquête"}) {
		t.Fatalf("labels = %q", got)
	}
}

// Critère 2.
func TestInvestigatePublishGroupsTwoAlertsOfOneOutageInOneTicket(t *testing.T) {
	b := newBench(t)
	b.ok(baseMeta("AlertA/x", "AlertB/y"), invReport)
	contains(t, b.one().Body, "`AlertA/x`", "`AlertB/y`")
	contains(t, b.one().Title, "AlertA/x (+1)")
}

// Critère 3.
func TestInvestigatePublishCommentsTheOpenTicketOfTheSameAlert(t *testing.T) {
	b := newBench(t)
	b.ok(baseMeta("AlertA", "AlertB"), invReport)

	later := baseMeta("AlertB", "AlertC")
	later["investigatedAt"] = "2026-12-25T11:00:00Z"
	out := b.ok(later, invReport)
	got := b.one()
	if len(got.Comments) != 1 {
		t.Fatalf("commentaires = %q", got.Comments)
	}
	contains(t, got.Comments[0], "`AlertB`", "`AlertC`", "2026-12-25T11:00:00Z")
	contains(t, out, "commentaire ajouté à o/tickets#1")

	// La clé apportée par le commentaire compte aussi.
	third := baseMeta("AlertC")
	third["investigatedAt"] = "2026-12-25T12:00:00Z"
	b.ok(third, invReport)
	if got := b.one(); len(got.Comments) != 2 {
		t.Fatalf("commentaires = %d, attendu 2", len(got.Comments))
	}

	// Un ticket fermé ne compte pas.
	b.f.CloseIssue(invRepo, 1)
	fourth := baseMeta("AlertA")
	fourth["investigatedAt"] = "2026-12-25T13:00:00Z"
	b.ok(fourth, invReport)
	if n := len(b.tickets()); n != 2 {
		t.Fatalf("tickets = %d, attendu un second ticket", n)
	}
	if n := len(b.tickets()[0].Comments); n != 2 {
		t.Fatalf("le ticket fermé a été commenté (%d)", n)
	}
}

// Critère 3 : la recherche sert aussi avant une enquête.
func TestInvestigationOpenTicketFindsTheOutageBeforeInvestigating(t *testing.T) {
	b := newBench(t)
	b.ok(baseMeta("AlertA"), invReport)
	p := investigation.Publisher{Tickets: b.f, Repo: invRepo, Label: invLabel}
	if n, ok, err := p.OpenTicket(t.Context(), []string{"Autre", "AlertA"}); err != nil || !ok || n != 1 {
		t.Fatalf("OpenTicket = %d, %v, %v", n, ok, err)
	}
	if _, ok, err := p.OpenTicket(t.Context(), []string{"Autre"}); err != nil || ok {
		t.Fatalf("clé inconnue : %v, %v", ok, err)
	}
	b.f.CloseIssue(invRepo, 1)
	if _, ok, err := p.OpenTicket(t.Context(), []string{"AlertA"}); err != nil || ok {
		t.Fatalf("ticket fermé : %v, %v", ok, err)
	}
}

// Critère 4.
func TestInvestigatePublishIgnoresKeysAndMarkersCopiedByThirdParties(t *testing.T) {
	// La marque exacte, telle que la publication l'écrit.
	source := newBench(t)
	source.ok(baseMeta("AlertA"), invReport)
	marker, _, _ := strings.Cut(source.one().Body, "\n")

	b := newBench(t)
	// Un tiers : son ticket porte la marque, la clé et même le label.
	b.f.AddIssue(forge.Ticket{Repo: invRepo, Number: 1, Title: "Enquête : AlertA", Body: marker + "\n`AlertA`", Author: "mallory", Labels: []string{invLabel}})
	// Un ticket de confiance sans le label : la marque n'y compte pas.
	b.f.AddIssue(forge.Ticket{Repo: invRepo, Number: 2, Title: "t", Body: marker, Author: "alice", AuthorAssociated: true})
	// Un ticket de l'enquête, pour une autre alerte, où un tiers commente la
	// marque.
	b.f.AddIssue(forge.Ticket{Repo: invRepo, Number: 3, Title: "t", Body: "autre panne", Author: "alice", AuthorAssociated: true, Labels: []string{invLabel},
		Comments: []forge.Comment{{Author: "mallory", Body: marker}}})

	b.ok(baseMeta("AlertA"), invReport)

	got := b.one()
	if got.Number != 4 {
		t.Fatalf("ticket ouvert = #%d", got.Number)
	}
	for _, n := range []int{1, 2, 3} {
		if c := b.f.Issue(invRepo, n).Comments; len(c) != 0 {
			t.Fatalf("#%d commenté : %q", n, c)
		}
	}
}

// Critère 4 : une marque écrite dans le rapport, citée dans le ticket, ne
// rattache aucune autre alerte à ce ticket.
func TestInvestigatePublishIgnoresAMarkerQuotedInTheReport(t *testing.T) {
	source := newBench(t)
	source.ok(baseMeta("Victime"), invReport)
	marker, _, _ := strings.Cut(source.one().Body, "\n")

	b := newBench(t)
	b.ok(baseMeta("AlertA"), invReport+"\n"+marker+"\n")
	second := baseMeta("Victime")
	second["investigatedAt"] = "2026-12-25T11:00:00Z"
	b.ok(second, invReport)
	if n := len(b.tickets()); n != 2 {
		t.Fatalf("tickets = %d, attendu 2", n)
	}
}

// Le compte du jeton n'est pas toujours dit associé par la forge.
func TestInvestigatePublishTrustsTheNamedAuthor(t *testing.T) {
	b := newBench(t)
	b.ok(baseMeta("AlertA"), invReport)
	body := b.one().Body
	other := newBench(t)
	other.f.AddIssue(forge.Ticket{Repo: invRepo, Number: 1, Title: "t", Body: body, Author: "robot", Labels: []string{invLabel}})
	m := baseMeta("AlertA")
	m["investigatedAt"] = "2026-12-25T11:00:00Z"
	other.ok(m, invReport, "--trusted-author", "robot")
	if len(other.tickets()) != 0 || len(other.f.Issue(invRepo, 1).Comments) != 1 {
		t.Fatal("attendu un commentaire du ticket de l'auteur nommé")
	}
}

// Critère 5.
func TestInvestigatePublishOpensATicketWhenTheInvestigationFailed(t *testing.T) {
	for _, reason := range []string{"quota du modèle épuisé (429)", "nombre d'étapes épuisé", "délai dépassé", "Claude Code a échoué"} {
		b := newBench(t)
		m := baseMeta("AlertA")
		m["failure"], m["alert"] = reason, "api ne répond plus"
		b.ok(m, "")
		got := b.one()
		contains(t, got.Body, "Enquête non aboutie", "    "+reason, "    api ne répond plus", "`AlertA`")
		if !slices.Equal(got.Labels, []string{invLabel}) {
			t.Fatalf("labels = %q", got.Labels)
		}
		if vs := b.verdicts(); len(vs) != 1 || vs[0].Result != verdict.Stopped {
			t.Fatalf("verdicts = %+v", vs)
		}
	}
	// Un rapport vide vaut un échec.
	b := newBench(t)
	b.ok(baseMeta("AlertA"), " \n")
	contains(t, b.one().Body, "l'agent a rendu un rapport vide")
}

// Critère 6 : chaque forme, dans chaque champ qui part sur la forge.
func TestInvestigatePublishHoldsAReportCarryingACredential(t *testing.T) {
	percent := ""
	for _, c := range []byte(invSecret) {
		percent += fmt.Sprintf("%%%02X", c)
	}
	forms := map[string]string{
		"tel quel":        invSecret,
		"coupé de blancs": invSecret[:7] + " \n\t " + invSecret[7:],
		"%XX":             percent,
	}
	for i, prefix := range []string{"", "a", "ab"} {
		forms[fmt.Sprintf("base64 décalage %d", i)] = base64.StdEncoding.EncodeToString([]byte(prefix + invSecret + "zz"))
		forms[fmt.Sprintf("base64url décalage %d", i)] = base64.URLEncoding.EncodeToString([]byte(prefix + invSecret + "zz"))
	}
	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			cred := "--credential=lecture-metriques=" + b.file("secret", invSecret+"\n")
			out := b.ok(baseMeta("AlertA"), invReport+"\nvu : "+form+"\n", cred)
			noLeak(t, b, out, invSecret, form, "Le pod redémarre")
			contains(t, b.one().Body, "Rapport retenu", "lecture-metriques")
			if vs := b.verdicts(); len(vs) != 1 || vs[0].Result != verdict.Refused {
				t.Fatalf("verdicts = %+v", vs)
			}
		})
	}
}

// noLeak vérifie qu'aucune des chaînes n'est dans un ticket, un commentaire,
// la sortie ni le journal.
func noLeak(t *testing.T, b *bench, output string, values ...string) {
	t.Helper()
	all := output
	for _, i := range b.tickets() {
		all += i.Title + i.Body + strings.Join(i.Labels, " ") + strings.Join(i.Comments, " ")
	}
	vs, err := json.Marshal(b.verdicts())
	if err != nil {
		t.Fatal(err)
	}
	all += string(vs)
	for _, v := range values {
		if strings.Contains(all, v) {
			t.Errorf("%q est sorti :\n%s", v, all)
		}
	}
}

// Critère 6 : titre, clés, configuration, raison d'échec et alerte.
func TestInvestigatePublishChecksEveryOutgoingField(t *testing.T) {
	const secret = "FauxSecretAlphanum123"
	for name, change := range map[string]func(meta){
		"clé":           func(m meta) { m["alertKeys"] = []string{"AlertA/" + secret} },
		"configuration": func(m meta) { m["agentConfig"] = "o/config@" + secret },
		"échec":         func(m meta) { m["failure"] = "refusé avec " + secret },
		"alerte":        func(m meta) { m["alert"] = "annotation " + secret },
		"deux clés":     func(m meta) { m["alertKeys"] = []string{secret[:10], secret[10:]} },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			m := baseMeta("AlertA")
			change(m)
			out := b.ok(m, invReport, "--credential", "modele="+b.file("secret", secret))
			noLeak(t, b, out, secret, secret[:10], "Le pod redémarre")
			contains(t, b.one().Body, "Rapport retenu", "« modele »")
		})
	}
}

// Critère 6 : le jeton de publication est contrôlé sans être déclaré.
func TestInvestigatePublishHoldsItsOwnToken(t *testing.T) {
	b := newBench(t)
	out := b.ok(baseMeta("AlertA"), "jeton : "+invToken)
	noLeak(t, b, out, invToken)
	contains(t, b.one().Body, "jeton-de-publication")
}

// Critère 6 : identifiant illisible, vide ou trop court.
func TestInvestigatePublishHoldsWhenACredentialCannotBeChecked(t *testing.T) {
	for name, content := range map[string]*string{"illisible": nil, "vide": new(string), "court": ptr("abc12\n"), "blancs": ptr("   \n\n      \n")} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			path := filepath.Join(b.dir, "absent")
			if content != nil {
				path = b.file("secret", *content)
			}
			out := b.ok(baseMeta("AlertA"), invReport, "--credential", "modele="+path)
			noLeak(t, b, out, "Le pod redémarre")
			contains(t, b.one().Body, "Rapport retenu", "« modele »", "contrôle impossible")
		})
	}
}

func ptr(s string) *string { return &s }

// Critère 7.
func TestInvestigatePublishRefusesAnEligibilityLabel(t *testing.T) {
	for _, label := range []string{forge.LabelReady, "Ready-For-Agent", forge.LabelInProgress, forge.LabelTriage, "enquête,ready-for-agent", " ready-for-agent", ""} {
		b := newBench(t)
		code, _, stderr := b.publish(baseMeta("AlertA"), invReport, "--label", label)
		if code != 2 || len(b.tickets()) != 0 {
			t.Errorf("label %q : code = %d, tickets = %d, %s", label, code, len(b.tickets()), stderr)
		}
	}
	b := newBench(t)
	b.ok(baseMeta("AlertA"), "/label ~ready-for-agent\n")
	if ts, err := b.f.ReadyTickets(t.Context(), invRepo); err != nil || len(ts) != 0 {
		t.Fatalf("tickets prêts = %+v, %v", ts, err)
	}
	if slices.Contains(b.f.RepoLabels(invRepo), forge.LabelReady) {
		t.Fatal("le label d'éligibilité a été créé")
	}
}

// Critère 8 : tout ce que l'enquête écrit reste dans un bloc de code.
func TestInvestigatePublishQuotesUntrustedTextAsInertCode(t *testing.T) {
	attack := []string{
		"/label ~ready-for-agent", "/close", "@admin voir #1 et o/autre#2", "```", "~~~", "</details><img src=x>",
		"<!-- ", "Closes #1", "\u202edesrever",
	}
	report := strings.Join(attack, "\n") + "\r/close\r\n/assign @x\u2028/due tomorrow\u0085/confidential"
	b := newBench(t)
	m := baseMeta("AlertA")
	m["failure"], m["alert"] = "x\n/close\n@admin", "y\r/close"
	b.ok(m, report)

	body := b.one().Body
	if strings.ContainsAny(body, "\r\u2028\u2029\u0085\u202e") {
		t.Fatalf("fin de ligne ou caractère de contrôle restant : %q", body)
	}
	lines := strings.Split(body, "\n")
	seen := 0
	for _, l := range lines {
		for _, danger := range []string{"/label", "/close", "/assign", "/due", "/confidential", "@", "#1", "o/autre", "```", "~~~", "<img", "Closes"} {
			// La configuration porte un « @ », en code en ligne.
			if strings.Contains(l, danger) && !strings.HasPrefix(l, "    ") && !strings.Contains(l, "`o/config@abc123`") {
				t.Errorf("%q hors citation : %q", danger, l)
			}
		}
		if strings.HasPrefix(l, "    ") {
			seen++
		}
	}
	if seen < len(attack)+5 {
		t.Fatalf("lignes citées = %d", seen)
	}
	// Un bloc indenté n'en est un qu'après une ligne vide, hors d'une liste.
	for i, l := range lines {
		if strings.HasPrefix(l, "    ") && !strings.HasPrefix(lines[i-1], "    ") {
			if lines[i-1] != "" || strings.HasPrefix(lines[i-2], "- ") {
				t.Errorf("bloc mal ouvert après %q, %q", lines[i-2], lines[i-1])
			}
		}
	}
}

// Critère 8 : les clés et la configuration, écrites hors citation, ont un
// alphabet fermé.
func TestInvestigatePublishRejectsActiveKeys(t *testing.T) {
	for _, bad := range []string{"@admin", "a #1", "a\n/close", "/close", "a`b", "a-->b", ""} {
		b := newBench(t)
		for _, m := range []meta{baseMeta(bad), {"alertKeys": []string{"k"}, "investigatedAt": "2026-12-25T10:00:00Z", "agentConfig": bad}} {
			code, _, stderr := b.publish(m, invReport)
			if code != 1 || len(b.tickets()) != 0 {
				t.Errorf("%q : code = %d, %s", bad, code, stderr)
			}
		}
	}
}

// Critère 9.
func TestInvestigatePublishReplayPublishesNothingTwice(t *testing.T) {
	b := newBench(t)
	first := baseMeta("AlertA")
	b.ok(first, invReport)
	b.ok(first, invReport)
	second := baseMeta("AlertA")
	second["investigatedAt"] = "2026-12-25T11:00:00Z"
	b.ok(second, invReport)
	b.ok(second, invReport)
	got := b.one()
	if len(got.Comments) != 1 {
		t.Fatalf("commentaires = %d", len(got.Comments))
	}
	if n := len(b.verdicts()); n != 2 {
		t.Fatalf("verdicts = %d, attendu un par publication", n)
	}
	// Ticket fermé entre deux : la relance ne le rouvre pas sous un autre.
	b.f.CloseIssue(invRepo, 1)
	contains(t, b.ok(first, invReport), "déjà publiée")
	contains(t, b.ok(second, invReport), "déjà publiée")
	b.one()
}

// Critère 9 : tué après la création, avant le verdict.
func TestInvestigatePublishInterruptedBeforeTheVerdictResumes(t *testing.T) {
	b := newBench(t)
	// Le journal de cette enquête est un lien symbolique, que verdict
	// refuse : la publication s'arrête juste après la forge.
	probe := newBench(t)
	probe.ok(baseMeta("AlertA"), invReport)
	pass := probe.verdicts()[0].Pass
	dir := filepath.Join(b.journal, pass)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, verdict.File)
	if err := os.Symlink(filepath.Join(b.dir, "ailleurs"), link); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := b.publish(baseMeta("AlertA"), invReport)
	if code == 0 || !strings.Contains(stderr, "verdict") || !strings.Contains(stderr, "#1") {
		t.Fatalf("code = %d, %s", code, stderr)
	}
	b.one()
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	b.ok(baseMeta("AlertA"), invReport)
	if got := b.one(); len(got.Comments) != 0 {
		t.Fatalf("commentaires = %q", got.Comments)
	}
	if n := len(b.verdicts()); n != 1 {
		t.Fatalf("verdicts = %d", n)
	}
}

// Critère 10 : la forge en panne à chaque appel.
func TestInvestigatePublishFailsClearlyWhenTheForgeFails(t *testing.T) {
	for _, op := range []string{"LabeledTickets", "CreateLabeledIssue", "Comment"} {
		t.Run(op, func(t *testing.T) {
			b := newBench(t)
			m := baseMeta("AlertA")
			if op == "Comment" {
				b.ok(m, invReport)
				m["investigatedAt"] = "2026-12-25T11:00:00Z"
			}
			b.f.Fail = func(o string) error {
				if o == op {
					return errors.New("HTTP 503")
				}
				return nil
			}
			report := b.file("garde.md", invReport)
			code, _, stderr := b.publish(m, "", "--report", report)
			if code != 1 || !strings.Contains(stderr, "HTTP 503") || !strings.Contains(stderr, "relancer") {
				t.Fatalf("code = %d, %s", code, stderr)
			}
			if got, err := os.ReadFile(report); err != nil || string(got) != invReport {
				t.Fatalf("rapport non conservé : %v", err)
			}
			b.f.Fail = nil
			b.ok(m, "", "--report", report)
			got := b.one()
			if op == "Comment" && len(got.Comments) != 1 {
				t.Fatalf("commentaires = %d", len(got.Comments))
			}
		})
	}
}

// Critère 11.
func TestInvestigatePublishCutsAReportTooLongForTheForge(t *testing.T) {
	for name, report := range map[string]string{
		"beaucoup de lignes":    strings.Repeat("é ligne de log\n", 20000),
		"une seule ligne":       strings.Repeat("é", 200000),
		"au-delà de la lecture": strings.Repeat("a\n", investigation.MaxReport),
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			m := baseMeta("AlertA")
			b.ok(m, report)
			body := b.one().Body
			if n := utf8.RuneCountInString(body); n > forge.MaxTicketBody || n < forge.MaxTicketBody-200 {
				t.Fatalf("longueur = %d", n)
			}
			contains(t, body, "**Rapport coupé**")
		})
	}
	b := newBench(t)
	b.ok(baseMeta("AlertA"), invReport)
	if strings.Contains(b.one().Body, "coupé") {
		t.Fatal("un rapport court n'est pas coupé")
	}
}

// Critère 12.
func TestInvestigatePublishDryRunWritesNothingOnTheForge(t *testing.T) {
	b := newBench(t)
	writes := func(op string) error {
		if op != "LabeledTickets" {
			t.Errorf("appel %s à blanc", op)
		}
		return nil
	}
	dry := filepath.Join(b.dir, "blanc")
	b.f.Fail = writes
	out := b.ok(baseMeta("AlertA"), invReport, "--dry-run", dry)
	contains(t, out, "à blanc, un ticket serait ouvert")
	b.ok(baseMeta("AlertA"), invReport, "--dry-run", dry)
	files, _ := filepath.Glob(filepath.Join(dry, "*"))
	if len(files) != 1 || !strings.HasSuffix(files[0], "-ticket.md") {
		t.Fatalf("fichiers = %q", files)
	}
	body, _ := os.ReadFile(files[0])
	contains(t, string(body), "Titre : Enquête : AlertA", "Label : "+invLabel, "Le pod redémarre")
	if vs := b.verdicts(); len(vs) != 1 || vs[0].Effect {
		t.Fatalf("verdicts = %+v, attendu un seul, sans effet", vs)
	}

	// Avec le jeton, la forge est lue : le commentaire prévu est écrit.
	b.f.Fail = nil
	b.ok(baseMeta("AlertA"), invReport)
	if n := len(b.verdicts()); n != 2 {
		t.Fatalf("la publication réelle après un essai à blanc a son verdict : %d", n)
	}
	b.f.Fail = writes
	m := baseMeta("AlertA")
	m["investigatedAt"] = "2026-12-25T11:00:00Z"
	contains(t, b.ok(m, invReport, "--dry-run", dry), "o/tickets#1 serait commenté")
	if files, _ = filepath.Glob(filepath.Join(dry, "*-comment.md")); len(files) != 1 {
		t.Fatalf("commentaire prévu : %q", files)
	}

	// Sans jeton, elle n'est pas lue, et la sortie le dit.
	b.f.Fail = func(op string) error { t.Errorf("appel %s sans jeton", op); return nil }
	code, stdout, stderr := run("investigate", "publish", "--repo", "o/a", "--dry-run", dry, "--journal", b.journal,
		"--metadata", b.file("m.json", `{"alertKeys":["k"],"investigatedAt":"2026-12-25T10:00:00Z","agentConfig":"main"}`),
		"--report", b.file("r.md", invReport))
	if code != 0 || !strings.Contains(stdout, "forge non lue") {
		t.Fatalf("code = %d\n%s%s", code, stdout, stderr)
	}
}

// Critère 12 : un dossier impossible à écrire.
func TestInvestigatePublishDryRunReportsAWriteFailure(t *testing.T) {
	b := newBench(t)
	code, _, stderr := b.publish(baseMeta("AlertA"), invReport, "--dry-run", b.file("occupe", "x"))
	if code != 1 || !strings.Contains(stderr, "à blanc") {
		t.Fatalf("code = %d, %s", code, stderr)
	}
}

// Critère 13.
func TestInvestigatePublishJournalsOneVerdict(t *testing.T) {
	b := newBench(t)
	b.ok(baseMeta("AlertA"), invReport)
	vs := b.verdicts()
	if len(vs) != 1 {
		t.Fatalf("verdicts = %+v", vs)
	}
	v := vs[0]
	if v.AgentConfig != "o/config@abc123" || v.Ticket != "o/tickets#1" || v.Repo != invRepo || v.Result != verdict.Left || !v.Effect || v.WrittenBy != "investigate publish" {
		t.Fatalf("verdict = %+v", v)
	}
}

// Arguments et entrées invalides : rien n'est publié, aucune valeur citée.
func TestInvestigatePublishRejectsBadInput(t *testing.T) {
	b := newBench(t)
	good := b.file("good.json", `{"alertKeys":["k"],"investigatedAt":"2026-12-25T10:00:00Z","agentConfig":"main"}`)
	report := b.file("r.md", invReport)
	base := []string{"investigate", "publish", "--forge", b.forge, "--repo", invRepo, "--journal", b.journal, "--token-file", b.token}
	for name, c := range map[string]struct {
		code int
		args []string
	}{
		"sans métadonnées":      {2, []string{"--report", report}},
		"argument en trop":      {2, []string{"--metadata", good, "--report", report, "surplus"}},
		"métadonnées absentes":  {1, []string{"--metadata", "/absent", "--report", report}},
		"rapport absent":        {1, []string{"--metadata", good, "--report", "/absent"}},
		"ni rapport ni échec":   {1, []string{"--metadata", good}},
		"JSON cassé":            {1, []string{"--metadata", b.file("a.json", `{"alertKeys":`), "--report", report}},
		"champ inconnu":         {1, []string{"--metadata", b.file("b.json", `{"`+invSecret+`":1}`), "--report", report}},
		"texte après":           {1, []string{"--metadata", b.file("c.json", `{"alertKeys":["k"],"investigatedAt":"2026-12-25T10:00:00Z","agentConfig":"main"} {}`), "--report", report}},
		"sans clé":              {1, []string{"--metadata", b.file("d.json", `{"alertKeys":[],"investigatedAt":"2026-12-25T10:00:00Z","agentConfig":"main"}`), "--report", report}},
		"sans date":             {1, []string{"--metadata", b.file("e.json", `{"alertKeys":["k"],"agentConfig":"main"}`), "--report", report}},
		"identifiant mal formé": {2, []string{"--metadata", good, "--report", report, "--credential", invSecret}},
		"jeton illisible":       {2, []string{"--metadata", good, "--report", report, "--token-file", "/absent"}},
		"jeton vide":            {2, []string{"--metadata", good, "--report", report, "--token-file", b.file("vide", "\n")}},
		"sans jeton":            {2, []string{"--metadata", good, "--report", report, "--token-file", ""}},
		"forge inconnue":        {2, []string{"--metadata", good, "--report", report, "--forge", "autre"}},
	} {
		code, stdout, stderr := run(append(slices.Clone(base), c.args...)...)
		if code != c.code {
			t.Errorf("%s : code = %d, attendu %d : %s", name, code, c.code, stderr)
		}
		if strings.Contains(stdout+stderr, invSecret) {
			t.Errorf("%s : valeur citée : %s", name, stderr)
		}
	}
	if len(b.tickets()) != 0 {
		t.Fatal("une entrée invalide a publié")
	}
	if code, _, _ := run("investigate"); code != 2 {
		t.Error("investigate seul : code attendu 2")
	}
}

// Deux publications en même temps de la même enquête.
func TestInvestigatePublishConcurrentReplaysOpenOneTicket(t *testing.T) {
	b := newBench(t)
	m := b.file("m.json", `{"alertKeys":["k"],"investigatedAt":"2026-12-25T10:00:00Z","agentConfig":"main"}`)
	report := b.file("r.md", invReport)
	done := make(chan int)
	for range 8 {
		go func() {
			code, _, _ := run("investigate", "publish", "--forge", b.forge, "--repo", invRepo, "--metadata", m,
				"--report", report, "--journal", b.journal, "--token-file", b.token)
			done <- code
		}()
	}
	for range 8 {
		if code := <-done; code != 0 {
			t.Errorf("code = %d", code)
		}
	}
	b.one()
}

// lost fait l'écriture puis perd la réponse, comme une étape tuée ou un
// réseau coupé juste après que la forge a accepté.
type lost struct{ *memforge.Forge }

func (l lost) CreateLabeledIssue(ctx context.Context, repo, label, title, body string) (int, string, error) {
	_, _, _ = l.Forge.CreateLabeledIssue(ctx, repo, label, title, body)
	return 0, "", errors.New("réponse perdue")
}

func (l lost) Comment(ctx context.Context, repo string, number int, body string) error {
	_ = l.Forge.Comment(ctx, repo, number, body)
	return errors.New("réponse perdue")
}

// Critère 9 : la forge a écrit, l'étape ne l'a pas su.
func TestInvestigatePublishReplayAfterALostResponse(t *testing.T) {
	b := newBench(t)
	cli.AddForge(t, "perdue", "X", "http://m", "http://m", func(_, _, _ string) cli.Forge { return lost{b.f} })
	for i, m := range []meta{baseMeta("AlertA"), {"alertKeys": []string{"AlertA"}, "investigatedAt": "2026-12-25T11:00:00Z", "agentConfig": "o/config@abc123"}} {
		if code, _, stderr := b.publish(m, invReport, "--forge", "perdue"); code != 1 {
			t.Fatalf("publication %d : code = %d, %s", i, code, stderr)
		}
		contains(t, b.ok(m, invReport), "déjà publiée")
	}
	if got := b.one(); len(got.Comments) != 1 {
		t.Fatalf("commentaires = %d", len(got.Comments))
	}
}
