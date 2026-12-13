package model

import (
	"errors"
	"testing"
)

func TestCheckDisplayName(t *testing.T) {
	for _, ok := range []string{"Ops", "Équipe 🚀", "👩\u200d💻", "می\u200cخواهم", "ann@laptop", "a b"} {
		if err := CheckDisplayName("name", ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", " ", "a\nb", "a\rb", "a\tb", "a\x00b", "a\x7fb", "a\u0085b", "a\u2028b", "a\u2029b",
		"a\U000E0041b", "a\u202eb", "a\u200bb", "a\u00a0b", "a\u3000b", "a\ue000b", "a\U000E0080b",
		"\u200c\u200d", " \u200d \u200c ",
	} {
		var e *Error
		if err := CheckDisplayName("name", bad); !errors.As(err, &e) || e.Code != CodeInvalid {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
}
