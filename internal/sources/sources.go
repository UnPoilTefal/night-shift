// Package sources lit les systèmes qu'une enquête consulte : métriques
// (PromQL, API HTTP de Prometheus), logs (LogsQL, VictoriaLogs) et cluster
// (kubectl). Les lectures de métriques et de logs ne font que des GET sur le
// seul chemin de requête.
package sources

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode"
)

var (
	// ErrRefused : la source répond et refuse l'identifiant.
	ErrRefused = errors.New("refusée")
	// ErrUnreachable : la source ne répond pas, ou pas comme attendu.
	ErrUnreachable = errors.New("injoignable")
)

// Bornes d'une lecture.
const (
	maxResponse = 10 << 20
	maxChars    = 500
	// MaxLines est le nombre de lignes le plus grand qu'une commande demande.
	MaxLines = 1000
)

// Kind désigne une source lue par une requête.
type Kind string

// Sources lues par une requête.
const (
	Metrics Kind = "metrics"
	Logs    Kind = "logs"
)

// Endpoint est l'accès à une source de métriques ou de logs.
type Endpoint struct {
	URL, User, Password, Token string
}

// FromEnv lit l'accès de la source dans NIGHT_SHIFT_<SOURCE>_URL, _USER,
// _PASSWORD_FILE et _TOKEN_FILE ; ok vaut false sans adresse, la source
// n'étant pas configurée. Un fichier de secret vide vaut une absence.
func FromEnv(k Kind) (e Endpoint, ok bool, err error) {
	prefix := "NIGHT_SHIFT_" + strings.ToUpper(string(k)) + "_"
	e.URL, e.User = os.Getenv(prefix+"URL"), os.Getenv(prefix+"USER")
	if e.URL == "" {
		return e, false, nil
	}
	for _, s := range []struct {
		name string
		dst  *string
	}{{prefix + "PASSWORD_FILE", &e.Password}, {prefix + "TOKEN_FILE", &e.Token}} {
		path := os.Getenv(s.name)
		if path == "" {
			continue
		}
		b, err := os.ReadFile(path) // #nosec G304 G703 -- chemin fourni par le déploiement
		if err != nil {
			return e, true, fmt.Errorf("le fichier de %s est illisible", s.name)
		}
		*s.dst = strings.TrimSpace(string(b))
	}
	return e, true, nil
}

// get fait la requête GET de la source et rend le corps de la réponse, borné.
func (e Endpoint) get(ctx context.Context, path string, q url.Values) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(e.URL, "/")+path+"?"+q.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w : adresse invalide", ErrUnreachable)
	}
	switch {
	case e.Token != "":
		req.Header.Set("Authorization", "Bearer "+e.Token)
	case e.User != "" || e.Password != "":
		req.SetBasicAuth(e.User, e.Password)
	}
	// Aucune redirection suivie : elle emporterait la requête ailleurs.
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req) // #nosec G704 -- adresse fournie par le déploiement
	if err != nil {
		return nil, fmt.Errorf("%w : pas de réponse", ErrUnreachable)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("%w (%d)", ErrRefused, res.StatusCode)
	case res.StatusCode != http.StatusOK:
		return body, fmt.Errorf("%w (code %d)", ErrUnreachable, res.StatusCode)
	case err != nil:
		return nil, fmt.Errorf("%w : réponse interrompue", ErrUnreachable)
	case len(body) > maxResponse:
		return nil, fmt.Errorf("réponse de plus de %d octets : resserrer la requête", maxResponse)
	}
	return body, nil
}

// Check essaie l'accès par une requête minimale.
func (e Endpoint) Check(ctx context.Context, k Kind) error {
	var out bytes.Buffer
	if k == Metrics {
		return e.QueryMetrics(ctx, &out, "vector(1)", 1)
	}
	return e.QueryLogs(ctx, &out, "*", "5m", 1)
}

// QueryMetrics écrit le résultat d'une requête PromQL instantanée, au plus
// limit lignes.
func (e Endpoint) QueryMetrics(ctx context.Context, w io.Writer, query string, limit int) error {
	body, err := e.get(ctx, "/api/v1/query", url.Values{"query": {query}})
	if err != nil {
		return withBody(err, body)
	}
	var r struct {
		Status string `json:"status"`
		Data   struct {
			ResultType string          `json:"resultType"`
			Result     json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &r) != nil || r.Status != "success" {
		return fmt.Errorf("%w : la réponse n'est pas celle de l'API de Prometheus", ErrUnreachable)
	}
	lines, ok := samples(r.Data.ResultType, r.Data.Result)
	if !ok {
		return fmt.Errorf("%w : résultat de type %q non reconnu", ErrUnreachable, r.Data.ResultType)
	}
	return writeBounded(w, lines, limit)
}

// samples rend un résultat de Prometheus, une ligne par mesure : « valeur
// étiquettes », et l'heure en plus pour une plage (up[5m]).
func samples(kind string, result json.RawMessage) (io.Reader, bool) {
	var lines bytes.Buffer
	if kind == "scalar" || kind == "string" {
		var v []any
		if json.Unmarshal(result, &v) != nil || len(v) != 2 {
			return nil, false
		}
		fmt.Fprintf(&lines, "%v\n", v[1])
		return &lines, true
	}
	var series []struct {
		Metric map[string]string `json:"metric"`
		Value  []any             `json:"value"`
		Values [][]any           `json:"values"`
	}
	if (kind != "vector" && kind != "matrix") || json.Unmarshal(result, &series) != nil {
		return nil, false
	}
	for _, s := range series {
		labels, err := json.Marshal(s.Metric)
		if err != nil {
			continue
		}
		if len(s.Value) == 2 {
			fmt.Fprintf(&lines, "%v\t%s\n", s.Value[1], labels)
		}
		for _, v := range s.Values {
			if len(v) != 2 {
				continue
			}
			at, _ := v[0].(float64)
			fmt.Fprintf(&lines, "%v\t%s\t%s\n", v[1], time.UnixMilli(int64(at*1000)).UTC().Format(time.RFC3339), labels)
		}
	}
	return &lines, true
}

// QueryLogs écrit les lignes d'une requête LogsQL sur la période since, au
// plus limit.
func (e Endpoint) QueryLogs(ctx context.Context, w io.Writer, query, since string, limit int) error {
	body, err := e.get(ctx, "/select/logsql/query", url.Values{
		"query": {query}, "start": {since}, "limit": {fmt.Sprint(limit)}, "timeout": {"30s"},
	})
	if err != nil {
		return withBody(err, body)
	}
	return writeBounded(w, bytes.NewReader(body), limit)
}

// withBody joint à l'erreur le début de la réponse : c'est là qu'une requête
// mal écrite est expliquée.
func withBody(err error, body []byte) error {
	var short bytes.Buffer
	_ = writeBounded(&short, bytes.NewReader(body), 3)
	if s := strings.TrimSpace(short.String()); s != "" {
		return fmt.Errorf("%w : %s", err, s)
	}
	return err
}

// writeBounded écrit au plus limit lignes de r, sans caractère de contrôle et
// d'au plus maxChars caractères chacune. Une ligne est coupée entre deux mots :
// le début d'un identifiant, recopié par l'agent, échapperait au contrôle de
// la publication.
func writeBounded(w io.Writer, r io.Reader, limit int) error {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 0, 64<<10), maxResponse+1)
	for n := 0; s.Scan(); n++ {
		if n >= limit {
			_, err := fmt.Fprintf(w, "[sortie coupée à %d lignes]\n", limit)
			return err
		}
		line := []rune(strings.Map(func(c rune) rune {
			if c != '\t' && unicode.IsControl(c) {
				return -1
			}
			return c
		}, s.Text()))
		if len(line) > maxChars {
			end := maxChars
			for end > 0 && !unicode.IsSpace(line[end]) && line[end] != '"' {
				end--
			}
			line = append(line[:end:end], []rune(" […]")...)
		}
		if _, err := fmt.Fprintln(w, string(line)); err != nil {
			return err
		}
	}
	return s.Err()
}

// CheckCluster essaie l'identité du cluster par « kubectl auth whoami », avec
// la kubeconfig de env. Il ne dit pas les droits du compte.
func CheckCluster(ctx context.Context, env []string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "kubectl", "auth", "whoami", "--request-timeout=15s")
	cmd.Env = env
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		for _, refusal := range []string{"Unauthorized", "Forbidden", "must be logged in"} {
			if strings.Contains(stderr.String(), refusal) {
				return ErrRefused
			}
		}
		return ErrUnreachable
	}
	return nil
}
