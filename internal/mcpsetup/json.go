package mcpsetup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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

// --- flag edits ------------------------------------------------------------

// readJSONBool is the boolean at path in a JSON (or JSONC) file: nil when
// the file or the key is absent (an explicit null reads as absent too),
// and an error when what is there is not true or false or the path runs
// through something that isn't an object.
func readJSONBool(file string, path ...string) (*bool, error) {
	raw, err := readEntry(file, path...)
	if err != nil || raw == nil {
		return nil, err
	}
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("%s in %s is not true or false: %s", strings.Join(path, "."), file, string(raw))
	}
	return &v, nil
}

// setJSONBool sets the boolean at path (nested object keys, e.g.
// {"experimental", "mcp_skills"}) with a minimal textual edit: everything
// outside the inserted text — the user's formatting, JSONC comments and
// other keys — is kept byte for byte. A missing (or blank) file becomes a
// small indented object holding just the path; containers the path names
// but the file lacks are created; a key that is already there is left as
// it is, except an explicit null, which reads as absent and becomes the
// value.
func setJSONBool(file string, path []string, value bool) error {
	if len(path) == 0 {
		return fmt.Errorf("setJSONBool %s: empty path", file)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return writeJSONBoolNew(file, path, value)
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return writeJSONBoolNew(file, path, value)
	}
	i := skipWS(b, 0)
	if i >= len(b) || b[i] != '{' {
		return fmt.Errorf("%s: no JSON object to edit", file)
	}
	obj := i
	for k := 0; k < len(path)-1; k++ {
		v, isObj, err := findMember(b, obj, path[k])
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if v < 0 {
			b = insertMember(b, obj, subtreeMember(path[k:], value))
			return writeEdited(file, b)
		}
		if !isObj {
			return fmt.Errorf("%s in %s is not an object", strings.Join(path[:k+1], "."), file)
		}
		obj = v
	}
	leaf, v := path[len(path)-1], fmt.Sprintf("%q: %v", path[len(path)-1], value)
	at, _, err := findMember(b, obj, leaf)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if at < 0 {
		b = insertMember(b, obj, v)
		return writeEdited(file, b)
	}
	// Already there. Only a null needs replacing: it reads as absent, so a
	// write must not leave it behind.
	e := scanValue(b, at)
	if string(b[at:e]) != "null" {
		return nil
	}
	out := make([]byte, 0, len(b))
	out = append(out, b[:at]...)
	out = append(out, v[strings.Index(v, ": ")+2:]...)
	return writeEdited(file, append(out, b[e:]...))
}

// writeJSONBoolNew writes file as a small indented object holding just
// path = value.
func writeJSONBoolNew(file string, path []string, value bool) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	var buf strings.Builder
	buf.WriteString("{\n")
	ind := ""
	for _, k := range path[:len(path)-1] {
		ind += "  "
		fmt.Fprintf(&buf, "%s%q: {\n", ind, k)
	}
	ind += "  "
	fmt.Fprintf(&buf, "%s%q: %v\n", ind, path[len(path)-1], value)
	for range path[:len(path)-1] {
		ind = ind[:len(ind)-2]
		fmt.Fprintf(&buf, "%s}\n", ind)
	}
	buf.WriteString("}\n")
	return os.WriteFile(file, []byte(buf.String()), 0o600)
}

// writeEdited writes b back to file, keeping the mode it had.
func writeEdited(file string, b []byte) error {
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(file); err == nil {
		mode = fi.Mode().Perm()
	}
	return os.WriteFile(file, b, mode)
}

// skipWS is the first index at or after i that is neither whitespace nor
// a // or /* */ comment.
func skipWS(b []byte, i int) int {
	for i < len(b) {
		switch {
		case b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r':
			i++
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '/':
			if n := bytes.IndexByte(b[i:], '\n'); n >= 0 {
				i += n + 1
			} else {
				return len(b)
			}
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '*':
			if n := bytes.Index(b[i+2:], []byte("*/")); n >= 0 {
				i += n + 4
			} else {
				return len(b)
			}
		default:
			return i
		}
	}
	return i
}

// scanString is the JSON string at i and the index just past its close,
// decoded (escapes and all).
func scanString(b []byte, i int) (string, int) {
	j := i + 1
	for j < len(b) {
		if b[j] == '\\' {
			j += 2
			continue
		}
		if b[j] == '"' {
			var s string
			json.Unmarshal(b[i:j+1], &s)
			return s, j + 1
		}
		j++
	}
	return "", len(b) // unterminated: the caller's next structural check errors
}

// scanValue is the index just after the JSON value at i: a string, an
// object or array (balanced, strings and comments inside left alone), or
// a bare literal, which ends at the next delimiter.
func scanValue(b []byte, i int) int {
	switch b[i] {
	case '"':
		_, n := scanString(b, i)
		return n
	case '{', '[':
		open, closeCh := b[i], byte('}')
		if b[i] == '[' {
			closeCh = ']'
		}
		depth := 0
		for ; i < len(b); i++ {
			switch b[i] {
			case '"':
				_, i = scanString(b, i)
				i--
			case '/':
				i = skipWS(b, i) - 1
			case open:
				depth++
			case closeCh:
				depth--
				if depth == 0 {
					return i + 1
				}
			}
		}
		return i
	default:
		for ; i < len(b); i++ {
			if c := b[i]; c == ',' || c == '}' || c == ']' || c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/' {
				return i
			}
		}
		return i
	}
}

// findMember is where key's value starts inside the object opened at
// objOpen, and whether that value is an object itself; -1 when the key is
// absent. Malformed structure is an error, so a broken file is never
// edited.
func findMember(b []byte, objOpen int, key string) (int, bool, error) {
	i := skipWS(b, objOpen+1)
	for {
		if i >= len(b) {
			return 0, false, fmt.Errorf("unterminated object")
		}
		if b[i] == '}' {
			return -1, false, nil
		}
		if b[i] != '"' {
			return 0, false, fmt.Errorf("expected a key at offset %d", i)
		}
		k, next := scanString(b, i)
		i = skipWS(b, next)
		if i >= len(b) || b[i] != ':' {
			return 0, false, fmt.Errorf("expected : after %q", k)
		}
		i = skipWS(b, i+1)
		if i >= len(b) {
			return 0, false, fmt.Errorf("unterminated object")
		}
		if k == key {
			return i, b[i] == '{', nil
		}
		i = skipWS(b, scanValue(b, i))
		if i >= len(b) {
			return 0, false, fmt.Errorf("unterminated object")
		}
		switch b[i] {
		case ',':
			i = skipWS(b, i+1)
		case '}':
			return -1, false, nil
		default:
			return 0, false, fmt.Errorf("expected , or } after a value, at offset %d", i)
		}
	}
}

// insertMember splices member in as the first member of the object opened
// at objOpen, matching the file's style: a newline after the brace puts
// the member on its own line at the indent of the lines that follow (a
// comma when it is not alone); anything else is compact, and an empty
// object gets the member and nothing else.
func insertMember(b []byte, objOpen int, member string) []byte {
	k := skipWS(b, objOpen+1)
	empty := k < len(b) && b[k] == '}'
	j := objOpen + 1
	for j < len(b) && (b[j] == ' ' || b[j] == '\t') {
		j++
	}
	multiline := j < len(b) && (b[j] == '\n' || b[j] == '\r')
	ins := member + "," // compact: the file's own spacing after the comma stays
	switch {
	case empty:
		ins = member // the only member: whatever whitespace is in there stays around it
	case multiline:
		if indent, ok := lineIndentAfter(b, objOpen+1); ok {
			ins = "\n" + indent + member + ","
		}
	}
	out := make([]byte, 0, len(b)+len(ins))
	out = append(out, b[:objOpen+1]...)
	out = append(out, ins...)
	return append(out, b[objOpen+1:]...)
}

// lineIndentAfter is the leading whitespace of the next non-blank line at
// or after i.
func lineIndentAfter(b []byte, i int) (string, bool) {
	for i < len(b) {
		j := i
		for j < len(b) && (b[j] == ' ' || b[j] == '\t') {
			j++
		}
		if j < len(b) && b[j] != '\n' && b[j] != '\r' {
			return string(b[i:j]), true
		}
		for j < len(b) && b[j] != '\n' {
			j++
		}
		if j >= len(b) {
			break
		}
		i = j + 1
	}
	return "", false
}

// subtreeMember is path with its value as one compact member:
// subtreeMember(["experimental", "mcp_skills"], true) is
// `"experimental": {"mcp_skills": true}`.
func subtreeMember(path []string, value bool) string {
	m := fmt.Sprintf("%q: %v", path[len(path)-1], value)
	for k := len(path) - 2; k >= 0; k-- {
		m = fmt.Sprintf("%q: {%s}", path[k], m)
	}
	return m
}
