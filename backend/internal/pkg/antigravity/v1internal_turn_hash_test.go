//go:build unit

package antigravity

import (
	"encoding/json"
	"testing"
)

func TestHashModelTurn_StreamedFragmentsMatchEchoedText(t *testing.T) {
	streamed := []GeminiPart{{Text: "Hel"}, {Text: "lo"}, {Text: "!"}}
	echoed := []GeminiPart{{Text: "Hello!"}}
	s1, w1 := HashModelTurn(streamed)
	s2, w2 := HashModelTurn(echoed)
	if s1 != s2 || w1 != w2 {
		t.Fatalf("流式分片与整段回显应得到相同哈希: streamed=%s/%s echoed=%s/%s", s1, w1, s2, w2)
	}
}

func TestHashModelTurn_FunctionCallArgsKeyOrderIrrelevant(t *testing.T) {
	a := []GeminiPart{{FunctionCall: &GeminiFunctionCall{Name: "read_file", Args: map[string]any{"path": "a.go", "limit": 10}}}}
	b := []GeminiPart{{FunctionCall: &GeminiFunctionCall{Name: "read_file", Args: map[string]any{"limit": 10, "path": "a.go"}}}}
	s1, _ := HashModelTurn(a)
	s2, _ := HashModelTurn(b)
	if s1 != s2 {
		t.Fatal("args 键顺序不同不应影响哈希")
	}
	c := []GeminiPart{{FunctionCall: &GeminiFunctionCall{Name: "read_file", Args: map[string]any{"path": "b.go", "limit": 10}}}}
	if s3, _ := HashModelTurn(c); s3 == s1 {
		t.Fatal("不同参数应得到不同哈希")
	}
}

func TestHashModelTurn_SignatureDistinguishesIdenticalText(t *testing.T) {
	a := []GeminiPart{{Text: "ok", ThoughtSignature: "sig-a"}}
	b := []GeminiPart{{Text: "ok", ThoughtSignature: "sig-b"}}
	sa, wa := HashModelTurn(a)
	sb, wb := HashModelTurn(b)
	if sa == sb {
		t.Fatal("不同签名应得到不同的强哈希")
	}
	if wa != wb {
		t.Fatal("忽略签名时相同文本应得到相同的弱哈希")
	}
}

func TestModelTurnsFromRequest_ExtractsOnlyModelTurns(t *testing.T) {
	body := []byte(`{"contents":[
		{"role":"user","parts":[{"text":"hi"}]},
		{"role":"model","parts":[{"text":"Hel"},{"text":"lo"}]},
		{"role":"user","parts":[{"text":"again"}]},
		{"role":"model","parts":[{"text":"ok"}]}
	]}`)
	turns := ModelTurnsFromRequestBody(body)
	if len(turns) != 2 {
		t.Fatalf("应提取 2 个 model 轮次: got %d", len(turns))
	}
	if CanonicalModelTurn(turns[0], true) != "t:Hello\n" {
		t.Errorf("第一个轮次文本不匹配: %q", CanonicalModelTurn(turns[0], true))
	}
}

func TestModelTurnsFromClaudeRequest_MatchesGeminiCanonicalForm(t *testing.T) {
	req := &ClaudeRequest{
		Messages: []ClaudeMessage{
			{Role: "user", Content: json.RawMessage(`[{"type":"text","text":"hi"}]`)},
			{Role: "assistant", Content: json.RawMessage(`[{"type":"text","text":"Hel"},{"type":"tool_use","id":"toolu_1","name":"read_file","input":{"path":"a.go","limit":10}}]`)},
			{Role: "user", Content: json.RawMessage(`[{"type":"tool_result","tool_use_id":"toolu_1","content":"file"}]`)},
		},
	}
	turns := ModelTurnsFromClaudeRequest(req)
	if len(turns) != 1 {
		t.Fatalf("应提取 1 个 assistant 轮次: got %d", len(turns))
	}
	// 上游流式分片形式（text 分两帧、functionCall 单帧）必须与客户端回显形式得到同一哈希
	upstream := []GeminiPart{{Text: "Hel"}, {FunctionCall: &GeminiFunctionCall{ID: "toolu_1", Name: "read_file", Args: map[string]any{"limit": 10, "path": "a.go"}}}}
	s1, w1 := HashModelTurn(turns[0])
	s2, w2 := HashModelTurn(upstream)
	if s1 != s2 || w1 != w2 {
		t.Fatalf("Claude 回显与上游分片应得到相同哈希: %s/%s vs %s/%s", s1, w1, s2, w2)
	}
}
