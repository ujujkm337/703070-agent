package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type User struct {
	Username string `json:"username"`
	ID       string `json:"id"`
	Email    string `json:"email"`
	Name     string `json:"name"`
}

type deviceStartResponse struct {
	Code            string `json:"code"`
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURL string `json:"verification_url"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

type devicePollResponse struct {
	Status      string `json:"status"`
	Token       string `json:"token,omitempty"`
	AccessToken string `json:"access_token,omitempty"`
	TokenType   string `json:"token_type,omitempty"`
	ExpiresAt   string `json:"expires_at,omitempty"`
	User        *User  `json:"user,omitempty"`
	Error       string `json:"error,omitempty"`
	Message     string `json:"message,omitempty"`
}

// resolvedAPIBase is set by loginFlow when a fallback host had to be used;
// apiDo then keeps talking to that host for the rest of the process.
var resolvedAPIBase string

func effectiveAPIBase() string {
	if resolvedAPIBase != "" {
		return resolvedAPIBase
	}
	return loadConfig().APIURL
}

func apiCandidates(cfg Config) []string {
	// An explicit AGENT_API_URL always wins and disables the fallback.
	if strings.TrimSpace(os.Getenv("AGENT_API_URL")) != "" {
		return []string{cfg.APIURL}
	}
	out := []string{cfg.APIURL}
	if cfg.APIURL == defaultAPIURL {
		out = append(out, fallbackAPIURL)
	}
	return out
}

func apiDo(method, path string, body any, token string) (int, []byte, error) {
	return apiDoWithBase(method, path, body, token, effectiveAPIBase(), 30*time.Second)
}

func apiDoWithBase(method, path string, body any, token, base string, timeout time.Duration) (int, []byte, error) {
	url := strings.TrimRight(base, "/") + path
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
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", appName+"/"+Version)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	return resp.StatusCode, b, err
}

func fetchMe(token string) (*User, int, error) {
	status, b, err := apiDo(http.MethodGet, "/api/agent/me", nil, token)
	if err != nil {
		return nil, status, err
	}
	if status < 200 || status >= 300 {
		return nil, status, fmt.Errorf("HTTP %d: %s", status, strings.TrimSpace(string(b)))
	}
	var wrapped struct {
		OK   bool `json:"ok"`
		User User `json:"user"`
	}
	if err := json.Unmarshal(b, &wrapped); err != nil {
		return nil, status, err
	}
	if wrapped.User.Username == "" {
		// Tolerate a bare user object.
		var u User
		if err := json.Unmarshal(b, &u); err != nil {
			return nil, status, err
		}
		return &u, status, nil
	}
	return &wrapped.User, status, nil
}

func loginFlow() error {
	cfg := loadConfig()
	candidates := apiCandidates(cfg)
	fmt.Printf("Starting login via %s ...\n", cfg.APIURL)
	var start deviceStartResponse
	var usedBase string
	var lastErr error
	for _, cand := range candidates {
		fmt.Printf("Requesting a one-time device code from %s ...\n", cand)
		status, b, err := apiDoWithBase(http.MethodPost, "/api/agent/device", map[string]any{}, "", cand, 8*time.Second)
		if err != nil {
			lastErr = err
			fmt.Printf("  unreachable: %v\n", err)
			continue
		}
		if status < 200 || status >= 300 {
			lastErr = fmt.Errorf("HTTP %d: %s", status, strings.TrimSpace(string(b)))
			fmt.Printf("  failed: HTTP %d\n", status)
			continue
		}
		var parsed deviceStartResponse
		if err := json.Unmarshal(b, &parsed); err != nil {
			lastErr = err
			continue
		}
		start = parsed
		usedBase = cand
		break
	}
	if usedBase == "" {
		return fmt.Errorf("could not reach the login server (tried %s): %v (check network/VPN, or run '703070 doctor')", strings.Join(candidates, ", "), lastErr)
	}
	if start.UserCode == "" {
		start.UserCode = start.Code
	}
	if start.DeviceCode == "" {
		start.DeviceCode = start.UserCode
	}
	if start.UserCode == "" || start.DeviceCode == "" {
		return fmt.Errorf("unexpected server response (no device code)")
	}
	resolvedAPIBase = usedBase
	if usedBase != cfg.APIURL {
		cfg.APIURL = usedBase
		if cfg.LLMBaseURL == defaultAPIURL+"/v1" {
			cfg.LLMBaseURL = strings.TrimRight(usedBase, "/") + "/v1"
		}
		_ = saveConfig(cfg)
		fmt.Printf("Saved fallback API host %s in config (reset anytime: 703070 config set api_url %s)\n", usedBase, defaultAPIURL)
	}
	verifyURL := start.VerificationURL
	if verifyURL == "" {
		verifyURL = cfg.APIURL + "/agent?code=" + start.UserCode
	}
	interval := start.Interval
	if interval < 2 {
		interval = 2
	}
	expires := time.Duration(start.ExpiresIn) * time.Second
	if expires <= 0 || expires > 15*time.Minute {
		expires = 10 * time.Minute
	}
	fmt.Println()
	fmt.Println("------------------------------------------------------------")
	fmt.Println("Open this link in your browser to log in:")
	fmt.Println(verifyURL)
	fmt.Printf("Code: %s\n", start.UserCode)
	fmt.Println("(the code is already in the link; if the page asks, enter it manually)")
	fmt.Println("------------------------------------------------------------")
	fmt.Println()
	fmt.Println("Waiting for confirmation in browser...")
	if err := openBrowser(verifyURL); err != nil {
		fmt.Printf("Browser did not open automatically (%v) — copy the link above into your browser.\n", err)
	}

	deadline := time.Now().Add(expires)
	for time.Now().Before(deadline) {
		time.Sleep(time.Duration(interval) * time.Second)
		st, body, err := apiDo(http.MethodPost, "/api/agent/device/"+start.DeviceCode+"/poll", map[string]any{}, "")
		if err != nil {
			fmt.Printf("\rStill waiting... (%v)      ", err)
			continue
		}
		var poll devicePollResponse
		if err := json.Unmarshal(body, &poll); err != nil {
			printfWaiting()
			continue
		}
		switch poll.Status {
		case "approved":
			token := poll.AccessToken
			if token == "" {
				token = poll.Token
			}
			if token == "" {
				return fmt.Errorf("server approved login but returned no token")
			}
			sess := Session{AccessToken: token, ExpiresAt: poll.ExpiresAt}
			if poll.User != nil {
				sess.Email = poll.User.Username
				sess.UserID = poll.User.Username
				sess.Name = poll.User.Username
			}
			if u, _, err := fetchMe(token); err == nil && u != nil && u.Username != "" {
				sess.Email = u.Username
				sess.UserID = u.Username
				sess.Name = u.Username
			}
			if key, err := fetchGatewayKey(token); err == nil && key != "" {
				_ = saveGatewayKey(key)
			}
			if err := saveSession(sess); err != nil {
				return err
			}
			_ = saveConfig(loadConfig()) // materialize config.json with defaults
			fmt.Printf("\nLogged in")
			if sess.Email != "" {
				fmt.Printf(" as %s", sess.Email)
			}
			if sess.Name != "" {
				fmt.Printf(" (%s)", sess.Name)
			}
			fmt.Println(".")
			return nil
		case "denied", "expired":
			return fmt.Errorf("login %s", poll.Status)
		case "pending":
			printfWaiting()
			continue
		default:
			if st == 401 || st == 403 {
				return fmt.Errorf("login rejected: %s", strings.TrimSpace(string(body)))
			}
			printfWaiting()
		}
	}
	return fmt.Errorf("login timed out; run '703070 login' again")
}

func printfWaiting() {
	fmt.Print("\rWaiting for confirmation in browser...   ")
}

func cmdLogout() error {
	if sess, ok := loadSession(); ok {
		_, _, _ = apiDo(http.MethodPost, "/api/agent/logout", map[string]any{}, sess.AccessToken)
	}
	clearGatewayKey()
	if err := clearSession(); err != nil {
		return err
	}
	fmt.Println("Logged out.")
	return nil
}

func cmdWhoami() error {
	sess, ok := loadSession()
	if !ok {
		fmt.Println("Not logged in. Run: 703070 login")
		return nil
	}
	u, status, err := fetchMe(sess.AccessToken)
	if err != nil {
		fmt.Printf("Session found locally")
		if sess.Email != "" {
			fmt.Printf(" for %s", sess.Email)
		}
		fmt.Printf(" (server check failed: %v, HTTP %d)\n", err, status)
		return nil
	}
	fmt.Printf("username %s\n", u.Username)
	return nil
}

func fetchGatewayKey(deviceToken string) (string, error) {
	status, b, err := apiDo(http.MethodGet, "/api/agent/key", nil, deviceToken)
	if err != nil {
		return "", err
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("HTTP %d: %s", status, strings.TrimSpace(string(b)))
	}
	var r struct {
		Key    string `json:"key"`
		APIKey string `json:"api_key"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", err
	}
	if r.Key != "" {
		return r.Key, nil
	}
	return r.APIKey, nil
}
