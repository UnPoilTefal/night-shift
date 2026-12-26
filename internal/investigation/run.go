package investigation

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Question est ce qu'une enquête confie au harnais.
type Question struct {
	// Instructions est la consigne de l'utilisateur, seul texte de confiance.
	Instructions string
	// Prompt porte l'alerte, présentée comme une donnée.
	Prompt string
}

// Run est ce que le harnais rend d'une enquête. Tout y est non fiable.
type Run struct {
	Report string
	// Failure dit pourquoi l'enquête n'a pas abouti ; vide sinon.
	Failure  string
	Steps    int
	CostUSD  float64
	Duration time.Duration
	// Commands sont les commandes lancées ; Denials, celles que le harnais a
	// refusées.
	Commands, Denials []string
}

// Investigator est le contrat du harnais d'une enquête (ADR 0012).
type Investigator interface {
	Investigate(ctx context.Context, q Question) Run
}

// Bornes, en caractères, de ce que le résultat joint au rapport : au-delà,
// la publication couperait le ticket.
const (
	maxModelReport = 36000
	maxCommands    = 30
	maxDenials     = 10
	maxCommand     = 300
)

// Compose joint au rapport du modèle ce que le code a constaté : durée,
// étapes, coût, sources inaccessibles, commandes lancées et refusées. run nil
// dit que le modèle n'a pas été appelé. Ce qui est coupé garde son surplus
// (Head), pour le contrôle des identifiants.
func Compose(run *Run, down []string) string {
	var b strings.Builder
	b.WriteString("## Exécution\n")
	if len(down) > 0 {
		fmt.Fprintf(&b, "Sources inaccessibles, constatées avant l'appel au modèle : %s.\n", strings.Join(down, ", "))
	}
	if run == nil {
		b.WriteString("Modèle non appelé.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "Durée : %s. Étapes : %s. Coût annoncé par le harnais : %s.\n",
		run.Duration.Round(time.Second), known(run.Steps, "%d"), known(run.CostUSD, "%.2f $"))
	if report := strings.TrimSpace(run.Report); report != "" {
		b.WriteString("\n" + Head(report, maxModelReport) + "\n")
	}
	list := func(title string, commands []string, limit int) {
		fmt.Fprintf(&b, "\n## %s\n", title)
		if len(commands) == 0 {
			b.WriteString("Aucune.\n")
		}
		for i, c := range commands {
			if i == limit {
				fmt.Fprintf(&b, "… et %d autres.\n", len(commands)-limit)
				return
			}
			b.WriteString("- " + Head(strings.Join(strings.Fields(c), " "), maxCommand) + "\n")
		}
	}
	list("Commandes lancées", run.Commands, maxCommands)
	list("Refus de permission", run.Denials, maxDenials)
	return b.String()
}

// known rend v, ou « inconnu » s'il est nul : le harnais interrompu ne l'a
// pas dit.
func known[T int | float64](v T, format string) string {
	if v == 0 {
		return "inconnu"
	}
	return fmt.Sprintf(format, v)
}
