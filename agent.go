package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func runAgent() error { return runAgentWithOptions(false) }

func runAgentWithOptions(resume bool) error {
	if stdinReader == nil {
		stdinReader = bufio.NewReader(os.Stdin)
	}
	sess, ok := loadSession()
	if !ok {
		fmt.Println("Not logged in — starting login...")
		if err := loginFlow(); err != nil {
			return err
		}
		sess, _ = loadSession()
	} else {
		if u, _, err := fetchMe(sess.AccessToken); err == nil && u != nil {
			sess.Email = u.Username
			sess.Name = u.Username
			_ = saveSession(sess)
		} else {
			fmt.Printf("Warning: could not verify session with server (%v). Continuing locally; run '703070 login' if needed.\n", err)
		}
	}
	cfg := loadConfig()
	fmt.Println()
	fmt.Printf("703070 %s", Version)
	if sess.Email != "" {
		fmt.Printf(" — %s", sess.Email)
	}
	fmt.Println()
	if loadLLMKey() == "" {
		fmt.Println("Local mode: no gateway key yet (login fetches one automatically). Type /help for local commands.")
		fmt.Println("To enable AI chat: set AGENT_LLM_API_KEY or OPENAI_API_KEY, or run: 703070 config set llm_api_key <key>")
	} else {
		fmt.Printf("Model: %s via %s\n", cfg.LLMModel, cfg.LLMBaseURL)
	}
	fmt.Println("Type /help for commands, /exit to quit.")
	fmt.Println()

	initRunID()
	history := []map[string]any{
		{
			"role": "system",
			"content": "You are 703070, a coding agent running in the user's terminal and current project directory. " +
				"Use tools to read and search files before making claims. File writes and shell commands require user confirmation and are handled by the client. " +
				"Be concise, explain changes briefly, and never ask for secrets or print tokens.",
		},
	}

	if resume {
		prior := historyMessagesForLLM(40)
		history = append(history, prior...)
		fmt.Printf("(resumed %d previous messages)\n", len(prior))
	}

	for {
		fmt.Print("703070> ")
		line, err := stdinReader.ReadString('\n')
		lineTrim := strings.TrimSpace(line)
		if lineTrim == "/clear" {
			history = history[:1]
			fmt.Println("(conversation cleared; saved history is kept — see /history)")
		} else if lineTrim != "" {
			if handled, herr := handleSlash(lineTrim); handled {
				if herr != nil {
					fmt.Println("error:", herr)
				}
				if lineTrim == "/exit" || lineTrim == "/quit" {
					break
				}
			} else if loadLLMKey() != "" {
				if err := runLLMChat(lineTrim, &history); err != nil {
					fmt.Println("error:", err)
					fmt.Println("Tip: check AGENT_LLM_API_KEY / model settings with '703070 doctor'. Type /help for local commands.")
				}
			} else {
				fmt.Println("Local mode (no LLM key): use /read <path>, /ls, /run <command>, /git <args>. Or set an LLM key — see /help.")
			}
		}
		if err != nil {
			break
		}
	}
	return nil
}

func handleSlash(line string) (bool, error) {
	if !strings.HasPrefix(line, "/") {
		return false, nil
	}
	parts := strings.Fields(line)
	cmd := parts[0]
	switch cmd {
	case "/exit", "/quit":
		fmt.Println("Bye.")
		return true, nil
	case "/help":
		fmt.Println(`Commands:
  /help              show this help
  /status            session + config status
  /whoami            show logged-in user
  /read <path>       read a file in the current directory
  /ls [path]         list files
  /run <command>     run a shell command (asks for confirmation)
  /git status|diff|log|add|commit|push ...   run git (mutating commands ask first)
  /login             start login flow again
  /history           show recent saved session history
  /clear             clear the in-memory conversation
  /exit              quit

Just type a task to chat with the AI model (requires an LLM API key).
Local commands always work without a model.`)
		return true, nil
	case "/status":
		cfg := loadConfig()
		sess, ok := loadSession()
		fmt.Printf("api_url: %s\n", cfg.APIURL)
		fmt.Printf("logged_in: %v\n", ok)
		if ok {
			fmt.Printf("username: %s\n", sess.Email)
		}
		fmt.Printf("llm_model: %s\n", cfg.LLMModel)
		fmt.Printf("llm_base_url: %s\n", cfg.LLMBaseURL)
		fmt.Printf("gateway_key: %s\n", maskSecret(loadGatewayKey()))
		fmt.Printf("llm_api_key: %s\n", maskSecret(loadLLMKey()))
		cwd, _ := os.Getwd()
		fmt.Printf("cwd: %s\n", cwd)
		return true, nil
	case "/whoami":
		return true, cmdWhoami()
	case "/history":
		printRecentHistory(20)
		return true, nil
	case "/login":
		return true, loginFlow()
	case "/read":
		if len(parts) < 2 {
			return true, fmt.Errorf("usage: /read <path>")
		}
		cwd, _ := os.Getwd()
		p, err := safePath(cwd, parts[1])
		if err != nil {
			return true, err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return true, err
		}
		fmt.Println(truncateRunes(string(b), 30000))
		return true, nil
	case "/ls":
		cwd, _ := os.Getwd()
		arg := "."
		if len(parts) >= 2 {
			arg = parts[1]
		}
		p, err := safePath(cwd, arg)
		if err != nil {
			return true, err
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return true, err
		}
		for _, e := range entries {
			kind := "file"
			if e.IsDir() {
				kind = "dir"
			}
			fmt.Printf("%s\t%s\n", kind, e.Name())
		}
		return true, nil
	case "/run":
		rest := strings.TrimSpace(strings.TrimPrefix(line, "/run"))
		if rest == "" {
			return true, fmt.Errorf("usage: /run <command>")
		}
		if !confirmCommand(rest) {
			fmt.Println("cancelled")
			return true, nil
		}
		cwd, _ := os.Getwd()
		fmt.Println(runShell(cwd, rest))
		return true, nil
	case "/git":
		rest := strings.Fields(strings.TrimSpace(strings.TrimPrefix(line, "/git")))
		if len(rest) == 0 {
			rest = []string{"status", "--short", "--branch"}
		}
		return true, localGit(rest)
	default:
		fmt.Printf("unknown command %s (type /help)\n", cmd)
		return true, nil
	}
}

func localGit(args []string) error {
	mutating := map[string]bool{
		"add": true, "commit": true, "push": true, "checkout": true, "switch": true,
		"merge": true, "rebase": true, "reset": true, "clean": true, "init": true, "pull": true,
	}
	if mutating[args[0]] && !confirm(fmt.Sprintf("Run git %s ...?", args[0])) {
		fmt.Println("cancelled")
		return nil
	}
	cmd := exec.Command("git", args...)
	out, err := cmd.CombinedOutput()
	if len(out) > 0 {
		fmt.Print(truncateRunes(string(out), 30000))
	}
	if err != nil {
		return err
	}
	return nil
}
