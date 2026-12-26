package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ---------- unified diff (LCS based, capped) ----------

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Split(s, "\n")
}

func unifiedDiff(oldText, newText, path string) string {
	if oldText == newText {
		return "(no changes)"
	}
	a := splitLines(oldText)
	b := splitLines(newText)
	if len(a) > 2000 || len(b) > 2000 || len(a)*len(b) > 4_000_000 {
		return fmt.Sprintf("(file too large for a full diff: %d -> %d lines)", len(a), len(b))
	}
	// LCS table lengths.
	dp := make([][]int, len(a)+1)
	for i := range dp {
		dp[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("--- a/%s\n+++ b/%s\n@@\n", path, path))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			sb.WriteString(" " + a[i] + "\n")
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			sb.WriteString("-" + a[i] + "\n")
			i++
		default:
			sb.WriteString("+" + b[j] + "\n")
			j++
		}
	}
	for ; i < len(a); i++ {
		sb.WriteString("-" + a[i] + "\n")
	}
	for ; j < len(b); j++ {
		sb.WriteString("+" + b[j] + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// ---------- dangerous command guard ----------

var dangerousPatterns = []struct {
	re     *regexp.Regexp
	reason string
}{
	{regexp.MustCompile(`\brm\b[^|;&]*(-[a-z]*r[a-z]*f|-)[^|;&]*(\s/|/~|\$HOME|\*|\.\s*$)`), "recursive force delete"},
	{regexp.MustCompile(`\brm\b[^|;&]*-[a-z]*r`), "recursive delete"},
	{regexp.MustCompile(`\bmkfs\b`), "filesystem formatting"},
	{regexp.MustCompile(`\bdd\b[^|;&]*of=/dev/`), "raw disk write"},
	{regexp.MustCompile(`>\s*/dev/(sd|nvme|hd|xvd)`), "raw disk write"},
	{regexp.MustCompile(`\b(shutdown|reboot|poweroff|halt)\b`), "system power control"},
	{regexp.MustCompile(`\binit\s+[06]\b`), "system power control"},
	{regexp.MustCompile(`:\(\)\s*\{`), "fork bomb"},
	{regexp.MustCompile(`\b(curl|wget)\b[^|]*\|\s*(sudo\s+)?(sh|bash|zsh)\b`), "piping remote script into a shell"},
	{regexp.MustCompile(`\bsudo\s+rm\b`), "sudo delete"},
	{regexp.MustCompile(`\bchmod\b[^|;&]*777[^|;&]*\s/(etc|usr|bin|sbin|var|home)(\s|$)`), "chmod on system paths"},
	{regexp.MustCompile(`\bchown\b[^|;&]*-R[^|;&]*\s/(\s|$)`), "recursive chown on /"},
	{regexp.MustCompile(`\bkill\s+-9\s+-1\b`), "kill all processes"},
	{regexp.MustCompile(`>\s*/etc/(passwd|shadow|sudoers)`), "overwriting system auth files"},
}

func dangerousReason(command string) string {
	lower := strings.ToLower(command)
	for _, p := range dangerousPatterns {
		if p.re.MatchString(lower) {
			return p.reason
		}
	}
	return ""
}

// confirmCommand asks for a normal y/N, or a typed YES for dangerous commands.
func confirmCommand(command string) bool {
	reason := dangerousReason(command)
	if stdinReader == nil {
		stdinReader = bufio.NewReader(os.Stdin)
	}
	if reason == "" {
		return confirm(fmt.Sprintf("Run command? %s", command))
	}
	fmt.Printf("\n⚠ Dangerous command (%s): %s\n", reason, command)
	fmt.Print("Type YES (uppercase) to run, anything else cancels: ")
	line, err := stdinReader.ReadString('\n')
	if err != nil && line == "" {
		return false
	}
	return strings.TrimSpace(line) == "YES"
}

// ---------- persistent session history ----------

var currentRunID string

func initRunID() string {
	if currentRunID == "" {
		currentRunID = fmt.Sprintf("%s-%d", time.Now().Format("20060102-150405"), os.Getpid())
	}
	return currentRunID
}

type historyEvent struct {
	TS      string `json:"ts"`
	RunID   string `json:"run_id"`
	Role    string `json:"role"`
	Content string `json:"content"`
	CWD     string `json:"cwd,omitempty"`
}

func historyPath() (string, error) {
	d, err := ensureConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "sessions.jsonl"), nil
}

func appendHistory(role, content string) {
	if strings.TrimSpace(content) == "" {
		return
	}
	p, err := historyPath()
	if err != nil {
		return
	}
	cwd, _ := os.Getwd()
	ev := historyEvent{
		TS:      time.Now().Format(time.RFC3339),
		RunID:   initRunID(),
		Role:    role,
		Content: truncateRunes(content, 4000),
		CWD:     cwd,
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

func loadHistoryEvents(limit int) []historyEvent {
	p, err := historyPath()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var events []historyEvent
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ev historyEvent
		if json.Unmarshal([]byte(line), &ev) == nil {
			events = append(events, ev)
		}
	}
	if limit > 0 && len(events) > limit {
		events = events[len(events)-limit:]
	}
	return events
}

func printRecentHistory(n int) {
	events := loadHistoryEvents(n)
	if len(events) == 0 {
		fmt.Println("(no session history yet)")
		return
	}
	for _, ev := range events {
		fmt.Printf("[%s %s] %s\n", ev.TS, ev.Role, truncateRunes(ev.Content, 500))
	}
}

// historyMessagesForLLM returns prior user/assistant turns for --continue.
// Tool events are skipped: orphan tool messages are invalid in chat APIs.
func historyMessagesForLLM(limit int) []map[string]any {
	var out []map[string]any
	for _, ev := range loadHistoryEvents(0) {
		if ev.Role != "user" && ev.Role != "assistant" {
			continue
		}
		out = append(out, map[string]any{"role": ev.Role, "content": ev.Content})
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}
