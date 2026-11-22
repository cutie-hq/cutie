package mcpsetup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"regexp"
	"strings"

	"github.com/brendanstennett/quick-ticket/internal/client"
)

// readEntry is the value at path in a JSON (or JSONC) file; nil when the
// file or the path is absent.
func readEntry(file string, path ...string) (json.RawMessage, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cur := json.RawMessage(stripJSONC(b))
	for _, k := range path {
		if len(bytes.TrimSpace(cur)) == 0 {
			return nil, nil
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(cur, &m); err != nil {
			return nil, fmt.Errorf("reading %s: %w", file, err)
		}
		v, ok := m[k]
		if !ok || string(v) == "null" {
			return nil, nil
		}
		cur = v
	}
	return cur, nil
}

// stripJSONC drops JSONC's comments and trailing commas, leaving JSON.
func stripJSONC(b []byte) []byte {
	// scan copies b, calling skip outside strings: it returns how many bytes
	// to drop at i (0 keeps b[i]).
	scan := func(b []byte, skip func(i int) int) []byte {
		out := make([]byte, 0, len(b))
		for i := 0; i < len(b); {
			if b[i] == '"' {
				j := i + 1
				for j < len(b) && b[j] != '"' {
					if b[j] == '\\' {
						j++
					}
					j++
				}
				j = min(j+1, len(b))
				out = append(out, b[i:j]...)
				i = j
				continue
			}
			if n := skip(i); n > 0 {
				i += n
				continue
			}
			out = append(out, b[i])
			i++
		}
		return out
	}
	b = scan(b, func(i int) int {
		switch {
		case bytes.HasPrefix(b[i:], []byte("//")):
			if n := bytes.IndexByte(b[i:], '\n'); n >= 0 {
				return n // keep the newline
			}
			return len(b) - i
		case bytes.HasPrefix(b[i:], []byte("/*")):
			if n := bytes.Index(b[i+2:], []byte("*/")); n >= 0 {
				return n + 4
			}
			return len(b) - i
		}
		return 0
	})
	return scan(b, func(i int) int {
		if b[i] == ',' {
			if rest := bytes.TrimLeft(b[i+1:], " \t\r\n"); len(rest) > 0 && (rest[0] == '}' || rest[0] == ']') {
				return 1
			}
		}
		return 0
	})
}

var tokenRE = regexp.MustCompile(`qt_[A-Za-z0-9_-]+`)

// maskTokens masks every qt token in s.
func maskTokens(s string) string { return tokenRE.ReplaceAllStringFunc(s, client.MaskToken) }

func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// prettyEntry is an entry as indented JSON, tokens masked.
func prettyEntry(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return maskTokens(string(raw)) + "\n"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	enc.Encode(v)
	return maskTokens(buf.String())
}

func indent(s string) string {
	return "  " + strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "\n", "\n  ") + "\n"
}
