package investigation

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/UnPoilTefal/night-shift/internal/forge"
	"github.com/UnPoilTefal/night-shift/internal/forge/memforge"
)

// Chaque texte de l'agent est rempli d'une lettre à lui, absente des textes
// fixes : on retrouve ainsi ce qui l'entoure dans ce qui est envoyé.
const agentLetters = "ЖДЛ"

// placements sont les formes que prennent les textes de l'agent dans un ticket
// ou un commentaire, courts et coupés.
var placements = []struct {
	name  string
	sizes []int
	input func(t []string) Input
}{
	{"raison", []int{40}, func(t []string) Input { return Input{Metadata: Metadata{Failure: t[0]}} }},
	{"raison coupée", []int{5000}, func(t []string) Input { return Input{Metadata: Metadata{Failure: t[0]}} }},
	{"rapport", []int{40}, func(t []string) Input { return Input{Report: t[0]} }},
	{"rapport coupé", []int{70000}, func(t []string) Input { return Input{Report: t[0]} }},
	{"alerte et rapport", []int{40, 40}, func(t []string) Input { return Input{Metadata: Metadata{Alert: t[0]}, Report: t[1]} }},
	{"alerte coupée et rapport", []int{5000, 40}, func(t []string) Input { return Input{Metadata: Metadata{Alert: t[0]}, Report: t[1]} }},
	{"raison, alerte et rapport", []int{40, 40, 40}, func(t []string) Input {
		return Input{Metadata: Metadata{Failure: t[0], Alert: t[1]}, Report: t[2]}
	}},
	{"raison coupée et rapport", []int{5000, 40}, func(t []string) Input { return Input{Metadata: Metadata{Failure: t[0]}, Report: t[1]} }},
	{"étape agent", []int{40, 40, 40}, func(t []string) Input {
		return composed(Run{Report: t[0], Commands: []string{t[1]}, Denials: []string{t[2]}})
	}},
	{"étape agent, deux commandes", []int{40, 40}, func(t []string) Input {
		return composed(Run{Report: "ok", Commands: []string{t[0], t[1]}})
	}},
	{"étape agent, tout coupé", []int{40000, 400, 400}, func(t []string) Input {
		return composed(Run{Report: t[0], Commands: []string{t[1]}, Denials: []string{t[2]}})
	}},
}

// before64 rend une valeur imprimable dont la forme base64, ou base64url,
// finit par end, et cette forme sans sa fin ; faux s'il n'y en a pas.
func before64(end string) (value, form string, ok bool) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	enc := base64.StdEncoding
	if strings.ContainsAny(end, "-_") {
		enc = base64.URLEncoding
	}
	head := base64.StdEncoding.EncodeToString([]byte("faux-jeton-base64-"))
	missing := (4 - len(end)%4) % 4
	n := 1
	for range missing {
		n *= len(alphabet)
	}
	for i := range n {
		pad := ""
		for k, j := 0, i; k < missing; k, j = k+1, j/len(alphabet) {
			pad += string(alphabet[j%len(alphabet)])
		}
		raw, err := enc.DecodeString(head + pad + end)
		if err == nil && !strings.ContainsFunc(string(raw), func(r rune) bool { return r <= ' ' || r > '~' }) {
			return string(raw), head + pad, true
		}
	}
	return "", "", false
}

// Un texte de l'agent touche, une fois les blancs retirés, un texte fixe : une
// phrase du ticket, ou le label. Que ce texte complète un identifiant ne
// supprime jamais le ticket. Le titre, fait des clés, n'en touche aucun : il
// précède la marque.
func TestNoFixedTextNextToTheAgentsPreventsTheTicket(t *testing.T) {
	labels := []string{DefaultLabel, "Enquête", "x-FIN"}
	at := time.Now()
	publish := func(t *testing.T, in Input, label, value string, comment bool) (Outcome, error) {
		t.Helper()
		dir := t.TempDir()
		secret := filepath.Join(dir, "secret")
		if err := os.WriteFile(secret, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
		p := Publisher{Repo: "o/r", Label: label, Journal: filepath.Join(dir, "j"), DryRun: filepath.Join(dir, "p"),
			Credentials: []Credential{{Name: "cluster", Path: secret}}}
		if comment {
			f := memforge.New()
			f.AddIssue(forge.Ticket{Repo: "o/r", Number: 1, Labels: []string{label}, AuthorAssociated: true,
				Body: marker("0123456789abcdef", in.Keys) + "\n"})
			p.Tickets = f
		}
		return p.Publish(t.Context(), in)
	}
	var mu sync.Mutex
	tried := map[string]int{}
	t.Run("textes", func(t *testing.T) {
		for _, c := range placements {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				for _, comment := range []bool{false, true} {
					for _, label := range labels {
						build := func(texts []string) Input {
							in := c.input(texts)
							in.Keys, in.At, in.AgentConfig = []string{"A/b/c"}, at, "x"
							return in
						}
						// sent est ce qui part, mis bout à bout sans blancs.
						sent := func(in Input) (flat string, labelAt int) {
							got := checker{}.screen(in)
							body := got.ticket()
							if comment {
								body = got.comment()
							}
							flat = stripSpaces(got.title() + body)
							return flat + stripSpaces(label), len(flat)
						}
						var plain []string
						for i, size := range c.sizes {
							plain = append(plain, strings.Repeat(string([]rune(agentLetters)[i]), size))
						}
						flat, labelAt := sent(build(plain))
						for i, size := range c.sizes {
							letter := string([]rune(agentLetters)[i])
							shown := strings.Count(flat, letter)
							first, last := strings.Index(flat, letter), strings.LastIndex(flat, letter)+len(letter)
							// put écrit s à la fin, ou au début, de ce qui est montré.
							put := func(s string, end bool) Input {
								texts := append([]string(nil), plain...)
								n := len([]rune(s))
								texts[i] = s + strings.Repeat(letter, size-n)
								if end {
									texts[i] = strings.Repeat(letter, shown-n) + s + strings.Repeat(letter, size-shown)
								}
								return build(texts)
							}
							check := func(form, value, glued string, in Input, inLabel bool) {
								t.Helper()
								if now, _ := sent(in); !strings.Contains(now, glued) {
									t.Fatalf("%s, %s : %q n'est pas formé", c.name, form, glued)
								}
								out, err := publish(t, in, label, value, comment)
								if err != nil {
									t.Errorf("%s, commentaire %v, %s, %q : aucun ticket : %v", c.name, comment, form, glued, err)
									return
								}
								// Le label part à part : il ne complète rien. Mais une
								// partie d'identifiant est retenue dans un texte coupé.
								if held := len(out.Held) > 0; held == inLabel && (!inLabel || shown == size) {
									t.Errorf("%s, commentaire %v, %s, %q : retenu %q", c.name, comment, form, glued, out.Held)
								}
								if inLabel {
									form += ", label"
								}
								mu.Lock()
								tried[form]++
								mu.Unlock()
							}
							for n := 1; n <= 3; n++ {
								const base = "faux-jeton-0123456789"
								if next := []rune(flat[last:]); len(next) >= n {
									end := string(next[:n])
									inLabel := last+len(end) > labelAt
									if !inLabel && label != labels[0] {
										break // les phrases ne dépendent pas du label
									}
									check("fin en clair", base+end, base+end, put(base, true), inLabel)
									if value, form, ok := before64(end); ok {
										check("fin en base64", value, form+end, put(form, true), inLabel)
									}
								}
								if label != labels[0] {
									continue
								}
								prev := []rune(flat[:first])
								start := string(prev[len(prev)-n:])
								check("début en clair", start+base, start+base, put(base, false), false)
							}
						}
					}
				}
			})
		}
	})
	for _, form := range []string{"fin en clair", "fin en base64", "début en clair", "fin en clair, label", "fin en base64, label"} {
		if tried[form] == 0 {
			t.Errorf("%s : aucun essai", form)
		}
	}
	t.Logf("essais : %v", tried)
}
