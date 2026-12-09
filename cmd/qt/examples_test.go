package main

import (
	"strings"
	"testing"
)

// applyExamples panics on a key that names no command, so building the tree
// is the whole check.
func TestExamplesNameRealCommands(t *testing.T) {
	root := newRoot()
	for path := range examples {
		c, _, err := root.Find(strings.Fields(path))
		if err != nil || c.CommandPath() != "qt "+path {
			t.Errorf("no command %q", path)
		}
	}
}
