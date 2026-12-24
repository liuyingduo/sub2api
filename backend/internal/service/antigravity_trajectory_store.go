package service

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/gin-gonic/gin"
)

// 会话 → trajectory 映射。
//
// 网关是无状态的，但客户端每一轮都会把历史里我们返回过的回答原样重发回来。
// 把这些回答按统一规则归一化哈希后作为索引，就能把同一会话的后续请求关联回
// 同一个 trajectory，并让 requestId 的步数与 labels.last_step_index 递增，
// 与官方 CLI 的多步会话形态一致。没有命中（新会话、客户端改写了回答、上下文压缩）
// 时退化为新建 trajectory。

const (
	// antigravityTrajectoryTTL 是会话映射的保留时间，与粘性会话一致。
	antigravityTrajectoryTTL = time.Hour
	// antigravityTurnAccumulatorMaxBytes 限制单个请求累积的响应片段大小。
	antigravityTurnAccumulatorMaxBytes = 2 << 20

	antigravityRequestIdentityCtxKey = "antigravity.request_identity"
	antigravityTurnAccumulatorCtxKey = "antigravity.turn_accumulator"
)

// antigravityTrajectoryEntry 记录某个回答哈希对应的 trajectory 及账号。
type antigravityTrajectoryEntry struct {
	accountID int64
	identity  antigravity.V1InternalIdentity
	expires   time.Time
}

// antigravityTrajectoryStore 按"我们返回的回答"索引 trajectory。
type antigravityTrajectoryStore struct {
	mu     sync.Mutex
	strong map[string]*antigravityTrajectoryEntry // hash(含 thoughtSignature)
	weak   map[string]*antigravityTrajectoryEntry // hash(不含 thoughtSignature)
	ttl    time.Duration
	now    func() time.Time
}

func newAntigravityTrajectoryStore() *antigravityTrajectoryStore {
	return &antigravityTrajectoryStore{
		strong: make(map[string]*antigravityTrajectoryEntry),
		weak:   make(map[string]*antigravityTrajectoryEntry),
		ttl:    antigravityTrajectoryTTL,
		now:    time.Now,
	}
}

// Resolve 在请求历史的 model 轮次中从最近往前查找我们返回过的回答；
// 命中则返回该 trajectory 的下一步标识，未命中返回 nil。
func (st *antigravityTrajectoryStore) Resolve(accountID int64, turns [][]antigravity.GeminiPart) *antigravity.V1InternalIdentity {
	if st == nil || accountID == 0 {
		return nil
	}
	now := st.now()
	st.mu.Lock()
	defer st.mu.Unlock()
	for i := len(turns) - 1; i >= 0; i-- {
		if len(turns[i]) == 0 {
			continue
		}
		strong, weak := antigravity.HashModelTurn(turns[i])
		for _, m := range []struct {
			index map[string]*antigravityTrajectoryEntry
			key   string
		}{{st.strong, strong}, {st.weak, weak}} {
			entry, ok := m.index[m.key]
			if !ok {
				continue
			}
			if now.After(entry.expires) {
				delete(m.index, m.key)
				continue
			}
			if entry.accountID != accountID {
				continue
			}
			next := entry.identity.WithStep(entry.identity.Step + 1)
			return &next
		}
	}
	return nil
}

// Record 记录本次请求的回答，供同一会话的下一轮请求匹配。
func (st *antigravityTrajectoryStore) Record(accountID int64, identity antigravity.V1InternalIdentity, parts []antigravity.GeminiPart) {
	if st == nil || accountID == 0 || len(parts) == 0 {
		return
	}
	if identity.TrajectoryID == "" {
		return
	}
	strong, weak := antigravity.HashModelTurn(parts)
	expires := st.now().Add(st.ttl)
	entry := &antigravityTrajectoryEntry{accountID: accountID, identity: identity, expires: expires}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.strong[strong] = entry
	st.weak[weak] = entry
	if len(st.strong) > 4096 {
		st.evictLocked(st.now())
	}
}

func (st *antigravityTrajectoryStore) evictLocked(now time.Time) {
	for k, v := range st.strong {
		if now.After(v.expires) {
			delete(st.strong, k)
		}
	}
	for k, v := range st.weak {
		if now.After(v.expires) {
			delete(st.weak, k)
		}
	}
}

// antigravityRequestIdentity 是一次客户端请求（含其内部重试）使用的 trajectory 标识。
type antigravityRequestIdentity struct {
	accountID  int64
	identity   antigravity.V1InternalIdentity
	aclWritten bool
}

// requestIdentity 返回本次请求使用的 trajectory 标识：同一 gin 上下文内复用，
// 否则按请求历史匹配已有会话，未命中则新建。
func (s *AntigravityGatewayService) requestIdentity(c *gin.Context, accountID int64, turns [][]antigravity.GeminiPart) *antigravityRequestIdentity {
	if c == nil {
		return nil
	}
	if v, ok := c.Get(antigravityRequestIdentityCtxKey); ok {
		if rec, ok := v.(*antigravityRequestIdentity); ok {
			return rec
		}
	}
	identity := antigravity.NewV1InternalIdentity()
	if s != nil && s.trajectories != nil {
		if next := s.trajectories.Resolve(accountID, turns); next != nil {
			identity = *next
		}
	}
	rec := &antigravityRequestIdentity{accountID: accountID, identity: identity}
	c.Set(antigravityRequestIdentityCtxKey, rec)
	return rec
}

// wrapV1InternalRequestFor 为 Gemini 格式请求体解析会话标识后包装为 v1internal 请求。
func (s *AntigravityGatewayService) wrapV1InternalRequestFor(c *gin.Context, accountID int64, projectID, model string, body []byte) ([]byte, error) {
	var identity *antigravity.V1InternalIdentity
	if rec := s.requestIdentity(c, accountID, antigravity.ModelTurnsFromRequestBody(body)); rec != nil {
		identity = &rec.identity
	}
	return s.wrapV1InternalRequestWithIdentity(identity, projectID, model, body)
}

// claudeTransformOptionsWithIdentity 为 Claude 格式请求解析会话标识并注入转换选项。
func (s *AntigravityGatewayService) claudeTransformOptionsWithIdentity(c *gin.Context, accountID int64, req *antigravity.ClaudeRequest, opts antigravity.TransformOptions) antigravity.TransformOptions {
	if rec := s.requestIdentity(c, accountID, antigravity.ModelTurnsFromClaudeRequest(req)); rec != nil {
		opts.V1Identity = &rec.identity
	}
	return opts
}

// antigravityTurnAccumulator 累积一次请求中上游返回的 model 片段，用于在流结束时计算回答哈希。
type antigravityTurnAccumulator struct {
	rec   *antigravityRequestIdentity
	parts []antigravity.GeminiPart
	bytes int
	done  bool
}

// observeAntigravityTurnParts 累积上游 SSE 帧中的 model 片段；收到带 finishReason 的终止帧时
// 把本轮流式分片拼成的回答记录到会话存储。非流式或异常中断的请求不会被记录。
func (s *AntigravityGatewayService) observeAntigravityTurnParts(c *gin.Context, payload []byte) {
	if c == nil || s == nil || s.trajectories == nil {
		return
	}
	v, ok := c.Get(antigravityRequestIdentityCtxKey)
	if !ok {
		return
	}
	rec, ok := v.(*antigravityRequestIdentity)
	if !ok || rec == nil {
		return
	}
	var frame struct {
		Response struct {
			Candidates []struct {
				Content struct {
					Parts []antigravity.GeminiPart `json:"parts"`
				} `json:"content"`
				FinishReason string `json:"finishReason"`
			} `json:"candidates"`
		} `json:"response"`
	}
	if err := json.Unmarshal(payload, &frame); err != nil {
		return
	}
	a := antigravityTurnAccumulatorFromContext(c, rec)
	if a.done {
		return
	}
	for _, candidate := range frame.Response.Candidates {
		for _, part := range candidate.Content.Parts {
			a.parts = append(a.parts, part)
			a.bytes += len(part.Text) + len(part.ThoughtSignature)
		}
		if a.bytes > antigravityTurnAccumulatorMaxBytes {
			a.done = true
			return
		}
		if strings.TrimSpace(candidate.FinishReason) != "" {
			a.done = true
			s.trajectories.Record(rec.accountID, rec.identity, a.parts)
			return
		}
	}
}

// antigravityTurnTeeReader 包装上游响应体：所有流式/非流式 handler 读取的每一行都会
// 同时交给 observeAntigravityTurnLine，因此不需要在各个 handler 里分别挂钩。
type antigravityTurnTeeReader struct {
	inner io.Reader
	s     *AntigravityGatewayService
	c     *gin.Context
	buf   []byte
}

func newAntigravityTurnTeeReader(inner io.Reader, s *AntigravityGatewayService, c *gin.Context) *antigravityTurnTeeReader {
	return &antigravityTurnTeeReader{inner: inner, s: s, c: c}
}

func (t *antigravityTurnTeeReader) Read(p []byte) (int, error) {
	n, err := t.inner.Read(p)
	if n > 0 {
		t.buf = append(t.buf, p[:n]...)
		for {
			idx := bytes.IndexByte(t.buf, '\n')
			if idx < 0 {
				break
			}
			line := string(t.buf[:idx])
			t.buf = t.buf[idx+1:]
			t.s.observeAntigravityTurnLine(t.c, line)
		}
		if len(t.buf) > antigravityTurnAccumulatorMaxBytes {
			t.buf = t.buf[:0]
		}
	}
	return n, err
}

func (t *antigravityTurnTeeReader) Close() error {
	if closer, ok := t.inner.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

// observeAntigravityTurnLine 处理上游 SSE 的一行，只关心 data: 载荷。
func (s *AntigravityGatewayService) observeAntigravityTurnLine(c *gin.Context, line string) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "data:") {
		return
	}
	payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	if payload == "" || payload == "[DONE]" {
		return
	}
	s.observeAntigravityTurnParts(c, []byte(payload))
}

// antigravityTurnAccumulatorFromContext 返回（或创建）本次请求的响应片段累积器。
func antigravityTurnAccumulatorFromContext(c *gin.Context, rec *antigravityRequestIdentity) *antigravityTurnAccumulator {
	if v, ok := c.Get(antigravityTurnAccumulatorCtxKey); ok {
		if a, ok := v.(*antigravityTurnAccumulator); ok && a != nil {
			return a
		}
	}
	a := &antigravityTurnAccumulator{rec: rec}
	c.Set(antigravityTurnAccumulatorCtxKey, a)
	return a
}
