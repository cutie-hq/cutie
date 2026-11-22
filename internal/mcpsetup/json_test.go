package mcpsetup

import (
	"os"
	"path/filepath"
	"testing"
)

// stripJSONC leaves strings alone, escaped quotes included, and drops a
// comment that never ends. (cmd/qt's setup tests cover line and block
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
