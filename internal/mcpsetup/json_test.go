package mcpsetup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stripJSONC leaves strings alone, escaped quotes included, and drops a
// comment that never ends. (TestOpenCodeUser covers line and block
// comments and trailing commas.)
func TestStripJSONC(t *testing.T) {
	for in, want := range map[string]string{
		`{"a":"say \"hi\" // not a comment, /* nor this */"}`: `{"a":"say \"hi\" // not a comment, /* nor this */"}`,
		`{"a":"x\\"} // gone`:     `{"a":"x\\"} `,
		`{"a":1} /* never closed`: `{"a":1} `,
		`{"a":"b,}",}`:            `{"a":"b,}"}`,
	} {
		if got := string(stripJSONC([]byte(in))); got != want {
			t.Errorf("stripJSONC(%s) = %s, want %s", in, got, want)
		}
	}
}

// readEntry is nil for a missing file, a missing key or an explicit null,
// and an error when the path runs through something that isn't an object.
func TestReadEntry(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "c.json")
	if err := os.WriteFile(file, []byte(`{"mcp":{"servers":{"quick-ticket":null}},"list":[1]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range [][]string{{"mcp", "servers", "quick-ticket"}, {"mcp", "nope"}} {
		if e, err := readEntry(file, path...); e != nil || err != nil {
			t.Errorf("readEntry %v = %s, %v; want nil", path, e, err)
		}
	}
	if e, err := readEntry(filepath.Join(dir, "missing.json"), "mcp"); e != nil || err != nil {
		t.Errorf("missing file = %s, %v; want nil", e, err)
	}
	if _, err := readEntry(file, "list", "x"); err == nil {
		t.Error("a path through an array: no error")
	}
}

// readJSONBool tells absent from true from false from anything else.
func TestReadJSONBool(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "c.json")
	writeFile(t, file, `{"experimental":{"mcp_skills":true,"off":false,"note":"x"},"other":{}}`)
	for path, want := range map[string]*bool{
		"experimental.mcp_skills": ptr(true), "experimental.off": ptr(false),
		"experimental.absent": nil, "other.absent": nil,
	} {
		if got, err := readJSONBool(file, strings.Split(path, ".")...); err != nil || got == nil != (want == nil) || (want != nil && *got != *want) {
			t.Errorf("readJSONBool(%s) = %v, %v; want %v", path, got, err, want)
		}
	}
	if got, err := readJSONBool(filepath.Join(dir, "missing.json"), "experimental", "mcp_skills"); got != nil || err != nil {
		t.Errorf("missing file = %v, %v; want nil", got, err)
	}
	if _, err := readJSONBool(file, "experimental", "note"); err == nil || !strings.Contains(err.Error(), "not true or false") {
		t.Errorf("a string value: %v, want a not-true-or-false error", err)
	}
}

func ptr(b bool) *bool { return &b }

// setJSONBool splices into existing JSONC without touching anything else:
// comments, formatting and other keys stay byte for byte, and every
// common shape (indented, compact, empty, trailing commas) stays valid
// JSONC with the key set.
func TestSetJSONBool(t *testing.T) {
	dir := t.TempDir()
	for name, tc := range map[string]struct{ before, want string }{
		"indented": {
			"{\n  \"mcp\": {},\n  \"experimental\": {\n    \"websearch\": true\n  }\n}",
			"{\n  \"mcp\": {},\n  \"experimental\": {\n    \"mcp_skills\": true,\n    \"websearch\": true\n  }\n}",
		},
		"compact": {
			`{"experimental":{"websearch":true}}`,
			`{"experimental":{"mcp_skills": true,"websearch":true}}`,
		},
		"no experimental key": {
			"{\n  \"mcp\": {\"servers\": {}}\n}\n",
			"{\n  \"experimental\": {\"mcp_skills\": true},\n  \"mcp\": {\"servers\": {}}\n}\n",
		},
		"empty file object": {
			"{}\n",
			"{\"experimental\": {\"mcp_skills\": true}}\n",
		},
		"empty experimental": {
			`{"experimental":{}}`,
			`{"experimental":{"mcp_skills": true}}`,
		},
		"jsonc comments and trailing commas": {
			"{\n  // the servers\n  \"mcp\": {},\n  \"experimental\": { // skills\n    \"websearch\": true,\n  },\n}\n",
			"{\n  // the servers\n  \"mcp\": {},\n  \"experimental\": {\"mcp_skills\": true, // skills\n    \"websearch\": true,\n  },\n}\n",
		},
		"null becomes the value": {
			`{"experimental":{"mcp_skills":null}}`,
			`{"experimental":{"mcp_skills":true}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(dir, name+".jsonc")
			writeFile(t, file, tc.before)
			if err := setJSONBool(file, []string{"experimental", "mcp_skills"}, true); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tc.want {
				t.Errorf("setJSONBool:\n%s\nwant:\n%s", b, tc.want)
			}
			var v map[string]any
			if err := json.Unmarshal(stripJSONC(b), &v); err != nil {
				t.Fatalf("the result is not valid JSONC: %v", err)
			}
			exp := v["experimental"].(map[string]any)
			if got, _ := exp["mcp_skills"].(bool); !got {
				t.Errorf("experimental.mcp_skills is not true: %v", exp)
			}
		})
	}

	// A key that is already there is left exactly as it is.
	file := filepath.Join(dir, "stays.jsonc")
	writeFile(t, file, `{"experimental":{"mcp_skills":false}}`)
	if err := setJSONBool(file, []string{"experimental", "mcp_skills"}, true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != `{"experimental":{"mcp_skills":false}}` {
		t.Errorf("already there, but changed:\n%s", b)
	}

	// A container that is not an object refuses rather than being edited.
	file = filepath.Join(dir, "broken.json")
	writeFile(t, file, `{"experimental":"x"}`)
	if err := setJSONBool(file, []string{"experimental", "mcp_skills"}, true); err == nil || !strings.Contains(err.Error(), "is not an object") {
		t.Errorf("a non-object experimental: %v, want an is-not-an-object error", err)
	}
}
