package sources

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serve(t *testing.T, body string) Endpoint {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	t.Cleanup(s.Close)
	return Endpoint{URL: s.URL}
}

// Une plage (up[5m]) tient sur une seule ligne de JSON : elle n'est pas coupée
// comme une ligne, mais rendue mesure par mesure.
func TestMetricsRendersEachResultType(t *testing.T) {
	var points []string
	for i := range 40 {
		points = append(points, fmt.Sprintf(`[%d,"%d"]`, 1766743200+15*i, i))
	}
	for _, c := range []struct {
		kind, result, first, last string
		lines                     int
	}{
		{"vector", `[{"metric":{"job":"api"},"value":[1766743200.5,"1"]}]`, "1\t{\"job\":\"api\"}", "1\t{\"job\":\"api\"}", 1},
		{"matrix", `[{"metric":{"job":"api"},"values":[` + strings.Join(points, ",") + `]}]`,
			"0\t2025-12-26T10:00:00Z\t{\"job\":\"api\"}", "39\t2025-12-26T10:09:45Z\t{\"job\":\"api\"}", 40},
		{"scalar", `[1766743200,"42"]`, "42", "42", 1},
		{"string", `[1766743200,"texte"]`, "texte", "texte", 1},
	} {
		var out bytes.Buffer
		e := serve(t, `{"status":"success","data":{"resultType":"`+c.kind+`","result":`+c.result+`}}`)
		if err := e.QueryMetrics(context.Background(), &out, "up", 50); err != nil {
			t.Errorf("%s : %v", c.kind, err)
			continue
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if len(lines) != c.lines || lines[0] != c.first || lines[len(lines)-1] != c.last {
			t.Errorf("%s : %d lignes\n%s", c.kind, len(lines), out.String())
		}
	}
	var out bytes.Buffer
	if err := serve(t, `{"status":"success","data":{"resultType":"autre","result":[]}}`).QueryMetrics(context.Background(), &out, "up", 50); err == nil {
		t.Error("un type inconnu est une erreur")
	}
}

// Le modèle ne reçoit pas le début d'un identifiant coupé par la commande.
func TestLinesAreCutBetweenWords(t *testing.T) {
	const secret = "faux-jeton-0123456789abcdefghijklmnopqrstuvwxyz-FIN"
	for name, c := range map[string]struct{ line, want string }{
		"identifiant à cheval": {strings.Repeat("a", 480) + " " + secret + " suite", strings.Repeat("a", 480) + " […]"},
		"entre guillemets":     {`{"m":"` + strings.Repeat("a", 480) + `","t":"` + secret + `"}`, `{"m":"` + strings.Repeat("a", 480) + `","t": […]`},
		"mot entier avant":     {strings.Repeat("a", 440) + " " + secret + " suite de la ligne", strings.Repeat("a", 440) + " " + secret + " suite […]"},
		"sans espace":          {strings.Repeat("a", 600), " […]"},
		"ligne ordinaire":      {strings.Repeat("mot ", 120), strings.Repeat("mot ", 120)},
	} {
		var out bytes.Buffer
		if err := serve(t, c.line+"\n").QueryLogs(context.Background(), &out, "*", "1h", 5); err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSuffix(out.String(), "\n"); got != c.want {
			t.Errorf("%s : %q", name, got)
		}
	}
}
