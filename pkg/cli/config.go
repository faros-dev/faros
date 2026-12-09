package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Config is the CLI's on-disk state: one entry per server it has logged in to.
type Config struct {
	CurrentContext string              `yaml:"current-context"`
	Contexts       map[string]*Context `yaml:"contexts"`
}

// Context is a server, the token for it and the org commands default to.
type Context struct {
	Server string `yaml:"server"`
	// Token is stored in this file, which is written with mode 0600.
	Token string `yaml:"token,omitempty"`
	Org   string `yaml:"org,omitempty"`
	// Setup is what `faros setup` was last run with on this machine, so a
	// run without flags repeats it.
	Setup *Setup `yaml:"setup,omitempty"`
}

// Setup is the choices `faros setup` remembers between runs. Flags given on
// a later run replace the stored ones; the model key is not kept here, since
// the server holds it as the organization's default credential.
type Setup struct {
	// Runner is this machine's runner, or noRunner when the machine is not
	// one.
	Runner string `yaml:"runner,omitempty"`
	// Mode is setupService or setupForeground.
	Mode string `yaml:"mode,omitempty"`
	// StateDir is where the runner keeps its registration; empty for the
	// default.
	StateDir string `yaml:"state-dir,omitempty"`
	// Repos are the repositories reviews are turned on for, or AllRepos
	// for every one the app is given.
	Repos    []string `yaml:"repos,omitempty"`
	AllRepos bool     `yaml:"all-repos,omitempty"`
}

const (
	noRunner        = "none"
	setupService    = "service"
	setupForeground = "foreground"
)

func configPath() string {
	if p := os.Getenv("FAROS_CONFIG"); p != "" {
		return p
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return filepath.Join(".faros", "config.yaml")
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "faros", "config.yaml")
}

func loadConfig() (*Config, error) {
	cfg := &Config{Contexts: map[string]*Context{}}
	data, err := os.ReadFile(configPath())
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", configPath(), err)
	}
	if cfg.Contexts == nil {
		cfg.Contexts = map[string]*Context{}
	}
	return cfg, nil
}

func (c *Config) save() error {
	path := configPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// current returns the active context, or nil if there is none.
func (c *Config) current() *Context {
	return c.Contexts[c.CurrentContext]
}
