package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// flexText accepts either a plain string or OpenAI-style content parts.
type flexText string

func (f *flexText) UnmarshalJSON(b []byte) error {
	var str string
	if err := json.Unmarshal(b, &str); err == nil {
		*f = flexText(str)
		return nil
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(b, &parts); err == nil {
		var sb strings.Builder
		for _, part := range parts {
			sb.WriteString(part.Text)
		}
		*f = flexText(sb.String())
		return nil
	}
	*f = ""
	return nil
}

type chatMessage struct {
	Role       string     `json:"role"`
	Content    flexText   `json:"content,omitempty"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func runLLMChat(userText string, history *[]map[string]any) error {
	cfg := loadConfig()
	key := loadLLMKey()
	if key == "" {
		return fmt.Errorf("no LLM API key configured")
	}
	base := cfg.LLMBaseURL
	if base == "" {
		base = "https://api.703070.xyz/v1"
	}
	model := cfg.LLMModel
	if model == "" {
		model = "auto"
	}
	*history = append(*history, map[string]any{"role": "user", "content": userText})
	appendHistory("user", userText)

	for step := 0; step < 12; step++ {
		payload := map[string]any{
			"model":    model,
			"messages": *history,
			"tools":    toolDefinitions(),
		}
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		req, err := http.NewRequest(http.MethodPost, strings.TrimRight(base, "/")+"/chat/completions", bytes.NewReader(b))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("User-Agent", appName+"/"+Version)
		client := &http.Client{Timeout: 5 * time.Minute}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			hint := ""
			switch resp.StatusCode {
			case 401, 403:
				hint = " (gateway key rejected — run '703070 login' again or check AGENT_LLM_API_KEY)"
			case 429:
				hint = " (rate limited by the gateway — wait a minute and retry)"
			}
			return fmt.Errorf("LLM request failed: HTTP %d%s: %s", resp.StatusCode, hint, truncateRunes(strings.TrimSpace(string(body)), 1000))
		}
		var cr chatResponse
		if err := json.Unmarshal(body, &cr); err != nil {
			return err
		}
		if cr.Error != nil && cr.Error.Message != "" {
			return fmt.Errorf("LLM error: %s", cr.Error.Message)
		}
		if len(cr.Choices) == 0 {
			return fmt.Errorf("LLM returned no choices")
		}
		msg := cr.Choices[0].Message
		assistant := map[string]any{"role": "assistant"}
		if string(msg.Content) != "" {
			assistant["content"] = string(msg.Content)
		}
		if len(msg.ToolCalls) > 0 {
			rawCalls := make([]any, 0, len(msg.ToolCalls))
			for _, tc := range msg.ToolCalls {
				rawCalls = append(rawCalls, map[string]any{
					"id":   tc.ID,
					"type": "function",
					"function": map[string]any{
						"name":      tc.Function.Name,
						"arguments": tc.Function.Arguments,
					},
				})
			}
			assistant["tool_calls"] = rawCalls
		}
		*history = append(*history, assistant)

		if len(msg.ToolCalls) == 0 {
			if strings.TrimSpace(string(msg.Content)) != "" {
				fmt.Println(string(msg.Content))
				appendHistory("assistant", string(msg.Content))
			}
			return nil
		}
		for _, tc := range msg.ToolCalls {
			args := map[string]any{}
			if strings.TrimSpace(tc.Function.Arguments) != "" {
				_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
			}
			fmt.Printf("[tool] %s\n", tc.Function.Name)
			result := executeTool(tc.Function.Name, args)
			appendHistory("tool", tc.Function.Name+": "+result)
			*history = append(*history, map[string]any{
				"role":         "tool",
				"tool_call_id": tc.ID,
				"name":         tc.Function.Name,
				"content":      result,
			})
		}
	}
	fmt.Println("[agent stopped after 12 tool steps]")
	return nil
}
