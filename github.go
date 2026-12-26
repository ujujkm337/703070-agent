package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type ghRepo struct {
	FullName    string `json:"full_name"`
	HTMLURL     string `json:"html_url"`
	SSHURL      string `json:"ssh_url"`
	CloneURL    string `json:"clone_url"`
	Description string `json:"description,omitempty"`
}

func githubToken() string {
	if v := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("GH_TOKEN")); v != "" {
		return v
	}
	if out, err := exec.Command("gh", "auth", "token").Output(); err == nil {
		return strings.TrimSpace(string(out))
	}
	return ""
}

func githubDo(method, url string, body any, token string) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", appName+"/"+Version)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := newHTTPClient(30 * time.Second).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, b, err
}

func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func cmdPublish(args []string) error {
	repoName := ""
	owner := ""
	private := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--repo", "--name":
			if i+1 < len(args) {
				repoName = args[i+1]
				i++
			}
		case "--owner":
			if i+1 < len(args) {
				owner = args[i+1]
				i++
			}
		case "--private":
			private = true
		default:
			if repoName == "" {
				repoName = args[i]
			}
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	if repoName == "" {
		repoName = filepath.Base(cwd)
	}
	token := githubToken()
	if token == "" {
		return fmt.Errorf("no GitHub token: set GITHUB_TOKEN or run 'gh auth login'")
	}
	cfg := loadConfig()
	if owner == "" {
		owner = cfg.GitHubOwner
	}
	if owner == "" {
		owner = strings.TrimSpace(os.Getenv("GITHUB_OWNER"))
	}
	// Infer authenticated user if owner still empty (works for personal accounts).
	if owner == "" {
		st, b, err := githubDo(http.MethodGet, "https://api.github.com/user", nil, token)
		if err != nil {
			return err
		}
		if st < 200 || st >= 300 {
			return fmt.Errorf("cannot determine GitHub user: HTTP %d: %s", st, strings.TrimSpace(string(b)))
		}
		var u struct {
			Login string `json:"login"`
		}
		if err := json.Unmarshal(b, &u); err != nil {
			return err
		}
		owner = u.Login
	}

	// Find or create repository.
	var repo ghRepo
	st, b, _ := githubDo(http.MethodGet, fmt.Sprintf("https://api.github.com/repos/%s/%s", owner, repoName), nil, token)
	if st == 200 {
		_ = json.Unmarshal(b, &repo)
		fmt.Printf("Repository exists: %s\n", repo.HTMLURL)
	} else {
		createURL := "https://api.github.com/user/repos"
		if owner != "" {
			// Authenticated user is resolved above when owner was empty; for explicit org owners use orgs endpoint.
			if out, err := exec.Command("gh", "api", "user", "--jq", ".login").Output(); err == nil {
				if login := strings.TrimSpace(string(out)); login != "" && login != owner {
					createURL = fmt.Sprintf("https://api.github.com/orgs/%s/repos", owner)
				}
			}
		}
		st2, b2, err := githubDo(http.MethodPost, createURL, map[string]any{
			"name":        repoName,
			"private":     private,
			"description": "703070 project",
		}, token)
		if err != nil {
			return err
		}
		if st2 < 200 || st2 >= 300 {
			return fmt.Errorf("create repo failed: HTTP %d: %s", st2, strings.TrimSpace(string(b2)))
		}
		_ = json.Unmarshal(b2, &repo)
		fmt.Printf("Created repository: %s\n", repo.HTMLURL)
	}
	if repo.CloneURL == "" {
		repo.CloneURL = fmt.Sprintf("https://github.com/%s/%s.git", owner, repoName)
	}

	// Ensure local git repo + initial commit.
	if _, err := gitOutput(cwd, "rev-parse", "--git-dir"); err != nil {
		out, err := gitOutput(cwd, "init", "-b", "main")
		fmt.Print(out)
		if err != nil {
			return err
		}
	}
	_, _ = gitOutput(cwd, "add", "-A")
	status, _ := gitOutput(cwd, "status", "--porcelain")
	if strings.TrimSpace(status) != "" {
		// Do not invent author identity if git has none configured.
		if name, _ := gitOutput(cwd, "config", "user.name"); strings.TrimSpace(name) == "" {
			fmt.Println("warning: git user.name is not set; commit may fail. Set it with: git config user.name \"Your Name\"")
		}
		out, err := gitOutput(cwd, "commit", "-m", "Initial commit")
		fmt.Print(out)
		if err != nil {
			return fmt.Errorf("git commit failed: %w", err)
		}
	} else {
		fmt.Println("No local changes to commit.")
	}
	if _, err := gitOutput(cwd, "rev-parse", "--abbrev-ref", "HEAD"); err != nil {
		_, _ = gitOutput(cwd, "branch", "-M", "main")
	}
	if out, err := gitOutput(cwd, "remote", "get-url", "origin"); err != nil || strings.TrimSpace(out) == "" {
		out2, err2 := gitOutput(cwd, "remote", "add", "origin", repo.CloneURL)
		fmt.Print(out2)
		if err2 != nil {
			return err2
		}
	} else if !strings.Contains(out, owner+"/"+repoName) {
		fmt.Printf("warning: existing origin is %s; leaving it unchanged\n", strings.TrimSpace(out))
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	push := exec.Command("git", "-c", "http.extraHeader=AUTHORIZATION: basic "+basic, "push", "-u", "origin", "HEAD:main")
	push.Dir = cwd
	push.Stdout = os.Stdout
	push.Stderr = os.Stderr
	if err := push.Run(); err != nil {
		return fmt.Errorf("git push failed: %w", err)
	}

	cfg.GitHubOwner = owner
	cfg.GitHubRepo = repoName
	_ = saveConfig(cfg)

	// Best-effort: link project on the 703070 backend.
	if sess, ok := loadSession(); ok {
		_, _, _ = apiDo(http.MethodPost, "/api/projects/publish", map[string]any{
			"name":        repoName,
			"github_repo": owner + "/" + repoName,
			"github_url":  repo.HTMLURL,
		}, sess.AccessToken)
	}
	fmt.Printf("Published: %s\n", repo.HTMLURL)
	return nil
}
