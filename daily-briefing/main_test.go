package main

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/Airiseina/local-plugins/daily-briefing/internal/briefing"
	"gopkg.in/yaml.v3"
)

func TestManifestVersionMatchesPluginDeclaration(t *testing.T) {
	raw, e := os.ReadFile("plugin.yaml")
	if e != nil {
		t.Fatal(e)
	}
	type metadata struct {
		ID                string   `yaml:"plugin_id" json:"plugin_id"`
		Version           string   `yaml:"version" json:"version"`
		Description       string   `yaml:"description" json:"description"`
		MinProtocol       string   `yaml:"min_protocol" json:"min_protocol"`
		Capabilities      []string `yaml:"capabilities" json:"capabilities"`
		RecommendedGrants []string `yaml:"recommended_grants" json:"recommended_grants"`
	}
	var d metadata
	if e = yaml.Unmarshal(raw, &d); e != nil {
		t.Fatal(e)
	}
	m := briefing.Manifest("daily-briefing", briefing.Defaults(false), false)
	if d.ID != m.PluginID || d.Version != m.Version {
		t.Fatal("store and runtime identity/version differ", d, m.Version)
	}
	if d.Version != "3.3.1" || d.MinProtocol != "2.4" || d.Description != m.Description || !slices.Equal(d.Capabilities, m.Capabilities) || !slices.Equal(d.RecommendedGrants, []string{"llm_digest", "push_forward"}) {
		t.Fatal("store and runtime protocol metadata differ")
	}
	indexRaw, err := os.ReadFile("../plugins.json")
	if err != nil {
		t.Fatal(err)
	}
	var index struct {
		Plugins map[string]json.RawMessage `json:"plugins"`
	}
	if err = json.Unmarshal(indexRaw, &index); err != nil {
		t.Fatal(err)
	}
	var entry metadata
	if err = json.Unmarshal(index.Plugins[d.ID], &entry); err != nil {
		t.Fatal(err)
	}
	if d.ID != entry.ID || d.Version != entry.Version || d.Description != entry.Description || d.MinProtocol != entry.MinProtocol || !slices.Equal(d.Capabilities, entry.Capabilities) || !slices.Equal(d.RecommendedGrants, entry.RecommendedGrants) {
		t.Fatal("plugins.json and plugin.yaml metadata differ")
	}
}
