package antigravity

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
)

// 本文件实现"会话身份识别"：用我们自己返回给客户端的回答作为会话身份证。
// 客户端每一轮都会把历史中的 assistant 回答原样重发回来，其中包含我们上一轮生成的内容；
// 对这些内容做归一化哈希，就能把同一会话的后续请求关联回同一个 trajectory。

// CanonicalModelTurn 把一个 model 轮次的 parts 归一化为可哈希的字符串。
// 归一化规则（请求侧与响应侧必须一致）：
//   - 普通 text 片段按顺序拼接为一个字符串（流式分片与客户端回显的整段文本得到相同结果）
//   - functionCall 记为 name + 规范化 JSON(args) + id
//   - thoughtSignature 单独按顺序列出，与所在片段位置无关
//
// includeSignatures 为 false 时忽略 thoughtSignature（客户端丢弃签名时的降级匹配）。
func CanonicalModelTurn(parts []GeminiPart, includeSignatures bool) string {
	var b strings.Builder
	var text strings.Builder
	var sigs []string
	flushText := func() {
		if text.Len() > 0 {
			b.WriteString("t:")
			b.WriteString(text.String())
			b.WriteByte('\n')
			text.Reset()
		}
	}
	for _, p := range parts {
		if p.Text != "" {
			text.WriteString(p.Text)
		}
		if sig := strings.TrimSpace(p.ThoughtSignature); sig != "" && includeSignatures {
			sigs = append(sigs, sig)
		}
		if p.FunctionCall != nil {
			flushText()
			args, _ := json.Marshal(p.FunctionCall.Args)
			b.WriteString("f:")
			b.WriteString(p.FunctionCall.Name)
			b.WriteByte(':')
			b.Write(args)
			b.WriteByte(':')
			b.WriteString(p.FunctionCall.ID)
			b.WriteByte('\n')
		}
	}
	flushText()
	for _, sig := range sigs {
		b.WriteString("s:")
		b.WriteString(sig)
		b.WriteByte('\n')
	}
	return b.String()
}

// HashModelTurn 返回 (含签名哈希, 不含签名哈希)。
func HashModelTurn(parts []GeminiPart) (strong, weak string) {
	sum := sha256.Sum256([]byte(CanonicalModelTurn(parts, true)))
	strong = hex.EncodeToString(sum[:])
	sum = sha256.Sum256([]byte(CanonicalModelTurn(parts, false)))
	weak = hex.EncodeToString(sum[:])
	return strong, weak
}

// modelTurnsFromContents 从 Gemini 请求的 contents 中按顺序提取每个 model 轮次的 parts。
func modelTurnsFromContents(contents []any) [][]GeminiPart {
	var turns [][]GeminiPart
	for _, raw := range contents {
		content, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		role, _ := content["role"].(string)
		if !strings.EqualFold(role, "model") {
			continue
		}
		rawParts, _ := content["parts"].([]any)
		if len(rawParts) == 0 {
			continue
		}
		encoded, err := json.Marshal(rawParts)
		if err != nil {
			continue
		}
		var parts []GeminiPart
		if err := json.Unmarshal(encoded, &parts); err != nil {
			continue
		}
		turns = append(turns, parts)
	}
	return turns
}

// ModelTurnsFromRequest 从 Gemini 格式请求体（map）中提取 model 轮次。
func ModelTurnsFromRequest(request map[string]any) [][]GeminiPart {
	contents, _ := request["contents"].([]any)
	return modelTurnsFromContents(contents)
}

// ModelTurnsFromRequestBody 从 Gemini 格式请求体 JSON 中提取 model 轮次。
func ModelTurnsFromRequestBody(body []byte) [][]GeminiPart {
	var request map[string]any
	if err := json.Unmarshal(body, &request); err != nil {
		return nil
	}
	return ModelTurnsFromRequest(request)
}

// ModelTurnsFromClaudeRequest 从 Claude 格式请求中提取 assistant 轮次并转换为 Gemini parts，
// 与响应侧（上游 Gemini 格式）使用同一套归一化规则。
func ModelTurnsFromClaudeRequest(req *ClaudeRequest) [][]GeminiPart {
	if req == nil {
		return nil
	}
	var turns [][]GeminiPart
	for _, msg := range req.Messages {
		if !strings.EqualFold(msg.Role, "assistant") {
			continue
		}
		var items []ClaudeContentItem
		if err := json.Unmarshal(msg.Content, &items); err != nil {
			continue
		}
		var parts []GeminiPart
		for _, item := range items {
			switch item.Type {
			case "text":
				parts = append(parts, GeminiPart{Text: item.Text})
			case "thinking":
				parts = append(parts, GeminiPart{Thought: true, Text: item.Thinking, ThoughtSignature: item.Signature})
			case "tool_use":
				parts = append(parts, GeminiPart{FunctionCall: &GeminiFunctionCall{
					ID:   item.ID,
					Name: item.Name,
					Args: item.Input,
				}})
			}
		}
		if len(parts) > 0 {
			turns = append(turns, parts)
		}
	}
	return turns
}

// WithStep 返回同一条 trajectory 上第 step 步的标识（cascade / trajectory / 起始时间不变）。
func (i V1InternalIdentity) WithStep(step int) V1InternalIdentity {
	next := i
	next.Step = step
	next.RequestID = i.requestIdentifier(step)
	return next
}

func (i V1InternalIdentity) requestIdentifier(step int) string {
	return "agent/" + i.CascadeID + "/" + strconv.FormatInt(i.StartMs, 10) + "/" + i.TrajectoryID + "/" + strconv.Itoa(step)
}
