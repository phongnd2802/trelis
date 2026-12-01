package handler

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"

	"github.com/phongnd2802/trelis/internal/parser"
)

// TestSwaggerUploadDescriptionsListEverySupportedFileType guards the two
// hand-written type lists against drift: every type POST /documents accepts
// must appear in both upload descriptions in the generated spec.
func TestSwaggerUploadDescriptionsListEverySupportedFileType(t *testing.T) {
	data, err := os.ReadFile("../apidocs/swagger.json")
	if err != nil {
		t.Fatalf("read swagger.json: %v", err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			Description string `json:"description"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatalf("decode swagger.json: %v", err)
	}

	descriptions := map[string]string{
		"POST /documents":          spec.Paths["/documents"]["post"].Description,
		"PUT /documents/{id}/file": spec.Paths["/documents/{id}/file"]["put"].Description,
	}
	for endpoint, description := range descriptions {
		if description == "" {
			t.Fatalf("%s has no description in the generated spec", endpoint)
		}
		for _, ext := range parser.SupportedFileTypes(true) {
			pattern := regexp.MustCompile(`(?i)(^|[^a-z0-9])` + regexp.QuoteMeta(ext) + `([^a-z0-9]|$)`)
			if !pattern.MatchString(description) {
				t.Errorf("%s description does not name %q", endpoint, ext)
			}
		}
	}
}
