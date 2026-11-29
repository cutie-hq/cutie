package textdiff

import (
	"strings"
	"testing"
)

func TestUnifiedHunks(t *testing.T) {
	var a, b []string
	for i := 1; i <= 20; i++ {
		a = append(a, "l"+string(rune('a'+i)))
	}
	b = append(b, a...)
	b[1] = "changed-2"
	b[17] = "changed-18"
	d := Unified("a", "b", strings.Join(a, "\n")+"\n", strings.Join(b, "\n")+"\n")
	if n := strings.Count(d, "@@ -"); n != 2 {
		t.Fatalf("want 2 hunks, got %d:\n%s", n, d)
	}
	if !strings.Contains(d, "@@ -1,5 +1,5 @@\n") || !strings.Contains(d, "@@ -15,6 +15,6 @@\n") {
		t.Fatalf("hunk headers:\n%s", d)
	}
	if d := Unified("a", "b", "x\ny\n", "x\ny"); !strings.Contains(d, "newline at end of file differs") {
		t.Fatalf("trailing-newline-only diff:\n%s", d)
	}
	if Unified("a", "b", "same\n", "same\n") != "" {
		t.Fatal("equal inputs produced a diff")
	}
}
