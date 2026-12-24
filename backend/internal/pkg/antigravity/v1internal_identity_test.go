//go:build unit

package antigravity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
)

// 以下测试的期望值均来自官方 CLI（agy 1.6.4，Linux）抓包。

func TestClient_ExchangeCode_SendsIdentityScopes(t *testing.T) {
	old := defaultClientSecret
	defaultClientSecret = "test-secret"
	t.Cleanup(func() { defaultClientSecret = old })

	var gotScope, gotRedirect string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("解析表单失败: %v", err)
		}
		gotScope = r.FormValue("scope")
		gotRedirect = r.FormValue("redirect_uri")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(TokenResponse{
			AccessToken: "identity-access", ExpiresIn: 3600, TokenType: "Bearer", RefreshToken: "refresh-1",
		})
	}))
	defer server.Close()

	client := newTestClientWithRedirect(map[string]string{TokenURL: server.URL})
	resp, err := client.ExchangeCode(context.Background(), "code", "verifier")
	if err != nil {
		t.Fatalf("ExchangeCode 失败: %v", err)
	}
	if gotScope != IdentityTokenScopes {
		t.Errorf("换 code 的 scope 应为身份 scope: got %q, want %q", gotScope, IdentityTokenScopes)
	}
	if gotRedirect != "https://antigravity.google/oauth-callback" {
		t.Errorf("redirect_uri 应与官方 CLI 一致: got %q", gotRedirect)
	}
	if resp.RefreshToken != "refresh-1" {
		t.Errorf("refresh_token 不匹配: got %q", resp.RefreshToken)
	}
}

func TestClient_RefreshToken_SendsAPIScopes(t *testing.T) {
	old := defaultClientSecret
	defaultClientSecret = "test-secret"
	t.Cleanup(func() { defaultClientSecret = old })

	var gotScopes []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("解析表单失败: %v", err)
		}
		if r.FormValue("grant_type") != "refresh_token" {
			t.Errorf("grant_type 不匹配: got %s", r.FormValue("grant_type"))
		}
		if r.FormValue("refresh_token") != "refresh-1" {
			t.Errorf("refresh_token 不匹配: got %s", r.FormValue("refresh_token"))
		}
		gotScopes = append(gotScopes, r.FormValue("scope"))
		// Google 的 refresh 响应不返回新的 refresh_token
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(TokenResponse{AccessToken: "api-access", ExpiresIn: 3599, TokenType: "Bearer"})
	}))
	defer server.Close()

	client := newTestClientWithRedirect(map[string]string{TokenURL: server.URL})
	resp, err := client.RefreshToken(context.Background(), "refresh-1")
	if err != nil {
		t.Fatalf("RefreshToken 失败: %v", err)
	}
	if len(gotScopes) != 1 || gotScopes[0] != APITokenScopesWithAICode {
		t.Errorf("refresh 应申请完整 API scope: got %q", gotScopes)
	}
	if resp.AccessToken != "api-access" || resp.RefreshToken != "" {
		t.Errorf("refresh 响应解析错误: %+v", resp)
	}

	if _, err := client.RefreshTokenWithScope(context.Background(), "refresh-1", APITokenScopes); err != nil {
		t.Fatalf("RefreshTokenWithScope 失败: %v", err)
	}
	if len(gotScopes) != 2 || gotScopes[1] != APITokenScopes {
		t.Errorf("RefreshTokenWithScope 应使用传入的 scope: got %q", gotScopes)
	}
}

func TestV1InternalIdentity_MatchesOfficialCLIFormat(t *testing.T) {
	identity := NewV1InternalIdentity()
	if !regexp.MustCompile(`^agent/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/\d{13}/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/1$`).MatchString(identity.RequestID) {
		t.Errorf("requestId 格式与官方 CLI 不一致: %q", identity.RequestID)
	}

	labels := identity.Labels("gemini-4-neon-high")
	wantKeys := []string{
		"cascade_id", "last_step_index", "model_enum", "request_id", "root_cascade_id",
		"trajectory_id", "trajectory_source", "used_claude", "used_claude_conservative", "used_non_gemini_model",
	}
	for _, key := range wantKeys {
		if _, ok := labels[key]; !ok {
			t.Errorf("labels 缺少 %s", key)
		}
	}
	if len(labels) != len(wantKeys) {
		t.Errorf("labels 字段数量不匹配: got %d, want %d", len(labels), len(wantKeys))
	}
	if labels["cascade_id"] != identity.CascadeID || labels["root_cascade_id"] != identity.CascadeID {
		t.Errorf("cascade_id 不匹配: %+v", labels)
	}
	if labels["trajectory_id"] != identity.TrajectoryID || labels["request_id"] != identity.TrajectoryID+"-0" {
		t.Errorf("trajectory_id / request_id 不匹配: %+v", labels)
	}
	if labels["trajectory_source"] != "CORTEX_TRAJECTORY_SOURCE_CLI" {
		t.Errorf("trajectory_source 不匹配: got %v", labels["trajectory_source"])
	}
	if labels["model_enum"] != "MODEL_PLACEHOLDER_M532" || labels["last_step_index"] != "0" {
		t.Errorf("model_enum / last_step_index 不匹配: %+v", labels)
	}
	for _, key := range []string{"used_claude", "used_claude_conservative", "used_non_gemini_model"} {
		if labels[key] != "false" {
			t.Errorf("Gemini 模型 %s 应为 false: got %v", key, labels[key])
		}
	}
	claudeLabels := identity.Labels("claude-sonnet-4-5")
	if claudeLabels["used_claude"] != "true" || claudeLabels["used_non_gemini_model"] != "true" {
		t.Errorf("Claude 模型 used_claude / used_non_gemini_model 应为 true: %+v", claudeLabels)
	}

	if !regexp.MustCompile(`^-?\d{1,20}$`).MatchString(NewV1InternalSessionID()) {
		t.Errorf("sessionId 应为 int64 十进制字符串: %q", NewV1InternalSessionID())
	}
}
