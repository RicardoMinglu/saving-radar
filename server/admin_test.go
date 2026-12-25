package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminAccess(t *testing.T) {
	s := newServer(Config{DataDir: t.TempDir(), Addr: "127.0.0.1:4173"})
	router := s.newRouter()
	for _, path := range []string{"/api/admin/products", "/api/admin/orders"} {
		for _, tc := range []struct {
			remote, host, forwarded, token, supplied string
			want                                     int
		}{
			{"192.0.2.4:1234", "localhost", "", "", "", 403},
			{"127.0.0.1:1234", "example.org", "", "", "", 403},
			{"127.0.0.1:1234", "localhost", "203.0.113.8", "", "", 403},
			{"127.0.0.1:1234", "127.0.0.1:4173", "", "", "", 503},
			{"127.0.0.1:1234", "localhost", "", "required", "", 401},
			{"192.0.2.4:1234", "example.org", "", "required", "wrong", 401},
			{"192.0.2.4:1234", "example.org", "", "required", "required", 503},
		} {
			s.cfg.AdminToken = tc.token
			req := httptest.NewRequest(http.MethodGet, path+"?adminToken=required", nil)
			req.RemoteAddr, req.Host = tc.remote, tc.host
			req.Header.Set("X-Forwarded-For", tc.forwarded)
			req.Header.Set("X-Admin-Token", tc.supplied)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			// Authorized requests reach the disabled partner configuration (503).
			if w.Code != tc.want || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s: expected %d, got %d", path, tc.want, w.Code)
			}
		}
	}
}

func TestAdminOrderCommissions(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), AdminToken: "admin", Jutuike: JutuikeConfig{Enabled: true, APIKey: "privatekey", DefaultSID: "onlysite"}}
	s := newServer(cfg)
	router := s.newRouter()
	var reply string
	s.partnerClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if err := req.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if req.Method != "POST" || req.URL.Scheme != "https" || req.URL.RawQuery != "" || req.URL.Path != "/union/orders" ||
			req.Form.Get("sid") != "onlysite" || req.Form.Get("apikey") != "privatekey" || req.Form.Get("query_type") != "3" ||
			req.Form.Get("start_time") != "2026-01-01 23:00:00" || req.Form.Get("end_time") != "2026-01-01 23:59:59" ||
			req.Form.Get("page") != "2" || req.Form.Get("pageSize") != "100" {
			t.Fatal("incorrect order query")
		}
		return mockReply(reply), nil
	})
	get := func(body string, code int) []commissionOrder {
		t.Helper()
		reply = body
		req := httptest.NewRequest("GET", "/api/admin/orders?end=2026-01-01+23:59:59&page=2", nil)
		req.Header.Set("X-Admin-Token", "admin")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		var data struct {
			Items []commissionOrder
			More  bool
		}
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &data) != nil || strings.Contains(w.Body.String(), "private") ||
			strings.Contains(w.Body.String(), "onlysite") || strings.Contains(w.Body.String(), "other") ||
			(len(data.Items) > 0 && !data.More) {
			t.Fatalf("unexpected order response %d: %s", w.Code, w.Body.String())
		}
		return data.Items
	}
	items := get(`{"code":1,"data":{"last_page":"3","data":[
        {"sid":"onlysite","order_title":"纸巾","status":3,"jtk_share_fee":"1.28","settle_status":1,"order_sn":"private"},
        {"sid":"onlysite","act_name":"京东","status":"2","jtk_share_fee":0.56,"settle_status":0},
        {"sid":"other","order_title":"other","status":3,"jtk_share_fee":"66.66"}
    ]}}`, 200)
	if len(items) != 2 || items[0].Status != "3" || items[0].Fee != "1.28" || items[0].CreditStatus != "1" ||
		items[1].Status != "2" || items[1].Fee != "0.56" || items[1].CreditStatus != "0" {
		t.Fatalf("incorrect order status or amount: %+v", items)
	}
	if empty := get(`{"code":0,"msg":"对应条件内无数据","data":[]}`, 200); empty == nil || len(empty) != 0 {
		t.Fatal("no orders should render an empty list")
	}
	get(`{"code":0,"msg":"private","data":[]}`, 502)
	get(`{"code":1,"data":[]}`, 502)
}
