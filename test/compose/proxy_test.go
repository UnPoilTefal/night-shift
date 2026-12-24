//go:build compose

package compose

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Essai du seul proxy de l'exemple, sans accès extérieur : son squid.conf et
// ses listes, un faux DNS et de faux serveurs sur deux réseaux internes. Le
// réseau 44.44.44.0/24 joue l'Internet public, 10.20.30.0/24 le réseau local
// de la passerelle LLM privée. Se rejoue seul :
//
//	go test -tags=compose ./test/compose/ -run TestProxy -v -count=1
const (
	probe     = "night-shift-e2e-squid"
	publicNet = probe + "-public"
	localNet  = probe + "-local"
	dnsImage  = probe + "-net:e2e"
	// alpine:3.22, épinglée par le digest de sa liste de manifestes.
	alpine = "alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f"
)

func TestProxyMatchesTheRequestedNameOnly(t *testing.T) {
	requireEngine(t)
	dir := t.TempDir()
	mustChmod(t, dir)
	conf := readExample(t, "squid.conf")
	squidImage := regexp.MustCompile(`ubuntu/squid@sha256:[0-9a-f]{64}`).FindString(readExample(t, "compose.yaml"))
	lists := filepath.Join(exampleDir(t), "allowlist")

	docker := func(args ...string) string { return mustRun(t, "", nil, "docker", args...) }
	containers := []string{"dns", "client", "web", "ptr-model", "ptr-toolchain", "gateway", "other", "base", "private"}
	cleanup := func() {
		for _, c := range containers {
			_, _ = run("", nil, "docker", "rm", "-f", probe+"-"+c)
		}
		_, _ = run("", nil, "docker", "network", "rm", publicNet, localNet)
		_, _ = run("", nil, "docker", "image", "rm", dnsImage)
	}
	cleanup()
	t.Cleanup(cleanup)

	writeFile(t, filepath.Join(dir, "Dockerfile"), "FROM "+alpine+"\nRUN apk add --no-cache dnsmasq busybox-extras\n")
	docker("build", "-q", "-t", dnsImage, dir)
	docker("network", "create", "--internal", "--subnet", "44.44.44.0/24", publicNet)
	docker("network", "create", "--internal", "--subnet", "10.20.30.0/24", localNet)

	// Le DNS inverse des adresses hors liste, et de celle de la passerelle,
	// porte un nom admis.
	docker("run", "-d", "--name", probe+"-dns", "--network", publicNet, "--ip", "44.44.44.53", dnsImage,
		"dnsmasq", "-k", "--no-resolv", "--no-hosts",
		"--host-record=api.anthropic.com,44.44.44.10",
		"--host-record=proxy.golang.org,44.44.44.10",
		"--host-record=sum.golang.org,44.44.44.10",
		"--host-record=sub.api.anthropic.com,44.44.44.10",
		"--host-record=sub.proxy.golang.org,44.44.44.10",
		"--host-record=sub.sum.golang.org,44.44.44.10",
		"--host-record=unlisted.test,44.44.44.10",
		"--host-record=llm.internal.example,10.20.30.40",
		"--host-record=double.internal.example,10.20.30.40",
		"--host-record=double.internal.example,10.20.30.99",
		"--ptr-record=44.44.44.44.in-addr.arpa,api.anthropic.com",
		"--ptr-record=45.44.44.44.in-addr.arpa,proxy.golang.org",
		"--ptr-record=40.30.20.10.in-addr.arpa,llm.internal.example")
	for _, s := range []struct{ name, network, ip string }{
		{"web", publicNet, "44.44.44.10"},
		{"ptr-model", publicNet, "44.44.44.44"},
		{"ptr-toolchain", publicNet, "44.44.44.45"},
		{"gateway", localNet, "10.20.30.40"},
		{"other", localNet, "10.20.30.99"},
	} {
		docker("run", "-d", "--name", probe+"-"+s.name, "--network", s.network, "--ip", s.ip, dnsImage,
			"sh", "-c", "mkdir /www && echo "+s.name+" >/www/index.html && exec httpd -f -p 443 -h /www")
	}
	docker("run", "-d", "--name", probe+"-client", "--network", publicNet, "--ip", "44.44.44.100", "--entrypoint", "sleep", curlImage, "600")

	proxy := func(name, ip, conf string, options ...string) {
		path := filepath.Join(dir, name+".conf")
		writeFile(t, path, conf+"\ndns_nameservers 44.44.44.53\n")
		create := append([]string{"create", "--name", probe + "-" + name, "--network", publicNet, "--ip", ip,
			"-v", path + ":/etc/squid/squid.conf:ro", "-v", lists + ":/etc/squid/allowlist:ro"}, options...)
		docker(append(create, squidImage)...)
		docker("network", "connect", localNet, probe+"-"+name)
		docker("start", probe+"-"+name)
		deadline := time.Now().Add(time.Minute)
		for {
			if _, err := run("", nil, "docker", "exec", probe+"-client", "curl", "-s", "-o", "/dev/null", "--max-time", "2", "http://"+ip+":3128"); err == nil {
				return
			}
			if time.Now().After(deadline) {
				logs, _ := run("", nil, "docker", "logs", probe+"-"+name)
				t.Fatalf("le proxy %s ne répond pas :\n%s", name, logs)
			}
			time.Sleep(time.Second)
		}
	}
	// connect demande un tunnel vers host:443 et rend le code du CONNECT,
	// suivi du nom du serveur atteint.
	connect := func(ip, host string) string {
		out, _ := run("", nil, "docker", "exec", probe+"-client", "curl", "-s", "--proxytunnel",
			"--proxy", "http://"+ip+":3128", "--max-time", "10", "-w", "%{http_connect}", "http://"+host+":443/")
		// La réponse du serveur précède le code écrit par -w.
		f := strings.Fields(out)
		if len(f) == 0 {
			return out
		}
		code := f[len(f)-1]
		if code == "200" && len(f) > 1 {
			return code + " " + f[0]
		}
		return code[:min(3, len(code))]
	}
	expect := func(label, ip, host, want string) {
		t.Helper()
		if got := connect(ip, host); got != want {
			t.Errorf("%s (%s) : %q, attendu %q", label, host, got, want)
		} else {
			t.Logf("%s (%s) : %s", label, host, got)
		}
	}

	const base, private = "44.44.44.2", "44.44.44.3"
	proxy("base", base, conf)

	// Chaque entrée des listes, par son nom : admise ; ses sous-domaines,
	// absents des listes, refusés.
	entries := 0
	for _, list := range []string{"model.txt", "toolchain.txt"} {
		for _, d := range strings.Fields(readExample(t, filepath.Join("allowlist", list))) {
			entries++
			expect("nom admis, "+list, base, d, "200 web")
			expect("sous-domaine non listé, "+list, base, "sub."+d, "403")
		}
	}
	if entries == 0 {
		t.Fatal("listes vides")
	}
	expect("nom hors liste", base, "unlisted.test", "403")
	expect("adresse, DNS inverse d'un nom de model.txt", base, "44.44.44.44", "403")
	expect("adresse, DNS inverse d'un nom de toolchain.txt", base, "44.44.44.45", "403")

	// Les autres garanties : plages privées, port 443, CONNECT seul.
	expect("nom hors liste vers une adresse privée", base, "llm.internal.example", "403")
	expect("adresse privée", base, "10.20.30.40", "403")
	for label, args := range map[string][]string{
		"port autre que 443":  {"--proxytunnel", "-w", "%{http_connect}", "http://api.anthropic.com:80/"},
		"HTTP en clair, GET":  {"-w", "%{http_code}", "-o", "/dev/null", "http://api.anthropic.com:443/"},
		"HTTP en clair, POST": {"-w", "%{http_code}", "-o", "/dev/null", "-X", "POST", "http://api.anthropic.com:443/"},
	} {
		out, _ := run("", nil, "docker", append([]string{"exec", probe + "-client", "curl", "-s",
			"--proxy", "http://" + base + ":3128", "--max-time", "10"}, args...)...)
		if !strings.HasSuffix(out, "403") {
			t.Errorf("%s : %q, attendu 403", label, out)
		} else {
			t.Logf("%s : 403", label)
		}
	}

	// La passerelle privée : le modèle commenté de squid.conf, décommenté.
	// Une seconde copie vise un nom à deux adresses dont une seule est admise.
	template := regexp.MustCompile(`(?m)^#   ((?:acl llm_gateway|http_access allow CONNECT).*)$`).FindAllStringSubmatch(conf, -1)
	if len(template) == 0 {
		t.Fatal("modèle de la passerelle privée absent de squid.conf")
	}
	var lines []string
	for _, m := range template {
		lines = append(lines, m[1])
	}
	gateway := strings.Join(lines, "\n") + "\n"
	double := strings.NewReplacer("llm_gateway", "double", "llm.internal.example", "double.internal.example").Replace(gateway)
	const refusal = "http_access deny private_dst"
	proxy("private", private, strings.Replace(conf, "\n"+refusal, "\n"+gateway+double+refusal, 1),
		"--add-host", "llm.internal.example:10.20.30.40", "--add-host", "double.internal.example:10.20.30.40")

	expect("passerelle privée par son nom", private, "llm.internal.example", "200 gateway")
	expect("passerelle privée, par son adresse et son DNS inverse", private, "10.20.30.40", "403")
	expect("adresse privée non admise", private, "10.20.30.99", "403")
	// Plusieurs essais et plusieurs graphies : l'ordre des adresses rendues par
	// le DNS tourne, et l'épinglage doit valoir pour tout nom admis.
	for _, host := range []string{"double.internal.example", "DOUBLE.Internal.Example", "double.internal.example."} {
		for i := range 4 {
			got := connect(private, host)
			t.Logf("nom à deux adresses, essai %d (%s) : %s", i+1, host, got)
			if strings.HasSuffix(got, "other") {
				t.Errorf("nom à deux adresses (%s) : l'adresse non admise est atteinte (%s)", host, got)
			}
		}
	}
	expect("nom à deux adresses, dont l'admise est épinglée", private, "double.internal.example", "200 gateway")

	if t.Failed() {
		for _, n := range []string{"base", "private"} {
			out, _ := run("", nil, "docker", "logs", probe+"-"+n)
			t.Log(fmt.Sprintf("journal %s :\n%s", n, out))
		}
	}
}

func readExample(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(exampleDir(t), name)) // #nosec G304 -- fichier de l'exemple
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// writeFile écrit un fichier lisible par l'utilisateur du conteneur.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil { // #nosec G306 -- relu dans un conteneur
		t.Fatal(err)
	}
}

func mustChmod(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o755); err != nil { // #nosec G302 -- relu dans un conteneur
		t.Fatal(err)
	}
}
