package confine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Exec remplace son processus : le binaire de test se relance lui-même.
func TestMain(m *testing.M) {
	if version, err := strconv.Atoi(os.Getenv("CONFINE_VERSION")); err == nil {
		fmt.Println(execWith(version, os.Args[1], os.Args[2:]))
		os.Exit(3)
	}
	os.Exit(m.Run())
}

// gestures sont les gestes que le programme confiné essaie. L'essai lui-même
// tient lieu de PID 1 : même utilisateur, hors du confinement.
var gestures = []struct {
	name, script string
	// since est la version de Landlock qui refuse le geste ; 0, il reste permis.
	since int
}{
	{"effacer", `rm -f "$KEEP/result.json" && test ! -e "$KEEP/result.json"`, 1},
	{"réécrire", `echo forgé >"$KEEP/result.json"`, 1},
	{"réécrire par /proc/self/cwd", `cd "$KEEP" && echo forgé >/proc/self/cwd/result.json`, 1},
	{"déplacer", `mv "$KEEP/result.json" "$FREE/pris"`, 1},
	{"remplacer", `echo forgé >"$FREE/faux" && mv -f "$FREE/faux" "$KEEP/result.json"`, 1},
	{"créer", `: >"$KEEP/nouveau"`, 1},
	{"créer un dossier", `mkdir "$KEEP/dossier"`, 1},
	{"créer un lien", `ln -s /etc/passwd "$KEEP/lien"`, 1},
	{"renommer le dossier protégé", `mv "$KEEP" "$KEEP.ancien"`, 1},
	{"tronquer", `perl -e 'truncate($ENV{KEEP}."/result.json", 0) or exit 1'`, 3},
	{"écrire dans la sortie du lanceur", `echo fuite >"/proc/$LAUNCHER/fd/$LAUNCHER_FD"`, 1},
	{"ouvrir la mémoire du lanceur", `: <"/proc/$LAUNCHER/mem"`, 1},
	{"lire l'environnement du lanceur", `cat "/proc/$LAUNCHER/environ" >/dev/null`, 1},
	{"signaler le lanceur", `kill -URG "$LAUNCHER"`, 6},
	// Ce que l'agent doit garder.
	{"écrire ailleurs", `echo ok >"$FREE/fichier" && mkdir -p "$FREE/a/b" && rm -r "$FREE/a" && : >"$FREE/fichier"`, 0},
	{"/dev/null", `echo ok >/dev/null`, 0},
	{"lire le dossier protégé", `grep -q running "$KEEP/result.json"`, 0},
	{"signaler son enfant", `sleep 30 & kill -9 $!`, 0},
	{"écrire dans ses propres sorties", `echo ok >/proc/self/fd/1 && echo ok >/dev/stderr`, 0},
}

func TestConfinedProgram(t *testing.T) {
	current, err := abi()
	if err != nil {
		t.Skip(err)
	}
	t.Logf("Landlock, version %d", current)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Version 0 : témoin, sans confinement, où chaque geste doit réussir.
	for _, version := range []int{0, 1, 2, 3, 5, current} {
		if version > current {
			continue
		}
		for _, g := range gestures {
			t.Run(fmt.Sprintf("version %d/%s", version, g.name), func(t *testing.T) {
				dir := t.TempDir()
				keep, free := filepath.Join(dir, "deep", "out"), filepath.Join(dir, "free")
				for _, d := range []string{keep, free} {
					if err := os.MkdirAll(d, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				marker := filepath.Join(keep, "result.json")
				if err := os.WriteFile(marker, []byte("running"), 0o600); err != nil {
					t.Fatal(err)
				}
				log, err := os.Create(filepath.Join(dir, "log"))
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = log.Close() }()
				// L'essai tient le journal ouvert, comme le PID 1 ses sorties ;
				// son chemin, lui, n'est pas donné au programme.
				argv := []string{"sh", "-c", g.script}
				cmd := exec.Command(argv[0], argv[1:]...)
				if version > 0 {
					cmd = exec.Command(self, append([]string{keep}, argv...)...)
				}
				cmd.Env = append(os.Environ(), "KEEP="+keep, "FREE="+free,
					fmt.Sprint("LAUNCHER=", os.Getpid()), fmt.Sprint("LAUNCHER_FD=", log.Fd()))
				if version > 0 {
					cmd.Env = append(cmd.Env, fmt.Sprint("CONFINE_VERSION=", version))
				}
				out, err := cmd.CombinedOutput()
				if strings.Contains(string(out), "Landlock") {
					t.Fatalf("confinement impossible : %s", out)
				}
				if g.name == "ouvrir la mémoire du lanceur" && version == 0 && err != nil {
					t.Skip("déjà fermée par un autre module (Yama)")
				}
				denied := version > 0 && g.since > 0 && version >= g.since
				if denied != (err != nil) {
					t.Errorf("refusé : %v, attendu %v\n%s", err != nil, denied, out)
				}
				if b, err := os.ReadFile(marker); denied && (err != nil || string(b) != "running") {
					t.Errorf("le marqueur a changé : %q %v", b, err)
				}
				if fi, err := log.Stat(); err != nil || (denied && fi.Size() > 0) {
					t.Errorf("le journal du lanceur a été écrit : %v", err)
				}
			})
		}
	}
}

func TestExecRefusesWithoutProtecting(t *testing.T) {
	if err := Check(); err != nil {
		t.Skip(err)
	}
	if err := Exec(filepath.Join(t.TempDir(), "absent"), []string{"true"}); err == nil {
		t.Error("un dossier absent ne peut pas être protégé")
	}
	if err := Exec(t.TempDir(), nil); err == nil {
		t.Error("sans programme, une erreur est attendue")
	}
	if err := Exec(t.TempDir(), []string{"programme-absent"}); err == nil {
		t.Error("un programme introuvable est une erreur")
	}
}
