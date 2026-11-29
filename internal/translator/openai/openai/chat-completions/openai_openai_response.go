// Package chat_completions provides passthrough response translation for OpenAI Chat Completions.
// It normalizes OpenAI-compatible SSE lines by stripping the "data:" prefix and dropping "[DONE]".
package chat_completions

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
)

// flattenContentLists rewrites any choices[].message.content or choices[].delta.content that is a list of
// typed parts (Mistral reasoning models answer this way) into a plain string `content` made of the `text`
// parts, plus `reasoning_content` made of the `thinking` parts. A payload with no such list is returned
// byte for byte, so ordinary upstreams are untouched.
func flattenContentLists(raw []byte) []byte {
	if !bytes.Contains(raw, []byte(`"content":[`)) && !bytes.Contains(raw, []byte(`"content": [`)) {
		return raw
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return raw
	}
	choices, _ := doc["choices"].([]any)
	changed := false
	for _, c := range choices {
		choice, _ := c.(map[string]any)
		for _, key := range []string{"message", "delta"} {
			msg, _ := choice[key].(map[string]any)
			parts, ok := msg["content"].([]any)
			if !ok {
				continue
			}
			var text, thinking strings.Builder
			collectParts(parts, &text, &thinking)
			msg["content"] = text.String()
			if thinking.Len() > 0 {
				prior, _ := msg["reasoning_content"].(string)
				msg["reasoning_content"] = prior + thinking.String()
			}
			changed = true
		}
	}
	if !changed {
		return raw
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return raw
	}
	return out
}

func collectParts(parts []any, text, thinking *strings.Builder) {
	for _, p := range parts {
		part, _ := p.(map[string]any)
		switch part["type"] {
		case "thinking", "reasoning":
			inner := part["thinking"]
			if inner == nil {
				inner = part["reasoning"]
			}
			collectThinking(inner, thinking)
		case "text", "output_text":
			if s, ok := part["text"].(string); ok {
				text.WriteString(s)
			}
		}
	}
}

func collectThinking(v any, out *strings.Builder) {
	switch t := v.(type) {
	case string:
		out.WriteString(t)
	case []any:
		for _, e := range t {
			collectThinking(e, out)
		}
	case map[string]any:
		if s, ok := t["text"].(string); ok {
			out.WriteString(s)
		}
	}
}

// ConvertOpenAIResponseToOpenAI normalizes a single chunk of an OpenAI-compatible streaming response.
// If the chunk is an SSE "data:" line, the prefix is stripped and the remaining JSON payload is returned.
// The "[DONE]" marker yields no output.
//
// Parameters:
//   - ctx: The context for the request, used for cancellation and timeout handling
//   - modelName: The name of the model being used for the response (unused in current implementation)
//   - rawJSON: The raw JSON response from the OpenAI API
//   - param: A pointer to a parameter object for maintaining state between calls
//
// Returns:
//   - [][]byte: A slice of JSON payload chunks in OpenAI format.
func ConvertOpenAIResponseToOpenAI(_ context.Context, _ string, originalRequestRawJSON, requestRawJSON, rawJSON []byte, param *any) [][]byte {
	if param != nil {
		if done, ok := (*param).(bool); ok && done {
			// Drop any chunks that arrive after the terminal [DONE] marker.
			return [][]byte{}
		}
	}
	if bytes.HasPrefix(rawJSON, []byte("data:")) {
		rawJSON = bytes.TrimSpace(rawJSON[5:])
	}
	if bytes.Equal(rawJSON, []byte("[DONE]")) {
		if param != nil {
			*param = true
		}
		return [][]byte{}
	}
	return [][]byte{flattenContentLists(rawJSON)}
}

// ConvertOpenAIResponseToOpenAINonStream passes through a non-streaming OpenAI response.
//
// Parameters:
//   - ctx: The context for the request, used for cancellation and timeout handling
//   - modelName: The name of the model being used for the response
//   - rawJSON: The raw JSON response from the OpenAI API
//   - param: A pointer to a parameter object for the conversion
//
// Returns:
//   - []byte: The OpenAI-compatible JSON response.
func ConvertOpenAIResponseToOpenAINonStream(ctx context.Context, modelName string, originalRequestRawJSON, requestRawJSON, rawJSON []byte, param *any) []byte {
	return flattenContentLists(rawJSON)
}
