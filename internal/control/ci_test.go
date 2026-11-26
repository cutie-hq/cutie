package control

import "testing"

func TestMatchGlob(t *testing.T) {
	for _, c := range []struct {
		pattern, s string
		want       bool
	}{
		{"project_path:acme/app:ref_type:branch:ref:main", "project_path:acme/app:ref_type:branch:ref:main", true},
		{"project_path:acme/app:ref_type:branch:ref:main", "project_path:acme/app:ref_type:branch:ref:main2", false},
		{"project_path:acme/*:ref_type:branch:ref:main", "project_path:acme/app:ref_type:branch:ref:main", true},
		{"project_path:acme/*:ref_type:branch:ref:main", "project_path:acme/app:ref_type:branch:ref:feature", false},
		{"repo:owner/repo:*", "repo:owner/repo:ref:refs/heads/main", true},
		{"repo:owner/repo:*", "repo:owner/repo-evil:ref:refs/heads/main", false},
		{"a*b*c", "aXbYc", true},
		{"a*b*c", "aXbY", false},
		{"*main", "refs/heads/main", true},
		{"", "", true},
		{"", "x", false},
	} {
		if got := MatchGlob(c.pattern, c.s); got != c.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", c.pattern, c.s, got, c.want)
		}
	}
}
