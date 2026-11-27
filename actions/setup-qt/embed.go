// Package setupqt embeds this repo's setup-qt GitHub Action, so that
// qt ci setup writes byte-for-byte the file the repo itself uses.
package setupqt

import _ "embed"

// ActionYML is actions/setup-qt/action.yml.
//
//go:embed action.yml
var ActionYML []byte
