package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type ReleaseAsset struct {
	Name   string `json:"name"`
	OS     string `json:"os,omitempty"`
	Arch   string `json:"arch,omitempty"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256,omitempty"`
}

type ReleaseManifest struct {
	Version string         `json:"version"`
	Assets  []ReleaseAsset `json:"assets"`
}

func selectAsset(m ReleaseManifest) *ReleaseAsset {
	want := assetNameFor(runtime.GOOS, runtime.GOARCH)
	for i := range m.Assets {
		a := &m.Assets[i]
		if a.Name == want {
			return a
		}
		if a.OS == runtime.GOOS && a.Arch == runtime.GOARCH && a.URL != "" {
			return a
		}
	}
	return nil
}

type ghRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func fetchManifestFromGitHub(cfg Config) (*ReleaseManifest, error) {
	if cfg.GitHubOwner == "" {
		return nil, fmt.Errorf("github_owner is not configured")
	}
	repo := cfg.GitHubRepo
	if repo == "" {
		repo = appName
	}
	url := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/latest", cfg.GitHubOwner, repo)
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", appName+"/"+Version)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GitHub latest release: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var rel ghRelease
	if err := json.Unmarshal(b, &rel); err != nil {
		return nil, err
	}
	m := &ReleaseManifest{Version: rel.TagName}
	checksums := map[string]string{}
	for _, a := range rel.Assets {
		if a.Name == "checksums.txt" {
			if cb, err := httpGetBytes(a.BrowserDownloadURL); err == nil {
				for _, line := range strings.Split(string(cb), "\n") {
					f := strings.Fields(line)
					if len(f) >= 2 {
						checksums[filepath.Base(f[1])] = f[0]
					}
				}
			}
		}
	}
	for _, a := range rel.Assets {
		if a.Name == "checksums.txt" {
			continue
		}
		asset := ReleaseAsset{Name: a.Name, URL: a.BrowserDownloadURL, SHA256: checksums[a.Name]}
		lname := strings.ToLower(a.Name)
		for _, goos := range []string{"linux", "darwin", "windows"} {
			if strings.Contains(lname, goos) {
				asset.OS = goos
			}
		}
		for _, ga := range []string{"amd64", "arm64"} {
			if strings.Contains(lname, ga) {
				asset.Arch = ga
			}
		}
		m.Assets = append(m.Assets, asset)
	}
	return m, nil
}

func httpGetBytes(url string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", appName+"/"+Version)
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

func fetchManifest() (*ReleaseManifest, error) {
	cfg := loadConfig()
	status, b, err := apiDo(http.MethodGet, "/releases/latest.json", nil, "")
	if err == nil && status >= 200 && status < 300 {
		var m ReleaseManifest
		if json.Unmarshal(b, &m) == nil && len(m.Assets) > 0 {
			return &m, nil
		}
	}
	if cfg.GitHubOwner != "" {
		return fetchManifestFromGitHub(cfg)
	}
	if err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("release manifest is empty or unavailable yet (HTTP %d)", status)
}

func cmdUpdate(force bool) error {
	fmt.Println("Checking for updates...")
	m, err := fetchManifest()
	if err != nil {
		return err
	}
	if m.Version == "" {
		return fmt.Errorf("manifest has no version")
	}
	if !force && compareVersion(m.Version, Version) <= 0 {
		fmt.Printf("Already up to date (%s).\n", Version)
		return nil
	}
	asset := selectAsset(*m)
	if asset == nil {
		return fmt.Errorf("no binary for %s/%s in release %s", runtime.GOOS, runtime.GOARCH, m.Version)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir, err := ensureConfigDir()
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "update-download")
	fmt.Printf("Downloading %s (%s)...\n", m.Version, asset.URL)
	if err := downloadFile(asset.URL, tmp); err != nil {
		return err
	}
	if asset.SHA256 != "" {
		got, err := sha256File(tmp)
		if err != nil {
			return err
		}
		if !strings.EqualFold(got, asset.SHA256) {
			_ = os.Remove(tmp)
			return fmt.Errorf("checksum mismatch: got %s want %s", got, asset.SHA256)
		}
		fmt.Println("Checksum OK.")
	}
	_ = os.Chmod(tmp, 0o755)
	if runtime.GOOS == "windows" {
		old := exe + ".old"
		_ = os.Remove(old)
		if err := os.Rename(exe, old); err != nil {
			return fmt.Errorf("cannot replace running executable: %w", err)
		}
		if err := os.Rename(tmp, exe); err != nil {
			_ = os.Rename(old, exe)
			return err
		}
		_ = os.Remove(old)
	} else {
		if err := os.Rename(tmp, exe); err != nil {
			return err
		}
	}
	fmt.Printf("Updated to %s. Restart 703070 to use the new version.\n", m.Version)
	return nil
}
