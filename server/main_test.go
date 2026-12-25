package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func setupTestServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tmpDir := t.TempDir()

	seedBytes, err := os.ReadFile(filepath.Join("..", "data", "seed_activities.json"))
	if err != nil {
		t.Fatalf("read seed_activities.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "seed_activities.json"), seedBytes, 0o644); err != nil {
		t.Fatalf("write temp seed: %v", err)
	}

	cfg := Config{
		DataDir:                tmpDir,
		StaticDir:              "..",
		ConvertCacheTTLMinutes: 15,
		FeedbackThreshold:      3,
		IPHashSalt:             "test-salt",
		IncludeSeedFallback:    true,
	}
	srv := newServer(cfg)
	srv.runSync()

	return srv, srv.newRouter()
}

func TestActivitiesAndConvertCache(t *testing.T) {
	_, handler := setupTestServer(t)

	// 1. GET /api/activities
	req := httptest.NewRequest(http.MethodGet, "/api/activities", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var listResp ActivitiesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode activities: %v", err)
	}
	if listResp.Total != 17 {
		t.Fatalf("expected 17 seed activities, got %d", listResp.Total)
	}

	// 2. POST /api/convert (miss then cache hit)
	body := `{"id":"food-meituan-001","sid":"u1001"}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/convert", bytes.NewBufferString(body))
	req1.Header.Set("Content-Type", "application/json")
	req1.RemoteAddr = "10.0.0.2:1234"
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("convert 1 expected 200, got %d", rec1.Code)
	}
	var c1 ConvertResponse
	_ = json.Unmarshal(rec1.Body.Bytes(), &c1)
	if c1.Cached {
		t.Fatalf("expected first convert not cached")
	}

	req2 := httptest.NewRequest(http.MethodPost, "/api/convert", bytes.NewBufferString(body))
	req2.Header.Set("Content-Type", "application/json")
	req2.RemoteAddr = "10.0.0.2:1234"
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	var c2 ConvertResponse
	_ = json.Unmarshal(rec2.Body.Bytes(), &c2)
	if !c2.Cached {
		t.Fatalf("expected second convert to hit cache")
	}
}

func TestFeedbackAntiAbuseAutoPending(t *testing.T) {
	_, handler := setupTestServer(t)
	ips := []string{"10.0.1.1:1000", "10.0.1.2:1000", "10.0.1.3:1000"}

	var lastResp FeedbackResponse
	for i, ip := range ips {
		req := httptest.NewRequest(http.MethodPost, "/api/feedback", bytes.NewBufferString(`{"id":"food-meituan-001","text":"已领完"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = ip
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("feedback #%d expected 200, got %d", i+1, rec.Code)
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &lastResp)
	}
	if !lastResp.AutoPending || lastResp.Status != "pending" {
		t.Fatalf("expected autoPending=true after 3 unique IPs, got %+v", lastResp)
	}
}

func TestStaticSecurityBlocking(t *testing.T) {
	root := t.TempDir()
	handler := newServer(Config{StaticDir: root, DataDir: filepath.Join(root, "data")}).newRouter()
	for _, name := range []string{"index.html", "app.js", ".env", ".git/config", "server/config.json.bak", "data/clicks.jsonl", "docs/report.html", "output/report.csv"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, path := range []string{"/.env", "/.git/config", "/server/config.json.bak", "/data/clicks.jsonl", "/docs/report.html", "/output/report.csv"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("expected 404 for %s, got %d", path, rec.Code)
		}
	}
	for _, path := range []string{"/", "/app.js"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("expected 200 for %s, got %d", path, rec.Code)
		}
	}
}

func TestSyncErrorsOmitCredentials(t *testing.T) {
	const fixture = "sample-credential"
	s := newServer(Config{
		DataDir:    t.TempDir(),
		RSSSources: []RSSSource{{Enabled: true, Name: "feed", URL: "invalid://example.org/feed?token=" + fixture}},
		CPSSources: []CPSSource{{Enabled: true, Name: "shop", URL: "invalid://example.org/shop", APIKey: fixture}},
	})
	result := s.runSync()
	if len(result.Errors) != 2 || strings.Contains(strings.Join(result.Errors, " "), fixture) {
		t.Fatal("expected both sync failures without credentials")
	}
}
