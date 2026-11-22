package client

import "strings"

// MaskToken keeps enough of a token to tell tokens apart: qt_abcd…wxyz.
func MaskToken(t string) string {
	body, ok := strings.CutPrefix(t, "qt_")
	if !ok {
		return "…"
	}
	if len(body) < 12 {
		return "qt_…"
	}
	return "qt_" + body[:4] + "…" + body[len(body)-4:]
}
