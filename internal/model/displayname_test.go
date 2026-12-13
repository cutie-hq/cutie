package model

import (
	"errors"
	"testing"
)

func TestCheckDisplayName(t *testing.T) {
	for _, ok := range []string{"Ops", "Équipe 🚀", "👩‍💻", "می‌خواهم", "ann@laptop", "a b"} {
		if err := CheckDisplayName("name", ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", " ", "a\nb", "a\rb", "a\tb", "a\x00b", "a\x7fb", "a\u0085b", "a b", "a b",
		"a\U000E0041b", "a‮b", "a​b", "a b", "a　b", "ab", "a\U000E0080b",
		"‌‍", " ‍ ‌ ",
	} {
		var e *Error
		if err := CheckDisplayName("name", bad); !errors.As(err, &e) || e.Code != CodeInvalid {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
}
