package gitlab_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"github.com/UnPoilTefal/night-shift/internal/forge"
	"github.com/UnPoilTefal/night-shift/internal/forge/gitlab"
	"github.com/UnPoilTefal/night-shift/internal/forge/gitlab/gitlabtest"
)

func TestCreateLabeledIssueReportsALabelTheAPIIgnored(t *testing.T) {
	up, err := url.Parse(gitlabtest.New(t, token).URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(up)
	// Le label est retiré de la demande d'ouverture : l'issue est rendue sans.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/issues") {
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			delete(body, "labels")
			raw, _ := json.Marshal(body)
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	c := gitlab.New(srv.URL, "https://gitlab.example", token)

	n, issue, err := c.CreateLabeledIssue(t.Context(), "o/a", "enquête", "T", "B")
	if !errors.Is(err, forge.ErrLabelNotSet) || n == 0 || issue == "" {
		t.Fatalf("CreateLabeledIssue = %d, %q, %v", n, issue, err)
	}
}
