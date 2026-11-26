package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

func update(t *testing.T, tn *Tenant, id string, in UpdateInput) (*WriteResult, error) {
	t.Helper()
	return do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Update(n(id), &in) })
}

func TestURLLinks(t *testing.T) {
	tn, _, _ := newTenant(t)
	x := create(t, tn, CreateInput{Title: "x"})
	const mr = "https://git.example.com/g/r/-/merge_requests/12"
	a := create(t, tn, CreateInput{Title: "a", Links: []LinkView{
		{Type: "relates", Target: x}, {Type: "MR", URL: mr}, {Type: "mr", URL: mr}, {Type: "relates", Target: x},
	}})
	want := []model.Link{{Type: "relates", Target: n(x)}, {Type: "mr", URL: mr}}
	if got := get(t, tn, a).Links; !slices.Equal(got, want) {
		t.Fatalf("create: duplicates not collapsed: %+v", got)
	}
	if v := view(t, tn, a, FLinks); len(v.Links) != 2 || v.Links[1] != (LinkView{Type: "mr", URL: mr}) || v.Links[0].Target != x {
		t.Fatalf("view: %+v", v.Links)
	}

	// add_links: one call, an existing link is a no-op (no version bump).
	r := must(update(t, tn, a, UpdateInput{AddLinks: []LinkView{{Type: "mr", URL: mr}}}))
	if r.Version != 1 {
		t.Fatalf("re-adding a link bumped the version: %+v", r)
	}
	const mr2 = "http://git.example.com/g/r/-/merge_requests/13"
	must(update(t, tn, a, UpdateInput{AddLinks: []LinkView{{Type: "mr", URL: mr2}}, RemoveLinks: []LinkView{{Type: "relates", Target: x}}}))
	want = []model.Link{{Type: "mr", URL: mr}, {Type: "mr", URL: mr2}}
	if got := get(t, tn, a).Links; !slices.Equal(got, want) {
		t.Fatalf("add/remove: %+v", got)
	}
	// links replaces, then add/remove apply.
	must(update(t, tn, a, UpdateInput{Links: &[]LinkView{{Type: "mr", URL: mr2}}, AddLinks: []LinkView{{Type: "relates", Target: x}}}))
	want = []model.Link{{Type: "mr", URL: mr2}, {Type: "relates", Target: n(x)}}
	if got := get(t, tn, a).Links; !slices.Equal(got, want) {
		t.Fatalf("replace+add: %+v", got)
	}

	for name, l := range map[string]LinkView{
		"both":     {Type: "mr", Target: x, URL: mr},
		"neither":  {Type: "mr"},
		"ftp":      {Type: "mr", URL: "ftp://example.com/x"},
		"js":       {Type: "mr", URL: "javascript:alert(1)"},
		"relative": {Type: "mr", URL: "/g/r/-/merge_requests/1"},
		"no host":  {Type: "mr", URL: "https:///x"},
		"too long": {Type: "mr", URL: "https://example.com/" + strings.Repeat("a", MaxURL)},
		"no type":  {URL: mr},
	} {
		if _, err := update(t, tn, a, UpdateInput{AddLinks: []LinkView{l}}); code(err) != model.CodeInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	many := make([]LinkView, MaxLinks+1)
	for i := range many {
		many[i] = LinkView{Type: "mr", URL: mr + "?" + strings.Repeat("x", i)}
	}
	if _, err := update(t, tn, a, UpdateInput{Links: &many}); code(err) != model.CodeInvalid {
		t.Fatalf("too many links: %v", err)
	}
}

func TestDeleteKeepsURLLinks(t *testing.T) {
	tn, _, _ := newTenant(t)
	x := create(t, tn, CreateInput{Title: "x"})
	const mr = "https://git.example.com/g/r/-/merge_requests/1"
	linker := create(t, tn, CreateInput{Title: "linker", Links: []LinkView{{Type: "relates", Target: x}, {Type: "mr", URL: mr}}})
	must(del(t, tn, admin, x, ver(1)))
	if got := get(t, tn, linker).Links; !slices.Equal(got, []model.Link{{Type: "mr", URL: mr}}) {
		t.Fatalf("links after delete: %+v", got)
	}
}
