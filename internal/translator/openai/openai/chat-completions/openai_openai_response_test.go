package chat_completions

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
)

func TestConvertOpenAIResponseToOpenAIDropsChunksAfterDone(t *testing.T) {
	var param any
	ctx := context.Background()

	first := ConvertOpenAIResponseToOpenAI(ctx, "m", nil, nil, []byte(`data: {"id":"x","choices":[]}`), &param)
	if len(first) != 1 || !bytes.Contains(first[0], []byte(`"id":"x"`)) {
		t.Fatalf("first chunk = %v", first)
	}

	done := ConvertOpenAIResponseToOpenAI(ctx, "m", nil, nil, []byte("data: [DONE]"), &param)
	if len(done) != 0 {
		t.Fatalf("DONE should yield no output, got %v", done)
	}
	if doneFlag, ok := param.(bool); !ok || !doneFlag {
		t.Fatalf("param after DONE = %#v, want true", param)
	}

	trailing := ConvertOpenAIResponseToOpenAI(ctx, "m", nil, nil, []byte(`data: {"choices":[],"cost":"0"}`), &param)
	if len(trailing) != 0 {
		t.Fatalf("post-DONE chunk should be dropped, got %v", trailing)
	}
}

func TestConvertOpenAIResponseToOpenAIPassthroughWithoutDone(t *testing.T) {
	var param any
	out := ConvertOpenAIResponseToOpenAI(context.Background(), "m", nil, nil, []byte(`{"id":"y"}`), &param)
	if len(out) != 1 || !bytes.Equal(out[0], []byte(`{"id":"y"}`)) {
		t.Fatalf("out = %v", out)
	}
}

func TestFlattenMistralContentListNonStream(t *testing.T) {
	raw := []byte(`{"id":"a","choices":[{"index":0,"message":{"role":"assistant","content":[{"type":"thinking","thinking":[{"type":"text","text":"hmm "}],"closed":true},{"type":"text","text":"PONG"}]},"finish_reason":"stop"}],"usage":{"total_tokens":12}}`)
	out := ConvertOpenAIResponseToOpenAINonStream(context.Background(), "m", nil, nil, raw, nil)
	var d struct {
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				Reasoning string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &d); err != nil {
		t.Fatal(err, string(out))
	}
	if m := d.Choices[0].Message; m.Content != "PONG" || m.Reasoning != "hmm " {
		t.Fatalf("got %+v from %s", m, out)
	}
}

func TestFlattenMistralContentListStreamDelta(t *testing.T) {
	var param any
	raw := []byte(`data: {"id":"a","choices":[{"index":0,"delta":{"content":[{"type":"thinking","thinking":[{"type":"text","text":"x"}]},{"type":"text","text":"PO"}]}}]}`)
	out := ConvertOpenAIResponseToOpenAI(context.Background(), "m", nil, nil, raw, &param)
	if len(out) != 1 || !bytes.Contains(out[0], []byte(`"content":"PO"`)) || !bytes.Contains(out[0], []byte(`"reasoning_content":"x"`)) {
		t.Fatalf("out = %s", out)
	}
}

func TestPlainContentUntouched(t *testing.T) {
	raw := []byte(`{"choices":[{"delta":{"content":"hi"}}]}`)
	if out := flattenContentLists(raw); !bytes.Equal(out, raw) {
		t.Fatalf("changed: %s", out)
	}
}
