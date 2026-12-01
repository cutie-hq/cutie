package client

import "strings"

// MaskToken keeps enough of a token to tell tokens apart: cutie_abcd…wxyz.
func MaskToken(t string) string {
	body, ok := strings.CutPrefix(t, "cutie_")
	if !ok {
		return "…"
	}
	if len(body) < 12 {
		return "cutie_…"
	}
	return "cutie_" + body[:4] + "…" + body[len(body)-4:]
}
