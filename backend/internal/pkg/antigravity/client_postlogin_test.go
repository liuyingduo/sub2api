//go:build unit

package antigravity

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 官方 CLI（agy 1.6.4，Linux）抓包中的请求形态：
//   POST /v1internal:writeTrajectoryAcls   {"trajectoryId":"<uuid>"}            -> {}
//   POST /v1internal:fetchAdminControls    {"project":"aicode-consumers"}      -> {}
//   POST /v1internal:listExperiments       {"project":"aicode-consumers"}      -> {...}
//   GET  https://aicode.googleapis.com/v1alpha:fetchConfig                      -> {...}

func assertAIDEAPIHeaders(t *testing.T, r *http.Request) {
	t.Helper()
	if got := r.Header.Get("User-Agent"); got != GetUserAgentForContext(r.Context()) {
		t.Errorf("User-Agent 不匹配: got %q", got)
	}
	if got := r.Header.Get("X-Aicode-Account-Track"); got != DefaultAccountTrack {
		t.Errorf("X-Aicode-Account-Track 不匹配: got %q, want %q", got, DefaultAccountTrack)
	}
}

func TestClient_WriteTrajectoryAcls_MatchesOfficialRequest(t *testing.T) {
	var gotPath, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		assertAIDEAPIHeaders(t, r)
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("Authorization 不匹配: got %q", r.Header.Get("Authorization"))
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer server.Close()

	client := mustNewClient(t, "")
	if err := client.WriteTrajectoryAcls(context.Background(), server.URL, "test-token", "ffef5a48-4f2b-4ed9-9ad0-5078b0f81a2f"); err != nil {
		t.Fatalf("WriteTrajectoryAcls 失败: %v", err)
	}
	if gotPath != "/v1internal:writeTrajectoryAcls" {
		t.Errorf("路径不匹配: got %q", gotPath)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(gotBody), &body); err != nil {
		t.Fatalf("请求体不是 JSON: %v (%q)", err, gotBody)
	}
	if len(body) != 1 || body["trajectoryId"] != "ffef5a48-4f2b-4ed9-9ad0-5078b0f81a2f" {
		t.Errorf("请求体应只有 trajectoryId: got %q", gotBody)
	}
}

func TestClient_PostLoginProjectRequests_MatchOfficialBodies(t *testing.T) {
	seen := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen[r.URL.Path] = string(b)
		assertAIDEAPIHeaders(t, r)
		switch r.URL.Path {
		case "/v1internal:fetchAdminControls":
			_, _ = io.WriteString(w, `{}`)
		case "/v1internal:listExperiments":
			_, _ = io.WriteString(w, `{"experiments":[]}`)
		default:
			t.Errorf("意外路径: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := mustNewClient(t, "")
	ctx := context.Background()
	if err := client.FetchAdminControls(ctx, server.URL, "test-token", "aicode-consumers"); err != nil {
		t.Fatalf("FetchAdminControls 失败: %v", err)
	}
	if err := client.ListExperiments(ctx, server.URL, "test-token", "aicode-consumers"); err != nil {
		t.Fatalf("ListExperiments 失败: %v", err)
	}
	for _, path := range []string{"/v1internal:fetchAdminControls", "/v1internal:listExperiments"} {
		if seen[path] != `{"project":"aicode-consumers"}` {
			t.Errorf("%s 请求体不匹配: got %q", path, seen[path])
		}
	}
}

func TestClient_FetchConfig_UsesAICodeEndpoint(t *testing.T) {
	var gotMethod, gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		assertAIDEAPIHeaders(t, r)
		if r.Header.Get("Content-Type") != "" {
			t.Errorf("GET 请求不应带 Content-Type: got %q", r.Header.Get("Content-Type"))
		}
		_, _ = io.WriteString(w, `{"experimentConfig":{"enabledExperimentIds":[1]}}`)
	}))
	defer server.Close()

	client := newTestClientWithRedirect(map[string]string{AICodeBaseURL: server.URL})
	if err := client.FetchConfig(context.Background(), "test-token"); err != nil {
		t.Fatalf("FetchConfig 失败: %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/v1alpha:fetchConfig" {
		t.Errorf("fetchConfig 应为 GET /v1alpha:fetchConfig: got %s %s", gotMethod, gotPath)
	}
}
