package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/UnPoilTefal/night-shift/internal/forge"
	"github.com/UnPoilTefal/night-shift/internal/investigation"
)

const investigateUsage = `usage : night-shift investigate publish [options]

  publish   publie le rapport d'une enquête : un ticket, ou un commentaire si la panne en a déjà un d'ouvert
`

func runInvestigate(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "publish" {
		_, _ = fmt.Fprint(stderr, investigateUsage)
		return 2
	}
	return runInvestigatePublish(args[1:], stdout, stderr)
}

// runInvestigatePublish est l'étape de confiance, sans modèle, d'une enquête
// (ADR 0015). Elle ne lit aucun jeton des passes : le sien vient d'un
// fichier.
func runInvestigatePublish(args []string, stdout, stderr io.Writer) int {
	const cmd = "investigate publish"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var p investigation.Publisher
	var credentials, authors stringList
	fs.StringVar(&p.Repo, "repo", "", "dépôt des tickets d'enquête")
	fs.StringVar(&p.Label, "label", investigation.DefaultLabel, "label des tickets ouverts par l'enquête")
	metadata := fs.String("metadata", "", "fichier JSON de l'enquête : alertKeys, investigatedAt, agentConfig, failure, alert")
	report := fs.String("report", "", "rapport Markdown de l'agent ; facultatif si failure dit l'échec")
	tokenFile := fs.String("token-file", "", "fichier du jeton de cette publication, limité aux tickets de --repo ; facultatif avec --dry-run, qui alors ne lit rien sur la forge")
	fs.Var(&credentials, "credential", "identifiant de l'enquête à ne jamais publier, NOM=fichier (répétable)")
	fs.Var(&authors, "trusted-author", "compte du jeton, quand la forge ne le dit pas associé au dépôt (répétable)")
	fs.StringVar(&p.Journal, "journal", "", "archive du journal des verdicts")
	fs.StringVar(&p.DryRun, "dry-run", "", "mode à blanc : écrit le ticket ou le commentaire prévu dans ce dossier, rien sur la forge")
	ff := addForgeFlags(fs, false)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	usageError := func(format string, a ...any) int {
		_, _ = fmt.Fprintf(stderr, cmd+" : "+format+"\n", a...)
		return 2
	}
	switch {
	case fs.NArg() > 0:
		return usageError("%d argument(s) en trop, après les options", fs.NArg())
	case p.Repo == "" || *metadata == "" || p.Journal == "":
		return usageError("--repo, --metadata et --journal sont requis")
	case *tokenFile == "" && p.DryRun == "":
		return usageError("--token-file est requis hors du mode à blanc")
	}
	if err := investigation.CheckLabel(p.Label); err != nil {
		return usageError("%v", err)
	}
	for _, s := range credentials {
		c, err := investigation.ParseCredential(s)
		if err != nil {
			return usageError("%v", err)
		}
		p.Credentials = append(p.Credentials, c)
	}
	p.TrustedAuthors = authors
	a, err := lookupForge(ff.name)
	if err != nil {
		return usageError("%v", err)
	}
	if err := a.validRepo(p.Repo); err != nil {
		return usageError("forge %s : %v", a.name, err)
	}
	apiURL, gitURL, err := ff.addresses(a)
	if err != nil {
		return usageError("%v", err)
	}
	if *tokenFile != "" {
		b, err := os.ReadFile(*tokenFile) // #nosec G304 -- chemin fourni par le déploiement
		if err != nil {
			return usageError("le fichier de --token-file est illisible")
		}
		token := strings.TrimSpace(string(b))
		if token == "" {
			return usageError("le fichier de --token-file est vide")
		}
		p.Tickets = a.open(apiURL, gitURL, token)
		p.Credentials = append(p.Credentials, investigation.Credential{Name: "jeton-de-publication", Path: *tokenFile})
	}

	in, err := investigation.Load(*metadata, *report)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s : %v\n", cmd, err)
		return 1
	}
	if len(credentials) == 0 {
		_, _ = fmt.Fprintf(stderr, "%s : aucun --credential : le rapport n'est contrôlé contre aucun identifiant de l'enquête\n", cmd)
	}
	ctx, stop := stageContext()
	defer stop()
	out, err := p.Publish(ctx, in)
	for _, h := range out.Held {
		_, _ = fmt.Fprintf(stdout, "rapport retenu : %s\n", h)
	}
	for _, n := range out.Unrecognized {
		_, _ = fmt.Fprintf(stderr, "%s : %s#%d porte la marque de cette enquête, mais elle ne compte pas : son auteur, ou celui du ticket, n'est pas reconnu. Si cet auteur est le compte du jeton, le nommer avec --trusted-author.\n", cmd, p.Repo, n)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s : %v\n", cmd, err)
		switch {
		case errors.Is(err, forge.ErrLabelNotSet):
			_, _ = fmt.Fprintln(stderr, "NE PAS relancer avant d'avoir corrigé les droits du jeton sur les labels : chaque relance ouvrirait un ticket de plus. Fermer le ticket ouvert sans label, ou lui poser le label à la main.")
		case investigation.Retryable(err) && len(out.Unrecognized) == 0:
			_, _ = fmt.Fprintln(stderr, "Le rapport est conservé : relancer la même commande.")
		case investigation.Retryable(err):
			_, _ = fmt.Fprintln(stderr, "Le rapport est conservé.")
		}
		if len(out.Unrecognized) > 0 {
			_, _ = fmt.Fprintln(stderr, "Avant de relancer : si le compte du jeton est l'auteur non reconnu signalé plus haut, le nommer avec --trusted-author, sans quoi chaque relance peut ouvrir un ticket de plus.")
		}
		return 1
	}
	_, _ = fmt.Fprintln(stdout, describe(p, out))
	return 0
}

// describe rend compte d'une publication en une ligne.
func describe(p investigation.Publisher, out investigation.Outcome) string {
	head := "enquête " + out.ID + " : "
	switch {
	case out.Action == investigation.Already:
		return head + fmt.Sprintf("déjà publiée sur %s#%d, rien à faire", p.Repo, out.Number)
	case p.DryRun != "":
		what := "un ticket serait ouvert dans " + p.Repo
		if out.Action == investigation.Commented {
			what = fmt.Sprintf("%s#%d serait commenté", p.Repo, out.Number)
		}
		if p.Tickets == nil {
			what += " (forge non lue : un ticket ouvert de la même panne n'est pas cherché)"
		}
		return head + "à blanc, " + what + " : " + out.File
	case out.Action == investigation.Commented:
		return head + fmt.Sprintf("commentaire ajouté à %s#%d", p.Repo, out.Number)
	}
	return head + fmt.Sprintf("ticket %s#%d ouvert, %s", p.Repo, out.Number, out.URL)
}

// stringList est une option répétable.
type stringList []string

func (l *stringList) String() string { return strings.Join(*l, ",") }

func (l *stringList) Set(v string) error {
	*l = append(*l, v)
	return nil
}
