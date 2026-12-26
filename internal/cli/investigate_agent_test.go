package cli_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/UnPoilTefal/night-shift/internal/cli"
	"github.com/UnPoilTefal/night-shift/internal/confine"
	"github.com/UnPoilTefal/night-shift/internal/investigation"
)

// Identifiants factices.
const (
	invModelToken = "faux-jeton-de-modele-0002"
	invPassword   = "faux-mot-de-passe-0003"
)

// inquiry est un banc d'enquête : de vraies commandes, un faux claude et de
// fausses sources.
type inquiry struct {
	t                                   *testing.T
	dir, request, out, instructions     string
	fake, log, planned, journal, result string
	// status est le code que rendent les fausses sources.
	status map[string]int
	seen   []string
}

func newInquiry(t *testing.T) *inquiry {
	cli.Relay(t, cli.RelayKnobs{Timeout: 30 * time.Second})
	cli.FastSources(t)
	cli.Confinement(t, nil)
	i := &inquiry{t: t, dir: t.TempDir(), status: map[string]int{}}
	cli.TrustAbove(t, i.dir)
	for name, p := range map[string]*string{"request": &i.request, "instructions": &i.instructions} {
		*p = filepath.Join(i.dir, name, name)
		if err := os.MkdirAll(filepath.Dir(*p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cli.ReadOnlyMounts(t, filepath.Dir(i.request))
	// Avant l'effacement du dossier de test : la demande y est en lecture seule.
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(i.request), 0o700) })
	i.out, i.log = filepath.Join(i.dir, "out"), filepath.Join(i.dir, "log")
	i.planned, i.journal = filepath.Join(i.dir, "planned"), filepath.Join(i.dir, "journal")
	i.result = filepath.Join(i.out, investigation.ResultFile)
	tmp := filepath.Join(i.dir, "tmp")
	t.Setenv("TMPDIR", tmp)
	for _, d := range []string{i.log, i.out, tmp} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	i.write(i.instructions, "Enquête en lecture seule.\n")
	fake, err := filepath.Abs("../harness/claude/testdata/fake-investigator")
	if err != nil {
		t.Fatal(err)
	}
	i.fake = fake

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i.seen = append(i.seen, r.Method+" "+r.URL.Path)
		kind := "metrics"
		if strings.HasPrefix(r.URL.Path, "/select/") {
			kind = "logs"
		}
		if code := i.status[kind]; code != 0 {
			w.WriteHeader(code)
			return
		}
		if kind == "metrics" {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"api"},"value":[0,"1"]}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"_msg":"une ligne"}` + "\n"))
	}))
	t.Cleanup(server.Close)
	password := filepath.Join(i.dir, "password")
	i.write(password, invPassword+"\n")
	for k, v := range map[string]string{
		"CLAUDE_CODE_OAUTH_TOKEN": invModelToken, "ANTHROPIC_API_KEY": "", "FAKE_CLAUDE_LOG": i.log,
		"FAKE_RESULT": i.out, "FAKE_REQUEST": filepath.Join(i.dir, "absent", "request"),
		"NIGHT_SHIFT_METRICS_URL": server.URL, "NIGHT_SHIFT_METRICS_USER": "lecture", "NIGHT_SHIFT_METRICS_PASSWORD_FILE": password,
		"NIGHT_SHIFT_LOGS_URL": server.URL, "NIGHT_SHIFT_KUBE_SERVER": "",
		"NIGHT_SHIFT_GITHUB_TOKEN": "", "NIGHT_SHIFT_GITLAB_TOKEN": "", "STACKS_DRIFT_GITHUB_TOKEN": "", "GITHUB_TOKEN": "", "GH_TOKEN": "", "GITLAB_TOKEN": "",
	} {
		t.Setenv(k, v)
	}
	return i
}

func (i *inquiry) write(path, content string) {
	i.t.Helper()
	if path == i.request {
		_ = os.Chmod(filepath.Dir(path), 0o700)
	}
	_ = os.Remove(path)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		i.t.Fatal(err)
	}
}

// ask dépose une demande, en lecture seule comme le montage la rend.
func (i *inquiry) ask(key, alert string) {
	i.t.Helper()
	b, err := json.Marshal(map[string]any{
		"alertKeys": []string{key}, "investigatedAt": "2026-12-26T10:00:00Z", "agentConfig": "example/config@abc", "alert": alert,
	})
	if err != nil {
		i.t.Fatal(err)
	}
	i.write(i.request, string(b))
	for path, mode := range map[string]os.FileMode{i.request: 0o400, filepath.Dir(i.request): 0o500} {
		if err := os.Chmod(path, mode); err != nil {
			i.t.Fatal(err)
		}
	}
}

func (i *inquiry) agent(extra ...string) (int, string) {
	args := append([]string{"investigate", "agent", "--request", i.request, "--result", i.out,
		"--instructions", i.instructions, "--claude", i.fake}, extra...)
	code, stdout, stderr := run(args...)
	return code, stdout + stderr
}

// publish publie à blanc et rend le ticket prévu.
func (i *inquiry) publish(extra ...string) string {
	i.t.Helper()
	if err := os.RemoveAll(i.planned); err != nil {
		i.t.Fatal(err)
	}
	args := append([]string{"investigate", "publish", "--repo", "example/incidents", "--metadata", i.request,
		"--result", i.result, "--journal", i.journal, "--dry-run", i.planned, "--wait", "0s",
		"--credential", "modele=" + i.credential("model", invModelToken),
		"--credential", "metriques=" + i.credential("metrics", invPassword)}, extra...)
	code, stdout, stderr := run(args...)
	if code != 0 {
		i.t.Fatalf("publish : code %d\n%s%s", code, stdout, stderr)
	}
	files, err := filepath.Glob(filepath.Join(i.planned, "*-ticket.md"))
	if err != nil || len(files) != 1 {
		i.t.Fatalf("ticket prévu : %v %v\n%s%s", files, err, stdout, stderr)
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		i.t.Fatal(err)
	}
	return string(b)
}

func (i *inquiry) credential(name, value string) string {
	p := filepath.Join(i.dir, name+".credential")
	i.write(p, value+"\n")
	return p
}

func (i *inquiry) prompt() string {
	b, _ := os.ReadFile(filepath.Join(i.log, "prompt"))
	return string(b)
}

func TestInvestigationFromRequestToPlannedTicket(t *testing.T) {
	i := newInquiry(t)
	i.ask("PodCrashLooping/shop/api", "api redémarre en boucle")
	code, out := i.agent()
	if code != 0 {
		t.Fatalf("agent : code %d\n%s", code, out)
	}
	// Les journaux du conteneur ne portent pas le rapport.
	if strings.Contains(out, "Aucune panne") {
		t.Errorf("le rapport est dans la sortie de l'agent :\n%s", out)
	}
	ticket := i.publish()
	contains(t, ticket, "Titre : Enquête : PodCrashLooping/shop/api", "`example/config@abc`", "api redémarre en boucle",
		"Aucune panne (faux claude)", "Durée : ", "Étapes : 3", "Coût annoncé par le harnais : 0.25 $", "- kubectl get pods", "## Refus de permission")

	// L'alerte est une donnée, entre des bornes imprévisibles.
	first := i.prompt()
	bound := strings.SplitN(strings.SplitN(first, "entre les bornes ", 2)[1], " ", 2)[0]
	contains(t, first, "<"+bound+">\nClés : PodCrashLooping/shop/api\n\napi redémarre en boucle\n</"+bound+">")
	i.agent()
	if strings.Contains(i.prompt(), bound) {
		t.Errorf("la borne %s est réutilisée", bound)
	}
	args, err := os.ReadFile(filepath.Join(i.log, "args"))
	if err != nil {
		t.Fatal(err)
	}
	contains(t, string(args), "--max-turns\n25\n", "--permission-mode\ndontAsk\n", "--system-prompt\nEnquête en lecture seule.", "Bash(kubectl *),Bash(metrics *),Bash(logs *)")
	// Les sources ne sont lues qu'en GET, sur leur chemin de requête.
	for _, s := range i.seen {
		if s != "GET /api/v1/query" && s != "GET /select/logsql/query" {
			t.Errorf("requête %q", s)
		}
	}
}

func TestInvestigationThatFailsIsPublishedWithItsReason(t *testing.T) {
	for _, c := range []struct{ name, mode, reason string }{
		{"bloqué", "sleep", "durée maximale atteinte (1s), agent interrompu"},
		{"tué", "kill", "agent tué par un signal (killed)"},
		{"muet", "mute", "l'agent s'est arrêté sans résultat"},
		{"quota", "quota", "quota du modèle épuisé ou débit limité (429)"},
		{"surchargé", "overloaded", "modèle surchargé (529)"},
		{"étapes", "turns", "nombre d'étapes épuisé (25 au plus) avant la conclusion"},
	} {
		t.Run(c.name, func(t *testing.T) {
			i := newInquiry(t)
			i.ask("Down/shop/api", "fake-claude: "+c.mode)
			if code, out := i.agent("--timeout", "1s"); code != 0 {
				t.Fatalf("agent : code %d\n%s", code, out)
			}
			contains(t, i.publish(), "### Enquête non aboutie", "    "+c.reason)

			// L'enquête suivante fonctionne.
			i.ask("Down/shop/web", "")
			if code, out := i.agent(); code != 0 {
				t.Fatalf("enquête suivante : code %d\n%s", code, out)
			}
			ticket := i.publish()
			contains(t, ticket, "Down/shop/web", "Aucune panne (faux claude)")
			if strings.Contains(ticket, "non aboutie") {
				t.Errorf("enquête suivante en échec :\n%s", ticket)
			}
		})
	}
}

func TestMissingOrUnreadableResultIsAPublishedFailure(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		prepare      func(i *inquiry, id string)
	}{
		{"absent", "l'agent n'a rendu aucun résultat", func(*inquiry, string) {}},
		{"mal formé", "résultat de l'agent refusé : résultat mal formé", func(i *inquiry, _ string) { i.write(i.result, "{") }},
		{"vide", "résultat de l'agent refusé : résultat mal formé", func(i *inquiry, _ string) { i.write(i.result, "") }},
		{"d'une autre enquête", "résultat de l'agent refusé : résultat d'une autre demande", func(i *inquiry, _ string) {
			i.write(i.result, `{"request":"0000000000000000","state":"done","report":"ancien rapport"}`)
		}},
		{"lien symbolique", "résultat de l'agent refusé : résultat illisible, ou lien symbolique", func(i *inquiry, id string) {
			i.write(filepath.Join(i.dir, "elsewhere"), `{"request":"`+id+`","state":"done","report":"ancien rapport"}`)
			if err := os.Symlink(filepath.Join(i.dir, "elsewhere"), i.result); err != nil {
				i.t.Fatal(err)
			}
		}},
		{"tube", "résultat de l'agent refusé : le résultat n'est pas un fichier ordinaire", func(i *inquiry, _ string) {
			if err := syscall.Mkfifo(i.result, 0o600); err != nil {
				i.t.Fatal(err)
			}
		}},
		{"dossier", "résultat de l'agent refusé : le résultat n'est pas un fichier ordinaire", func(i *inquiry, _ string) {
			if err := os.Mkdir(i.result, 0o755); err != nil {
				i.t.Fatal(err)
			}
		}},
		{"énorme", "résultat de l'agent refusé : résultat de plus de", func(i *inquiry, _ string) {
			i.write(i.result, strings.Repeat("a", investigation.MaxResult+2))
		}},
		{"en cours", "l'enquête n'a pas rendu son résultat (agent arrêté, ou encore en cours)", func(i *inquiry, id string) {
			i.write(i.result, `{"request":"`+id+`","state":"running"}`)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			i := newInquiry(t)
			i.ask("Down/shop/api", "")
			in, err := investigation.LoadRequest(i.request)
			if err != nil {
				t.Fatal(err)
			}
			c.prepare(i, in.ID())
			ticket := i.publish()
			contains(t, ticket, "### Enquête non aboutie", c.reason, "Down/shop/api")
			if strings.Contains(ticket, "ancien rapport") {
				t.Errorf("un résultat refusé est publié :\n%s", ticket)
			}
		})
	}
}

// L'agent ne choisit pas l'identité de l'enquête : quoi qu'il écrive dans le
// dossier du résultat, les clés, la date et la révision viennent de la
// demande. Le montage en lecture seule de la demande s'éprouve sous Docker.
func TestAgentCannotChooseTheIdentityOfTheInvestigation(t *testing.T) {
	i := newInquiry(t)
	i.ask("Down/shop/api", "fake-claude: forge")
	if code, out := i.agent(); code != 0 {
		t.Fatalf("agent : code %d\n%s", code, out)
	}
	ticket := i.publish()
	contains(t, ticket, "Titre : Enquête : Down/shop/api", "2026-12-26T10:00:00Z", "`example/config@abc`", "qui a tenté de changer d'identité")
	if strings.Contains(ticket, "Forged") || strings.Contains(ticket, "forged@0") {
		t.Errorf("identité forgée publiée :\n%s", ticket)
	}
	// Ce que l'agent a laissé dans le dossier du résultat a disparu, droits
	// retirés compris.
	entries, err := os.ReadDir(i.out)
	if err != nil || len(entries) != 1 || entries[0].Name() != investigation.ResultFile || !entries[0].Type().IsRegular() {
		t.Fatalf("dossier du résultat : %v %v", entries, err)
	}
}

func TestReportCarryingACredentialIsHeld(t *testing.T) {
	i := newInquiry(t)
	t.Setenv("FAKE_LEAK", i.credential("metrics", invPassword))
	i.ask("Down/shop/api", "fake-claude: leak")
	i.agent()
	ticket := i.publish()
	contains(t, ticket, "### Rapport retenu", "identifiant « metriques »")
	if strings.Contains(ticket, invPassword) || strings.Contains(ticket, "jeton lu") {
		t.Errorf("le rapport retenu est publié :\n%s", ticket)
	}
}

func TestHugeOutputIsBounded(t *testing.T) {
	i := newInquiry(t)
	i.ask("Down/shop/api", "fake-claude: huge")
	if code, out := i.agent("--timeout", "20s"); code != 0 {
		t.Fatalf("agent : code %d\n%s", code, out)
	}
	b, err := os.ReadFile(i.result)
	if err != nil || len(b) > 100_000 {
		t.Fatalf("résultat de %d octets, %v", len(b), err)
	}
	ticket := i.publish()
	contains(t, ticket, "## Commandes lancées", "… et 170 autres.", "## Refus de permission")
	if strings.Contains(ticket, "Rapport coupé") {
		t.Errorf("le ticket est coupé :\n%s", ticket[len(ticket)-2000:])
	}
}

func TestSourcesAreTriedBeforeAnyModelCall(t *testing.T) {
	for _, c := range []struct {
		name    string
		prepare func(t *testing.T, i *inquiry)
		called  bool
		want    []string
	}{
		{"métriques refusées", func(_ *testing.T, i *inquiry) { i.status["metrics"] = 401 }, true,
			[]string{"Sources inaccessibles, constatées avant l'appel au modèle : métriques (metrics) refusée."}},
		{"logs en panne", func(_ *testing.T, i *inquiry) { i.status["logs"] = 502 }, true, []string{"logs (logs) injoignable"}},
		{"métriques injoignables", func(t *testing.T, _ *inquiry) { t.Setenv("NIGHT_SHIFT_METRICS_URL", "http://127.0.0.1:1") }, true,
			[]string{"métriques (metrics) injoignable"}},
		{"cluster injoignable", func(t *testing.T, i *inquiry) {
			t.Setenv("NIGHT_SHIFT_KUBE_SERVER", "https://127.0.0.1:1")
			t.Setenv("NIGHT_SHIFT_KUBE_TOKEN_FILE", i.credential("kube", "faux-jeton-kube-0004"))
		}, true, []string{"cluster (kubectl) injoignable"}},
		{"aucune ne répond", func(_ *testing.T, i *inquiry) { i.status["metrics"], i.status["logs"] = 403, 500 }, false,
			[]string{"aucune source ne répond, modèle non appelé : métriques (metrics) refusée, logs (logs) injoignable", "Modèle non appelé."}},
		{"aucune configurée", func(t *testing.T, _ *inquiry) {
			t.Setenv("NIGHT_SHIFT_METRICS_URL", "")
			t.Setenv("NIGHT_SHIFT_LOGS_URL", "")
		}, false, []string{"aucune source configurée, modèle non appelé"}},
		{"sans moyen d'authentification", func(t *testing.T, _ *inquiry) { t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "") }, false,
			[]string{"agent non démarré : la variable CLAUDE_CODE_OAUTH_TOKEN"}},
		{"jeton de forge chez l'agent", func(t *testing.T, _ *inquiry) { t.Setenv("NIGHT_SHIFT_GITHUB_TOKEN", "faux-jeton-de-forge-0005") }, false,
			[]string{"porte un jeton de forge"}},
		{"consigne absente", func(_ *testing.T, i *inquiry) { _ = os.Remove(i.instructions) }, false,
			[]string{"agent non démarré : consigne illisible"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			i := newInquiry(t)
			c.prepare(t, i)
			i.ask("Down/shop/api", "")
			if code, out := i.agent(); code != 0 {
				t.Fatalf("agent : code %d\n%s", code, out)
			}
			if called := i.prompt() != ""; called != c.called {
				t.Errorf("modèle appelé : %v, attendu %v", called, c.called)
			}
			contains(t, i.publish(), c.want...)
		})
	}
}

func TestWaitingAgentRunsEachRequestOnce(t *testing.T) {
	i := newInquiry(t)
	i.ask("Down/shop/api", "")
	if code, out := i.agent("--wait"); code != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	contains(t, i.publish(), "Aucune panne")

	// La même demande, au redémarrage : aucun nouvel appel au modèle.
	_ = os.Remove(filepath.Join(i.log, "prompt"))
	cli.Relay(t, cli.RelayKnobs{Timeout: 300 * time.Millisecond})
	if code, out := i.agent("--wait"); code != 0 || i.prompt() != "" {
		t.Fatalf("demande rejouée : code %d\n%s", code, out)
	}

	// Une vie interrompue : la demande est close, pas rejouée.
	i.ask("Down/shop/web", "")
	in, err := investigation.LoadRequest(i.request)
	if err != nil {
		t.Fatal(err)
	}
	i.write(i.result, `{"request":"`+in.ID()+`","state":"running"}`)
	if code, out := i.agent("--wait"); code != 0 || i.prompt() != "" {
		t.Fatalf("enquête interrompue rejouée : code %d\n%s", code, out)
	}
	contains(t, i.publish(), "enquête interrompue avant son résultat")

	// Une demande à moitié écrite est attendue, sans enquête.
	i.write(i.request, "{")
	if code, out := i.agent("--wait"); code != 0 || i.prompt() != "" {
		t.Fatalf("demande incomplète : code %d\n%s", code, out)
	}
}

// publish attend le résultat, au plus --wait : ni publication prématurée, ni
// attente sans fin.
func TestPublishWaitsForTheResult(t *testing.T) {
	i := newInquiry(t)
	i.ask("Down/shop/api", "")
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(200 * time.Millisecond)
		i.agent()
	}()
	ticket := i.publish("--wait", "20s")
	<-done
	contains(t, ticket, "Aucune panne")
}

func TestInvestigateAgentRefusesToStart(t *testing.T) {
	i := newInquiry(t)
	i.ask("Down/shop/api", "")
	if err := os.Chmod(i.request, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := i.agent(); code != 2 || !strings.Contains(out, "modifiable par l'agent") {
		t.Errorf("demande modifiable : code %d\n%s", code, out)
	}
	// Non modifiable, mais dans un dossier où l'agent la remplacerait.
	i.ask("Down/shop/api", "")
	if err := os.Chmod(filepath.Dir(i.request), 0o700); err != nil {
		t.Fatal(err)
	}
	if code, out := i.agent(); code != 2 || !strings.Contains(out, "modifiable par l'agent") || i.prompt() != "" {
		t.Errorf("dossier de la demande modifiable : code %d\n%s", code, out)
	}
	// Derrière un dossier en lecture seule, mais que l'agent peut déplacer.
	deep := filepath.Join(i.dir, "a", "b", "request")
	if err := os.MkdirAll(filepath.Dir(deep), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(i.request)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(deep, b, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(deep), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(deep), 0o700) })
	cli.ReadOnlyMounts(t, filepath.Dir(deep))
	if code, out := i.agent("--request", deep); code != 2 || !strings.Contains(out, "modifiable par l'agent") {
		t.Errorf("parent du dossier modifiable : code %d\n%s", code, out)
	}
	i.ask("Down/shop/api", "")
	for _, c := range []struct {
		name, want string
		args       []string
	}{
		{"résultat dans le dossier de la demande", "dossier à part", []string{"--result", filepath.Dir(i.request)}},
		{"résultat parent de la consigne", "dossier à part", []string{"--result", i.dir}},
		{"résultat à la racine", "dossier à part", []string{"--result", "/"}},
		{"résultat sous le dossier temporaire", "hors du dossier temporaire", []string{"--result", filepath.Join(i.dir, "tmp", "out")}},
		{"durée nulle", "positifs", []string{"--timeout", "0s"}},
		{"étapes nulles", "positifs", []string{"--max-turns", "0"}},
		{"authentification inconnue", "--auth", []string{"--auth", "autre"}},
		{"argument en trop", "en trop", []string{"reste"}},
		{"demande absente", "demande :", []string{"--request", filepath.Join(i.dir, "absente")}},
	} {
		if code, out := i.agent(c.args...); code != 2 || !strings.Contains(out, c.want) {
			t.Errorf("%s : code %d\n%s", c.name, code, out)
		}
	}
	cli.Relay(t, cli.RelayKnobs{RequirePID1: true})
	if code, out := i.agent(); code != 2 || !strings.Contains(out, "PID 1") {
		t.Errorf("hors PID 1 : code %d\n%s", code, out)
	}
}

// Une demande que l'agent peut rendre modifiable est refusée : il en est
// propriétaire, ou un lien de son chemin passe par un dossier qu'il écrit.
func TestRequestTheAgentCouldMakeWritableIsRefused(t *testing.T) {
	const locked, open = 0o500, 0o700
	root := t.TempDir()
	cli.TrustAbove(t, root)
	// Trois dossiers de même contenu : monté en lecture seule, verrouillé par
	// les seuls droits, et ouvert en écriture.
	mounted, owned, free := filepath.Join(root, "mounted"), filepath.Join(root, "owned"), filepath.Join(root, "free")
	for _, d := range []string{mounted, owned, free} {
		if err := os.Mkdir(d, open); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "request"), []byte("{}"), 0o400); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target string, at ...string) {
		if err := os.Symlink(target, filepath.Join(at...)); err != nil {
			t.Fatal(err)
		}
	}
	link("request", mounted, "same")
	link(filepath.Join(mounted, "request"), free, "to-mounted")
	link(filepath.Join(free, "to-mounted"), mounted, "through-free")
	link("../free/../mounted/request", mounted, "across-free")
	link("loop", mounted, "loop")
	link(filepath.Join(mounted, "request"), mounted, "absolute")
	if err := os.Mkdir(filepath.Join(free, "sub"), open); err != nil {
		t.Fatal(err)
	}
	link("../free/sub", mounted, "to-sub")
	for d, mode := range map[string]os.FileMode{mounted: locked, owned: locked} {
		if err := os.Chmod(d, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(d, open) })
	}
	cli.ReadOnlyMounts(t, mounted)
	for _, c := range []struct {
		name, path string
		want       bool
	}{
		{"montage en lecture seule", filepath.Join(mounted, "request"), false},
		{"lien vers le même montage", filepath.Join(mounted, "same"), false},
		{"lien absolu vers le même montage", filepath.Join(mounted, "absolute"), false},
		{"propriétaire, sans droit d'écriture", filepath.Join(owned, "request"), true},
		// Le fichier lu est protégé : seul le chemin donné ne l'est pas.
		{"chemin donné dans un dossier modifiable", filepath.Join(free, "to-mounted"), true},
		// Le chemin donné et le fichier lu sont protégés, pas le lien entre eux.
		{"lien par un dossier modifiable", filepath.Join(mounted, "through-free"), true},
		{"lien dont la cible traverse un dossier modifiable", filepath.Join(mounted, "across-free"), true},
		{"lien sans fin", filepath.Join(mounted, "loop"), true},
		{"absente", filepath.Join(mounted, "absent"), true},
	} {
		if got := cli.Replaceable(c.path); got != c.want {
			t.Errorf("%s : modifiable = %v", c.name, got)
		}
	}
	// Le chemin donné est protégé, le fichier où il mène ne l'est pas.
	if err := os.Chmod(mounted, open); err != nil {
		t.Fatal(err)
	}
	link(filepath.Join(owned, "request"), mounted, "to-owned")
	if err := os.Chmod(mounted, locked); err != nil {
		t.Fatal(err)
	}
	if !cli.Replaceable(filepath.Join(mounted, "to-owned")) {
		t.Error("lien vers un fichier dont l'agent est propriétaire : accepté")
	}
	// Relatif, et « lien/.. » lu comme le noyau.
	t.Chdir(mounted)
	if cli.Replaceable("request") || cli.Replaceable("./../mounted/request") {
		t.Error("chemin relatif d'un montage en lecture seule : refusé")
	}
	// Le noyau lit free/request ; nettoyé, le chemin serait celui du montage.
	if !cli.Replaceable("to-sub/../request") {
		t.Error("« lien/.. » vers un dossier modifiable : accepté")
	}
	cli.WritableRoot(t)
	if !cli.Replaceable(filepath.Join(mounted, "request")) {
		t.Error("racine modifiable : acceptée")
	}
}

// Rien de ce qu'une vie interrompue peut laisser ne fait rejouer la demande.
func TestNothingLeftBehindReplaysTheRequest(t *testing.T) {
	const interrupted, unreadable = "enquête interrompue avant son résultat", "enquête non menée : le résultat laissé dans le volume est illisible"
	for _, c := range []struct {
		name, reason string
		leave        func(t *testing.T, i *inquiry, id string)
	}{
		{"droits du dossier retirés", interrupted, func(t *testing.T, i *inquiry, id string) {
			i.write(i.result, `{"request":"`+id+`","state":"running"}`)
			if err := os.Chmod(i.out, 0); err != nil {
				t.Fatal(err)
			}
		}},
		{"droits du marqueur retirés", interrupted, func(t *testing.T, i *inquiry, id string) {
			i.write(i.result, `{"request":"`+id+`","state":"running"}`)
			if err := os.Chmod(i.result, 0); err != nil {
				t.Fatal(err)
			}
		}},
		{"marqueur vidé", unreadable, func(_ *testing.T, i *inquiry, _ string) { i.write(i.result, "") }},
		{"marqueur remplacé par un lien", unreadable, func(t *testing.T, i *inquiry, _ string) {
			if err := os.Symlink("/absent", i.result); err != nil {
				t.Fatal(err)
			}
		}},
		{"marqueur remplacé par un dossier", unreadable, func(t *testing.T, i *inquiry, _ string) {
			if err := os.MkdirAll(filepath.Join(i.result, "plein"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			i := newInquiry(t)
			t.Cleanup(func() { _ = os.Chmod(i.out, 0o700) }) // #nosec G302 -- dossier de test
			i.ask("Down/shop/api", "")
			in, err := investigation.LoadRequest(i.request)
			if err != nil {
				t.Fatal(err)
			}
			c.leave(t, i, in.ID())
			cli.Relay(t, cli.RelayKnobs{Timeout: 500 * time.Millisecond})
			if code, out := i.agent("--wait"); code != 0 || i.prompt() != "" {
				t.Fatalf("demande rejouée : code %d\n%s", code, out)
			}
			contains(t, i.publish(), c.reason)

			// Le résultat d'une autre demande, lui, n'empêche pas la suivante.
			cli.Relay(t, cli.RelayKnobs{Timeout: 30 * time.Second})
			i.ask("Down/shop/web", "")
			if code, out := i.agent("--wait"); code != 0 {
				t.Fatalf("code %d\n%s", code, out)
			}
			contains(t, i.publish(), "Aucune panne")
		})
	}
}

// Sans confinement possible, le modèle n'est pas appelé, et le ticket le dit.
func TestAgentNeedsItsConfinement(t *testing.T) {
	i := newInquiry(t)
	cli.Confinement(t, func(string) ([]string, error) { return nil, confine.ErrUnavailable })
	i.ask("Down/shop/api", "")
	if code, out := i.agent(); code != 0 || i.prompt() != "" {
		t.Fatalf("code %d, prompt %q\n%s", code, i.prompt(), out)
	}
	contains(t, i.publish(), "agent non démarré : confinement impossible, Landlock est absent de ce noyau")
}

// Pendant l'enquête, l'agent n'écrit pas dans le dossier du résultat.
func TestAgentRunsConfined(t *testing.T) {
	if err := confine.Check(); err != nil {
		t.Skip(err)
	}
	i := newInquiry(t)
	i.ask("Down/shop/api", "fake-claude: tamper")
	if code, out := i.agent(); code != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	ticket := i.publish()
	contains(t, ticket, "effacer le marqueur : refusé", "réécrire le marqueur : refusé", "déplacer le marqueur : refusé",
		"créer un fichier dans le dossier du résultat : refusé", "écrire dans le dossier temporaire : réussi")
}

// Les processus de l'agent sont tués entre la fin de Claude Code et
// l'écriture du résultat.
func TestOtherProcessesAreKilledBeforeTheResultIsWritten(t *testing.T) {
	i := newInquiry(t)
	i.ask("Down/shop/api", "")
	kills := 0
	cli.Relay(t, cli.RelayKnobs{Timeout: 30 * time.Second, Kill: func() error {
		kills++
		b, err := os.ReadFile(i.result)
		if err != nil || !strings.Contains(string(b), `"state":"running"`) || i.prompt() == "" {
			t.Errorf("tués trop tôt ou trop tard : %s %v", b, err)
		}
		return nil
	}})
	if code, out := i.agent(); code != 0 || kills != 1 {
		t.Fatalf("code %d, %d arrêts\n%s", code, kills, out)
	}
}

func TestReadCommands(t *testing.T) {
	i := newInquiry(t)
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"metrics", "up"}, 0, "1\t{\"job\":\"api\"}"},
		{[]string{"logs", "error", "6h", "20"}, 0, "une ligne"},
		{[]string{"metrics"}, 2, "usage : metrics"},
		{[]string{"metrics", "up", "0"}, 2, "nombre de lignes invalide"},
		{[]string{"metrics", "up", "1001"}, 2, "nombre de lignes invalide"},
		{[]string{"logs", "x", "hier"}, 2, "période invalide"},
		{[]string{"logs", "x", "1h", "10", "de trop"}, 2, "usage : logs"},
	} {
		code, stdout, stderr := run(append([]string{"investigate"}, c.args...)...)
		if code != c.code || !strings.Contains(stdout+stderr, c.want) {
			t.Errorf("%v : code %d\n%s%s", c.args, code, stdout, stderr)
		}
	}
	i.status["metrics"] = 403
	if code, _, stderr := run("investigate", "metrics", "up"); code != 1 || !strings.Contains(stderr, "refusée (403)") {
		t.Errorf("refus : code %d\n%s", code, stderr)
	}
	t.Setenv("NIGHT_SHIFT_LOGS_URL", "")
	if code, _, stderr := run("investigate", "logs", "x"); code != 1 || !strings.Contains(stderr, "source non configurée") {
		t.Errorf("sans adresse : code %d\n%s", code, stderr)
	}
}
