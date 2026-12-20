// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
)

// LM Studio's OpenAI endpoint accepts a different vocabulary from its native
// model metadata. Keep template arguments and historical tool calls intact.
func studioChatBody(body []byte, lookup func() effortSupport) []byte {
	if !bytes.Contains(body, []byte("reasoning_effort")) && !bytes.Contains(body, []byte("tool_choice")) {
		return body
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil {
		return body
	}
	changed := false
	var effort string
	if json.Unmarshal(obj["reasoning_effort"], &effort) == nil && effort != "" {
		mapped := lookup().choose(effort)
		switch mapped {
		case "off":
			mapped = "none"
		case "max":
			mapped = "xhigh"
		}
		if mapped != effort {
			obj["reasoning_effort"], _ = json.Marshal(mapped)
			changed = true
		}
	}
	if tool := studioNamedTool(obj["tool_choice"], obj["tools"]); tool != nil {
		obj["tools"], _ = json.Marshal([]json.RawMessage{tool})
		obj["tool_choice"] = json.RawMessage(`"required"`)
		changed = true
	}
	if !changed {
		return body
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}

func studioNamedTool(choice, tools json.RawMessage) json.RawMessage {
	type named struct {
		Type     string
		Function struct{ Name string }
	}
	var want named
	var definitions []json.RawMessage
	if json.Unmarshal(choice, &want) != nil || want.Type != "function" || want.Function.Name == "" || json.Unmarshal(tools, &definitions) != nil {
		return nil
	}
	var match json.RawMessage
	for _, raw := range definitions {
		var tool named
		if json.Unmarshal(raw, &tool) != nil {
			return nil
		}
		if tool == want {
			if match != nil {
				return nil
			}
			match = raw
		}
	}
	return match
}

// Engine errors can echo arbitrary input. Emit only fixed categories and
// restore the body for the client, including any unread suffix.
func reportStudioRejection(resp *http.Response) {
	category := "other"
	if resp.Body != nil && resp.Header.Get("Content-Encoding") == "" {
		prefix, err := io.ReadAll(io.LimitReader(resp.Body, 8192))
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(prefix), resp.Body), resp.Body}
		if err == nil {
			category = studioRejectionCategory(prefix)
		}
	}
	slog.Warn("LM Studio rejected chat request", "category", category)
}

func studioRejectionCategory(data []byte) string {
	var envelope struct{ Error json.RawMessage }
	if json.Unmarshal(data, &envelope) != nil {
		return "other"
	}
	var detail struct{ Param, Code, Message string }
	if json.Unmarshal(envelope.Error, &detail) != nil {
		_ = json.Unmarshal(envelope.Error, &detail.Message)
	}
	text := strings.ToLower(detail.Param + " " + detail.Code + " " + detail.Message)
	for _, field := range []string{"reasoning_effort", "tool_choice", "tool_calls", "tools", "context", "max_tokens", "messages", "response_format", "temperature", "invalid_json", "stream_options", "model", "reasoning", "tool", "token", "schema", "content", "parameter"} {
		if strings.Contains(text, field) {
			return field
		}
	}
	return "other"
}
