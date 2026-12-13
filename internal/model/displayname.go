package model

import "unicode"

// CheckDisplayName reports whether s is display text: a name people see
// and agents read (leases, the MCP instructions), so it must stay one line
// of visible text. Every character is printable (unicode.IsPrint: no
// control, format, line-break or non-ASCII space characters; Unicode tags,
// for one, carry text an agent reads but the UI doesn't show), bar the
// zero-width joiners U+200C/U+200D that emoji sequences (👩‍💻) and some
// scripts need. Those show nothing alone, so at least one character must be
// visible too. what names the field in the error ("project name"). Length
// rules are the caller's (design.md §12, T-190, T-212).
func CheckDisplayName(what, s string) error {
	visible := false
	for _, r := range s {
		joiner := r == '\u200c' || r == '\u200d'
		if !joiner && !unicode.IsPrint(r) {
			return Invalid("%s has invalid character %q", what, r).WithHint(displayNameHint)
		}
		visible = visible || !joiner && !unicode.IsSpace(r)
	}
	if !visible {
		return Invalid("%s has no visible character", what).WithHint(displayNameHint)
	}
	return nil
}

const displayNameHint = "a name is one line of printable text"
