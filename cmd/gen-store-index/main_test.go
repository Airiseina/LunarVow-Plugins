package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func fixture(id, subdir string) Descriptor {
	return Descriptor{SchemaVersion: 1, Subdir: subdir, Plugin: Plugin{
		PluginID: id, Name: "公开简报", Author: "Airiseina", Version: "2.2.0", Description: "公开素材",
		Tags: []string{"news"}, RepoURL: repository, MinProtocol: "2.2", Runtime: "managed_binary", DefaultMode: "http",
		Capabilities: []string{"pull_read", "push_forward"}, RecommendedGrants: []string{"pull_read"},
		Resources: Resources{MemoryMB: 64}, Entrypoint: Entrypoint{Binary: id, Args: []string{"--data-dir", "{data_dir}"}, Env: map[string]string{"PLUGIN_MODE": "http", "PLUGIN_AUTO_SCHEDULE": "false"}},
	}}
}
func encode(t *testing.T, d Descriptor) []byte {
	t.Helper()
	b, err := yaml.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func put(t *testing.T, file string, raw []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
}
func testGenerator() generator {
	return generator{client: &http.Client{Timeout: time.Second}, apiBase: "https://api.github.com"}
}
func testOptions(root string) options {
	return options{Root: root, Repo: repository, Now: time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)}
}
func TestDescriptorSchemaAndUnsafePaths(t *testing.T) {
	for _, bad := range []string{"../plugin", "bin/../../plugin", "/usr/bin/plugin", `C:\bin\plugin`, `C:plugin`, `\\server\share\plugin`, `bin\plugin`, "a..b", "./plugin", "bin//plugin", "bin/", ".", ""} {
		t.Run("path-"+strings.ReplaceAll(bad, "/", "_"), func(t *testing.T) {
			d := fixture("plugin", "plugin")
			d.Entrypoint.Binary = bad
			if _, err := parseDescriptor(encode(t, d)); err == nil {
				t.Fatalf("unsafe path accepted: %q", bad)
			}
		})
	}
	cases := []struct {
		name string
		edit func(*Descriptor)
	}{
		{"schema", func(d *Descriptor) { d.SchemaVersion = 2 }},
		{"id-upper", func(d *Descriptor) { d.PluginID = "Bad" }},
		{"id-slash", func(d *Descriptor) { d.PluginID = "a/b" }},
		{"id-length", func(d *Descriptor) { d.PluginID = strings.Repeat("a", 65) }},
		{"runtime", func(d *Descriptor) { d.Runtime = "shell" }},
		{"version", func(d *Descriptor) { d.Version = "../../v1" }},
		{"mode", func(d *Descriptor) { d.DefaultMode = "exec" }},
		{"subdir", func(d *Descriptor) { d.Subdir = "../plugin" }},
		{"grants", func(d *Descriptor) { d.RecommendedGrants = []string{"admin"} }},
		{"secret-url", func(d *Descriptor) { d.RepoURL = "https://user:secret@github.com/a/b" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := fixture("plugin", "plugin")
			c.edit(&d)
			if _, err := parseDescriptor(encode(t, d)); err == nil {
				t.Fatal("invalid declaration accepted")
			}
		})
	}
	for _, runtime := range []string{"managed_binary", "docker_compose", "local_pull"} {
		d := fixture("valid.id_1-x", "plugin")
		d.Runtime = runtime
		d.Entrypoint.Binary = "bin/plugin"
		if _, err := parseDescriptor(encode(t, d)); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range [][]byte{[]byte("schema_version: ["), append(encode(t, fixture("plugin", "plugin")), []byte("typo: true\n")...), append(encode(t, fixture("plugin", "plugin")), []byte("---\nschema_version: 1\n")...)} {
		if _, err := parseDescriptor(b); err == nil {
			t.Fatal("malformed YAML accepted")
		}
	}
}
func TestGenerateInitialIndexAndAtomicOutput(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"hot-briefing", "cloud-briefing"} {
		put(t, filepath.Join(root, id, "plugin.yaml"), encode(t, fixture(id, id)))
	}
	put(t, filepath.Join(root, "plugins.list"), []byte("# no external repositories\n\n  # comment\n"))
	index, err := testGenerator().generate(t.Context(), testOptions(root))
	if err != nil || len(index.Plugins) != 2 {
		t.Fatal(index, err)
	}
	if index.Meta.UpdatedAt != "2026-12-07T08:00:00Z" || index.Meta.SchemaVersion != 1 {
		t.Fatal(index.Meta)
	}
	file := filepath.Join(root, "plugins.json")
	if err := writeIndex(file, index); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"$meta"`, `"artifacts": {}`, `"requires_external_services": []`, `"PLUGIN_AUTO_SCHEDULE": "false"`} {
		if !bytes.Contains(b, []byte(field)) {
			t.Fatalf("missing %s", field)
		}
	}
	if bytes.Contains(b, []byte(`"subdir"`)) {
		t.Fatal("declaration-only field leaked into index")
	}
	if err := writeIndex(file, index); err != nil {
		t.Fatal("could not replace existing index", err)
	}
	leftovers, _ := filepath.Glob(filepath.Join(root, ".plugins-index-*"))
	if len(leftovers) != 0 {
		t.Fatal("temporary files leaked")
	}
}
func TestArtifactsHashSizeAndDownloadURL(t *testing.T) {
	root := t.TempDir()
	d := fixture("plugin", "plugin")
	put(t, filepath.Join(root, "plugin", "plugin.yaml"), encode(t, d))
	payload := []byte("actual archive bytes\x00with binary data")
	for _, arch := range []string{"amd64", "arm64"} {
		put(t, filepath.Join(root, "dist", "plugin_2.2.0_linux_"+arch+".tar.gz"), payload)
	}
	put(t, filepath.Join(root, "dist", "plugin_1.0.0_linux_amd64.tar.gz"), []byte("old version"))
	put(t, filepath.Join(root, "dist", "unrelated_2.2.0_linux_amd64.tar.gz"), []byte("other plugin"))
	opts := testOptions(root)
	opts.Dist = "dist"
	opts.BaseURL = repository + "/releases/download/v2.2.0?mirror=test"
	index, err := testGenerator().generate(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	assets := index.Plugins["plugin"].Artifacts
	if len(assets) != 2 {
		t.Fatal(assets)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(payload))
	for _, arch := range []string{"amd64", "arm64"} {
		got := assets["linux/"+arch]
		if got.SHA256 != sum || len(got.SHA256) != 64 || got.Size != int64(len(payload)) {
			t.Fatal(got)
		}
		if got.URL != repository+"/releases/download/v2.2.0/plugin_2.2.0_linux_"+arch+".tar.gz?mirror=test" {
			t.Fatal(got.URL)
		}
	}
	opts.BaseURL = ""
	if _, err := testGenerator().generate(t.Context(), opts); err == nil {
		t.Fatal("invented download base")
	}
	opts.BaseURL = repository
	put(t, filepath.Join(root, "dist", "plugin_2.2.0_bad_target_extra.tar.gz"), nil)
	if _, err := testGenerator().generate(t.Context(), opts); err == nil {
		t.Fatal("invalid target accepted")
	}
}
func TestDuplicateIDAndSubdirectoryConflict(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "one", "plugin.yaml"), encode(t, fixture("same-id", "one")))
	put(t, filepath.Join(root, "two", "plugin.yaml"), encode(t, fixture("same-id", "two")))
	if _, err := testGenerator().generate(t.Context(), testOptions(root)); err == nil || !strings.Contains(err.Error(), "重复 plugin_id") {
		t.Fatal(err)
	}
	put(t, filepath.Join(root, "two", "plugin.yaml"), encode(t, fixture("second", "wrong-folder")))
	if _, err := testGenerator().generate(t.Context(), testOptions(root)); err == nil {
		t.Fatal("subdir mismatch accepted")
	}
}
func TestPluginsListRemoteMetadata(t *testing.T) {
	d := fixture("remote-plugin", "plugins/remote")
	d.RepoURL = "https://github.com/example/collection"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/example/collection/releases/latest" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Path != "/repos/example/collection/contents/plugins/remote/plugin.yaml" || r.URL.Query().Get("ref") != "sdk/v1" || r.Header.Get("Accept") != "application/vnd.github.raw+json" {
			t.Error("incorrect GitHub request")
		}
		w.Write(encode(t, d))
	}))
	defer server.Close()
	root := t.TempDir()
	put(t, filepath.Join(root, "plugins.list"), []byte("# external\nhttps://github.com/example/collection.git sdk/v1 plugins/remote\n"))
	g := generator{client: server.Client(), apiBase: server.URL}
	index, err := g.generate(t.Context(), testOptions(root))
	if err != nil || len(index.Plugins) != 1 || index.Plugins["remote-plugin"].RepoURL != d.RepoURL {
		t.Fatal(index, err)
	}
	put(t, filepath.Join(root, "local", "plugin.yaml"), encode(t, fixture("remote-plugin", "local")))
	if _, err := g.generate(t.Context(), testOptions(root)); err == nil || !strings.Contains(err.Error(), "重复 plugin_id") {
		t.Fatal(err)
	}
}
func TestExternalSourceValidationAndHTTPFailures(t *testing.T) {
	for _, line := range []string{"http://github.com/a/b", "https://evil.test/a/b", "https://user:secret@github.com/a/b", "https://github.com/a/b?token=secret", "https://github.com/a/b/tree/main", "https://github.com/a/b - ../outside", "https://github.com/a/b main sub extra"} {
		if _, err := parseSource(line); err == nil {
			t.Fatalf("unsafe source accepted: %s", line)
		}
	}
	source, err := parseSource("https://github.com/a/b - subdir")
	if err != nil || source.Ref != "" || source.Subdir != "subdir" {
		t.Fatal(source, err)
	}
	for _, status := range []int{http.StatusNotFound, http.StatusForbidden} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			w.Write([]byte("secret response"))
		}))
		g := generator{client: server.Client(), apiBase: server.URL}
		_, err := g.fetchDescriptor(t.Context(), source)
		server.Close()
		if err == nil || strings.Contains(err.Error(), "secret response") {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(bytes.Repeat([]byte("x"), maxManifestSize+1)) }))
	defer server.Close()
	if _, err := (generator{client: server.Client(), apiBase: server.URL}).fetchDescriptor(t.Context(), source); err == nil {
		t.Fatal("unbounded external manifest")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (generator{client: server.Client(), apiBase: server.URL}).fetchDescriptor(ctx, source); err == nil {
		t.Fatal("cancellation ignored")
	}
}
func TestReadManifestAndArtifactsRejectNonRegularFiles(t *testing.T) {
	dir := t.TempDir()
	if _, err := readManifest(dir); err == nil {
		t.Fatal("directory declaration accepted")
	}
	if _, _, err := hashArtifact(dir); err == nil {
		t.Fatal("directory artifact accepted")
	}
	large := filepath.Join(dir, "large.yaml")
	put(t, large, bytes.Repeat([]byte("x"), maxManifestSize+1))
	if _, err := readManifest(large); err == nil {
		t.Fatal("large manifest accepted")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(large, link); err == nil {
		if _, err := readManifest(link); err == nil {
			t.Fatal("symlink manifest accepted")
		}
		if _, _, err := hashArtifact(link); err == nil {
			t.Fatal("symlink artifact accepted")
		}
	}
}
func TestCLIFlagsAndOutput(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "plugin", "plugin.yaml"), encode(t, fixture("plugin", "plugin")))
	var log bytes.Buffer
	if code := run([]string{"--root", root, "--out", "nested/plugins.json", "--repo", repository}, &log); code != 0 {
		t.Fatal(code, log.String())
	}
	if _, err := os.Stat(filepath.Join(root, "nested", "plugins.json")); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"--unknown"}, &log); code != 2 {
		t.Fatal(code)
	}
	if code := run([]string{"extra"}, &log); code != 2 {
		t.Fatal(code)
	}
	put(t, filepath.Join(root, "plugin", "plugin.yaml"), []byte("schema_version: 9"))
	if code := run([]string{"--root", root}, &log); code != 1 {
		t.Fatal(code)
	}
}

func TestPluginsListReleaseArtifactsDigestAndChecksumChain(t *testing.T) {
	d := fixture("remote-plugin", "plugins/remote")
	d.RepoURL = "https://github.com/example/collection"
	amd64 := "remote-plugin_2.2.0_linux_amd64.tar.gz"
	arm64 := "remote-plugin_2.2.0_linux_arm64.tar.gz"
	amdSum := fmt.Sprintf("%x", sha256.Sum256([]byte("amd64 archive")))
	armSum := fmt.Sprintf("%x", sha256.Sum256([]byte("arm64 archive")))
	var checksumRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/repos/example/collection/contents/plugins/remote/plugin.yaml":
			if r.URL.Query().Get("ref") != "v2.2.0" {
				t.Error("declaration ref lost")
			}
			w.Write(encode(t, d))
		case "/repos/example/collection/releases/latest":
			if r.Header.Get("Accept") != "application/vnd.github+json" {
				t.Error("incorrect Release Accept header")
			}
			json.NewEncoder(w).Encode(release{Assets: []releaseAsset{
				{Name: amd64, URL: base + "/download/" + amd64, Digest: "sha256:" + strings.ToUpper(amdSum), Size: 120},
				{Name: amd64 + ".sha256", URL: base + "/do-not-fetch", Size: 120},
				{Name: arm64, URL: base + "/download/" + arm64, Size: 130},
				{Name: arm64 + ".sha256", URL: base + "/download/" + arm64 + ".sha256", Size: 120},
				{Name: "remote-plugin_1.0.0_linux_amd64.tar.gz", URL: "invalid", Size: 999},
				{Name: "other-plugin_2.2.0_linux_amd64.tar.gz", URL: "invalid", Size: 999},
			}})
		case "/download/" + arm64 + ".sha256":
			checksumRequests.Add(1)
			fmt.Fprintf(w, "%s  %s\r\n", armSum, arm64)
		default:
			t.Error("unexpected download (archives and digest-backed sidecars must not be fetched)", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	root := t.TempDir()
	put(t, filepath.Join(root, "plugins.list"), []byte("https://github.com/example/collection v2.2.0 plugins/remote\n"))
	// Even when a same-named local file exists, external entries must use their own Release.
	put(t, filepath.Join(root, "dist", amd64), []byte("wrong local archive"))
	opts := testOptions(root)
	opts.Dist = "dist"
	opts.BaseURL = repository + "/releases/download/local-tag"
	index, err := (generator{client: server.Client(), apiBase: server.URL}).generate(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	assets := index.Plugins[d.PluginID].Artifacts
	if len(assets) != 2 || checksumRequests.Load() != 1 {
		t.Fatal(assets, checksumRequests.Load())
	}
	for _, test := range []struct {
		target, name, sum string
		size              int64
	}{
		{"linux/amd64", amd64, amdSum, 120}, {"linux/arm64", arm64, armSum, 130},
	} {
		asset := assets[test.target]
		if asset.URL != server.URL+"/download/"+test.name || asset.SHA256 != test.sum || asset.Size != test.size {
			t.Fatal(asset)
		}
	}
	file := filepath.Join(root, "plugins.json")
	if err := writeIndex(file, index); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(file)
	if err != nil || !bytes.Contains(raw, []byte(`"linux/arm64"`)) {
		t.Fatal(err)
	}
}

func TestReleaseArtifactsSkipUnpublishedAndOtherVersions(t *testing.T) {
	d := fixture("remote-plugin", "")
	source := remoteSource{Owner: "example", Name: "plugin"}
	for _, scenario := range []struct {
		name      string
		status    int
		published release
	}{
		{"no-release", 404, release{}},
		{"draft", 200, release{Draft: true, Assets: []releaseAsset{{Name: "remote-plugin_2.2.0_linux_amd64.tar.gz"}}}},
		{"prerelease", 200, release{Prerelease: true, Assets: []releaseAsset{{Name: "remote-plugin_2.2.0_linux_amd64.tar.gz"}}}},
		{"other-version", 200, release{Assets: []releaseAsset{{Name: "remote-plugin_2.3.0_linux_amd64.tar.gz"}}}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(scenario.status)
				json.NewEncoder(w).Encode(scenario.published)
			}))
			defer server.Close()
			assets, err := (generator{client: server.Client(), apiBase: server.URL}).fetchReleaseArtifacts(t.Context(), source, d)
			if err != nil || assets == nil || len(assets) != 0 {
				t.Fatal(assets, err)
			}
		})
	}
}

func TestReleaseArtifactsRejectInvalidIntegrityAndResponses(t *testing.T) {
	d := fixture("remote-plugin", "")
	source := remoteSource{Owner: "example", Name: "plugin"}
	sum := strings.Repeat("a", 64)
	for _, scenario := range []string{"release-403", "release-429", "release-500", "malformed-json", "large-release", "missing-checksum", "bad-digest", "bad-checksum", "empty-checksum", "checksum-404", "large-checksum", "unsafe-url", "zero-size", "bad-target", "duplicate-asset"} {
		t.Run(scenario, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/checksum" {
					switch scenario {
					case "checksum-404":
						w.WriteHeader(404)
					case "large-checksum":
						w.Write(bytes.Repeat([]byte("x"), (16<<10)+1))
					case "empty-checksum":
						w.Write([]byte(" \n"))
					default:
						w.Write([]byte("secret-invalid-hash archive.tar.gz"))
					}
					return
				}
				if strings.HasPrefix(scenario, "release-") {
					var status int
					fmt.Sscanf(scenario, "release-%d", &status)
					w.WriteHeader(status)
					w.Write([]byte("secret-raw-response"))
					return
				}
				if scenario == "malformed-json" {
					w.Write([]byte("secret-raw-response"))
					return
				}
				if scenario == "large-release" {
					w.Write(bytes.Repeat([]byte("x"), (4<<20)+1))
					return
				}
				a := releaseAsset{Name: "remote-plugin_2.2.0_linux_amd64.tar.gz", URL: "https://github.com/example/plugin/releases/download/v2.2.0/asset", Size: 10, Digest: "sha256:" + sum}
				if scenario == "bad-digest" {
					a.Digest = "sha256:secret-invalid-hash"
				}
				if strings.Contains(scenario, "checksum") {
					a.Digest = ""
				}
				if scenario == "unsafe-url" {
					a.URL = "https://user:secret@github.com/asset"
				}
				if scenario == "zero-size" {
					a.Size = 0
				}
				if scenario == "bad-target" {
					a.Name = "remote-plugin_2.2.0_bad_target_extra.tar.gz"
				}
				assets := []releaseAsset{a}
				if scenario == "duplicate-asset" {
					assets = append(assets, a)
				}
				if strings.Contains(scenario, "checksum") && scenario != "missing-checksum" {
					assets = append(assets, releaseAsset{Name: a.Name + ".sha256", URL: "http://" + r.Host + "/checksum"})
				}
				json.NewEncoder(w).Encode(release{Assets: assets})
			}))
			defer server.Close()
			_, err := (generator{client: server.Client(), apiBase: server.URL}).fetchReleaseArtifacts(t.Context(), source, d)
			if err == nil || strings.Contains(err.Error(), "secret") {
				t.Fatal("invalid release accepted or raw error leaked", err)
			}
		})
	}
}

func TestReleaseArtifactsContextCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("cancelled request reached server") }))
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := (generator{client: server.Client(), apiBase: server.URL}).fetchReleaseArtifacts(ctx, remoteSource{Owner: "example", Name: "plugin"}, fixture("remote-plugin", ""))
	if err == nil {
		t.Fatal("cancelled Release request accepted")
	}
}
