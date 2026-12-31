package outputs

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"
)

// A reader relies on each file naming its format and holding no unlisted fields.
func TestPublishedFormats(t *testing.T) {
	if _, err := Catalog(); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	raw, _ := files.ReadFile("catalog.json")
	if err := json.Unmarshal(raw, &names); err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for id, name := range names {
		listed[name] = true
		raw, err := Source(id)
		if err != nil {
			t.Fatal(id, err)
		}
		var schema map[string]any
		if err = json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(id, err)
		}
		open(t, name, "", schema)
		properties, _ := schema["properties"].(map[string]any)
		version, _ := properties["schema_version"].(map[string]any)
		if older, ok := properties["api_version"].(map[string]any); ok {
			version = older // Formats that are older than this folder.
		}
		part := strings.HasPrefix(id, prefix+"review-common:") || strings.HasPrefix(id, prefix+"campaign-record:") || strings.HasPrefix(id, prefix+"campaign-analysis:")
		if !part && (version["const"] != Version(id) || schema["title"] == nil) {
			t.Error(name, "does not name its format", version)
		}
	}
	found, _ := fs.Glob(files, "*.schema.json")
	for _, name := range found {
		if !listed[name] {
			t.Error(name, "is not in the catalog")
		}
	}
}

func open(t *testing.T, name, path string, value any) {
	switch v := value.(type) {
	case map[string]any:
		if _, object := v["properties"].(map[string]any); object && v["type"] == "object" && v["additionalProperties"] != false {
			t.Error(name, path, "accepts unlisted fields")
		}
		for key, child := range v {
			open(t, name, path+"/"+key, child)
		}
	case []any:
		for _, child := range v {
			open(t, name, path+"/", child)
		}
	}
}

func TestCheckNamesTheFileAndTheProblem(t *testing.T) {
	for text, says := range map[string]string{
		`{`:  "x.json is not valid",
		`{}`: `x.json has no published format: "operator.dev/" is unknown`,
		`{"schema_version":"operator.dev/task-receipt/v1alpha1"}`:                "x.json does not have the format operator.dev/task-receipt/v1alpha1",
		`{"schema_version":"operator.dev/blueprint-dependencies/v1alpha1"}`:      "has no published format",
		`{"schema_version":"https://example.test/schema","campaign_id":"other"}`: "has no published format",
	} {
		if err := Check("x.json", []byte(text)); err == nil || !strings.Contains(err.Error(), says) {
			t.Error(text, err)
		}
	}
}
