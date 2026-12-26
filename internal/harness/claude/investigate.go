package claude

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/UnPoilTefal/night-shift/internal/investigation"
)

// InvestigationTools sont les outils permis à une enquête : des lectures.
// Cette liste n'est pas une frontière, les droits des comptes fournis et le
// réseau le sont.
var InvestigationTools = []string{"Bash(kubectl *)", "Bash(metrics *)", "Bash(logs *)"}

// Investigator fait mener une enquête à « claude -p ».
type Investigator struct {
	// Launcher est la commande qui lance Claude Code confiné ; elle reçoit son
	// exécutable et ses arguments. Vide : aucun confinement.
	Launcher []string
	// Bin est l'exécutable de Claude Code ("claude" par défaut).
	Bin string
	// Dir est son dossier de travail.
	Dir      string
	Model    string
	MaxTurns int
	Timeout  time.Duration
	// Env est son environnement, moyen d'authentification compris.
	Env []string
}

var _ investigation.Investigator = Investigator{}

// maxEvent borne une ligne du flux ; une ligne plus longue est ignorée.
const maxEvent = 4 << 20

// stream lit le flux d'événements de Claude Code au fil de l'eau : ce qui est
// lu reste connu si l'agent est interrompu.
type stream struct {
	line     []byte
	skipping bool

	commands []string
	// apiStatus est le dernier état connu de l'API du modèle : 0 après une
	// réponse.
	apiStatus int
	result    *event
}

type event struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	// api_retry
	ErrorStatus int `json:"error_status"`
	// rate_limit_event
	RateLimit struct {
		Status string `json:"status"`
	} `json:"rate_limit_info"`
	// assistant
	Message json.RawMessage `json:"message"`
	// result
	IsError        bool            `json:"is_error"`
	Result         string          `json:"result"`
	Errors         json.RawMessage `json:"errors"`
	APIErrorStatus int             `json:"api_error_status"`
	NumTurns       int             `json:"num_turns"`
	CostUSD        float64         `json:"total_cost_usd"`
	Denials        []struct {
		Tool  string          `json:"tool_name"`
		Input json.RawMessage `json:"tool_input"`
	} `json:"permission_denials"`
}

const maxKept = 200

// Write implémente io.Writer : il découpe le flux en lignes.
func (s *stream) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		chunk := p
		if i >= 0 {
			chunk = p[:i]
		}
		if !s.skipping {
			if len(s.line)+len(chunk) > maxEvent {
				s.skipping, s.line = true, nil
			} else {
				s.line = append(s.line, chunk...)
			}
		}
		if i < 0 {
			break
		}
		s.flush()
		p = p[i+1:]
	}
	return n, nil
}

func (s *stream) flush() {
	var e event
	if !s.skipping && json.Unmarshal(s.line, &e) == nil {
		s.read(e)
	}
	s.line, s.skipping = s.line[:0], false
}

func (s *stream) read(e event) {
	switch e.Type {
	case "system":
		if e.Subtype == "api_retry" {
			s.apiStatus = e.ErrorStatus
		}
	case "rate_limit_event":
		if e.RateLimit.Status == "rejected" {
			s.apiStatus = 429
		}
	case "assistant":
		var m struct {
			Content []struct {
				Type  string          `json:"type"`
				Input json.RawMessage `json:"input"`
			} `json:"content"`
		}
		if json.Unmarshal(e.Message, &m) != nil {
			return
		}
		s.apiStatus = 0
		for _, c := range m.Content {
			if c.Type == "tool_use" && len(s.commands) < maxKept {
				s.commands = append(s.commands, command(c.Input))
			}
		}
	case "result":
		s.apiStatus = e.APIErrorStatus
		s.result = &e
	}
}

// command rend la commande d'un appel d'outil, ou son entrée telle quelle.
func command(input json.RawMessage) string {
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(input, &in) == nil && in.Command != "" {
		return in.Command
	}
	return string(input)
}

// maxStderr est ce qui est cité de la fin de stderr, et maxDetail du début d'un
// autre détail d'échec, en caractères.
const (
	maxStderr = 2000
	maxDetail = 2000
)

// tailBuffer garde la fin de ce qu'on lui écrit : ce qui en est cité, et le
// surplus que lit le contrôle des identifiants.
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	keep := investigation.TailBytes(maxStderr)
	t.b = append(t.b, p...)
	if len(t.b) > 2*keep {
		t.b = append(t.b[:0], t.b[len(t.b)-keep:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	return investigation.Tail(strings.TrimSpace(strings.ToValidUTF8(string(t.b), "\uFFFD")), maxStderr)
}

// Investigate implémente investigation.Investigator. À l'échéance, le groupe
// de processus de Claude Code est tué ; ce qui s'en est détaché reste à tuer
// par l'appelant.
func (c Investigator) Investigate(ctx context.Context, q investigation.Question) investigation.Run {
	rctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	argv := append(slices.Clone(c.Launcher), cmp.Or(c.Bin, "claude"),
		"-p",
		"--output-format", "stream-json", "--verbose",
		"--model", c.Model,
		"--max-turns", fmt.Sprint(c.MaxTurns),
		"--tools", "Bash",
		"--allowedTools", strings.Join(InvestigationTools, ","),
		"--permission-mode", "dontAsk",
		"--strict-mcp-config",
		"--setting-sources", "",
		"--no-session-persistence",
		"--system-prompt", q.Instructions,
	)
	cmd := exec.CommandContext(rctx, argv[0], argv[1:]...) // #nosec G204 -- exécutables configurés par l'opérateur, sans shell
	cmd.Dir = c.Dir
	cmd.Env = c.Env
	cmd.Stdin = strings.NewReader(q.Prompt)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	// Un processus détaché peut tenir la sortie ouverte après la fin de
	// claude : elle n'est pas attendue au-delà.
	cmd.WaitDelay = 2 * time.Second
	var out stream
	var stderr tailBuffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	start := time.Now()
	err := cmd.Run()
	out.flush()

	run := investigation.Run{Duration: time.Since(start), Commands: out.commands}
	res := out.result
	if res != nil {
		run.Steps, run.CostUSD, run.Report = res.NumTurns, res.CostUSD, res.Result
		for _, d := range res.Denials {
			if len(run.Denials) < maxKept {
				run.Denials = append(run.Denials, d.Tool+" : "+command(d.Input))
			}
		}
	}
	// claude a fini et rendu son résultat : un processus détaché qui retient
	// sa sortie n'en fait pas un échec.
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		err = nil
	}
	succeeded := err == nil && res != nil && !res.IsError && res.Subtype == "success"
	if succeeded {
		if strings.TrimSpace(run.Report) == "" {
			run.Failure = "l'agent n'a rendu aucun rapport"
		}
		return run
	}
	// Le texte d'une erreur n'est pas un rapport.
	run.Report = ""
	model := ""
	switch out.apiStatus {
	case 429:
		model = "quota du modèle épuisé ou débit limité (429)"
	case 529:
		model = "modèle surchargé (529)"
	}
	timeout := fmt.Sprintf("%s (%s), agent interrompu", TimeoutReason, c.Timeout)
	switch {
	case ctx.Err() != nil:
		run.Failure = "agent interrompu : arrêt du conteneur"
	case errors.Is(rctx.Err(), context.DeadlineExceeded):
		run.Failure = timeout
		if model != "" {
			run.Failure = model + " ; " + timeout
		}
	case model != "":
		run.Failure = model
	case res != nil && res.Subtype == "error_max_turns":
		run.Failure = fmt.Sprintf("nombre d'étapes épuisé (%d au plus) avant la conclusion", c.MaxTurns)
	default:
		run.Failure = failure(err, res, stderr.String())
	}
	return run
}

// failure dit pourquoi Claude Code n'a pas abouti, hors des cas nommés.
func failure(err error, res *event, stderr string) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return fmt.Sprintf("agent tué par un signal (%s)", status.Signal())
		}
	}
	if err == nil && res == nil {
		return "l'agent s'est arrêté sans résultat"
	}
	// Le modèle écrit ces textes : bornés, et sans les bornes d'un surplus, que
	// Head retire. stderr les porte déjà (tailBuffer).
	bounded := func(s string) string { return investigation.Head(strings.TrimSpace(s), maxDetail) }
	var detail []string
	if res != nil {
		detail = append(detail, bounded(res.Result), bounded(string(res.Errors)))
	}
	detail = append(detail, stderr)
	if err != nil {
		detail = append(detail, bounded(err.Error()))
	}
	for _, d := range detail {
		if d = strings.TrimSpace(d); d != "" {
			return "l'agent a échoué : " + d
		}
	}
	return "l'agent a échoué, sans détail"
}
