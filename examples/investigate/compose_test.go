// Package investigate vérifie l'exemple Compose d'une enquête, sans Docker :
// chaque garantie que porte un fichier de l'exemple. Le test de bout en bout
// (test/compose) les éprouve en vrai.
package investigate

import (
	"os"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type service struct {
	Image       string            `yaml:"image"`
	Command     []string          `yaml:"command"`
	Restart     string            `yaml:"restart"`
	User        string            `yaml:"user"`
	Init        *bool             `yaml:"init"`
	ReadOnly    bool              `yaml:"read_only"`
	Privileged  bool              `yaml:"privileged"`
	CapDrop     []string          `yaml:"cap_drop"`
	CapAdd      []string          `yaml:"cap_add"`
	SecurityOpt []string          `yaml:"security_opt"`
	NetworkMode string            `yaml:"network_mode"`
	Pid         string            `yaml:"pid"`
	Ipc         string            `yaml:"ipc"`
	Networks    []string          `yaml:"networks"`
	Ports       []string          `yaml:"ports"`
	Environment map[string]string `yaml:"environment"`
	Secrets     []string          `yaml:"secrets"`
	Volumes     []string          `yaml:"volumes"`
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name) // #nosec G304 -- fichier de l'exemple
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// rules sont les lignes actives d'un fichier, sans commentaire.
func rules(conf string) []string {
	var out []string
	for _, l := range strings.Split(conf, "\n") {
		if i := strings.IndexByte(l, '#'); i >= 0 {
			l = l[:i]
		}
		if f := strings.Fields(l); len(f) > 0 {
			out = append(out, strings.Join(f, " "))
		}
	}
	return out
}

func TestExampleKeepsItsGuarantees(t *testing.T) {
	var p struct {
		Services map[string]service `yaml:"services"`
		Networks map[string]struct {
			Internal   bool              `yaml:"internal"`
			DriverOpts map[string]string `yaml:"driver_opts"`
		} `yaml:"networks"`
	}
	if err := yaml.Unmarshal([]byte(read(t, "compose.yaml")), &p); err != nil {
		t.Fatal(err)
	}
	fail := t.Errorf
	if len(p.Services) != 3 {
		t.Fatalf("services = %d, attendu agent, publish et proxy", len(p.Services))
	}
	for name, s := range p.Services {
		if !s.ReadOnly || !slices.Equal(s.CapDrop, []string{"ALL"}) || !slices.Contains(s.SecurityOpt, "no-new-privileges:true") {
			fail("%s : racine en lecture seule, cap_drop ALL et no-new-privileges attendus", name)
		}
		if s.Privileged || s.Pid != "" || s.Ipc != "" || len(s.Ports) > 0 {
			fail("%s : ni privilège, ni espace de l'hôte, ni port publié", name)
		}
		if name != "proxy" && (s.User != "65532:65532" || len(s.CapAdd) > 0) {
			fail("%s : utilisateur 65532 sans capacité attendu", name)
		}
		for _, v := range s.Volumes {
			if strings.Contains(v, "docker.sock") {
				fail("%s : le socket Docker n'est monté nulle part", name)
			}
		}
		for k := range s.Environment {
			if strings.Contains(k, "GITHUB") || strings.Contains(k, "GITLAB") {
				fail("%s : variable de forge %s", name, k)
			}
		}
		for _, secret := range s.Secrets {
			if strings.Contains(secret, "forge") {
				fail("%s : secret de forge", name)
			}
		}
	}

	agent := p.Services["agent"]
	if agent.Restart != "unless-stopped" || agent.Init == nil || *agent.Init || agent.NetworkMode != "" || !slices.Equal(agent.Networks, []string{"agent-net"}) {
		fail("agent : redémarré, PID 1, sur agent-net seulement")
	}
	want := []string{"./request:/request:ro", "./instructions.md:/etc/investigation/instructions.md:ro", "result:/out"}
	if !slices.Equal(agent.Volumes, want) {
		fail("agent : volumes = %v, attendu %v", agent.Volumes, want)
	}

	publish := p.Services["publish"]
	command := strings.Join(publish.Command, " ")
	if publish.NetworkMode != "none" || !strings.Contains(command, "--dry-run ") || strings.Contains(command, "--token-file") {
		fail("publish : à blanc, sans réseau ni jeton par défaut")
	}
	if !strings.Contains(command, "--metadata /request/request.json --result /out/result.json") {
		fail("publish : l'identité vient de la demande, le rapport du résultat")
	}
	want = []string{"./request:/request:ro", "result:/out:ro", "publication:/publication"}
	if !slices.Equal(publish.Volumes, want) {
		fail("publish : volumes = %v, attendu %v", publish.Volumes, want)
	}
	// Chaque identifiant de l'agent est contrôlé à la publication.
	for _, secret := range agent.Secrets {
		if secret != "kube_ca" && !strings.Contains(command, "=/run/secrets/"+secret) {
			fail("publish : --credential manque pour %s", secret)
		}
	}
	net := p.Networks["agent-net"]
	if !net.Internal || net.DriverOpts["com.docker.network.bridge.gateway_mode_ipv4"] != "isolated" {
		fail("agent-net : interne et isolé")
	}
}

// La liste des règles d'accès et des directives est fermée : toute autre est à
// justifier ici.
func TestProxyRulesAreClosed(t *testing.T) {
	var access []string
	squid := rules(read(t, "squid.conf"))
	for _, r := range squid {
		if rest, ok := strings.CutPrefix(r, "http_access "); ok {
			access = append(access, rest)
		}
	}
	want := []string{
		"allow relay_metrics GET metrics_path", "deny relay_metrics",
		"allow relay_logs GET logs_path", "deny relay_logs",
		"deny !CONNECT",
		"allow CONNECT cluster_api_port cluster_api_name cluster_api_addr",
		"deny !SSL_ports", "deny private_dst", "allow model", "deny all",
	}
	if !slices.Equal(access, want) {
		t.Errorf("http_access = %q", access)
	}
	for _, r := range []string{
		`acl metrics_path urlpath_regex ^/api/v1/query(\?|$)`, `acl logs_path urlpath_regex ^/select/logsql/query(\?|$)`,
		`acl model dstdomain -n "/etc/squid/allowlist/model.txt"`, "cache deny all",
	} {
		if !slices.Contains(squid, r) {
			t.Errorf("squid.conf : « %s » attendu", r)
		}
	}
	for _, r := range rules(read(t, "egress.conf")) {
		f := strings.Fields(r)
		switch {
		case f[0] == "cache_peer":
		case f[0] == "acl" && strings.HasPrefix(f[1], "cluster_api_"):
			if f[2] == "dst" && (len(f) != 4 || !strings.HasSuffix(f[3], "/32")) {
				t.Errorf("egress.conf : « %s » : une seule adresse exacte", r)
			}
			if f[2] == "dstdomain" && (len(f) != 5 || f[3] != "-n" || strings.HasPrefix(f[4], ".")) {
				t.Errorf("egress.conf : « %s » : un seul nom exact, avec -n", r)
			}
		default:
			t.Errorf("egress.conf : déclaration seulement, pas « %s »", r)
		}
	}
	if got := rules(read(t, "allowlist/model.txt")); !slices.Equal(got, []string{"api.anthropic.com"}) {
		t.Errorf("model.txt = %v", got)
	}
}
