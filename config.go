package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const appName = "703070-agent"
const binName = "703070"
const defaultAPIURL = "https://api.703070.xyz"

// Direct workers.dev host of the same Worker. Used automatically as a login
// fallback when the api.* custom domain is unreachable from the user's
// network (e.g. carrier/VPN resets), and saved into the config then.
const fallbackAPIURL = "https://voice-chat-api.kleshnya-dimon.workers.dev"

type Config struct {
	APIURL      string `json:"api_url"`
	GitHubOwner string `json:"github_owner,omitempty"`
	GitHubRepo  string `json:"github_repo,omitempty"`
	LLMBaseURL  string `json:"llm_base_url,omitempty"`
	LLMModel    string `json:"llm_model,omitempty"`
	LLMProvider string `json:"llm_provider,omitempty"`
	LastProject string `json:"last_project,omitempty"`
}

type Session struct {
	AccessToken string `json:"access_token,omitempty"`
	Email       string `json:"email,omitempty"`
	UserID      string `json:"user_id,omitempty"`
	Name        string `json:"name,omitempty"`
	ExpiresAt   string `json:"expires_at,omitempty"`
}

func defaultConfig() Config {
	return Config{
		APIURL:      defaultAPIURL,
		GitHubOwner: "ujujkm337",
		GitHubRepo:  "703070-agent",
		LLMBaseURL:  envOr("AGENT_LLM_BASE_URL", "https://api.703070.xyz/v1"),
		LLMModel:    envOr("AGENT_LLM_MODEL", "auto"),
		LLMProvider: "openai-compatible",
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func configDir() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, appName), nil
}

func configPath() (string, error) {
	d, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "config.json"), nil
}

func ensureConfigDir() (string, error) {
	d, err := configDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", err
	}
	// Best-effort on Unix; ignored on Windows.
	_ = os.Chmod(d, 0o700)
	return d, nil
}

func loadConfig() Config {
	cfg := defaultConfig()
	p, err := configPath()
	if err == nil {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &cfg)
		}
	}
	if cfg.APIURL == "" {
		cfg.APIURL = defaultAPIURL
	}
	if v := strings.TrimSpace(os.Getenv("AGENT_API_URL")); v != "" {
		cfg.APIURL = v
	}
	if v := strings.TrimSpace(os.Getenv("AGENT_GITHUB_OWNER")); v != "" {
		cfg.GitHubOwner = v
	}
	if v := strings.TrimSpace(os.Getenv("AGENT_GITHUB_REPO")); v != "" {
		cfg.GitHubRepo = v
	}
	if v := strings.TrimSpace(os.Getenv("AGENT_LLM_BASE_URL")); v != "" {
		cfg.LLMBaseURL = v
	}
	if v := strings.TrimSpace(os.Getenv("AGENT_LLM_MODEL")); v != "" {
		cfg.LLMModel = v
	}
	cfg.APIURL = strings.TrimRight(cfg.APIURL, "/")
	cfg.LLMBaseURL = strings.TrimRight(cfg.LLMBaseURL, "/")
	return cfg
}

func saveConfig(cfg Config) error {
	dir, err := ensureConfigDir()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFile0600(filepath.Join(dir, "config.json"), b)
}

func writeFile0600(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

func currentUsername() string {
	if u := strings.TrimSpace(os.Getenv("USER")); u != "" {
		return u
	}
	if u := strings.TrimSpace(os.Getenv("USERNAME")); u != "" {
		return u
	}
	if u, err := os.UserHomeDir(); err == nil && u != "" {
		return filepath.Base(u)
	}
	return "default"
}

// --- OS keychain (best effort) with 0600-file fallback ---

func keychainGet(service string) (string, bool) {
	user := currentUsername()
	var out []byte
	var err error
	switch runtime.GOOS {
	case "darwin":
		out, err = exec.Command("security", "find-generic-password", "-s", service, "-a", user, "-w").Output()
	case "linux":
		out, err = exec.Command("secret-tool", "lookup", "service", service, "account", user).Output()
	default:
		return "", false
	}
	if err != nil {
		return "", false
	}
	v := strings.TrimSpace(string(out))
	return v, v != ""
}

func keychainSet(service, secret string) bool {
	user := currentUsername()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("security", "add-generic-password", "-U", "-s", service, "-a", user, "-w", secret)
	case "linux":
		cmd = exec.Command("secret-tool", "store", "--label=703070", "service", service, "account", user)
		cmd.Stdin = strings.NewReader(secret + "\n")
	default:
		return false
	}
	return cmd.Run() == nil
}

func keychainDelete(service string) {
	user := currentUsername()
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("security", "delete-generic-password", "-s", service, "-a", user).Run()
	case "linux":
		_ = exec.Command("secret-tool", "clear", "service", service, "account", user).Run()
	}
}

func sessionFilePath() (string, error) {
	d, err := ensureConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "session.json"), nil
}

func saveSession(s Session) error {
	// Try OS keychain for the token itself; keep only non-secret meta in the file then.
	tokenInFile := s.AccessToken
	if s.AccessToken != "" && keychainSet(appName, s.AccessToken) {
		tokenInFile = ""
	}
	meta := s
	meta.AccessToken = tokenInFile
	p, err := sessionFilePath()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return writeFile0600(p, b)
}

func loadSession() (Session, bool) {
	p, err := sessionFilePath()
	if err != nil {
		return Session{}, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return Session{}, false
	}
	var s Session
	if err := json.Unmarshal(b, &s); err != nil {
		return Session{}, false
	}
	if s.AccessToken == "" {
		if v, ok := keychainGet(appName); ok {
			s.AccessToken = v
		}
	}
	if strings.TrimSpace(s.AccessToken) == "" {
		return Session{}, false
	}
	return s, true
}

func clearSession() error {
	keychainDelete(appName)
	p, err := sessionFilePath()
	if err != nil {
		return err
	}
	_ = os.Remove(p)
	return nil
}

func llmKeyFilePath() (string, error) {
	d, err := ensureConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "llm.key"), nil
}

func gatewayKeyFilePath() (string, error) {
	d, err := ensureConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "gateway.key"), nil
}

func loadGatewayKey() string {
	if v := strings.TrimSpace(os.Getenv("AGENT_GATEWAY_KEY")); v != "" {
		return v
	}
	if v, ok := keychainGet(appName + "-gateway"); ok {
		return v
	}
	p, err := gatewayKeyFilePath()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func saveGatewayKey(key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("empty key")
	}
	if keychainSet(appName+"-gateway", key) {
		return nil
	}
	p, err := gatewayKeyFilePath()
	if err != nil {
		return err
	}
	return writeFile0600(p, []byte(key+"\n"))
}

func clearGatewayKey() {
	keychainDelete(appName + "-gateway")
	if p, err := gatewayKeyFilePath(); err == nil {
		_ = os.Remove(p)
	}
}

func loadLLMKey() string {
	if v := strings.TrimSpace(os.Getenv("AGENT_LLM_API_KEY")); v != "" {
		return v
	}
	if v := loadGatewayKey(); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); v != "" {
		return v
	}
	if v, ok := keychainGet(appName + "-llm"); ok {
		return v
	}
	p, err := llmKeyFilePath()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func saveLLMKey(key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("empty key")
	}
	if keychainSet(appName+"-llm", key) {
		return nil
	}
	p, err := llmKeyFilePath()
	if err != nil {
		return err
	}
	return writeFile0600(p, []byte(key+"\n"))
}

func cmdConfig(args []string) error {
	cfg := loadConfig()
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "list", "get":
		if len(args) >= 2 && args[0] == "get" {
			switch args[1] {
			case "api_url":
				fmt.Println(cfg.APIURL)
			case "github_owner":
				fmt.Println(cfg.GitHubOwner)
			case "github_repo":
				fmt.Println(cfg.GitHubRepo)
			case "llm_base_url":
				fmt.Println(cfg.LLMBaseURL)
			case "llm_model":
				fmt.Println(cfg.LLMModel)
			case "llm_api_key", "llm_key":
				if loadLLMKey() != "" {
					fmt.Println("(set)")
				} else {
					fmt.Println("(not set)")
				}
			default:
				return fmt.Errorf("unknown config key %q", args[1])
			}
			return nil
		}
		fmt.Printf("api_url        %s\n", cfg.APIURL)
		fmt.Printf("github_owner   %s\n", cfg.GitHubOwner)
		fmt.Printf("github_repo    %s\n", cfg.GitHubRepo)
		fmt.Printf("llm_base_url   %s\n", cfg.LLMBaseURL)
		fmt.Printf("llm_model      %s\n", cfg.LLMModel)
		if loadLLMKey() != "" {
			fmt.Println("llm_api_key    (set)")
		} else {
			fmt.Println("llm_api_key    (not set)")
		}
		return nil
	case "set":
		if len(args) < 3 {
			return fmt.Errorf("usage: 703070 config set <key> <value>")
		}
		key, val := args[1], args[2]
		switch key {
		case "api_url":
			cfg.APIURL = val
		case "github_owner":
			cfg.GitHubOwner = val
		case "github_repo":
			cfg.GitHubRepo = val
		case "llm_base_url":
			cfg.LLMBaseURL = val
		case "llm_model":
			cfg.LLMModel = val
		case "llm_api_key", "llm_key":
			return saveLLMKey(val)
		default:
			return fmt.Errorf("unknown config key %q", key)
		}
		return saveConfig(cfg)
	default:
		return fmt.Errorf("usage: 703070 config list|get <key>|set <key> <value>")
	}
}
