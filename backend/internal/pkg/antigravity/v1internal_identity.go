package antigravity

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// 本文件中的取值均来自官方 CLI（agy 1.6.4，Linux）的抓包：
// POST daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse

// V1InternalTrajectorySourceCLI 是官方 CLI 在 request.labels.trajectory_source 中发送的值。
const V1InternalTrajectorySourceCLI = "CORTEX_TRAJECTORY_SOURCE_CLI"

// v1InternalModelEnumPlaceholder 是官方 CLI 在 request.labels.model_enum 中发送的占位值。
const v1InternalModelEnumPlaceholder = "MODEL_PLACEHOLDER_M532"

// V1InternalIdentity 是一次 v1internal 请求用到的会话标识。
type V1InternalIdentity struct {
	RequestID    string
	CascadeID    string
	TrajectoryID string
	StartMs      int64
	Step         int
}

// NewV1InternalIdentity 生成与官方 CLI 相同结构的标识：
// requestId = agent/<cascade_id>/<unix_ms>/<trajectory_id>/<step>，新会话 step 为 1。
func NewV1InternalIdentity() V1InternalIdentity {
	cascadeID := uuid.New().String()
	trajectoryID := uuid.New().String()
	startMs := time.Now().UnixMilli()
	return V1InternalIdentity{
		RequestID:    fmt.Sprintf("agent/%s/%d/%s/1", cascadeID, startMs, trajectoryID),
		CascadeID:    cascadeID,
		TrajectoryID: trajectoryID,
		StartMs:      startMs,
		Step:         1,
	}
}

// NewV1InternalSessionID 生成 request.sessionId（官方为随机 int64 的十进制字符串）。
func NewV1InternalSessionID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return strconv.FormatInt(int64(binary.LittleEndian.Uint64(b[:])), 10)
}

// Labels 构造 request.labels。
// used_claude / used_non_gemini_model 的官方判定规则未验证，这里按模型名是否为 Claude 推断。
func (i V1InternalIdentity) Labels(model string) map[string]any {
	usedClaude := "false"
	if strings.Contains(strings.ToLower(model), "claude") {
		usedClaude = "true"
	}
	lastStepIndex := strconv.Itoa(i.Step - 1)
	return map[string]any{
		"cascade_id":               i.CascadeID,
		"last_step_index":          lastStepIndex,
		"model_enum":               v1InternalModelEnumPlaceholder,
		"request_id":               i.TrajectoryID + "-" + lastStepIndex,
		"root_cascade_id":          i.CascadeID,
		"trajectory_id":            i.TrajectoryID,
		"trajectory_source":        V1InternalTrajectorySourceCLI,
		"used_claude":              usedClaude,
		"used_claude_conservative": usedClaude,
		"used_non_gemini_model":    usedClaude,
	}
}
