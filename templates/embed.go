// Package templates embeds this repo's GitLab CI/CD component, so that
// qt ci setup writes byte-for-byte the file the repo itself uses.
package templates

import _ "embed"

// QtYML is templates/qt.yml.
//
//go:embed qt.yml
var QtYML []byte
