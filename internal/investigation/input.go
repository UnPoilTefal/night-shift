// Package investigation publie le rapport d'une enquête sur une alerte : un
// ticket, ou un commentaire si la panne a déjà un ticket ouvert (ADR 0015).
// L'étape est de confiance et sans modèle ; tout ce qu'elle lit d'une
// enquête est non fiable.
package investigation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Metadata accompagne le rapport : c'est le contrat entre l'étape qui mène
// l'enquête et la publication (docs/investigate.md).
type Metadata struct {
	// Keys sont les clés des alertes de la panne.
	Keys []string `json:"alertKeys"`
	// At date l'enquête (RFC 3339).
	At time.Time `json:"investigatedAt"`
	// AgentConfig est la révision de la configuration de l'agent.
	AgentConfig string `json:"agentConfig"`
	// Failure dit pourquoi l'enquête n'a pas abouti ; non fiable.
	Failure string `json:"failure,omitempty"`
	// Alert est le texte de l'alerte ; non fiable.
	Alert string `json:"alert,omitempty"`
}

// Input est une enquête à publier.
type Input struct {
	Metadata
	// Report est le rapport Markdown de l'agent ; non fiable.
	Report string
	// Cut dit que le rapport dépassait MaxReport et n'a pas été lu en entier.
	Cut bool
	// folded dit que Failure et Report viennent de l'étape agent, et peuvent
	// porter un surplus (cut.go).
	folded bool
}

// Bornes de l'entrée.
const (
	MaxReport   = 4 << 20
	MaxMetadata = 64 << 10
	MaxKeys     = 50
)

// Les clés et la révision sont écrites hors de la citation : leur alphabet
// exclut les espaces, les retours à la ligne, « # », « ! » et le balisage,
// et une clé exclut « @ ». Il n'exclut pas tout : dans un titre, GitLab
// pourrait lire « GL-12 » ou l'adresse d'un ticket comme une référence.
var (
	keyForm    = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._:/=,-]{0,199}$`)
	configForm = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._/@:+-]{0,199}$`)
)

// Load lit les métadonnées et le rapport. Un rapport est facultatif quand
// les métadonnées disent l'échec de l'enquête (reportPath vide). Aucune
// erreur ne cite le contenu lu.
func Load(metadataPath, reportPath string) (Input, error) {
	var in Input
	if err := loadMetadata(metadataPath, &in); err != nil {
		return in, err
	}
	if reportPath != "" {
		report, cut, err := readBounded(reportPath, MaxReport)
		if err != nil {
			return in, fmt.Errorf("rapport illisible : %w", err)
		}
		in.Report, in.Cut = string(report), cut
	}
	// Une raison d'échec faite d'espaces n'en est pas une.
	if strings.TrimSpace(in.Failure) == "" {
		in.Failure = ""
	}
	if strings.TrimSpace(in.Report) == "" && in.Failure == "" {
		if reportPath == "" {
			return in, errors.New("sans rapport, les métadonnées doivent dire l'échec de l'enquête (failure)")
		}
		in.Failure = "l'agent a rendu un rapport vide"
	}
	return in, nil
}

// loadMetadata lit et valide les métadonnées d'une enquête dans in.
func loadMetadata(path string, in *Input) error {
	raw, cut, err := readBounded(path, MaxMetadata)
	if err != nil {
		return fmt.Errorf("métadonnées illisibles : %w", err)
	}
	if cut {
		return fmt.Errorf("métadonnées trop longues (plus de %d octets)", MaxMetadata)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&in.Metadata) != nil {
		return errors.New("métadonnées invalides : un objet JSON aux champs alertKeys, investigatedAt (RFC 3339), agentConfig, failure, alert est attendu")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("métadonnées invalides : du texte suit l'objet JSON")
	}
	return in.validate()
}

func (in *Input) validate() error {
	if len(in.Keys) == 0 || len(in.Keys) > MaxKeys {
		return fmt.Errorf("métadonnées invalides : alertKeys compte de 1 à %d clés", MaxKeys)
	}
	for i, k := range in.Keys {
		if !keyForm.MatchString(k) {
			return fmt.Errorf("métadonnées invalides : la clé %d n'a pas la forme attendue (lettres, chiffres et . _ : / = , -, 200 au plus)", i+1)
		}
	}
	var keys []string
	for _, k := range in.Keys {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	in.Keys = keys
	if in.At.IsZero() {
		return errors.New("métadonnées invalides : investigatedAt est requis")
	}
	if !configForm.MatchString(in.AgentConfig) {
		return errors.New("métadonnées invalides : agentConfig, la révision de la configuration de l'agent, est requise (lettres, chiffres et . _ / @ : + -)")
	}
	return nil
}

// ID identifie l'enquête, pour ne la publier qu'une fois. Il ne dépend que
// des clés, de la date et de la configuration : il reste le même quand le
// contrôle des identifiants change de verdict d'une relance à l'autre.
func (in Input) ID() string {
	keys := slices.Clone(in.Keys)
	slices.Sort(keys)
	return digest(in.At.UTC().Format(time.RFC3339Nano) + "\n" + in.AgentConfig + "\n" + strings.Join(keys, "\n"))
}

func digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

// readBounded lit au plus max octets ; cut dit que le fichier en avait plus.
func readBounded(path string, limit int) ([]byte, bool, error) {
	f, err := os.Open(path) // #nosec G304 -- chemin fourni par le déploiement
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, false, err
	}
	if len(b) > limit {
		return b[:limit], true, nil
	}
	return b, false, nil
}
