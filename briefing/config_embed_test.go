package briefing

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultPoolFallbackPolicy(t *testing.T) {
	t.Chdir(t.TempDir())
	embedded := []byte("sections:\n- name: Embedded\n  max_items: 3\n")
	p, err := ReadPoolWithDefault(DefaultSectionsPath, false, embedded)
	if err != nil || len(p.Sections) != 1 || p.Sections[0].Name != "Embedded" {
		t.Fatalf("missing implicit default did not fall back: %v", err)
	}
	for _, path := range []string{DefaultSectionsPath, "custom.yaml"} {
		if _, err := ReadPoolWithDefault(path, true, embedded); err == nil {
			t.Fatalf("explicit missing path accepted: %s", path)
		}
	}
	if _, err := ReadPoolWithDefault("custom.yaml", false, embedded); err == nil {
		t.Fatal("non-default path fell back")
	}
	if _, err := ReadPoolWithDefault(DefaultSectionsPath, false, nil); err == nil {
		t.Fatal("Main without embedded defaults changed behavior")
	}
	if err := os.MkdirAll(filepath.Dir(DefaultSectionsPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(DefaultSectionsPath, []byte("sections:\n- name: External\n  max_items: 2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err = ReadPoolWithDefault(DefaultSectionsPath, false, embedded)
	if err != nil || p.Sections[0].Name != "External" {
		t.Fatal("external file lost priority", err)
	}
	if err := os.WriteFile(DefaultSectionsPath, []byte("sections: ["), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPoolWithDefault(DefaultSectionsPath, false, embedded); err == nil {
		t.Fatal("invalid external YAML was hidden")
	}
	if err := os.Remove(DefaultSectionsPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(DefaultSectionsPath, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPoolWithDefault(DefaultSectionsPath, false, embedded); err == nil {
		t.Fatal("read error was hidden")
	}
}

func TestEmbeddedPoolEnvironmentExpansionAndValidation(t *testing.T) {
	t.Setenv("EMBED_TEST_FEED", "https://example.test/rss")
	p, err := ParsePool([]byte("sections:\n- name: Test\n  max_items: 3\n  sources:\n  - {kind: rss, url: '${EMBED_TEST_FEED}'}\n"))
	if err != nil || p.Sections[0].Sources[0].URL != "https://example.test/rss" {
		t.Fatal(p, err)
	}
	for _, data := range []string{"sections: [", "sections:\n- name: Test\n  max_items: 99\n", "settings: {max_candidates: 1000}"} {
		if _, err := ParsePool([]byte(data)); err == nil {
			t.Fatal("invalid embedded config accepted")
		}
	}
}
