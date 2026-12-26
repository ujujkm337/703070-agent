package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var stdinReader *bufio.Reader

func confirm(prompt string) bool {
	if stdinReader == nil {
		stdinReader = bufio.NewReader(os.Stdin)
	}
	fmt.Printf("%s [y/N] ", prompt)
	line, err := stdinReader.ReadString('\n')
	if err != nil && line == "" {
		return false
	}
	line = strings.TrimSpace(strings.ToLower(line))
	return line == "y" || line == "yes"
}

func toolDefinitions() []any {
	str := map[string]any{"type": "string"}
	return []any{
		map[string]any{
			"name":        "read_file",
			"description": "Read a text file inside the current project directory.",
			"parameters": map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": str},
				"required":   []string{"path"},
			},
		},
		map[string]any{
			"name":        "list_files",
			"description": "List files in a directory inside the current project.",
			"parameters": map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": str},
			},
		},
		map[string]any{
			"name":        "write_file",
			"description": "Write a text file inside the current project. Requires user confirmation.",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":    str,
					"content": str,
				},
				"required": []string{"path", "content"},
			},
		},
		map[string]any{
			"name":        "run_command",
			"description": "Run a shell command in the current project directory. Requires user confirmation.",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"command": str,
				},
				"required": []string{"command"},
			},
		},
		map[string]any{
			"name":        "search_files",
			"description": "Search file contents for a text substring inside the current project.",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": str,
					"path":  str,
				},
				"required": []string{"query"},
			},
		},
		map[string]any{
			"name":        "git_status",
			"description": "Show git status in the current directory.",
			"parameters": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
	}
}

func executeTool(name string, args map[string]any) string {
	cwd, err := os.Getwd()
	if err != nil {
		return "error: " + err.Error()
	}
	getStr := func(k string) string {
		if v, ok := args[k].(string); ok {
			return v
		}
		return ""
	}
	switch name {
	case "read_file":
		p, err := safePath(cwd, getStr("path"))
		if err != nil {
			return "error: " + err.Error()
		}
		info, err := os.Stat(p)
		if err != nil {
			return "error: " + err.Error()
		}
		if info.Size() > 512*1024 {
			return fmt.Sprintf("error: file too large (%d bytes; limit 512 KiB)", info.Size())
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return "error: " + err.Error()
		}
		return truncateRunes(string(b), 30000)
	case "list_files":
		p, err := safePath(cwd, getStr("path"))
		if err != nil {
			return "error: " + err.Error()
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return "error: " + err.Error()
		}
		var sb strings.Builder
		for _, e := range entries {
			kind := "file"
			if e.IsDir() {
				kind = "dir"
			}
			sb.WriteString(fmt.Sprintf("%s\t%s\n", kind, e.Name()))
		}
		return truncateRunes(sb.String(), 10000)
	case "write_file":
		p, err := safePath(cwd, getStr("path"))
		if err != nil {
			return "error: " + err.Error()
		}
		content := getStr("content")
		if len(content) > 1024*1024 {
			return "error: content too large (limit 1 MiB)"
		}
		oldContent := ""
		if old, err := os.ReadFile(p); err == nil {
			oldContent = string(old)
		}
		diff := unifiedDiff(oldContent, content, getStr("path"))
		if diff != "(no changes)" {
			fmt.Println(truncateRunes(diff, 12000))
		}
		if !confirm(fmt.Sprintf("Write %d bytes to %s?", len(content), getStr("path"))) {
			return "user declined write_file"
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "error: " + err.Error()
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return "error: " + err.Error()
		}
		return fmt.Sprintf("wrote %s (%d bytes)", getStr("path"), len(content))
	case "run_command":
		cmdStr := strings.TrimSpace(getStr("command"))
		if cmdStr == "" {
			return "error: empty command"
		}
		if !confirmCommand(cmdStr) {
			return "user declined run_command"
		}
		return runShell(cwd, cmdStr)
	case "search_files":
		query := getStr("query")
		if query == "" {
			return "error: empty query"
		}
		root := cwd
		if pth := getStr("path"); pth != "" {
			p, err := safePath(cwd, pth)
			if err != nil {
				return "error: " + err.Error()
			}
			root = p
		}
		var hits []string
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				if info != nil && info.IsDir() && (info.Name() == ".git" || info.Name() == "node_modules") {
					return filepath.SkipDir
				}
				return nil
			}
			if info.Size() > 1<<20 {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			for i, line := range strings.Split(string(b), "\n") {
				if strings.Contains(line, query) {
					rel, _ := filepath.Rel(cwd, path)
					hits = append(hits, fmt.Sprintf("%s:%d: %s", rel, i+1, truncateRunes(line, 200)))
					if len(hits) >= 100 {
						return filepath.SkipAll
					}
				}
			}
			return nil
		})
		if len(hits) == 0 {
			return "no matches"
		}
		return strings.Join(hits, "\n")
	case "git_status":
		return runShell(cwd, "git status --short --branch")
	default:
		return "error: unknown tool " + name
	}
}

func shellCommand(ctx context.Context, dir, command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		c := exec.CommandContext(ctx, "cmd", "/C", command)
		c.Dir = dir
		return c
	}
	c := exec.CommandContext(ctx, "sh", "-c", command)
	c.Dir = dir
	return c
}

func runShell(dir, command string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := shellCommand(ctx, dir, command)
	out, err := cmd.CombinedOutput()
	s := truncateRunes(string(out), 30000)
	if err != nil {
		return fmt.Sprintf("exit error: %v\n%s", err, s)
	}
	if s == "" {
		return "(no output)"
	}
	return s
}
