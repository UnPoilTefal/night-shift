package investigation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/UnPoilTefal/night-shift/internal/forge"
	"github.com/UnPoilTefal/night-shift/internal/verdict"
)

// DefaultLabel marque les tickets ouverts par l'enquête.
const DefaultLabel = "opened-by-investigation"

// La virgule sépare des labels sur certaines forges : elle est exclue, sans
// quoi un label en cacherait un second.
var labelForm = regexp.MustCompile(`^[\p{L}\p{N}]([\p{L}\p{N} ._:'’-]{0,48}[\p{L}\p{N}._:'’-])?$`)

// CheckLabel refuse un label qui ferait d'un ticket d'enquête un ticket
// d'une passe, ou qui se confondrait avec son cycle de vie.
func CheckLabel(label string) error {
	// GitLab lit ces deux mots comme des mots-clés dans son filtre par label.
	if strings.EqualFold(label, "Any") || strings.EqualFold(label, "None") {
		return fmt.Errorf("le label %q est un mot-clé des filtres de la forge", label)
	}
	for _, reserved := range []string{
		forge.LabelReady, forge.LabelInProgress, forge.LabelHuman, forge.LabelNeedsInfo,
		forge.LabelTriage, forge.LabelSensitiveZone,
	} {
		if strings.EqualFold(strings.TrimSpace(label), reserved) {
			return fmt.Errorf("le label %q est réservé aux passes : un ticket d'enquête n'est jamais éligible à une passe", reserved)
		}
	}
	if !labelForm.MatchString(label) {
		return errors.New("label invalide : lettres, chiffres, espaces, apostrophes et . _ : -, 50 caractères au plus, sans virgule")
	}
	return nil
}

// Publisher publie des enquêtes dans un dépôt.
type Publisher struct {
	// Tickets est la source de tickets ; nil n'est permis qu'à blanc, et
	// rien n'est alors lu sur la forge.
	Tickets forge.TicketSource
	Repo    string
	Label   string
	// TrustedAuthors complète les auteurs que la forge dit associés au
	// dépôt : le compte du jeton, quand la forge ne le dit pas associé.
	TrustedAuthors []string
	// Credentials sont les identifiants qu'aucun texte publié ne doit porter.
	Credentials []Credential
	// Journal est l'archive du journal des verdicts.
	Journal string
	// DryRun, s'il est renseigné, est le dossier où écrire ce qui aurait été
	// publié : rien n'est écrit sur la forge.
	DryRun string
}

// Action est ce qu'une publication a fait.
type Action string

// Actions d'une publication.
const (
	// Created : un ticket est ouvert.
	Created Action = "created"
	// Commented : un ticket ouvert de la panne est commenté.
	Commented Action = "commented"
	// Already : cette enquête était déjà publiée.
	Already Action = "already-published"
)

// Outcome rend compte d'une publication. Il ne porte aucun texte de
// l'enquête.
type Outcome struct {
	Action Action
	ID     string
	// Number est le ticket ; zéro à blanc quand il serait à créer.
	Number int
	URL    string
	// Held dit que le rapport est retenu, et pourquoi.
	Held []string
	// File est le fichier écrit à blanc.
	File string
	// Unrecognized sont les tickets où un auteur non reconnu a écrit la
	// marque de cette enquête : elle n'y compte pas.
	Unrecognized []int
}

// blocked marque une erreur que relancer la commande ne lèverait pas.
type blocked struct{ error }

func (b blocked) Unwrap() error { return b.error }

// Retryable dit si, après err, relancer la même commande est correct.
func Retryable(err error) bool {
	var b blocked
	return !errors.Is(err, forge.ErrLabelNotSet) && !errors.As(err, &b)
}

// Publish publie l'enquête in. La relancer ne publie rien de plus. Une
// erreur laisse in intacte ; Retryable dit si la relance est correcte.
func (p Publisher) Publish(ctx context.Context, in Input) (Outcome, error) {
	if err := CheckLabel(p.Label); err != nil {
		return Outcome{}, err
	}
	if p.Tickets == nil && p.DryRun == "" {
		return Outcome{}, errors.New("aucune source de tickets")
	}
	check := newChecker(p.Credentials)
	c := check.screen(in)
	out := Outcome{ID: c.id, Held: c.held}

	// Deux publications à la fois sur la même machine liraient avant que
	// l'autre n'écrive : elles passent l'une après l'autre.
	unlock, err := lock(p.Journal)
	if err != nil {
		return out, fmt.Errorf("journal des verdicts : %w", err)
	}
	defer unlock()

	var target *forge.Ticket
	// restricted : le commentaire ne recopie rien, le ticket étant confié à
	// une passe.
	restricted := false
	if p.Tickets != nil {
		// Ce qu'une publication précédente de cette enquête a écrit est
		// postérieur à sa date, à un jour d'écart d'horloge près.
		since := in.At
		if now := time.Now(); since.After(now) {
			since = now
		}
		tickets, all, err := p.tickets(ctx, since.Add(-24*time.Hour))
		if err != nil {
			return out, fmt.Errorf("lecture des tickets : %w", err)
		}
		if n, text, ok := published(tickets, c.id); ok {
			out.Action, out.Number = Already, n
			// En début de ligne : une citation, indentée, ne l'imite pas. La
			// forge peut retirer la fin de ligne finale.
			return out, p.record(out, in, c, strings.Contains(text, "\n"+withheld))
		}
		// Aucun ticket de confiance ne porte la marque : ceux qui la portent
		// viennent d'auteurs non reconnus.
		for _, t := range all {
			if _, _, ok := published([]forge.Ticket{t}, c.id); ok {
				out.Unrecognized = append(out.Unrecognized, t.Number)
			}
		}
		target = openFor(tickets, in.Keys)
	}

	title, body := c.title(), ""
	out.Action = Created
	if target != nil {
		out.Action, out.Number, body = Commented, target.Number, c.comment()
		if restricted = delegated(*target); restricted {
			body = c.bareComment()
		}
	} else {
		body = c.ticket()
	}
	// Dernier filet : rien ne part qui porte encore un identifiant. Le titre et
	// le corps sont lus comme screen les a lus. Le label part dans un champ à
	// part, et se contrôle seul : mis bout à bout avec le corps, il compléterait
	// un identifiant que l'agent aurait écrit sans sa fin.
	names := check.found(title, body)
	if len(names) == 0 {
		names = check.found(p.Label)
	}
	if len(names) > 0 {
		return out, blocked{fmt.Errorf("rien n'est publié : le texte à envoyer porte l'identifiant %q", names)}
	}

	switch {
	case p.DryRun != "":
		out.File, err = p.writeDryRun(out, title, body)
		if err != nil {
			return out, fmt.Errorf("mode à blanc : %w", err)
		}
	case out.Action == Commented:
		if err := p.Tickets.Comment(ctx, p.Repo, out.Number, body); err != nil {
			return out, fmt.Errorf("commentaire du ticket #%d : %w", out.Number, err)
		}
	default:
		out.Number, out.URL, err = p.Tickets.CreateLabeledIssue(ctx, p.Repo, p.Label, title, body)
		if err != nil {
			return out, fmt.Errorf("ouverture du ticket : %w", err)
		}
	}
	return out, p.record(out, in, c, restricted)
}

// delegated dit si le ticket est confié à une passe, ou près de l'être : ce
// qui s'y écrit entre dans le brief de l'agent.
func delegated(t forge.Ticket) bool {
	return slices.ContainsFunc(t.Labels, func(l string) bool {
		return strings.EqualFold(l, forge.LabelReady) || strings.EqualFold(l, forge.LabelInProgress)
	})
}

// OpenTicket rend le ticket ouvert qui porte déjà l'une des clés, pour ne
// pas enquêter deux fois sur la même panne. Il ne lit que les tickets
// ouverts.
func (p Publisher) OpenTicket(ctx context.Context, keys []string) (number int, ok bool, err error) {
	tickets, _, err := p.tickets(ctx, time.Time{})
	if err != nil {
		return 0, false, err
	}
	if t := openFor(tickets, keys); t != nil {
		return t.Number, true, nil
	}
	return 0, false, nil
}

// tickets rend les tickets de l'enquête, du plus ancien au plus récent : ils
// portent son label et leur auteur est de confiance. Seuls les commentaires
// de tels auteurs sont gardés : la marque recopiée par un tiers ne compte
// pas. all sont tous les tickets lus, sans ce filtre.
func (p Publisher) tickets(ctx context.Context, closedSince time.Time) (out, all []forge.Ticket, err error) {
	all, err = p.Tickets.LabeledTickets(ctx, p.Repo, p.Label, closedSince)
	if err != nil {
		return nil, nil, err
	}
	// Comme les passes, sans tenir compte de la casse des identifiants.
	trusted := func(author string, associated bool) bool {
		return associated || slices.ContainsFunc(p.TrustedAuthors, func(a string) bool { return strings.EqualFold(a, author) })
	}
	for _, t := range all {
		if !trusted(t.Author, t.AuthorAssociated) {
			continue
		}
		t.Comments = slices.DeleteFunc(slices.Clone(t.Comments), func(c forge.Comment) bool { return !trusted(c.Author, c.Associated) })
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b forge.Ticket) int { return cmp.Compare(a.Number, b.Number) })
	return out, all, nil
}

// texts rend le corps du ticket et ses commentaires.
func texts(t forge.Ticket) []string {
	out := []string{t.Body}
	for _, c := range t.Comments {
		out = append(out, c.Body)
	}
	return out
}

// markers rend les marques d'un ticket, corps et commentaires.
func markers(t forge.Ticket) [][]string {
	var out [][]string
	for _, text := range texts(t) {
		out = append(out, markerLine.FindAllStringSubmatch(text, -1)...)
	}
	return out
}

// published dit quel ticket, ouvert ou fermé, porte déjà l'enquête id, et
// dans quel texte.
func published(tickets []forge.Ticket, id string) (int, string, bool) {
	for _, t := range tickets {
		for _, text := range texts(t) {
			for _, m := range markerLine.FindAllStringSubmatch(text, -1) {
				if m[1] == id {
					return t.Number, text, true
				}
			}
		}
	}
	return 0, "", false
}

// openFor rend le plus ancien ticket ouvert qui porte l'une des clés.
func openFor(tickets []forge.Ticket, keys []string) *forge.Ticket {
	for _, t := range tickets {
		if t.Closed {
			continue
		}
		for _, m := range markers(t) {
			have := strings.Split(m[2], ",")
			if slices.ContainsFunc(keys, func(k string) bool { return slices.Contains(have, digest(k)) }) {
				return &t
			}
		}
	}
	return nil
}

// writeDryRun écrit ce qui aurait été publié. Le nom ne dépend que de
// l'enquête : la rejouer remplace le même fichier.
func (p Publisher) writeDryRun(out Outcome, title, body string) (string, error) {
	if err := os.MkdirAll(p.DryRun, 0o750); err != nil {
		return "", err
	}
	name, head := out.ID+"-ticket.md", fmt.Sprintf("Dépôt : %s\nLabel : %s\nTitre : %s\n\n", p.Repo, p.Label, title)
	if out.Action == Commented {
		name, head = out.ID+"-comment.md", fmt.Sprintf("Dépôt : %s\nCommentaire du ticket : #%d\n\n", p.Repo, out.Number)
	}
	tmp, err := os.CreateTemp(p.DryRun, ".partial-*")
	if err != nil {
		return "", err
	}
	_, err = tmp.WriteString(head + body)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	path := filepath.Join(p.DryRun, name)
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	return path, nil
}

// record écrit le verdict de la publication, une fois par enquête : une
// relance après une interruption écrit celui qui manque.
func (p Publisher) record(out Outcome, in Input, c content, restricted bool) error {
	pass := "investigation-" + out.ID
	v := verdict.Verdict{
		At: time.Now().UTC(), Platform: verdict.Platform, Pass: pass, Repo: p.Repo, AgentConfig: c.config,
		Brick: "B28", Realization: "publication d'un rapport d'enquête (ADR 0015)",
		Result: verdict.Left, Effect: p.DryRun == "",
		ActionClass: "publication d'un rapport d'enquête", Fingerprint: out.ID, WrittenBy: "investigate publish",
	}
	if out.Number > 0 {
		v.Ticket = fmt.Sprintf("%s#%d", p.Repo, out.Number)
	}
	switch {
	case len(c.held) > 0:
		v.Result, v.Rule = verdict.Refused, "contrôle des identifiants"
	case in.Failure != "":
		v.Result, v.Rule = verdict.Stopped, "enquête non aboutie"
	}
	if restricted {
		const rule = "ticket confié à une passe : rapport non recopié"
		if v.Rule != "" {
			v.Rule += " ; "
		}
		v.Rule += rule
	}
	where := "à blanc"
	if p.DryRun == "" {
		where = fmt.Sprintf("sur le ticket #%d", out.Number)
	}
	wrap := func(err error) error {
		hint := "relancer l'écrira, une fois le journal accessible en écriture"
		// La marque d'un auteur non reconnu : une relance peut publier de
		// nouveau, au lieu de seulement écrire le verdict.
		if len(out.Unrecognized) > 0 {
			hint = "le journal est à rendre accessible en écriture"
		}
		return fmt.Errorf("enquête publiée %s, mais son verdict n'est pas écrit (%s) : %w", where, hint, err)
	}
	have, err := verdict.Read(p.Journal, pass)
	if err != nil {
		return blocked{fmt.Errorf("enquête publiée %s, mais son verdict n'est pas écrit : %s est illisible, à réparer ou à déplacer avant toute relance : %w",
			where, filepath.Join(p.Journal, pass, verdict.File), err)}
	}
	if slices.ContainsFunc(have, func(h verdict.Verdict) bool { return h.Effect == v.Effect }) {
		return nil
	}
	if err := verdict.Append(p.Journal, v); err != nil {
		return wrap(err)
	}
	return nil
}

// lock prend le verrou du journal, rendu par la fonction retournée ou par la
// fin du processus.
func lock(journal string) (func(), error) {
	if err := os.MkdirAll(journal, 0o750); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(journal, ".investigate.lock"), os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW, 0o600) // #nosec G304 -- nom construit ici
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil { // #nosec G115 -- un descripteur tient dans un int
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}
