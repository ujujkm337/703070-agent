package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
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

type streamToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type streamChunk struct {
	Choices []struct {
		Delta struct {
			Role             string           `json:"role"`
			Content          flexText         `json:"content"`
			ReasoningContent string           `json:"reasoning_content"`
			ToolCalls        []streamToolCall `json:"tool_calls"`
		} `json:"delta"`
		Message *struct {
			Content   flexText         `json:"content"`
			ToolCalls []streamToolCall `json:"tool_calls"`
		} `json:"message"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type toolAccumulator struct {
	id        string
	typ       string
	name      string
	arguments string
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
			"stream":   true,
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
		req.Header.Set("Accept", "text/event-stream, application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("User-Agent", appName+"/"+Version)
		streamCtx, cancelStream := context.WithCancel(context.Background())
		idleTimer := time.AfterFunc(20*time.Second, cancelStream)
		req = req.WithContext(streamCtx)
		client := newHTTPClient(5 * time.Minute)
		resp, err := client.Do(req)
		if err != nil {
			idleTimer.Stop()
			cancelStream()
			return err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			idleTimer.Stop()
			cancelStream()
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			resp.Body.Close()
			hint := ""
			switch resp.StatusCode {
			case 401, 403:
				hint = " (gateway key rejected — run '703070 login' again or check AGENT_LLM_API_KEY)"
			case 429:
				hint = " (rate limited by the gateway — wait a minute and retry)"
			}
			return fmt.Errorf("LLM request failed: HTTP %d%s: %s", resp.StatusCode, hint, truncateRunes(strings.TrimSpace(string(body)), 1000))
		}

		contentType := strings.ToLower(resp.Header.Get("Content-Type"))
		var fullContent strings.Builder
		var printed bool
		toolCalls := map[int]*toolAccumulator{}

		if strings.Contains(contentType, "application/json") {
			body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			resp.Body.Close()
			if err != nil {
				return err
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
			fullContent.WriteString(string(msg.Content))
			for i, tc := range msg.ToolCalls {
				acc := &toolAccumulator{id: tc.ID, typ: tc.Type, name: tc.Function.Name, arguments: tc.Function.Arguments}
				if acc.typ == "" {
					acc.typ = "function"
				}
				toolCalls[i] = acc
			}
			if string(msg.Content) != "" {
				fmt.Print(string(msg.Content))
				printed = true
			}
		} else {
			scanner := bufio.NewScanner(resp.Body)
			scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
			streamErr := error(nil)
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if line == "" || strings.HasPrefix(line, ":") || strings.HasPrefix(line, "event:") {
					continue
				}
				if !strings.HasPrefix(line, "data:") {
					continue
				}
				data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				if data == "" || data == "[DONE]" {
					continue
				}
				var ch streamChunk
				if err := json.Unmarshal([]byte(data), &ch); err != nil {
					continue
				}
				if ch.Error != nil && ch.Error.Message != "" {
					streamErr = fmt.Errorf("LLM error: %s", ch.Error.Message)
					break
				}
				if len(ch.Choices) == 0 {
					continue
				}
				idleTimer.Reset(20 * time.Second)
				choice := ch.Choices[0]
				delta := choice.Delta
				piece := string(delta.Content)
				toolCallsDelta := delta.ToolCalls
				if choice.Message != nil {
					if piece == "" {
						piece = string(choice.Message.Content)
					}
					if len(toolCallsDelta) == 0 {
						toolCallsDelta = choice.Message.ToolCalls
					}
				}
				if piece != "" {
					fullContent.WriteString(piece)
					fmt.Print(piece)
					printed = true
				}
				for _, tc := range toolCallsDelta {
					idx := tc.Index
					acc := toolCalls[idx]
					if acc == nil {
						acc = &toolAccumulator{typ: "function"}
						toolCalls[idx] = acc
					}
					if tc.ID != "" {
						acc.id = tc.ID
					}
					if tc.Type != "" {
						acc.typ = tc.Type
					}
					if tc.Function.Name != "" {
						acc.name += tc.Function.Name
					}
					if tc.Function.Arguments != "" {
						acc.arguments += tc.Function.Arguments
					}
				}
				if choice.FinishReason != nil && *choice.FinishReason != "" {
					break
				}
			}
			idleTimer.Stop()
			cancelStream()
			if err := scanner.Err(); err != nil && streamErr == nil {
				streamErr = err
			}
			resp.Body.Close()
			if streamErr != nil {
				if fullContent.Len() > 0 {
					// Some proxies/edge connections reset right after the final chunk;
					// if we already received content, treat it as success.
					streamErr = nil
				} else {
					return streamErr
				}
			}
		}
		if printed {
			fmt.Println()
		}

		assistant := map[string]any{"role": "assistant"}
		contentStr := fullContent.String()
		if contentStr != "" {
			assistant["content"] = contentStr
		}
		ordered := make([]int, 0, len(toolCalls))
		for idx := range toolCalls {
			ordered = append(ordered, idx)
		}
		sort.Ints(ordered)
		if len(ordered) > 0 {
			rawCalls := make([]any, 0, len(ordered))
			for _, idx := range ordered {
				acc := toolCalls[idx]
				if acc.name == "" {
					continue
				}
				if acc.id == "" {
					acc.id = fmt.Sprintf("call_%d_%d", step, idx)
				}
				rawCalls = append(rawCalls, map[string]any{
					"id":   acc.id,
					"type": "function",
					"function": map[string]any{
						"name":      acc.name,
						"arguments": acc.arguments,
					},
				})
			}
			if len(rawCalls) > 0 {
				assistant["tool_calls"] = rawCalls
			}
		}
		*history = append(*history, assistant)

		if len(ordered) == 0 {
			if strings.TrimSpace(contentStr) != "" {
				appendHistory("assistant", contentStr)
			}
			return nil
		}
		for _, idx := range ordered {
			acc := toolCalls[idx]
			if acc.name == "" {
				continue
			}
			args := map[string]any{}
			if strings.TrimSpace(acc.arguments) != "" {
				_ = json.Unmarshal([]byte(acc.arguments), &args)
			}
			fmt.Printf("[tool] %s\n", acc.name)
			result := executeTool(acc.name, args)
			appendHistory("tool", acc.name+": "+result)
			*history = append(*history, map[string]any{
				"role":         "tool",
				"tool_call_id": acc.id,
				"name":         acc.name,
				"content":      result,
			})
		}
	}
	fmt.Println("[agent stopped after 12 tool steps]")
	return nil
}
