package github_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/UnPoilTefal/night-shift/internal/forge"
)

func TestCreateLabeledIssueReportsALabelTheAPIIgnored(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"number": 7, "html_url": "https://github.example/o/a/issues/7", "labels": []}`))
	})
	n, url, err := c.CreateLabeledIssue(t.Context(), "o/a", "enquête", "T", "B")
	if !errors.Is(err, forge.ErrLabelNotSet) || n != 7 || url == "" {
		t.Fatalf("CreateLabeledIssue = %d, %q, %v", n, url, err)
	}
}
