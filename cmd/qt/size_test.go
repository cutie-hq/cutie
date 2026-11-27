package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestNoTemplatePackages keeps text/template and html/template out of qt.
// Executing a template calls methods by name through reflection, which
// stops the linker dropping unused methods anywhere in the binary: about
// 8 MB (+38%) of a stripped qt when T-135 first used one. Generated text
// uses internal/cisetup's strings.Replacer renderer instead.
//
// cobra imports text/template but executes it only for a template set
// with Set{Usage,Help,Version}Template, so while qt sets none the linker
// keeps nothing of it but the package's init. (The linked symbols can't
// be checked directly: go test strips its binaries.)
func TestNoTemplatePackages(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-tags=sqlite_fts5", "-f", `{{.ImportPath}} {{join .Imports " "}}`, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for line := range strings.Lines(string(out)) {
		pkg, imports, _ := strings.Cut(strings.TrimSpace(line), " ")
		for _, imp := range strings.Fields(imports) {
			if (imp == "text/template" || imp == "html/template") && pkg != "github.com/spf13/cobra" {
				t.Errorf("%s imports %s, which costs qt ~8 MB: use internal/cisetup's renderer", pkg, imp)
			}
		}
	}
	files, _ := filepath.Glob("*.go")
	setTemplate := regexp.MustCompile(`\.Set(Usage|Help|Version)Template\(`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		if b, _ := os.ReadFile(f); setTemplate.Match(b) {
			t.Errorf("%s sets a cobra template, which links text/template's execution (~8 MB): write a usage or help func instead", f)
		}
	}
}
