package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func testCity(t *testing.T, code string) City {
	t.Helper()
	for _, p := range directory.Provinces {
		for _, city := range p.Cities {
			if city.Code == code {
				return city
			}
		}
	}
	t.Fatalf("unknown city %s", code)
	return City{}
}

func TestDirectoryAndRegionScope(t *testing.T) {
	report := buildCoverage(Config{}, nil, nil)
	if len(report.Provinces) != 31 || report.Stats.Total != 370 || report.Stats.Mapped != 339 || report.Stats.Unmapped != 31 || report.Stats.Unauthorized != 339 {
		t.Fatalf("unexpected coverage: %+v", report.Stats)
	}
	ids := map[string]bool{}
	for _, p := range directory.Provinces {
		for _, c := range p.Cities {
			if c.hasMeituan() {
				if c.MeituanCityID == c.Code || ids[c.MeituanCityID] {
					t.Errorf("unexpected partner ID for %s", c.Code)
				}
				ids[c.MeituanCityID] = true
			}
		}
	}
	for _, tc := range []struct {
		names             []string
		scope             string
		matches, excluded []string
	}{
		{nil, "unknown", []string{"all"}, []string{"110000", "510100", "national"}},
		{[]string{"活动标题写着北京", "全国连锁"}, "unknown", nil, []string{"110000", "510000"}},
		{[]string{"全国"}, "national", []string{"110000", "510000", "510100", "national"}, nil},
		{[]string{"北京市"}, "city", []string{"110000"}, []string{"120000", "510000"}},
		{[]string{"仙桃市"}, "city", []string{"420000", "429004"}, []string{"420100"}},
		{[]string{"四川省"}, "province", []string{"510000", "510100", "510700"}, []string{"110000"}},
		{[]string{"成都"}, "city", []string{"510100", "510000"}, []string{"510700", "110000"}},
	} {
		a := Activity{Region: tc.names}
		normalizeRegion(&a)
		if a.RegionScope != tc.scope || a.RegionCodes == nil {
			t.Fatalf("scope %v: %+v", tc.names, a)
		}
		for _, c := range tc.matches {
			if !a.matchesRegion(c) {
				t.Errorf("%v should match %s", tc.names, c)
			}
		}
		for _, c := range tc.excluded {
			if a.matchesRegion(c) {
				t.Errorf("%v should skip %s", tc.names, c)
			}
		}
	}
}

func TestRegionPaginationAndSharedFilters(t *testing.T) {
	s, router := setupTestServer(t)
	s.activities = mergeActivities([]Activity{
		{ID: "a", Title: "火锅", Region: []string{"成都"}, Category: "food", Status: "valid"},
		{ID: "b", Title: "火锅", Region: []string{"四川"}, Category: "food", Status: "valid"},
		{ID: "c", Title: "火锅", Region: []string{"绵阳"}, Category: "food", ClickCount: 50},
		{ID: "d", Title: "茶", Region: []string{"全国"}, Category: "food"},
		{ID: "e", Title: "火锅", ClickCount: 80, Category: "food"},
		{ID: "f", Title: "火锅", Region: []string{"成都"}, Category: "bank"},
	}, time.Now())
	get := func(query string) ActivitiesResponse {
		req := httptest.NewRequest("GET", "/api/activities?"+query, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		var list ActivitiesResponse
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
			t.Fatalf("query %s returned %d", query, w.Code)
		}
		return list
	}
	q := "regionCode=510100&q=火锅&category=food&pageSize=1"
	first, second := get(q+"&page=1"), get(q+"&page=2")
	if first.Total != 2 || first.Valid != 2 || first.Counts["bank"] != 1 || len(first.Hot) != 2 || first.Activities[0].ID == second.Activities[0].ID {
		t.Fatalf("pagination mismatch: %+v", first)
	}
	if get(q+"&favorites=1&ids=c,e").Total != 0 || get("regionCode=510000").Total != 5 || get("regionCode=110000").Total != 1 {
		t.Error("scope not respected")
	}
	for _, invalid := range []string{"page=0", "pageSize=201", "regionCode=999999"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/activities?"+invalid, nil))
		if w.Code != 400 {
			t.Errorf("expected bad request for %s", invalid)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func mockReply(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func TestMeituanQueryEvidenceAndConvert(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), Meituan: MeituanConfig{Enabled: true, AppKey: "fixture", AppSecret: "fixture", CityCodes: []string{"110000", "510100", "419001"}}, RegionRequestIntervalMS: 1, ConvertCacheTTLMinutes: 10}
	s := newServer(cfg)
	seen := map[string]int{}
	conversions := 0
	s.partnerClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != "POST" || req.Header.Get("S-Ca-Signature") == "" || req.Header.Get("Content-MD5") == "" {
			t.Fatal("unsigned request")
		}
		var body map[string]any
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(req.URL.Path, "get_referral_link") {
			conversions++
			if body["productViewSign"] != "shared" || body["linkType"] != float64(1) || body["bizLine"] != float64(1) || body["sid"] != "test" {
				t.Fatal("incorrect referral parameters")
			}
			if conversions == 1 {
				return mockReply(`{"code":0,"data":""}`), nil
			}
			return mockReply(`{"code":0,"data":"https://example.org/redeem"}`), nil
		}
		if !strings.HasSuffix(req.URL.Path, "query_coupon") || body["platform"] != float64(2) || body["listTopiId"] != float64(3) {
			t.Fatal("incorrect leaderboard request")
		}
		var code string
		for _, c := range []string{"110000", "510100"} {
			if body["cityId"] == testCity(t, c).MeituanCityID {
				code = c
			}
		}
		if code == "" {
			t.Fatal("request without a mapped city")
		}
		city := testCity(t, code)
		if body["cityId"] != city.MeituanCityID || body["latitude"] != float64(city.Latitude) || body["longitude"] != float64(city.Longitude) {
			t.Fatal("invalid location")
		}
		line := int(body["bizLine"].(float64))
		seen[fmt.Sprintf("%s/%d", code, line)]++
		if line == 2 {
			return mockReply(`{"code":0,"data":[]}`), nil
		}
		return mockReply(`{"code":0,"data":[
  {"availablePoiInfo":{"availablePoiNum":2},"couponPackDetail":{"name":"双人餐","productViewSign":"shared","saleStatus":true}},
  {"availablePoiInfo":{"availablePoiNum":0},"couponPackDetail":{"name":"门店数为零","productViewSign":"zero"}},
  {"couponPackDetail":{"name":"缺少可用门店数据","productViewSign":"missing"}},
  {"availablePoiInfo":{"availablePoiNum":2},"couponPackDetail":{"name":"已下架","productViewSign":"off","saleStatus":false}},
  {"availablePoiInfo":{"availablePoiNum":1},"couponPackDetail":{"name":"已过期","productViewSign":"old","endTime":100}}
  ]}`), nil
	})
	result := s.runSync()
	if result.Total != 1 || len(result.Errors) != 0 || len(seen) != 4 {
		t.Fatalf("unexpected results: %+v %v", result, seen)
	}
	a := s.activities[0]
	if !slices.Equal(a.RegionCodes, []string{"110000", "510100"}) || !a.NeedConvert {
		t.Fatal("missing shared city coverage", a.RegionCodes)
	}
	client := dealClient{http: s.partnerClient}
	city := testCity(t, "110000")
	city.Longitude = 0
	if _, err := client.fetchMeituan(cfg.Meituan, city, 1, ""); err == nil {
		t.Fatal("missing coordinate accepted")
	}
	router := s.newRouter()
	for i, want := range []int{502, 200, 200} {
		raw, _ := json.Marshal(ConvertRequest{ID: a.ID, SID: "test"})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/api/convert", bytes.NewReader(raw)))
		if rec.Code != want {
			t.Fatalf("convert %d: %d", i, rec.Code)
		}
		if want == 200 {
			var resp ConvertResponse
			if json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.Link != "https://example.org/redeem" || resp.Cached != (i == 2) {
				t.Errorf("unexpected conversion %+v", resp)
			}
		}
	}
	if conversions != 2 {
		t.Fatal("failed link was cached or success was not cached")
	}
}

func TestJutuikePartitionsAcrossCycles(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), SyncIntervalMinutes: 30, RegionRequestIntervalMS: 1}
	cfg.Jutuike = JutuikeConfig{DealsEnabled: true, PubID: "sample", Cat0IDs: []int{226, 226}, JutuikeCityID: map[string]int{"510100": 101, "510700": 202}}
	batch := map[string]string{"101": "ok", "202": "ok"}
	requests := 0
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		q := req.URL.Query()
		city := q.Get("cityId")
		if q.Get("cat0Id") != "226" || q.Get("pub_id") != "sample" || q.Get("sid") == "" || batch[city] == "" {
			t.Fatal("unexpected city parameters")
		}
		switch batch[city] {
		case "fail":
			return mockReply(`{"code":0}`), nil
		case "empty":
			return mockReply(`{"code":1,"data":{"records":[]}}`), nil
		}
		name := map[string]string{"101": "成都", "202": "绵阳"}[city]
		return mockReply(fmt.Sprintf(`{"code":1,"data":{"records":[
  {"dealBaseInfo":{"dealGroupId":111,"dealTitle":"双人餐"},"shopInfo":{"cityName":"%s"},"couponInfo":{"couponPageUrl":"https://example.org/1"}},
  {"dealBaseInfo":{"dealGroupId":112,"dealTitle":"城市错误"},"shopInfo":{"cityName":"北京"},"couponInfo":{"couponPageUrl":"https://example.org/2"}},
  {"dealBaseInfo":{"dealGroupId":113,"dealTitle":"无城市"},"shopInfo":{},"couponInfo":{"couponPageUrl":"https://example.org/3"}}
  ]}}`, name)), nil
	})
	sync := func() *Server {
		s := newServer(cfg)
		s.partnerClient.Transport = transport
		s.restoreSnapshot()
		s.runSync()
		return s
	}
	first := sync()
	if len(first.activities) != 1 || len(first.activities[0].RegionCodes) != 2 || requests != 2 {
		t.Fatalf("bad initial result %d/%d", len(first.activities), requests)
	}
	id := first.activities[0].ID
	batch["101"], batch["202"] = "fail", "empty"
	for round := 1; round <= 3; round++ {
		s := sync()
		if round <= 2 {
			if len(s.activities) != 1 || s.activities[0].ID != id || !slices.Equal(s.activities[0].RegionCodes, []string{"510100"}) {
				t.Fatal("incorrect retained coverage", round)
			}
		} else if len(s.activities) != 0 {
			t.Error("failed partitions retained too long")
		}
		if s.coverage.Stats.Failed != 1 || s.coverage.Stats.Empty != 1 {
			t.Error("failure and empty confused")
		}
	}
	batch["101"] = "ok"
	s := sync()
	if len(s.activities) != 1 {
		t.Fatal("retry failed")
	}
	s.activities[0].EndTime = time.Now().Add(-time.Second).Unix()
	if len(mergeActivities(s.activities, time.Now())) != 0 {
		t.Error("expired coupon retained")
	}
	if !s.syncMu.TryLock() {
		t.Fatal("unexpected sync lock")
	}
	if len(s.runSync().Errors) == 0 {
		t.Error("overlapping sync allowed")
	}
	s.syncMu.Unlock()
}

func TestLegacyJutuikeSnapshotAndExplicitScope(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), Jutuike: JutuikeConfig{Enabled: true}}
	s := newServer(cfg)
	if err := s.persistActivities([]Activity{{ID: "jtk-1", SourceType: "jutuike", Region: []string{"全国"}}}); err != nil {
		t.Fatal(err)
	}
	s.restoreSnapshot()
	if len(s.activities) != 1 || s.activities[0].RegionScope != "unknown" || s.activities[0].matchesRegion("110000") {
		t.Fatal("legacy label leaked into local listings")
	}
	a := Activity{Region: explicitRegions(map[string]any{"regionCodes": []any{float64(510100), "510700"}})}
	normalizeRegion(&a)
	if !slices.Equal(a.RegionCodes, []string{"510100", "510700"}) {
		t.Fatal("explicit codes lost", a.RegionCodes)
	}
	body := `{"code":1,"data":{"last_page":1,"data":[
 {"act_id":1,"act_name":"全国连锁成都券"},
 {"act_id":2,"act_name":"范围明确","region":"全国"},
 {"act_id":3,"act_name":"多城市券","city_name":"成都、绵阳"}
 ]}}`
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) { return mockReply(body), nil })}
	rows, err := fetchJutuikeActivities(client, cfg.Jutuike, time.Now().Format(time.DateOnly))
	if err != nil {
		t.Fatal(err)
	}
	list := mergeActivities(rows, time.Now())
	if len(list) != 3 || list[0].RegionScope != "unknown" || list[1].RegionScope != "national" || len(list[2].RegionCodes) != 2 {
		t.Fatal("unexpected upstream scope", len(list))
	}
}

func TestCoverageSeparatesCollectorResultsAndExpiredDeals(t *testing.T) {
	other := Activity{ID: "cps", SourceType: "cps", Region: []string{"110000"}}
	local := Activity{ID: "coupon", SourceType: "meituan", Region: []string{"110000"}, EndTime: time.Now().Add(-time.Second).Unix()}
	normalizeRegion(&other)
	normalizeRegion(&local)
	report := buildCoverage(Config{}, []Activity{other, local}, map[string]citySync{"110000": {attempted: true}})
	if report.Stats.Empty != 1 || report.Stats.WithDeals != 0 || report.Provinces[0].Cities[0].Count != 1 {
		t.Fatalf("unrelated or expired coupons counted as city sync results: %+v", report.Stats)
	}
}
