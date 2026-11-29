package control

import (
	"errors"
	"testing"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

func TestCheckSubject(t *testing.T) {
	for _, c := range []struct {
		subject string
		claims  map[string]string
		ok      bool
	}{
		// A literal namespace ending at a literal /; the rest may be a glob.
		{"project_path:mygroup/*:ref_type:branch:ref:main", nil, true},
		{"project_path:a/b/c:ref_type:branch:ref:*", nil, true},
		{"project_path:a/b/*", nil, true},
		{"project_path:group/project:ref_type:branch:ref:release-*", nil, true},
		{"repo:myorg/*:ref:refs/heads/main", nil, true},
		{"repo:owner/repo:ref:refs/heads/*", nil, true},
		// A wildcard (or missing) namespace trusts strangers.
		{"project_path:*:ref_type:branch:ref:main", nil, false},
		{"project_path:*quick-ticket*", nil, false},
		{"project_path:mygroup*:ref_type:branch:ref:main", nil, false},
		{"project_path:mygroup*/app:ref_type:branch:ref:main", nil, false},
		{"project_path:/app:ref_type:branch:ref:main", nil, false},
		{"repo:*/myrepo:*", nil, false},
		{"repo:my*/repo:ref:refs/heads/main", nil, false},
		// Unknown shapes are refused.
		{"main", nil, false},
		{"*:ref:refs/heads/main", nil, false},
		// A literal pin claim stands in; one with * (or empty) doesn't.
		{"project_path:*:ref_type:branch:ref:main", map[string]string{"namespace_path": "mygroup"}, true},
		{"project_path:*:ref_type:branch:ref:main", map[string]string{"project_path": "mygroup/app"}, true},
		{"repo:*/myrepo:*", map[string]string{"repository_owner": "myorg"}, true},
		{"repo:*/myrepo:*", map[string]string{"repository": "myorg/myrepo"}, true},
		{"main", map[string]string{"namespace_path": "mygroup"}, true},
		{"project_path:*:ref_type:branch:ref:main", map[string]string{"namespace_path": "mygroup*"}, false},
		{"project_path:*:ref_type:branch:ref:main", map[string]string{"project_path": "*/app"}, false},
		{"repo:*/myrepo:*", map[string]string{"repository_owner": ""}, false},
		{"repo:*/myrepo:*", map[string]string{"ref_protected": "true"}, false},
	} {
		err := CheckSubject(c.subject, c.claims)
		if (err == nil) != c.ok {
			t.Errorf("CheckSubject(%q, %v) = %v, want ok=%v", c.subject, c.claims, err, c.ok)
			continue
		}
		var me *model.Error
		if err != nil && (!errors.As(err, &me) || me.Code != model.CodeInvalid || me.Hint == "") {
			t.Errorf("CheckSubject(%q): want invalid with a hint, got %#v", c.subject, err)
		}
	}
}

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
