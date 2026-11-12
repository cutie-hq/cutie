package engine

import (
	"strings"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

// keyWildcard reports whether l (normalised) is a "key:*" pattern and
// returns its key. query_tickets' label filter and LabelPattern share it.
// The key is never empty: ":*" is not a wildcard and matches nothing.
func keyWildcard(l string) (key string, ok bool) {
	key, ok = strings.CutSuffix(l, ":*")
	return key, ok && key != ""
}

type patternKind uint8

const (
	patExact  patternKind = iota // "kind:bug"
	patKey                       // "sprint:*": any value of the key
	patPrefix                    // "spr*": plain prefix; "*" alone matches all
)

// LabelPattern matches label names: an exact name, "key:*" for any value
// of a key, or a trailing "*" for a plain prefix.
type LabelPattern struct {
	s    string // the name, key or prefix
	kind patternKind
}

// ParseLabelPatterns parses repeatable (or comma-list) pattern values.
// Every entry must be non-empty, and "*" may appear only at the end.
func ParseLabelPatterns(vals []string) ([]LabelPattern, error) {
	var out []LabelPattern
	for _, v := range vals {
		for raw := range strings.SplitSeq(v, ",") {
			l := NormalizeLabel(raw)
			if l == "" {
				return nil, model.Invalid("empty label pattern").WithHint("use a name (kind:bug), key:* or a prefix ending in *")
			}
			if i := strings.IndexByte(l, '*'); i >= 0 && i != len(l)-1 {
				return nil, model.Invalid("label pattern %q: * is allowed only at the end", l)
			}
			switch k, ok := keyWildcard(l); {
			case ok:
				out = append(out, LabelPattern{s: k, kind: patKey})
			case strings.HasSuffix(l, "*"):
				out = append(out, LabelPattern{s: l[:len(l)-1], kind: patPrefix})
			default:
				out = append(out, LabelPattern{s: l})
			}
		}
	}
	return out, nil
}

// Match reports whether the label name matches p.
func (p LabelPattern) Match(name string) bool {
	switch p.kind {
	case patKey:
		return labelKey(name) == p.s
	case patPrefix:
		return strings.HasPrefix(name, p.s)
	default:
		return name == p.s
	}
}

func matchAny(ps []LabelPattern, name string) bool {
	for _, p := range ps {
		if p.Match(name) {
			return true
		}
	}
	return false
}

// FilterLabels keeps the labels matching any of in (all when in is empty),
// then drops those matching any of notIn. It filters ls in place, so a
// non-nil ls (State.Labels) gives a non-nil result: [] on the wire.
func FilterLabels(ls []LabelInfo, in, notIn []LabelPattern) []LabelInfo {
	if len(in) == 0 && len(notIn) == 0 {
		return ls
	}
	out := ls[:0]
	for _, l := range ls {
		if (len(in) == 0 || matchAny(in, l.Name)) && !matchAny(notIn, l.Name) {
			out = append(out, l)
		}
	}
	return out
}
