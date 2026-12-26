package investigation

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Le contrat de fichiers d'une enquête (ADR 0016) :
//
//   - la demande, au format des métadonnées de la publication, est écrite par
//     le côté de confiance et montée en lecture seule chez l'agent ; les clés,
//     la date et la révision ne viennent que d'elle ;
//   - le résultat est écrit par l'étape agent, à partir de ce que le modèle
//     rend : il est non fiable tout entier, et ne porte que l'empreinte de la
//     demande à laquelle il répond, pour écarter celui d'une enquête
//     précédente.

// ResultFile est le nom du résultat dans le dossier de sortie de l'agent.
const ResultFile = "result.json"

// États d'un résultat.
const (
	// Running : l'enquête a commencé et n'a pas rendu son résultat.
	Running = "running"
	// Done : le résultat est définitif.
	Done = "done"
)

// ErrOtherRequest dit que le résultat lu répond à une autre demande.
var ErrOtherRequest = errors.New("résultat d'une autre demande")

// MaxResult borne la lecture d'un résultat.
const MaxResult = 8 << 20

// Result est ce que l'étape agent rend d'une enquête.
type Result struct {
	// Request est l'empreinte de la demande (Input.ID).
	Request string `json:"request"`
	State   string `json:"state"`
	// Failure dit pourquoi l'enquête n'a pas abouti ; non fiable. Comme dans
	// Report, un texte coupé y garde un surplus que seul le contrôle des
	// identifiants lit (Head, Tail).
	Failure string `json:"failure,omitempty"`
	// Report est le rapport Markdown ; non fiable.
	Report string `json:"report,omitempty"`
}

// LoadRequest lit une demande d'enquête. Aucune erreur ne cite le contenu lu.
func LoadRequest(path string) (Input, error) {
	var in Input
	err := loadMetadata(path, &in)
	return in, err
}

// ReadResult lit le résultat de la demande id, sans suivre de lien
// symbolique ni bloquer sur un tube. L'erreur dit pourquoi aucun résultat de
// cette demande n'est lisible ; os.ErrNotExist s'il n'y en a pas.
func ReadResult(path, id string) (Result, error) {
	var r Result
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) // #nosec G304 -- chemin fourni par le déploiement
	if errors.Is(err, os.ErrNotExist) {
		return r, os.ErrNotExist
	}
	if err != nil {
		return r, errors.New("résultat illisible, ou lien symbolique")
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return r, errors.New("le résultat n'est pas un fichier ordinaire")
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxResult+1))
	switch {
	case err != nil:
		return r, errors.New("résultat illisible")
	case len(b) > MaxResult:
		return r, fmt.Errorf("résultat de plus de %d octets", MaxResult)
	case json.Unmarshal(b, &r) != nil || (r.State != Running && r.State != Done):
		return Result{}, errors.New("résultat mal formé")
	case r.Request != id:
		return Result{}, ErrOtherRequest
	}
	return r, nil
}

// WriteResult écrit le résultat dans le dossier dir, en une fois : un lecteur
// voit l'ancien ou le nouveau, jamais la moitié d'un.
func WriteResult(dir string, r Result) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".result-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	if cerr := tmp.Chmod(0o644); err == nil {
		err = cerr
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, ResultFile))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// WithResult complète une demande de ce que l'étape agent a rendu : rapport
// et raison d'échec, rien d'autre.
func (in Input) WithResult(r Result) Input {
	in.folded = true
	in.Report = r.Report
	if len(in.Report) > MaxReport {
		in.Report, in.Cut = in.Report[:MaxReport], true
	}
	if in.Failure == "" {
		in.Failure = strings.TrimSpace(r.Failure)
	}
	if strings.TrimSpace(in.Report) == "" && in.Failure == "" {
		in.Failure = "l'agent a rendu un rapport vide"
	}
	return in
}
