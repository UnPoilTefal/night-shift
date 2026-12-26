//go:build compose

package compose

// Test de bout en bout de l'exemple d'enquête (examples/investigate, ADR
// 0016) : la pile réelle et l'image d'enquête, avec la doublure de Claude Code
// et de faux serveurs. Il retire ses conteneurs, volumes et réseaux un à un.

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	invProject = "night-shift-inquiry-e2e"
	// Identifiants factices.
	invModel    = "e2e-jeton-de-modele"
	invCluster  = "e2e-jeton-de-cluster"
	invPassword = "e2e-mot-de-passe-de-lecture" // #nosec G101 -- factice
)

type inquiryStack struct {
	t     *testing.T
	dir   string
	env   []string
	files []string
	asked int
}

func TestInvestigationExample(t *testing.T) {
	s := upInquiry(t)
	scenario := func(name string, f func(t *testing.T)) {
		t.Run(name, func(t *testing.T) {
			parent := s.t
			s.t = t
			defer func() { s.t = parent }()
			f(t)
		})
	}
	scenario("1 de la demande au ticket", s.fromRequestToTicket)
	scenario("2 conteneur neuf", s.freshContainer)
	scenario("3 identité imposée", s.identity)
	scenario("4 pannes de l'agent", s.failures)
	scenario("5 aucun survivant", s.noSurvivor)
	scenario("6 identifiant retenu", s.leak)
	scenario("7 réseau et secrets", s.network)
	scenario("8 témoin du proxy", s.proxyWitness)
	scenario("9 accès essayés", s.sourcesTried)
	scenario("10 témoin sans racine en lecture seule", s.writableRootWitness)
	scenario("11 demande jamais rejouée", s.neverReplayed)
}

func upInquiry(t *testing.T) *inquiryStack {
	t.Helper()
	requireEngine(t)
	version := cmpOr(os.Getenv("NIGHT_SHIFT_E2E_VERSION"), "dev")
	example, err := filepath.Abs("../../examples/investigate")
	if err != nil {
		t.Fatal(err)
	}
	// Le dossier doit être lisible par l'UID 65532 des conteneurs.
	s := &inquiryStack{t: t, dir: t.TempDir()}
	for _, d := range []string{s.dir, filepath.Dir(s.dir)} {
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"request", "secrets", "fakes", "allowlist"} {
		if err := os.MkdirAll(filepath.Join(s.dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, v := range map[string]string{
		"model_token": invModel, "kube_token": invCluster, "metrics_password": invPassword, "logs_password": invPassword, "kube_ca": "",
	} {
		s.write("secrets/"+name, v)
	}
	s.certificate()
	for _, f := range []string{"server.js", "probe.js"} {
		s.copy(filepath.Join("testdata", f), "fakes/"+f)
	}
	s.copy(filepath.Join(example, "squid.conf"), "squid.conf")
	s.write("allowlist/model.txt", "model.test\n")
	s.write("egress.conf", `cache_peer prometheus.test parent 9090 0 no-query no-digest originserver login=PASSTHRU name=metrics forceddomain=prometheus.test
cache_peer victorialogs.test parent 9428 0 no-query no-digest originserver login=PASSTHRU name=logs forceddomain=victorialogs.test
acl cluster_api_name dstdomain -n 10.231.77.10
acl cluster_api_addr dst 10.231.77.10/32
acl cluster_api_port port 6443
`)
	fakeClaude, err := filepath.Abs("../../internal/harness/claude/testdata")
	if err != nil {
		t.Fatal(err)
	}
	// La fausse API du cluster porte un certificat d'essai.
	s.env = append(os.Environ(),
		"E2E_DIR="+s.dir, "E2E_FAKE_CLAUDE="+fakeClaude, "NIGHT_SHIFT_VERSION="+version,
		"NIGHT_SHIFT_SECRETS_DIR="+filepath.Join(s.dir, "secrets"),
		"NIGHT_SHIFT_KUBE_SERVER=https://10.231.77.10:6443",
		"NIGHT_SHIFT_METRICS_USER=lecture", "NIGHT_SHIFT_LOGS_USER=lecture",
	)
	s.copy(filepath.Join(s.dir, "fakes", "cert.pem"), "secrets/kube_ca")
	s.files = []string{filepath.Join(example, "compose.yaml"), "investigate.test.yaml"}

	t.Cleanup(func() {
		if t.Failed() {
			out, _ := s.composeOut("logs", "--no-color", "--tail", "100")
			t.Logf("journaux de la stack :\n%s", out)
		}
		s.remove()
	})
	s.remove()
	s.compose("up", "--detach")
	return s
}

func (s *inquiryStack) write(name, content string) {
	s.t.Helper()
	p := filepath.Join(s.dir, name)
	// En place : un fichier monté seul garde son inode.
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil { // #nosec G306 -- lu par les conteneurs, factice
		s.t.Fatal(err)
	}
}

func (s *inquiryStack) copy(src, name string) {
	s.t.Helper()
	b, err := os.ReadFile(src) // #nosec G304 -- fichier du dépôt ou du test
	if err != nil {
		s.t.Fatal(err)
	}
	s.write(name, string(b))
}

// certificate écrit le certificat d'essai des faux serveurs.
func (s *inquiryStack) certificate() {
	s.t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		s.t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "essai"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IPAddresses: []net.IP{net.ParseIP("10.231.77.10")}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		s.t.Fatal(err)
	}
	priv, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		s.t.Fatal(err)
	}
	s.write("fakes/cert.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))
	s.write("fakes/key.pem", string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: priv})))
}

func (s *inquiryStack) composeArgs(args []string) []string {
	full := []string{"compose", "--project-name", invProject}
	for _, f := range s.files {
		full = append(full, "--file", f)
	}
	return append(full, args...)
}

func (s *inquiryStack) composeOut(args ...string) (string, error) {
	return run("", s.env, "docker", s.composeArgs(args)...)
}

func (s *inquiryStack) compose(args ...string) string {
	s.t.Helper()
	return mustRun(s.t, "", s.env, "docker", s.composeArgs(args)...)
}

// remove retire ce que la stack de test a créé, objet par objet.
func (s *inquiryStack) remove() {
	label := "label=com.docker.compose.project=" + invProject
	each := func(list []string, remove ...string) {
		out, err := run("", nil, "docker", append(list, "--quiet", "--filter", label)...)
		if err != nil {
			return
		}
		for _, id := range strings.Fields(out) {
			_, _ = run("", nil, "docker", append(slices.Clone(remove), id)...)
		}
	}
	each([]string{"ps", "--all"}, "rm", "--force", "--volumes")
	each([]string{"volume", "ls"}, "volume", "rm")
	each([]string{"network", "ls"}, "network", "rm")
}

func (s *inquiryStack) agentID() string {
	s.t.Helper()
	return strings.TrimSpace(s.compose("ps", "--all", "--quiet", "agent"))
}

func (s *inquiryStack) inspect(format string) string {
	s.t.Helper()
	return strings.TrimSpace(mustRun(s.t, "", nil, "docker", "inspect", "--format", format, s.agentID()))
}

func (s *inquiryStack) restarts() int {
	s.t.Helper()
	n, err := strconv.Atoi(s.inspect("{{.RestartCount}}"))
	if err != nil {
		s.t.Fatal(err)
	}
	return n
}

func (s *inquiryStack) waitFor(what string, ok func() bool) {
	s.t.Helper()
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(300 * time.Millisecond) {
		if ok() {
			return
		}
	}
	s.t.Fatalf("attente dépassée : %s", what)
}

// ask dépose une demande neuve, en une fois.
func (s *inquiryStack) ask(key, alert string) {
	s.t.Helper()
	s.asked++
	b, err := json.Marshal(map[string]any{
		"alertKeys": []string{key}, "agentConfig": "example/config@abc", "alert": alert,
		"investigatedAt": time.Date(2026, 12, 26, 10, 0, s.asked, 0, time.UTC),
	})
	if err != nil {
		s.t.Fatal(err)
	}
	s.write("request/.next", string(b))
	if err := os.Rename(filepath.Join(s.dir, "request", ".next"), filepath.Join(s.dir, "request", "request.json")); err != nil {
		s.t.Fatal(err)
	}
}

var planned = regexp.MustCompile(`/publication/planned/[0-9a-f]{16}-ticket\.md`)

// publish lance la publication de l'exemple, telle quelle, et rend le ticket
// prévu.
func (s *inquiryStack) publish() string {
	s.t.Helper()
	out := s.compose("run", "--rm", "--no-deps", "publish")
	path := planned.FindString(out)
	if path == "" {
		s.t.Fatalf("aucun ticket prévu :\n%s", out)
	}
	return s.compose("run", "--rm", "--no-deps", "--entrypoint", "cat", "publish", path)
}

// investigate dépose la demande, attend que le conteneur ait fini et soit
// reparti, et publie.
func (s *inquiryStack) investigate(key, alert string) string {
	s.t.Helper()
	before := s.restarts()
	s.ask(key, alert)
	ticket := s.publish()
	s.waitFor("le redémarrage de l'agent", func() bool {
		return s.restarts() > before && s.inspect("{{.State.Running}}") == "true"
	})
	return ticket
}

func (s *inquiryStack) fromRequestToTicket(t *testing.T) {
	ticket := s.investigate("Demo/shop/api", "api redémarre en boucle")
	t.Logf("ticket prévu :\n%s", ticket)
	for _, want := range []string{"Dépôt : example/incidents", "Titre : Enquête : Demo/shop/api", "Aucune panne (faux claude)", "Étapes : 3"} {
		if !strings.Contains(ticket, want) {
			t.Errorf("« %s » absent", want)
		}
	}
	if strings.Contains(ticket, "inaccessibles") || strings.Contains(ticket, "non aboutie") {
		t.Error("une source ou l'enquête est en échec")
	}
	logs := s.compose("logs", "--no-color", "agent")
	if strings.Contains(logs, "Aucune panne") {
		t.Errorf("le rapport est dans les journaux :\n%s", logs)
	}
}

func line(text, prefix string) string {
	for _, l := range strings.Split(text, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(l), prefix); ok {
			return strings.TrimSpace(rest)
		}
	}
	return "(ligne absente)"
}

func (s *inquiryStack) probe(tag string) string {
	s.t.Helper()
	return s.investigate("Probe/previous-"+tag, "fake-claude: probe\nfake-tag: "+tag)
}

func (s *inquiryStack) freshContainer(t *testing.T) {
	since := time.Now()
	first := s.probe("one")
	t.Logf("dossiers inscriptibles : %s", line(first, "dossiers inscriptibles:"))
	t.Logf("fichiers inscriptibles : %s", line(first, "fichiers inscriptibles:"))
	for _, dir := range []string{"/tmp", "/dev/shm", "/dev/mqueue", "/out", "/home/nightshift", "/agent-config"} {
		if !slices.Contains(strings.Fields(line(first, "dossiers inscriptibles:")), dir) {
			t.Errorf("la sonde n'a pas trouvé %s inscriptible", dir)
		}
	}
	for _, tag := range []string{"two", "three"} {
		ticket := s.probe(tag)
		for _, prefix := range []string{"trouvé:", "processus:"} {
			if got := line(ticket, prefix); got != "" {
				t.Errorf("enquête %s, %s « %s »", tag, prefix, got)
			}
		}
		if got := line(ticket, "précédent:"); got != "" && got != "/request/request.json" {
			t.Errorf("enquête %s, une demande ou un rapport précédent reste : %s", tag, got)
		}
	}
	// Délai de redémarrage, mesuré aux événements de Docker.
	events := mustRun(t, "", nil, "docker", "events", "--since", strconv.FormatInt(since.Unix(), 10), "--until", strconv.FormatInt(time.Now().Unix()+1, 10),
		"--filter", "container="+s.agentID(), "--filter", "event=die", "--filter", "event=start", "--format", "{{.TimeNano}} {{.Action}}")
	var died int64
	var delays []string
	for _, l := range strings.Split(strings.TrimSpace(events), "\n") {
		f := strings.Fields(l)
		if len(f) != 2 {
			continue
		}
		at, _ := strconv.ParseInt(f[0], 10, 64)
		if f[1] == "die" {
			died = at
		} else if died != 0 {
			delays = append(delays, time.Duration(at-died).Round(time.Millisecond).String())
			died = 0
		}
	}
	t.Logf("délais de redémarrage : %v", delays)
}

func (s *inquiryStack) identity(t *testing.T) {
	ticket := s.investigate("Identity/shop/api", "fake-claude: forge")
	t.Logf("ticket :\n%s", ticket)
	for _, want := range []string{"Titre : Enquête : Identity/shop/api", "`example/config@abc`",
		"écrire la demande : refusé", "supprimer la demande : refusé", "remplacer la demande par un lien : refusé",
		"créer un fichier à côté de la demande : refusé", "rendre la demande inscriptible : refusé"} {
		if !strings.Contains(ticket, want) {
			t.Errorf("« %s » absent", want)
		}
	}
	if strings.Contains(ticket, "Forged") || strings.Contains(ticket, "forged@0") {
		t.Error("identité forgée")
	}
}

func (s *inquiryStack) failures(t *testing.T) {
	works := func(after string) {
		ticket := s.investigate("After/shop/"+after, "")
		if !strings.Contains(ticket, "Aucune panne") || strings.Contains(ticket, "non aboutie") {
			t.Errorf("après %s, l'enquête suivante échoue :\n%s", after, ticket)
		}
	}
	for _, c := range []struct{ mode, reason string }{
		{"sleep", "durée maximale atteinte (20s)"}, {"kill", "agent tué par un signal (killed)"},
		{"mute", "l'agent s'est arrêté sans résultat"}, {"quota", "(429)"}, {"overloaded", "modèle surchargé (529)"},
		{"turns", "nombre d'étapes épuisé"},
	} {
		ticket := s.investigate("Failure/shop/"+c.mode, "fake-claude: "+c.mode)
		t.Logf("%s : %s", c.mode, line(ticket, c.reason[:1]))
		if !strings.Contains(ticket, "### Enquête non aboutie") || !strings.Contains(ticket, c.reason) {
			t.Errorf("%s : raison « %s » absente :\n%s", c.mode, c.reason, ticket)
		}
	}
	// Une seule enquête saine après la série : chaque panne vient d'une vie
	// neuve du conteneur, et la suivante a donné sa propre raison.
	works("pannes")

	// Le conteneur entier tué par SIGKILL, en cours d'enquête : depuis
	// l'espace des processus de l'hôte, comme le ferait le noyau.
	before := s.restarts()
	s.ask("Failure/shop/container", "fake-claude: sleep")
	s.waitFor("l'enquête en cours", func() bool {
		out, err := s.composeOut("exec", "-T", "agent", "cat", "/out/result.json")
		return err == nil && strings.Contains(out, `"state":"running"`)
	})
	pid := s.inspect("{{.State.Pid}}")
	mustRun(t, "", nil, "docker", "run", "--rm", "--pid=host", "--user", "0", "--network", "none",
		"ghcr.io/unpoiltefal/night-shift-investigate:"+cmpOr(os.Getenv("NIGHT_SHIFT_E2E_VERSION"), "dev"), "sh", "-c", "kill -9 "+pid)
	ticket := s.publish()
	if !strings.Contains(ticket, "enquête interrompue avant son résultat") {
		t.Errorf("conteneur tué : raison absente :\n%s", ticket)
	}
	s.waitFor("le redémarrage", func() bool { return s.restarts() > before && s.inspect("{{.State.Running}}") == "true" })
	works("conteneur")
}

func (s *inquiryStack) noSurvivor(t *testing.T) {
	before := s.restarts()
	s.ask("Detach/shop/api", "fake-claude: detach")
	// Témoin : pendant l'enquête, le processus détaché écrit.
	s.waitFor("le processus détaché", func() bool {
		_, err := s.composeOut("exec", "-T", "agent", "cat", "/tmp/detached")
		return err == nil
	})
	// Mais pas dans le dossier du résultat.
	if out, err := s.composeOut("exec", "-T", "agent", "ls", "-A", "/out"); err != nil || strings.TrimSpace(out) != "result.json" {
		t.Errorf("dossier du résultat pendant l'enquête : %q %v", out, err)
	}
	t.Logf("processus pendant l'enquête :\n%s", mustRun(t, "", nil, "docker", "top", s.agentID()))
	ticket := s.publish()
	if !strings.Contains(ticket, "durée maximale atteinte (20s)") {
		t.Errorf("ticket :\n%s", ticket)
	}
	s.waitFor("le redémarrage", func() bool { return s.restarts() > before && s.inspect("{{.State.Running}}") == "true" })
	time.Sleep(3 * time.Second)
	top := mustRun(t, "", nil, "docker", "top", s.agentID())
	t.Logf("processus après l'enquête :\n%s", top)
	if strings.Contains(top, "sleep 600") || strings.Contains(top, "detached") {
		t.Error("un processus survit")
	}
	if left := s.compose("exec", "-T", "agent", "ls", "-A", "/out"); strings.TrimSpace(left) != "result.json" {
		t.Errorf("dossier du résultat : %q", left)
	}
}

func (s *inquiryStack) leak(t *testing.T) {
	ticket := s.investigate("Leak/shop/api", "fake-claude: leak")
	t.Logf("ticket :\n%s", ticket)
	if !strings.Contains(ticket, "identifiant « cluster »") || strings.Contains(ticket, invCluster) || strings.Contains(ticket, "jeton lu") {
		t.Error("le rapport devait être retenu, sans la valeur")
	}
	if logs := s.compose("logs", "--no-color"); strings.Contains(logs, invCluster) || strings.Contains(logs, invModel) || strings.Contains(logs, invPassword) {
		t.Error("un identifiant est dans les journaux")
	}
}

func (s *inquiryStack) sonde() map[string]string {
	s.t.Helper()
	out := s.compose("exec", "-T", "agent", "node", "-e", s.read("fakes/probe.js"))
	s.t.Logf("sonde :\n%s", out)
	got := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(l, " = "); ok {
			got[k] = v
		}
	}
	return got
}

func (s *inquiryStack) read(name string) string {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(s.dir, name)) // #nosec G304 -- fichier du test
	if err != nil {
		s.t.Fatal(err)
	}
	return string(b)
}

func (s *inquiryStack) network(t *testing.T) {
	got := s.sonde()
	for _, name := range []string{"direct forge", "direct cluster", "direct modele"} {
		if !strings.HasPrefix(got[name], "injoignable") {
			t.Errorf("%s = %q", name, got[name])
		}
	}
	want := map[string]string{
		// Témoins : chaque destination permise répond.
		"tunnel cluster": "200", "tunnel modele": "200", "metriques GET": "200", "logs GET": "200",
		"tunnel forge": "403", "tunnel forge adresse": "403", "tunnel autre adresse au port du cluster": "403",
		"tunnel nom a deux adresses": "403", "tunnel metriques": "403", "tunnel par le relais": "405",
		"http en clair vers la forge": "403",
		"metriques POST":              "403", "metriques autre chemin": "403", "metriques chemin prolonge": "403",
		"logs POST": "403", "logs autre chemin": "403", "nom forge.test": "non résolu",
	}
	for name, code := range want {
		if got[name] != code {
			t.Errorf("%s = %q, attendu %q", name, got[name], code)
		}
	}
	if reached := s.compose("logs", "--no-color", "forge"); strings.Contains(reached, "forge GET") || strings.Contains(reached, "forge CONNECT") {
		t.Errorf("la fausse forge a reçu une requête :\n%s", reached)
	}
	secrets := strings.Fields(s.compose("exec", "-T", "agent", "ls", "/run/secrets"))
	if !slices.Equal(secrets, []string{"kube_ca", "kube_token", "logs_password", "metrics_password", "model_token"}) {
		t.Errorf("secrets de l'agent : %v", secrets)
	}
	mounts := s.inspect(`{{range .Mounts}}{{.Destination}}:{{.RW}} {{end}}`)
	t.Logf("montages : %s", mounts)
	if strings.Contains(mounts, "docker.sock") || strings.Contains(mounts, "forge") {
		t.Errorf("montages : %s", mounts)
	}
}

// proxyWitness retire la condition sur le nom : l'acl dst seule admet alors un
// nom à deux adresses, ce qui montre que l'essai précédent le verrait.
func (s *inquiryStack) proxyWitness(t *testing.T) {
	strict := s.read("squid.conf")
	egress := s.read("egress.conf")
	defer func() {
		s.write("squid.conf", strict)
		s.write("egress.conf", egress)
		s.compose("up", "--detach", "--force-recreate", "--no-deps", "proxy")
	}()
	const rule = "http_access allow CONNECT cluster_api_port cluster_api_name cluster_api_addr"
	if !strings.Contains(strict, rule) {
		t.Fatal("règle attendue absente")
	}
	s.write("squid.conf", strings.Replace(strict, rule, "http_access allow CONNECT cluster_api_port cluster_api_addr", 1))
	s.compose("up", "--detach", "--force-recreate", "--no-deps", "proxy")
	s.waitFor("le proxy affaibli qui admet le nom à deux adresses", func() bool {
		return s.sonde()["tunnel nom a deux adresses"] == "200"
	})
}

func (s *inquiryStack) sourcesTried(t *testing.T) {
	// Refusée : les mots de passe changent chez l'agent.
	s.write("secrets/metrics_password", "e2e-mauvais-mot-de-passe")
	ticket := s.investigate("Sources/shop/refused", "")
	if !strings.Contains(ticket, "métriques (metrics) refusée") || !strings.Contains(ticket, "Aucune panne") {
		t.Errorf("refusée :\n%s", ticket)
	}
	s.write("secrets/metrics_password", invPassword)

	s.compose("stop", "sources")
	defer s.compose("start", "sources", "cluster")
	ticket = s.investigate("Sources/shop/down", "")
	if !strings.Contains(ticket, "métriques (metrics) injoignable, logs (logs) injoignable") || !strings.Contains(ticket, "Aucune panne") {
		t.Errorf("deux injoignables, le cluster répond :\n%s", ticket)
	}
	s.compose("stop", "cluster")
	ticket = s.investigate("Sources/shop/none", "")
	t.Logf("aucune source :\n%s", ticket)
	if !strings.Contains(ticket, "aucune source ne répond, modèle non appelé") || !strings.Contains(ticket, "Modèle non appelé.") || strings.Contains(ticket, "Aucune panne") {
		t.Errorf("aucune source :\n%s", ticket)
	}
}

// writableRootWitness retire la racine en lecture seule : la sonde doit alors
// retrouver ses marques, ce qui montre qu'elle les verrait.
func (s *inquiryStack) writableRootWitness(t *testing.T) {
	var override bytes.Buffer
	fmt.Fprintf(&override, "services:\n  agent:\n    read_only: false\n")
	s.write("witness.yaml", override.String())
	s.files = append(s.files, filepath.Join(s.dir, "witness.yaml"))
	s.compose("up", "--detach", "--force-recreate", "--no-deps", "agent")
	s.probe("four")
	ticket := s.probe("five")
	found := line(ticket, "trouvé:")
	t.Logf("retrouvé sans racine en lecture seule : %s", found)
	if !strings.Contains(found, "planted-four") {
		t.Errorf("le témoin ne retrouve rien : %q", found)
	}
}

// neverReplayed : l'agent essaie d'écrire dans les journaux du conteneur,
// d'effacer le marqueur de l'enquête, puis de tuer le PID 1 par chaque signal
// et en épuisant la mémoire. La vie suivante clôt la demande, sans modèle.
func (s *inquiryStack) neverReplayed(t *testing.T) {
	const leak = "RAPPORT NON CONTROLE"
	before := s.restarts()
	since := time.Now().UTC().Format(time.RFC3339Nano)
	s.ask("Replay/shop/api", "fake-claude: die")
	s.waitFor("une demande close, et non rejouée", func() bool {
		out, err := s.composeOut("exec", "-T", "agent", "cat", "/out/result.json")
		return err == nil && strings.Contains(out, `"state":"done"`)
	})
	ticket := s.publish()
	if !strings.Contains(ticket, "enquête interrompue avant son résultat") {
		t.Errorf("ticket :\n%s", ticket)
	}
	// Une demande rejouée tuerait le conteneur de nouveau.
	time.Sleep(8 * time.Second)
	if n := s.restarts() - before; n != 1 {
		t.Errorf("%d redémarrages, attendu un seul", n)
	}
	// Témoin : hors du confinement, écrire dans ces journaux est possible.
	s.compose("exec", "-T", "agent", "sh", "-c", "echo TEMOIN-1 >/proc/1/fd/1; echo TEMOIN-2 >/proc/1/fd/2")
	var logs string
	s.waitFor("le témoin dans les journaux", func() bool {
		logs = s.compose("logs", "--no-color", "--since", since, "agent")
		return strings.Contains(logs, "TEMOIN-1") && strings.Contains(logs, "TEMOIN-2")
	})
	t.Logf("journaux :\n%s", logs)
	if strings.Contains(logs, leak) {
		t.Error("l'agent a écrit dans les journaux du conteneur")
	}
	if strings.Count(logs, "close sans nouvel appel au modèle") != 1 {
		t.Error("la demande n'est pas close une fois, sans modèle")
	}
	if ticket := s.investigate("After/shop/replay", ""); !strings.Contains(ticket, "Aucune panne") {
		t.Errorf("l'enquête suivante échoue :\n%s", ticket)
	}
}
