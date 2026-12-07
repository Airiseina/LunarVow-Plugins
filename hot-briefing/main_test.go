package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	external "github.com/Airiseina/LunarVow/sdk/external"
	"github.com/Airiseina/local-plugins/briefing"
	"gopkg.in/yaml.v3"
)

func TestIndependentPluginManifestAndCommandReplay(t *testing.T) {
	hot := true
	c := briefing.Defaults(hot)
	m := briefing.Manifest("hot-briefing", c, hot)
	if len(m.Capabilities) != 2 || m.Capabilities[0] != external.CapPushForward || m.Capabilities[1] != external.CapPullRead {
		t.Fatal(m)
	}
	count := 0
	r := external.Runner{Manifest: m, StateFile: filepath.Join(t.TempDir(), "commands.json"), HandleCommand: func(context.Context, external.Command) (string, error) { count++; return "accepted", nil }}
	for range 2 {
		w := httptest.NewRecorder()
		r.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/actions/run_now", strings.NewReader(`{"command_id":1}`)))
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) {
			t.Fatal(w.Code)
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
}

func TestStandaloneEmbeddedDefaultSections(t *testing.T) {
	t.Chdir(t.TempDir())
	p, err := briefing.ReadPoolWithDefault(briefing.DefaultSectionsPath, false, defaultSections)
	if err != nil || len(p.Sections) != 6 || p.Sections[0].Name != "要闻" {
		t.Fatal("single binary is missing default source pool", err)
	}
}

func TestManifestVersionMatchesPluginDeclaration(t *testing.T) {
	raw, err := os.ReadFile("plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var declaration struct {
		ID      string `yaml:"plugin_id"`
		Version string `yaml:"version"`
	}
	if err := yaml.Unmarshal(raw, &declaration); err != nil {
		t.Fatal(err)
	}
	if declaration.Version == "" {
		t.Fatal("plugin.yaml has no version")
	}
	manifest := briefing.Manifest(declaration.ID, briefing.Defaults(true), true)
	if manifest.Version != declaration.Version {
		t.Fatalf("Manifest version %q differs from plugin.yaml version %q", manifest.Version, declaration.Version)
	}
}
