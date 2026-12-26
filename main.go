package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Version is set at release build time:
// go build -ldflags "-X main.Version=v0.1.0"
var Version = "0.1.0-dev"

func main() {
	stdinReader = bufio.NewReader(os.Stdin)
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Printf(`703070 %s — cross-platform AI coding agent

Usage:
  703070                  Start login (first run) or the agent
  703070 login            Log in via browser device-code flow
  703070 logout           Log out and remove the stored token
  703070 whoami           Show the logged-in user
  703070 update           Update to the latest release
  703070 version          Show version
  703070 continue         Resume the previous conversation
  703070 doctor           Check config, API, git and keys
  703070 config list|get <key>|set <key> <value>
  703070 publish [--repo NAME] [--owner OWNER] [--private]
                             Create a GitHub repo and push the current project

Environment:
  AGENT_API_URL          API base URL (default %s)
  AGENT_LLM_API_KEY      LLM API key (or OPENAI_API_KEY)
  AGENT_LLM_BASE_URL     OpenAI-compatible base URL (default https://api.703070.xyz/v1)
  AGENT_LLM_MODEL        Model name (default gpt-4o-mini)
  GITHUB_TOKEN               Token used by 'publish'
  GITHUB_OWNER               GitHub user/org used by 'publish'/'update'
`, Version, defaultAPIURL)
}

func run(args []string) error {
	if len(args) == 0 {
		return runAgent()
	}
	if args[0] == "continue" || args[0] == "--continue" {
		return runAgentWithOptions(true)
	}
	switch args[0] {
	case "login":
		return loginFlow()
	case "logout":
		return cmdLogout()
	case "whoami":
		return cmdWhoami()
	case "version", "--version", "-v", "-version":
		fmt.Printf("703070 %s (%s/%s)\n", Version, runtime.GOOS, runtime.GOARCH)
		return nil
	case "help", "--help", "-h":
		usage()
		return nil
	case "doctor":
		return cmdDoctor()
	case "update":
		force := false
		for _, a := range args[1:] {
			if a == "--force" {
				force = true
			}
		}
		return cmdUpdate(force)
	case "config":
		return cmdConfig(args[1:])
	case "publish":
		return cmdPublish(args[1:])
	default:
		if strings.HasPrefix(args[0], "-") {
			usage()
			return fmt.Errorf("unknown flag %s", args[0])
		}
		// Unknown word: show usage and fail clearly instead of silently chatting.
		usage()
		return fmt.Errorf("unknown command %q (try: 703070 login | 703070 doctor | 703070 publish)", args[0])
	}
}

func cmdDoctor() error {
	cfg := loadConfig()
	fmt.Printf("703070 %s (%s/%s)\n", Version, runtime.GOOS, runtime.GOARCH)
	fmt.Println()

	check := func(name string, ok bool, detail string) {
		status := "OK  "
		if !ok {
			status = "WARN"
		}
		fmt.Printf("[%s] %-24s %s\n", status, name, detail)
	}

	dir, err := ensureConfigDir()
	check("config dir", err == nil, dir)
	if err == nil {
		check("config writable", isWritable(dir), dir)
	}
	p, _ := configPath()
	check("config file", fileExists(p), p)

	sess, hasSession := loadSession()
	check("session token", hasSession, map[bool]string{true: maskSecret(sess.AccessToken), false: "not logged in (run: 703070 login)"}[hasSession])

	// API health
	healthOK := false
	healthDetail := ""
	client := &http.Client{Timeout: 15 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, cfg.APIURL+"/api/health", nil)
	req.Header.Set("User-Agent", appName+"/"+Version)
	resp, err := client.Do(req)
	if err != nil {
		healthDetail = err.Error()
	} else {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		var h map[string]any
		_ = json.Unmarshal(b, &h)
		healthOK = resp.StatusCode >= 200 && resp.StatusCode < 300
		healthDetail = fmt.Sprintf("HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	check("api /api/health", healthOK, cfg.APIURL+" — "+healthDetail)

	if hasSession {
		u, _, err := fetchMe(sess.AccessToken)
		if err == nil && u != nil {
			check("api /api/agent/me", true, u.Username)
		} else {
			check("api /api/agent/me", false, fmt.Sprintf("%v (try: 703070 login)", err))
		}
	}

	if out, err := exec.Command("git", "--version").Output(); err == nil {
		check("git", true, strings.TrimSpace(string(out)))
	} else {
		check("git", false, "not found in PATH")
	}
	if _, err := exec.LookPath("gh"); err == nil {
		check("gh cli", true, "found (optional)")
	} else {
		check("gh cli", false, "not found (optional; GITHUB_TOKEN also works)")
	}

	check("gateway/llm key", loadLLMKey() != "", valueOrHint(loadLLMKey(), "not set (run login to fetch a gateway key, or set AGENT_LLM_API_KEY)"))
	fmt.Printf("       llm: %s via %s\n", cfg.LLMModel, cfg.LLMBaseURL)
	check("github token", githubToken() != "", valueOrHint(githubToken(), "not set (needed for publish/releases)"))
	check("github owner", cfg.GitHubOwner != "", valueOrHint(cfg.GitHubOwner, "not set in config (GITHUB_OWNER)"))

	if exe, err := os.Executable(); err == nil {
		check("executable", true, exe)
		_ = filepath.Dir(exe)
	}
	return nil
}

func isWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".doctor-test-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func valueOrHint(v, hint string) string {
	if strings.TrimSpace(v) != "" {
		if len(v) > 4 && !strings.Contains(v, " ") && len(v) > 20 {
			return "(set)"
		}
		return v
	}
	return hint
}
