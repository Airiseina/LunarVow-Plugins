package main

import (
	"github.com/Airiseina/local-plugins/daily-briefing/internal/briefing"
	"gopkg.in/yaml.v3"
	"os"
	"testing"
)

func TestManifestVersionMatchesPluginDeclaration(t *testing.T) {
	raw, e := os.ReadFile("plugin.yaml")
	if e != nil {
		t.Fatal(e)
	}
	var d struct {
		ID      string `yaml:"plugin_id"`
		Version string `yaml:"version"`
	}
	if e = yaml.Unmarshal(raw, &d); e != nil {
		t.Fatal(e)
	}
	m := briefing.Manifest("daily-briefing", briefing.Defaults(false), false)
	if d.ID != m.PluginID || d.Version != m.Version {
		t.Fatal("store and runtime identity/version differ", d, m.Version)
	}
}
