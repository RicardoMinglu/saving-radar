package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProductListAndReferral(t *testing.T) {
	s := newServer(Config{DataDir: t.TempDir(), Jutuike: JutuikeConfig{Enabled: true, PubID: "privatepub", DefaultSID: "site1"}, ConvertCacheTTLMinutes: 10})
	calls := map[string]int{}
	s.partnerClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if err := req.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if req.Method != "POST" || req.URL.Scheme != "https" || req.URL.RawQuery != "" || req.Form.Get("pub_id") != "privatepub" || req.Form.Get("source") != "jd" {
			t.Fatal("incorrect platform request")
		}
		calls[req.URL.Path]++
		switch req.URL.Path {
		case "/union/query_goods":
			if req.Form.Get("cat") != "1" || req.Form.Get("page") != "1" {
				t.Fatal("incorrect page or category")
			}
			return mockReply(`{"code":1,"total_results":"23","data":[
                {"goodsId":9007199254740993,"goodsName":"<b>抽纸</b>","goodsThumbUrl":"//example.org/paper.jpg","price":26.6,"marketPrice":"33","commission":"0.27","commissionRate":1.05},
                {"goodsId":"second","goodsName":"无佣金","price":"19.99","commission":0},
                {"goodsId":"third","goodsName":"无效商品","price":"NaN","commission":1.5}
            ]}`), nil
		case "/union/search":
			if req.Form.Get("keyword") != "纸巾" || req.Form.Get("sid") != "site1" || req.Form.Get("page") != "2" {
				t.Fatal("incorrect search parameters")
			}
			return mockReply(`{"code":1,"total_results":0,"data":[]}`), nil
		case "/union/convert":
			if req.Form.Get("goodsId") != "9007199254740993" || req.Form.Get("sid") != "site1" {
				t.Fatal("incorrect single item or attribution")
			}
			return mockReply(`{"code":1,"data":{"url":"https://u.jd.com/item"}}`), nil
		default:
			t.Fatalf("unexpected path %s", req.URL.Path)
			return nil, nil
		}
	})
	router := s.newRouter()
	get := func(path string) productPage {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		var result productPage
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "commission") || strings.Contains(rec.Body.String(), "9007199254740993") || strings.Contains(rec.Body.String(), "privatepub") || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
			t.Fatalf("unexpected catalog %d: %s", rec.Code, rec.Body.String())
		}
		return result
	}
	page := get("/api/products?source=jd")
	if len(page.Items) != 1 || !page.More {
		t.Fatalf("incorrect list: %+v", page)
	}
	item := page.Items[0]
	if item.Price != 26.6 || item.Title != "抽纸" || item.Platform != "京东" || item.Image != "https://example.org/paper.jpg" {
		t.Fatalf("incorrect card: %+v", item)
	}
	adminReq := httptest.NewRequest("GET", "/api/admin/products?source=jd", nil)
	s.cfg.AdminToken = "test-token"
	adminReq.Header.Set("X-Admin-Token", "test-token")
	adminRec := httptest.NewRecorder()
	router.ServeHTTP(adminRec, adminReq)
	var private struct {
		Items []struct {
			ID                         string
			Commission, CommissionRate float64
		}
	}
	if adminRec.Code != 200 || json.Unmarshal(adminRec.Body.Bytes(), &private) != nil || len(private.Items) != 1 ||
		private.Items[0].ID != item.ID || private.Items[0].Commission != 0.27 || private.Items[0].CommissionRate != 1.05 ||
		strings.Contains(adminRec.Body.String(), "9007199254740993") || adminRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("incorrect admin data")
	}
	get("/api/products?source=jd&admin=true")
	empty := get("/api/products?source=jd&page=2&q=纸巾")
	if calls["/union/query_goods"] != 1 || calls["/union/search"] != 1 || len(empty.Items) != 0 || empty.More {
		t.Fatal("incorrect pagination or cache isolation")
	}
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/api/convert", strings.NewReader(`{"id":"`+item.ID+`"}`)))
		var result ConvertResponse
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.Link != "https://u.jd.com/item" || !result.IsAffiliate || result.Cached != (i > 0) {
			t.Fatalf("unexpected product link %d: %s", rec.Code, rec.Body.String())
		}
	}
	if calls["/union/convert"] != 1 {
		t.Fatal("expected cached conversion")
	}
}

func TestProductConversionRejectsInvalidItems(t *testing.T) {
	s := newServer(Config{DataDir: t.TempDir(), Jutuike: JutuikeConfig{Enabled: true, PubID: "mock"}})
	q := productQuery{source: "pdd", page: 1}
	row := product{ID: productPrefix + "pdd-test", Source: "pdd", goodsID: "upstream", Platform: "拼多多"}
	s.products.put(q, productPage{Items: []product{row}, fetched: time.Now()})
	calls := 0
	s.partnerClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return mockReply(`{"code":0,"msg":"系统维护中","data":[]}`), nil
		}
		return mockReply(`{"code":1,"data":{"url":"javascript:bad()"}}`), nil
	})
	router := s.newRouter()
	for _, path := range []string{"/api/products?source=bad", "/api/products?page=0", "/api/products?page=x"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 400 {
			t.Fatal("invalid parameters accepted")
		}
	}
	for _, status := range []int{502, 502, 404} {
		if status == 404 {
			s.products.put(q, productPage{Items: []product{row}, fetched: time.Now().Add(-time.Hour)})
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/api/convert", strings.NewReader(`{"id":"`+row.ID+`"}`)))
		if rec.Code != status || (calls == 1 && !strings.Contains(rec.Body.String(), "维护")) || strings.Contains(rec.Body.String(), "javascript:") {
			t.Fatalf("unexpected conversion %d: %s", rec.Code, rec.Body.String())
		}
	}
	if calls != 2 {
		t.Fatalf("unexpected upstream requests: %d", calls)
	}
}

func TestProductSyncWarmsEachPlatform(t *testing.T) {
	s := newServer(Config{
		DataDir:             t.TempDir(),
		SyncIntervalMinutes: 30,
		Jutuike:             JutuikeConfig{Enabled: true, PubID: "privatepub", APIKey: "privatekey"},
	})
	s.partnerClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if err := req.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if req.URL.Path != "/union/query_goods" || req.Form.Get("pub_id") != "privatepub" || req.Form.Get("cat") != "1" || req.Form.Get("page") != "1" {
			t.Fatalf("incorrect sync request: %s", req.Form.Encode())
		}
		source := req.Form.Get("source")
		body := "{\"code\":1,\"total_results\":1,\"data\":[{\"goodsId\":\"" + source + "-item\",\"goodsName\":\"" + source + "商品\",\"price\":\"9.9\",\"commission\":\"0.5\"}]}"
		return mockReply(body), nil
	})

	result := s.syncProducts()
	if result.pages != 3 || len(result.errors) != 0 || result.syncedAt.IsZero() {
		t.Fatalf("unexpected product sync result: %+v", result)
	}
	if s.products.size() != 3 {
		t.Fatalf("expected three warmed product pages, got %d", s.products.size())
	}
	for _, source := range []string{"jd", "pdd", "taobao"} {
		if _, ok := s.products.get(productQuery{source: source, page: 1}); !ok {
			t.Fatalf("missing warmed page for %s", source)
		}
	}
}
