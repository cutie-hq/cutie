package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// globalConfig is the user's cutie config (os.UserConfigDir()/cutie/config.json,
// ~/.config/cutie on Linux): server logins and repo → project mappings. It is
// shaped for several logins (keyed by name, one default) and for repo
// entries that name a login, but qt uses one login today.
type globalConfig struct {
	Version      int                  `json:"version"`
	DefaultLogin string               `json:"default_login,omitempty"`
	Logins       map[string]*login    `json:"logins,omitempty"`
	Repos        map[string]*repoConf `json:"repos,omitempty"`
}

// login is a hosted server and the token qt uses there.
type login struct {
	URL   string `json:"url"`
	Token string `json:"token"`
	// Project is the default project (a prefix) for repos with no mapping.
	Project string `json:"project,omitempty"`
}

// repoConf is what qt knows about one repo, keyed by repoIdentity.
type repoConf struct {
	Project string `json:"project,omitempty"`
}

const configVersion = 2

// defaultLoginName names the one login qt keeps today.
const defaultLoginName = "default"

// userConfigDir is where cutie/config.json goes (a var: tests move it).
var userConfigDir = os.UserConfigDir

func configPath() (string, error) {
	dir, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "cutie", "config.json"), nil
}

// loadGlobal reads the config; a missing file is an empty config. The
// original {url, token} file becomes the default login and is rewritten in
// the new shape.
func loadGlobal() (*globalConfig, error) {
	path, err := configPath()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &globalConfig{Version: configVersion}, nil
	}
	if err != nil {
		return nil, err
	}
	var raw struct {
		globalConfig
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c := &raw.globalConfig
	if c.Version == 0 {
		c.Version = configVersion
		if raw.URL != "" || raw.Token != "" {
			c.setLogin(&login{URL: raw.URL, Token: raw.Token})
		}
		if err := saveGlobal(c); err != nil {
			return nil, fmt.Errorf("migrating %s: %w", path, err)
		}
	}
	if c.Version > configVersion {
		return nil, fmt.Errorf("%s is config version %d, newer than this qt (%d): upgrade qt", path, c.Version, configVersion)
	}
	return c, nil
}

// saveGlobal writes the config atomically, readable only by the user (it
// holds tokens).
func saveGlobal(c *globalConfig) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	c.Version = configVersion
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".config-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// login returns the default login, or nil.
func (c *globalConfig) login() *login {
	name := c.DefaultLogin
	if name == "" {
		name = defaultLoginName
	}
	if l := c.Logins[name]; l != nil && l.URL != "" && l.Token != "" {
		return l
	}
	return nil
}

func (c *globalConfig) setLogin(l *login) {
	if c.Logins == nil {
		c.Logins = map[string]*login{}
	}
	c.Logins[defaultLoginName] = l
	c.DefaultLogin = defaultLoginName
}

// repoProject is the project mapped to a repo identity, or "".
func (c *globalConfig) repoProject(id string) string {
	if r := c.Repos[id]; r != nil {
		return r.Project
	}
	return ""
}
