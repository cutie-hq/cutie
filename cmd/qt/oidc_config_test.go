package main

import "testing"

func TestOIDCConfig(t *testing.T) {
	if c, err := oidcConfig("", "", "", ""); c != nil || err != nil {
		t.Fatalf("none: %+v %v", c, err)
	}
	for _, partial := range [][3]string{
		{"https://idp.example", "", ""},
		{"https://idp.example", "id", ""}, // the secret is env-only
		{"", "id", "secret"},
	} {
		if _, err := oidcConfig(partial[0], partial[1], partial[2], ""); err == nil {
			t.Fatalf("partial config %q accepted", partial)
		}
	}
	if _, err := oidcConfig("idp.example", "id", "secret", ""); err == nil {
		t.Fatal("issuer without a scheme accepted")
	}
	c, err := oidcConfig("https://idp.example", "id", "secret", "GitLab")
	if err != nil || c.Issuer != "https://idp.example" || c.ClientSecret != "secret" || c.Name != "GitLab" {
		t.Fatalf("full: %+v %v", c, err)
	}
}
