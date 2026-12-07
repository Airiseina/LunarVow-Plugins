// gen-store-index builds a LunarVow store feed from declarative plugin sources.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const repository = "https://github.com/Airiseina/LunarVow-Plugins"
const maxManifestSize = 1 << 20

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)
var targetPattern = regexp.MustCompile(`^[a-z0-9]+_[a-z0-9]+$`)
var githubNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

type Resources struct {
	MemoryMB                 int      `json:"memory_mb" yaml:"memory_mb"`
	RequiresExternalServices []string `json:"requires_external_services" yaml:"requires_external_services"`
}
type Entrypoint struct {
	Binary string            `json:"binary" yaml:"binary"`
	Args   []string          `json:"args" yaml:"args"`
	Env    map[string]string `json:"env" yaml:"env"`
}
type Artifact struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}
type Plugin struct {
	PluginID          string              `json:"plugin_id" yaml:"plugin_id"`
	Name              string              `json:"name" yaml:"name"`
	Author            string              `json:"author" yaml:"author"`
	Version           string              `json:"version" yaml:"version"`
	Description       string              `json:"description" yaml:"description"`
	Tags              []string            `json:"tags" yaml:"tags"`
	RepoURL           string              `json:"repo_url" yaml:"repo_url"`
	MinProtocol       string              `json:"min_protocol" yaml:"min_protocol"`
	Runtime           string              `json:"runtime" yaml:"runtime"`
	DefaultMode       string              `json:"default_mode" yaml:"default_mode"`
	Capabilities      []string            `json:"capabilities" yaml:"capabilities"`
	RecommendedGrants []string            `json:"recommended_grants" yaml:"recommended_grants"`
	Resources         Resources           `json:"resources" yaml:"resources"`
	Entrypoint        Entrypoint          `json:"entrypoint" yaml:"entrypoint"`
	Artifacts         map[string]Artifact `json:"artifacts" yaml:"-"`
}
type Descriptor struct {
	SchemaVersion int    `yaml:"schema_version"`
	Subdir        string `yaml:"subdir"`
	Plugin        `yaml:",inline"`
}
type Meta struct {
	SchemaVersion int    `json:"schema_version"`
	Name          string `json:"name"`
	Repository    string `json:"repository"`
	UpdatedAt     string `json:"updated_at"`
}
type Index struct {
	Meta    Meta              `json:"$meta"`
	Plugins map[string]Plugin `json:"plugins"`
}
type options struct {
	Root, Dist, BaseURL, Out, Repo string
	Now                            time.Time
}
type generator struct {
	client  *http.Client
	apiBase string
}

func safeRelative(value string) bool {
	// Check Windows and POSIX forms regardless of the generator host OS.
	return value != "" && value != "." && !strings.Contains(value, "..") &&
		!strings.ContainsAny(value, `\:`) && !path.IsAbs(value) &&
		!filepath.IsAbs(value) && path.Clean(value) == value &&
		!strings.ContainsAny(value, "\x00\r\n")
}
func webURL(value string) bool {
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}
func parseDescriptor(raw []byte) (Descriptor, error) {
	var d Descriptor
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&d); err != nil {
		return d, errors.New("plugin.yaml 格式或字段无效")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return d, errors.New("plugin.yaml 必须只有一个文档")
	}
	if d.SchemaVersion != 1 {
		return d, errors.New("schema_version 必须为 1")
	}
	if !idPattern.MatchString(d.PluginID) {
		return d, errors.New("plugin_id 无效")
	}
	if d.Name == "" || d.Author == "" || d.Description == "" || !versionPattern.MatchString(d.Version) {
		return d, errors.New("名称、作者、描述或版本无效")
	}
	if d.Runtime != "managed_binary" && d.Runtime != "docker_compose" && d.Runtime != "local_pull" {
		return d, errors.New("runtime 无效")
	}
	if d.DefaultMode != "http" && d.DefaultMode != "pull" {
		return d, errors.New("default_mode 无效")
	}
	if !safeRelative(d.Entrypoint.Binary) {
		return d, errors.New("entrypoint.binary 必须为安全的包内相对路径")
	}
	if d.Subdir != "" && !safeRelative(d.Subdir) {
		return d, errors.New("subdir 必须为安全相对路径")
	}
	if !webURL(d.RepoURL) || d.MinProtocol == "" || d.Resources.MemoryMB < 0 {
		return d, errors.New("仓库、协议版本或资源声明无效")
	}
	caps := map[string]bool{}
	for _, cap := range d.Capabilities {
		caps[cap] = true
	}
	for _, grant := range d.RecommendedGrants {
		if !caps[grant] {
			return d, errors.New("recommended_grants 必须属于 capabilities")
		}
	}
	// Keep collection fields stable in the public JSON (never null).
	if d.Tags == nil {
		d.Tags = []string{}
	}
	if d.Capabilities == nil {
		d.Capabilities = []string{}
	}
	if d.RecommendedGrants == nil {
		d.RecommendedGrants = []string{}
	}
	if d.Resources.RequiresExternalServices == nil {
		d.Resources.RequiresExternalServices = []string{}
	}
	if d.Entrypoint.Args == nil {
		d.Entrypoint.Args = []string{}
	}
	if d.Entrypoint.Env == nil {
		d.Entrypoint.Env = map[string]string{}
	}
	d.Artifacts = map[string]Artifact{}
	return d, nil
}

func readManifest(file string) ([]byte, error) {
	info, err := os.Lstat(file)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxManifestSize {
		return nil, errors.New("声明必须为不超过 1 MiB 的普通文件")
	}
	return os.ReadFile(file)
}
func hashArtifact(file string) (string, int64, error) {
	info, err := os.Lstat(file)
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, errors.New("产物必须为普通文件")
	}
	f, err := os.Open(file)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}
func artifacts(d Descriptor, dist, base string) (map[string]Artifact, error) {
	result := map[string]Artifact{}
	if dist == "" {
		return result, nil
	}
	entries, err := os.ReadDir(dist)
	if err != nil {
		return nil, errors.New("无法读取 dist 目录")
	}
	prefix := d.PluginID + "_" + d.Version + "_"
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".tar.gz") {
			continue
		}
		target := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".tar.gz")
		if !targetPattern.MatchString(target) {
			return nil, errors.New("产物文件名的 OS/arch 无效")
		}
		if !webURL(base) {
			return nil, errors.New("发现产物时必须提供有效 --base-url")
		}
		sum, size, err := hashArtifact(filepath.Join(dist, name))
		if err != nil {
			return nil, err
		}
		u, _ := url.Parse(base)
		u.Path = strings.TrimRight(u.Path, "/") + "/" + name
		u.RawPath = ""
		result[strings.Replace(target, "_", "/", 1)] = Artifact{URL: u.String(), SHA256: sum, Size: size}
	}
	return result, nil
}

type remoteSource struct{ Repo, Ref, Subdir, Owner, Name string }

func parseSource(line string) (remoteSource, error) {
	var source remoteSource
	fields := strings.Fields(line)
	if len(fields) < 1 || len(fields) > 3 {
		return source, errors.New("plugins.list 行格式无效")
	}
	u, err := url.Parse(fields[0])
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return source, errors.New("plugins.list 仅接受无认证信息的 GitHub HTTPS 仓库地址")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 {
		return source, errors.New("plugins.list 需要仓库根地址")
	}
	parts[1] = strings.TrimSuffix(parts[1], ".git")
	for _, part := range parts {
		if !githubNamePattern.MatchString(part) || part == "." || part == ".." {
			return source, errors.New("GitHub 仓库名无效")
		}
	}
	source.Owner, source.Name = parts[0], parts[1]
	source.Repo = "https://github.com/" + source.Owner + "/" + source.Name
	if len(fields) >= 2 && fields[1] != "-" {
		source.Ref = fields[1]
	}
	if len(fields) == 3 {
		if !safeRelative(fields[2]) {
			return source, errors.New("plugins.list 子目录无效")
		}
		source.Subdir = fields[2]
	}
	return source, nil
}
func (g generator) fetchDescriptor(ctx context.Context, source remoteSource) (Descriptor, error) {
	endpoint := g.apiBase + "/repos/" + source.Owner + "/" + source.Name + "/contents/"
	if source.Subdir != "" {
		endpoint += source.Subdir + "/"
	}
	endpoint += "plugin.yaml"
	u, err := url.Parse(endpoint)
	if err != nil {
		return Descriptor{}, errors.New("仓库 API 地址无效")
	}
	if source.Ref != "" {
		q := u.Query()
		q.Set("ref", source.Ref)
		u.RawQuery = q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Descriptor{}, errors.New("无法创建仓库请求")
	}
	req.Header.Set("Accept", "application/vnd.github.raw+json")
	req.Header.Set("User-Agent", "LunarVowStoreIndex/1")
	response, err := g.client.Do(req)
	if err != nil {
		return Descriptor{}, errors.New("无法读取外部仓库声明")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Descriptor{}, fmt.Errorf("外部仓库声明 HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxManifestSize+1))
	if err != nil || len(raw) > maxManifestSize {
		return Descriptor{}, errors.New("外部仓库声明超过上限或读取失败")
	}
	d, err := parseDescriptor(raw)
	if err != nil {
		return d, err
	}
	if d.RepoURL != source.Repo || d.Subdir != source.Subdir {
		return d, errors.New("外部声明 repo_url/subdir 与 plugins.list 不一致")
	}
	return d, nil
}

// Release assets are metadata only: archives are never downloaded or executed.
type releaseAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}
type release struct {
	Draft      bool           `json:"draft"`
	Prerelease bool           `json:"prerelease"`
	Assets     []releaseAsset `json:"assets"`
}

// remoteBytes bounds API and checksum responses and never returns raw HTTP errors/bodies.
func (g generator) remoteBytes(ctx context.Context, address, accept string, limit int64) ([]byte, int, error) {
	if !webURL(address) {
		return nil, 0, errors.New("外部产物地址无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, 0, errors.New("无法创建外部产物请求")
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "LunarVowStoreIndex/1")
	response, err := g.client.Do(req)
	if err != nil {
		return nil, 0, errors.New("无法读取外部产物信息")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, response.StatusCode, nil
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, response.StatusCode, errors.New("外部产物信息超过上限或读取失败")
	}
	return raw, response.StatusCode, nil
}

func normalizeSHA256(value string) (string, error) {
	value = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), "sha256:")
	raw, err := hex.DecodeString(value)
	if err != nil || len(raw) != sha256.Size {
		return "", errors.New("Release SHA-256 无效")
	}
	return value, nil
}

func (g generator) fetchReleaseArtifacts(ctx context.Context, source remoteSource, d Descriptor) (map[string]Artifact, error) {
	result := map[string]Artifact{}
	endpoint := strings.TrimRight(g.apiBase, "/") + "/repos/" + source.Owner + "/" + source.Name + "/releases/latest"
	raw, status, err := g.remoteBytes(ctx, endpoint, "application/vnd.github+json", 4<<20)
	if err != nil {
		return nil, err
	}
	// Repositories without a published release remain discoverable as metadata-only entries.
	if status == http.StatusNotFound {
		return result, nil
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("外部 Release HTTP %d", status)
	}
	var published release
	if json.Unmarshal(raw, &published) != nil {
		return nil, errors.New("外部 Release JSON 无效")
	}
	if published.Draft || published.Prerelease {
		return result, nil
	}
	byName := make(map[string]releaseAsset, len(published.Assets))
	for _, asset := range published.Assets {
		if _, exists := byName[asset.Name]; exists {
			return nil, errors.New("外部 Release 存在重复资产名")
		}
		byName[asset.Name] = asset
	}
	prefix := d.PluginID + "_" + d.Version + "_"
	for _, asset := range published.Assets {
		if !strings.HasPrefix(asset.Name, prefix) || !strings.HasSuffix(asset.Name, ".tar.gz") {
			continue
		}
		target := strings.TrimSuffix(strings.TrimPrefix(asset.Name, prefix), ".tar.gz")
		if !targetPattern.MatchString(target) {
			return nil, errors.New("外部产物文件名的 OS/arch 无效")
		}
		if !webURL(asset.URL) || asset.Size <= 0 {
			return nil, errors.New("外部产物下载地址或大小无效")
		}
		digest := asset.Digest
		if digest == "" {
			checksum, exists := byName[asset.Name+".sha256"]
			if !exists {
				return nil, errors.New("外部产物缺少 SHA-256 校验信息")
			}
			body, status, err := g.remoteBytes(ctx, checksum.URL, "application/octet-stream", 16<<10)
			if err != nil {
				return nil, err
			}
			if status != http.StatusOK {
				return nil, fmt.Errorf("外部校验文件 HTTP %d", status)
			}
			fields := strings.Fields(string(body))
			if len(fields) == 0 {
				return nil, errors.New("外部校验文件为空")
			}
			digest = fields[0]
		}
		digest, err := normalizeSHA256(digest)
		if err != nil {
			return nil, err
		}
		result[strings.Replace(target, "_", "/", 1)] = Artifact{URL: asset.URL, SHA256: digest, Size: asset.Size}
	}
	return result, nil
}

func resolve(root, value string) string {
	if value == "" || filepath.IsAbs(value) {
		return value
	}
	return filepath.Join(root, value)
}
func (g generator) generate(ctx context.Context, opts options) (Index, error) {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	index := Index{Meta: Meta{SchemaVersion: 1, Name: "LunarVow Official Plugins", Repository: opts.Repo, UpdatedAt: now.UTC().Format(time.RFC3339)}, Plugins: map[string]Plugin{}}
	if !webURL(opts.Repo) {
		return index, errors.New("--repo 需要有效 HTTP(S) 地址")
	}
	root, err := filepath.Abs(opts.Root)
	if err != nil {
		return index, err
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return index, errors.New("--root 必须为可读取的仓库目录")
	}
	dist := resolve(root, opts.Dist)
	if dist != "" {
		info, err := os.Stat(dist)
		if err != nil || !info.IsDir() {
			return index, errors.New("--dist 必须为可读取的产物目录")
		}
	}
	add := func(d Descriptor, source *remoteSource) error {
		if _, exists := index.Plugins[d.PluginID]; exists {
			return fmt.Errorf("重复 plugin_id：%s", d.PluginID)
		}
		var assets map[string]Artifact
		var err error
		if source != nil {
			assets, err = g.fetchReleaseArtifacts(ctx, *source, d)
		} else {
			assets, err = artifacts(d, dist, opts.BaseURL)
		}
		if err != nil {
			return err
		}
		d.Artifacts = assets
		index.Plugins[d.PluginID] = d.Plugin
		return nil
	}
	files, err := filepath.Glob(filepath.Join(root, "*", "plugin.yaml"))
	if err != nil {
		return index, err
	}
	for _, file := range files {
		raw, err := readManifest(file)
		if err != nil {
			return index, err
		}
		d, err := parseDescriptor(raw)
		if err != nil {
			return index, fmt.Errorf("%s: %w", filepath.Base(filepath.Dir(file)), err)
		}
		if d.Subdir != filepath.Base(filepath.Dir(file)) {
			return index, errors.New("本地声明 subdir 必须匹配所在目录")
		}
		if err := add(d, nil); err != nil {
			return index, err
		}
	}
	list, err := os.Open(filepath.Join(root, "plugins.list"))
	if errors.Is(err, os.ErrNotExist) {
		return index, nil
	}
	if err != nil {
		return index, err
	}
	defer list.Close()
	scanner := bufio.NewScanner(list)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		source, err := parseSource(line)
		if err != nil {
			return index, err
		}
		d, err := g.fetchDescriptor(ctx, source)
		if err != nil {
			return index, err
		}
		if err := add(d, &source); err != nil {
			return index, err
		}
	}
	return index, scanner.Err()
}
func writeIndex(file string, index Index) error {
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".plugins-index-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	encoder := json.NewEncoder(tmp)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err = encoder.Encode(index); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Chmod(0644); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}
func run(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("gen-store-index", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts options
	fs.StringVar(&opts.Root, "root", ".", "仓库根目录")
	fs.StringVar(&opts.Dist, "dist", "", "可选产物目录，相对于 root")
	fs.StringVar(&opts.BaseURL, "base-url", "", "Release 下载基址")
	fs.StringVar(&opts.Out, "out", "plugins.json", "输出路径，相对于 root")
	fs.StringVar(&opts.Repo, "repo", repository, "商店源仓库地址")
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		return 2
	}
	g := generator{client: &http.Client{Timeout: 10 * time.Second}, apiBase: "https://api.github.com"}
	index, err := g.generate(context.Background(), opts)
	if err == nil {
		err = writeIndex(resolve(opts.Root, opts.Out), index)
	}
	if err != nil {
		fmt.Fprintln(stderr, "生成商店索引失败：", err)
		return 1
	}
	return 0
}
func main() { os.Exit(run(os.Args[1:], os.Stderr)) }
