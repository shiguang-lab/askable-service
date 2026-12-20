package release

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/shiguanglab/askable-service/internal/store"
)

// GitHubFeed reads published desktop releases from a GitHub repository.
type GitHubFeed struct {
	repo  string
	token string
	http  *http.Client

	mu      sync.Mutex
	cached  []store.Release
	fetched time.Time
}

// NewGitHubFeed returns nil when repo is empty.
func NewGitHubFeed(repo, token string) *GitHubFeed {
	repo = strings.TrimSpace(repo)
	if repo == "" {
		return nil
	}
	return &GitHubFeed{
		repo:  repo,
		token: strings.TrimSpace(token),
		http:  &http.Client{Timeout: 8 * time.Second},
	}
}

// Releases returns recent GitHub releases, cached for five minutes.
func (g *GitHubFeed) Releases(ctx context.Context) ([]store.Release, error) {
	if g == nil {
		return nil, nil
	}
	g.mu.Lock()
	if time.Since(g.fetched) < 5*time.Minute && g.cached != nil {
		out := append([]store.Release(nil), g.cached...)
		g.mu.Unlock()
		return out, nil
	}
	g.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/"+g.repo+"/releases?per_page=20", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "askable-service")
	if g.token != "" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}
	resp, err := g.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github releases HTTP %d", resp.StatusCode)
	}
	var raw []struct {
		TagName     string    `json:"tag_name"`
		Draft       bool      `json:"draft"`
		Prerelease  bool      `json:"prerelease"`
		Body        string    `json:"body"`
		PublishedAt time.Time `json:"published_at"`
		Assets      []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
			Size               int64  `json:"size"`
			Digest             string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	out := make([]store.Release, 0, len(raw))
	for _, item := range raw {
		if item.Draft {
			continue
		}
		channel := "stable"
		if item.Prerelease || IsPrerelease(item.TagName) {
			channel = "beta"
		}
		rel := store.Release{
			Version:     Normalize(item.TagName),
			Channel:     channel,
			Notes:       item.Body,
			PublishedAt: item.PublishedAt,
		}
		for _, asset := range item.Assets {
			platform, arch, ok := classifyAsset(asset.Name)
			if !ok {
				continue
			}
			sum := strings.TrimPrefix(asset.Digest, "sha256:")
			rel.Assets = append(rel.Assets, store.Asset{
				Platform: platform,
				Arch:     arch,
				URL:      asset.BrowserDownloadURL,
				SHA256:   sum,
				Size:     asset.Size,
			})
		}
		out = append(out, rel)
	}
	g.mu.Lock()
	g.cached = out
	g.fetched = time.Now()
	g.mu.Unlock()
	return out, nil
}

func classifyAsset(name string) (platform, arch string, ok bool) {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "darwin") || strings.Contains(lower, "macos") || strings.HasSuffix(lower, ".dmg"):
		platform = "darwin"
	case strings.Contains(lower, "windows") || strings.HasSuffix(lower, ".exe") || strings.Contains(lower, "win"):
		platform = "windows"
	case strings.Contains(lower, "linux"):
		platform = "linux"
	default:
		return "", "", false
	}
	switch {
	case strings.Contains(lower, "arm64") || strings.Contains(lower, "aarch64"):
		arch = "arm64"
	case strings.Contains(lower, "amd64") || strings.Contains(lower, "x86_64") || strings.Contains(lower, "x64"):
		arch = "amd64"
	default:
		arch = "any"
	}
	return platform, arch, true
}

// Pick chooses the newest release that matches channel, platform, and arch.
func Pick(items []store.Release, channel, platform, arch string) (store.Release, store.Asset, bool) {
	channel = strings.ToLower(strings.TrimSpace(channel))
	if channel == "" {
		channel = "stable"
	}
	platform = strings.ToLower(strings.TrimSpace(platform))
	arch = strings.ToLower(strings.TrimSpace(arch))
	var best store.Release
	var bestAsset store.Asset
	found := false
	for _, item := range items {
		if channel == "stable" && (item.Channel == "beta" || IsPrerelease(item.Version)) {
			continue
		}
		asset, ok := matchAsset(item.Assets, platform, arch)
		if !ok {
			continue
		}
		if !found || Compare(item.Version, best.Version) > 0 {
			best = item
			bestAsset = asset
			found = true
		}
	}
	return best, bestAsset, found
}

func matchAsset(assets []store.Asset, platform, arch string) (store.Asset, bool) {
	var fallback store.Asset
	haveFallback := false
	for _, asset := range assets {
		if platform != "" && asset.Platform != "" && asset.Platform != platform {
			continue
		}
		if arch != "" && asset.Arch != "" && asset.Arch != "any" && asset.Arch != arch {
			if !haveFallback && (asset.Arch == "any" || asset.Arch == "") {
				fallback = asset
				haveFallback = true
			}
			continue
		}
		return asset, true
	}
	if haveFallback {
		return fallback, true
	}
	if len(assets) == 1 && platform == "" {
		return assets[0], true
	}
	return store.Asset{}, false
}
