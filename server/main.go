package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type Server struct {
	syncMu              sync.Mutex
	productSyncMu       sync.Mutex
	xhsMu               sync.Mutex
	coverage            coverage
	partitions          partitions
	offers              partitions
	partnerClient       *http.Client
	products            productCatalog
	cfg                 Config
	mu                  sync.RWMutex
	activities          []Activity
	mode                string
	lastSyncedAt        time.Time
	lastProductSyncedAt time.Time
	startedAt           time.Time
	feedbacks           []FeedbackRecord
	autoPendingIDs      map[string]bool
	listLimiter         *SlidingWindowLimiter
	convertLimiter      *SlidingWindowLimiter
	feedbackLimiter     *SlidingWindowLimiter
	convertCache        *ConvertCache
}

func main() {
	cfg := loadConfig()
	srv := newServer(cfg)

	srv.restoreSnapshot()
	go srv.syncLoop()
	if cfg.XHSGPT.Auto && cfg.XHSGPT.ready() {
		go srv.prepareDailyNotes()
	}

	router := srv.newRouter()
	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
	}

	log.Printf("Saving Radar Gin proxy listening on http://%s (static=%s, data=%s)", cfg.Addr, cfg.StaticDir, cfg.DataDir)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("server failed: %v", err)
	}
}

func (s *Server) newRouter() *gin.Engine {
	r := gin.New()
	_ = r.SetTrustedProxies([]string{"127.0.0.1", "::1"})
	r.Use(gin.Logger(), gin.Recovery(), securityHeadersMiddleware())

	api := r.Group("/api")
	{
		api.GET("/health", s.handleHealth)
		api.GET("/activities", s.handleActivities)
		api.GET("/products", s.handleProducts)
		admin := api.Group("/admin", s.requireAdmin)
		admin.GET("/products", s.handleAdminProducts)
		admin.GET("/orders", s.handleAdminOrders)
		admin.GET("/xhs", s.handleXHS)
		admin.PUT("/xhs", s.saveXHS)
		admin.POST("/xhs/rewrite", s.rewriteXHS)
		api.GET("/regions", s.handleRegions)
		api.POST("/convert", s.handleConvert)
		api.POST("/feedback", s.handleFeedback)
		api.POST("/sync", s.handleSync)
	}

	registerAdminPage(r)

	// The project root can also contain local secrets, reports and runtime data.
	r.StaticFile("/", filepath.Join(s.cfg.StaticDir, "index.html"))
	for _, file := range []string{"index.html", "app.js", "products.js", "styles.css", "manifest.json", "sw.js"} {
		r.StaticFile("/"+file, filepath.Join(s.cfg.StaticDir, file))
	}
	r.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			c.JSON(http.StatusNotFound, gin.H{"error": "api route not found"})
			return
		}
		c.Status(http.StatusNotFound)
	})

	return r
}

func securityHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Referrer-Policy", "strict-origin-when-cross-origin")
		c.Next()
	}
}

func loadConfig() Config {
	cfg := Config{
		Addr:                   "127.0.0.1:4173",
		DataDir:                "data",
		StaticDir:              ".",
		SyncIntervalMinutes:    30,
		Meituan:                MeituanConfig{CityCodes: []string{"110000", "510100"}},
		ConvertCacheTTLMinutes: 15,
		FeedbackThreshold:      3,
		IPHashSalt:             "saving-radar-local-salt",
		IncludeSeedFallback:    true,
	}

	paths := []string{}
	if envPath := strings.TrimSpace(os.Getenv("CONFIG_PATH")); envPath != "" {
		paths = append(paths, envPath)
	}
	paths = append(paths, "server/config.json", "server/config.example.json")

	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			log.Printf("[config] failed to parse %s: %v", p, err)
			continue
		}
		log.Printf("[config] loaded %s", p)
		break
	}

	if port := strings.TrimSpace(os.Getenv("PORT")); port != "" {
		if strings.Contains(port, ":") {
			cfg.Addr = port
		} else {
			cfg.Addr = "127.0.0.1:" + port
		}
	}
	if token := strings.TrimSpace(os.Getenv("ADMIN_TOKEN")); token != "" {
		cfg.AdminToken = token
	}
	cfg.XHSGPT.loadEnv()
	if hook := strings.TrimSpace(os.Getenv("ALERT_WEBHOOK_URL")); hook != "" {
		cfg.AlertWebhookURL = hook
	}
	if key := strings.TrimSpace(os.Getenv("MEITUAN_APP_KEY")); key != "" {
		cfg.Meituan.AppKey = key
	}
	if raw := strings.TrimSpace(os.Getenv("MEITUAN_ENABLED")); raw != "" {
		cfg.Meituan.Enabled = raw == "true" || raw == "1"
	}
	if codes, present := os.LookupEnv("MEITUAN_CITY_CODES"); present {
		cfg.Meituan.CityCodes = strings.FieldsFunc(codes, func(r rune) bool { return r == ',' || r == '，' || r == ' ' })
	}
	if secret := strings.TrimSpace(os.Getenv("MEITUAN_APP_SECRET")); secret != "" {
		cfg.Meituan.AppSecret = secret
	}
	if cfg.FeedbackThreshold <= 0 {
		cfg.FeedbackThreshold = 3
	}
	if cfg.ConvertCacheTTLMinutes <= 0 {
		cfg.ConvertCacheTTLMinutes = 15
	}
	return cfg
}

func newServer(cfg Config) *Server {
	s := &Server{
		cfg:             cfg,
		products:        productCatalog{ttl: productCacheTTL(cfg.SyncIntervalMinutes)},
		startedAt:       time.Now(),
		autoPendingIDs:  make(map[string]bool),
		listLimiter:     NewSlidingWindowLimiter(120, time.Minute),
		convertLimiter:  NewSlidingWindowLimiter(15, time.Minute),
		feedbackLimiter: NewSlidingWindowLimiter(3, time.Hour),
		convertCache:    NewConvertCache(),
	}
	s.partnerClient = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	s.partitions = s.loadPartitions("local_deals.json")
	s.offers = s.loadPartitions(offersFile)
	s.coverage = buildCoverage(cfg, nil, nil)
	s.loadFeedbackHistory()
	return s
}

func (s *Server) handleHealth(c *gin.Context) {
	s.mu.RLock()
	total := len(s.activities)
	mode := s.mode
	syncedAt := s.lastSyncedAt.Format(time.RFC3339)
	productSyncedAt := s.lastProductSyncedAt.Format(time.RFC3339)
	s.mu.RUnlock()

	c.JSON(http.StatusOK, gin.H{
		"ok":                  true,
		"framework":           "gin",
		"mode":                mode,
		"totalActivities":     total,
		"lastSyncedAt":        syncedAt,
		"lastProductSyncedAt": productSyncedAt,
		"cachedProductPages":  s.products.size(),
		"convertCacheSize":    s.convertCache.Size(),
		"uptimeSeconds":       int(time.Since(s.startedAt).Seconds()),
	})
}

func (s *Server) handleConvert(c *gin.Context) {
	ip := c.ClientIP()
	if !s.convertLimiter.Allow(ip) {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "转链请求过于频繁，请 1 分钟后再试"})
		return
	}

	var req ConvertRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的请求参数"})
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	req.SID = strings.TrimSpace(req.SID)
	if req.ID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少活动或商品 id"})
		return
	}
	if strings.HasPrefix(req.ID, productPrefix) {
		s.convertProduct(c, req, ip)
		return
	}

	activity, ok := s.findActivity(req.ID)
	if !ok || activity.StartTime > time.Now().Unix() || activity.expired(time.Now()) {
		c.JSON(http.StatusNotFound, gin.H{"error": "活动不存在或已下线"})
		return
	}

	if activity.SourceType == "bank" {
		// A bank rule page is a public reference. Never send attribution data to the bank.
		if !officialBankURL(activity.Link, activity.Platform) {
			c.JSON(http.StatusBadGateway, gin.H{"error": "银行活动页暂时不可用"})
			return
		}
		c.JSON(http.StatusOK, ConvertResponse{ID: activity.ID, Link: activity.Link})
		return
	}

	s.appendClickLog(ClickLog{
		ID:        activity.ID,
		SID:       req.SID,
		IPHash:    hashIP(ip, s.cfg.IPHashSalt),
		UserAgent: truncateRunes(c.Request.UserAgent(), 120),
		CreatedAt: time.Now(),
	})
	s.incrementClickCount(activity.ID)

	cacheKey := activity.ID + "|" + req.SID + "|" + activity.ExternalID
	if activity.SourceType == "jtk-deal" {
		cacheKey += "|" + activity.Link
	}
	if cached, hit := s.convertCache.Get(cacheKey); hit {
		c.JSON(http.StatusOK, cached)
		return
	}

	resp := ConvertResponse{
		ID:          activity.ID,
		Code:        activity.Code,
		Link:        appendTrackingSID(activity.Link, req.SID),
		IsAffiliate: activity.IsAffiliate,
		Cached:      false,
	}

	if activity.SourceType == "meituan" {
		link, err := s.cfg.Meituan.referral(s.partnerClient, activity, req.SID)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": "美团领券链接暂时不可用，请稍后再试"})
			return
		}
		resp.Link = link
	} else if activity.SourceType == "jtk-deal" {
		resp.Link = activity.Link
	} else if isCouponFeed(activity.SourceType) {
		converted, err := s.convertCoupon(c.Request.Context(), activity, req.SID)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": activity.Platform + "活动入口暂时不可用，请稍后再试"})
			return
		}
		resp.Link, resp.MiniCode = converted.Link, converted.MiniCode
	} else if activity.SourceType == "jutuike" && s.cfg.Jutuike.Enabled && activity.ExternalID != "" {
		effectiveSID := req.SID
		if effectiveSID == "" {
			effectiveSID = s.cfg.Jutuike.DefaultSID
		}
		if effectiveSID == "" {
			effectiveSID = s.cfg.Jutuike.PubID
		}
		if effectiveSID == "" {
			effectiveSID = "savingradar"
		}
		if converted, err := s.callJutuikeConvert(activity, effectiveSID); err == nil {
			if converted.Link != "" {
				resp.Link = converted.Link
			}
			if converted.MiniCode != "" {
				resp.MiniCode = converted.MiniCode
			}
			if converted.Code != "" {
				resp.Code = converted.Code
			}
		} else {
			log.Printf("[convert] jutuike convert failed for act_id=%s", activity.ExternalID)
			c.JSON(http.StatusBadGateway, gin.H{"error": "聚推客转链暂时不可用，请稍后重试"})
			return
		}
	} else if s.cfg.ConvertAPI.Enabled && s.cfg.ConvertAPI.URL != "" && (activity.NeedConvert || activity.IsAffiliate) {
		if converted, err := s.callUpstreamConvert(activity, req.SID); err == nil {
			if converted.Code != "" {
				resp.Code = converted.Code
			}
			if converted.Link != "" {
				resp.Link = converted.Link
			}
		} else {
			log.Printf("[convert] upstream fallback for id=%s", activity.ID)
		}
	}

	ttl := time.Duration(s.cfg.ConvertCacheTTLMinutes) * time.Minute
	resp.ExpiresAt = time.Now().Add(ttl).Format(time.RFC3339)
	s.convertCache.Set(cacheKey, resp, ttl)

	c.JSON(http.StatusOK, resp)
}

func (s *Server) callJutuikeConvert(activity Activity, sid string) (ConvertResponse, error) {
	baseURL := strings.TrimSpace(s.cfg.Jutuike.ConvertURL)
	if baseURL == "" {
		baseURL = "https://api.jutuike.com/union/act"
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return ConvertResponse{}, err
	}
	q := u.Query()
	q.Set("apikey", s.cfg.Jutuike.APIKey)
	q.Set("sid", sid)
	q.Set("act_id", activity.ExternalID)
	u.RawQuery = q.Encode()

	client := s.partnerClient
	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return ConvertResponse{}, err
	}
	req.Header.Set("User-Agent", "SavingRadar/1.0 (+local-proxy)")

	res, err := client.Do(req)
	if err != nil {
		return ConvertResponse{}, errors.New("请求转链接口失败")
	}
	defer res.Body.Close()

	if res.StatusCode >= 400 {
		return ConvertResponse{}, fmt.Errorf("jutuike HTTP %d", res.StatusCode)
	}

	var parsed struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			H5        string `json:"h5"`
			LongH5    string `json:"long_h5"`
			MiniCode  string `json:"miniCode"`
			Tpwd      string `json:"tpwd"`
			WeAppInfo struct {
				AppID    string `json:"app_id"`
				PagePath string `json:"page_path"`
				MiniCode string `json:"miniCode"`
			} `json:"we_app_info"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&parsed); err != nil {
		return ConvertResponse{}, err
	}
	if parsed.Code != 1 {
		return ConvertResponse{}, fmt.Errorf("jutuike error code=%d", parsed.Code)
	}

	link := strings.TrimSpace(parsed.Data.H5)
	if link == "" {
		link = strings.TrimSpace(parsed.Data.LongH5)
	}
	miniCode := strings.TrimSpace(parsed.Data.WeAppInfo.MiniCode)
	if miniCode == "" {
		miniCode = strings.TrimSpace(parsed.Data.MiniCode)
	}
	if link == "" && miniCode == "" && strings.TrimSpace(parsed.Data.Tpwd) == "" {
		return ConvertResponse{}, errors.New("缺少有效入口")
	}
	return ConvertResponse{
		ID:       activity.ID,
		Link:     link,
		MiniCode: miniCode,
		Code:     strings.TrimSpace(parsed.Data.Tpwd),
	}, nil
}

func (s *Server) callUpstreamConvert(activity Activity, sid string) (ConvertResponse, error) {
	timeout := s.cfg.ConvertAPI.TimeoutSeconds
	if timeout <= 0 {
		timeout = 8
	}
	payload := map[string]any{
		"apikey":   s.cfg.ConvertAPI.APIKey,
		"pid":      s.cfg.ConvertAPI.PID,
		"sid":      sid,
		"id":       activity.ID,
		"platform": activity.Platform,
		"url":      activity.Link,
		"code":     activity.Code,
	}
	raw, _ := json.Marshal(payload)

	client := &http.Client{Timeout: time.Duration(timeout) * time.Second}
	req, err := http.NewRequest(http.MethodPost, s.cfg.ConvertAPI.URL, bytes.NewReader(raw))
	if err != nil {
		return ConvertResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "SavingRadar/1.0 (+local-proxy)")

	res, err := client.Do(req)
	if err != nil {
		return ConvertResponse{}, errors.New("请求转链接口失败")
	}
	defer res.Body.Close()

	if res.StatusCode >= 400 {
		return ConvertResponse{}, fmt.Errorf("upstream HTTP %d", res.StatusCode)
	}

	var parsed map[string]any
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&parsed); err != nil {
		return ConvertResponse{}, err
	}
	target := parsed
	if data, ok := parsed["data"].(map[string]any); ok {
		target = data
	}
	return ConvertResponse{
		ID:   activity.ID,
		Code: firstString(target, "code", "kouling", "tpwd", "coupon_code"),
		Link: firstString(target, "link", "url", "short_url", "click_url"),
	}, nil
}

func (s *Server) handleFeedback(c *gin.Context) {
	var req FeedbackRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的反馈数据"})
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	req.Text = truncateRunes(strings.TrimSpace(req.Text), 300)
	if req.ID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少活动 id"})
		return
	}

	ipHash := hashIP(c.ClientIP(), s.cfg.IPHashSalt)
	if !s.feedbackLimiter.Allow(ipHash + "|" + req.ID) {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "你已提交过该活动的反馈，请稍后再试"})
		return
	}

	activity, ok := s.findActivity(req.ID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "活动不存在"})
		return
	}

	rec := FeedbackRecord{
		ID:        req.ID,
		Text:      req.Text,
		IPHash:    ipHash,
		CreatedAt: time.Now(),
	}

	cutoff := time.Now().Add(-24 * time.Hour)
	uniqueIPs := make(map[string]struct{})
	autoPending := false
	newlyTriggered := false

	s.mu.Lock()
	s.feedbacks = append(s.feedbacks, rec)
	for _, fb := range s.feedbacks {
		if fb.ID == req.ID && fb.CreatedAt.After(cutoff) {
			uniqueIPs[fb.IPHash] = struct{}{}
		}
	}
	recentCount := len(uniqueIPs)
	if recentCount >= s.cfg.FeedbackThreshold {
		autoPending = true
		if !s.autoPendingIDs[req.ID] {
			newlyTriggered = true
			s.autoPendingIDs[req.ID] = true
		}
		for i := range s.activities {
			if s.activities[i].ID == req.ID {
				s.activities[i].Status = "pending"
				break
			}
		}
	}
	feedbackSnapshot := make([]FeedbackRecord, len(s.feedbacks))
	copy(feedbackSnapshot, s.feedbacks)
	activitiesSnapshot := make([]Activity, len(s.activities))
	copy(activitiesSnapshot, s.activities)
	s.mu.Unlock()

	_ = s.persistFeedbacks(feedbackSnapshot)
	if autoPending {
		_ = s.persistActivities(activitiesSnapshot)
	}
	if newlyTriggered && s.cfg.AlertWebhookURL != "" {
		go s.sendAlertWebhook(activity, recentCount, req.Text)
	}

	msg := "反馈已提交，感谢协助核验"
	if autoPending {
		msg = "反馈已提交，该活动已自动标记为待核验"
	}
	c.JSON(http.StatusOK, FeedbackResponse{
		OK:          true,
		Status:      map[bool]string{true: "pending", false: activity.Status}[autoPending],
		RecentCount: recentCount,
		AutoPending: autoPending,
		Message:     msg,
	})
}

func (s *Server) handleSync(c *gin.Context) {
	if s.cfg.AdminToken != "" {
		if !s.validAdminToken(c) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			return
		}
	} else if !loopbackHost(c.ClientIP()) {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅限本机触发同步，或配置 adminToken"})
		return
	}
	res := s.runSync()
	productResult := s.syncProducts()
	res.ProductPages = productResult.pages
	res.ProductSynced = productResult.syncedAt.Format(time.RFC3339)
	res.ProductErrors = productResult.errors
	c.JSON(http.StatusOK, res)
}

func (s *Server) findActivity(id string) (Activity, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, a := range s.activities {
		if a.ID == id {
			return a, true
		}
	}
	return Activity{}, false
}

func (s *Server) loadFeedbackHistory() {
	path := filepath.Join(s.cfg.DataDir, "feedback.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var records []FeedbackRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		return
	}
	s.feedbacks = records
	cutoff := time.Now().Add(-24 * time.Hour)
	counts := make(map[string]map[string]struct{})
	for _, rec := range records {
		if rec.CreatedAt.After(cutoff) {
			if counts[rec.ID] == nil {
				counts[rec.ID] = make(map[string]struct{})
			}
			counts[rec.ID][rec.IPHash] = struct{}{}
		}
	}
	for id, ips := range counts {
		if len(ips) >= s.cfg.FeedbackThreshold {
			s.autoPendingIDs[id] = true
		}
	}
}

func (s *Server) persistFeedbacks(records []FeedbackRecord) error {
	if err := os.MkdirAll(s.cfg.DataDir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.cfg.DataDir, "feedback.json"), raw, 0o600)
}

func (s *Server) incrementClickCount(id string) {
	s.mu.Lock()
	for i := range s.activities {
		if s.activities[i].ID == id {
			s.activities[i].ClickCount++
			break
		}
	}
	s.mu.Unlock()
}

func (s *Server) loadClickCounts() map[string]int {
	counts := make(map[string]int)
	raw, err := os.ReadFile(filepath.Join(s.cfg.DataDir, "clicks.jsonl"))
	if err != nil {
		return counts
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry ClickLog
		if json.Unmarshal([]byte(line), &entry) == nil && entry.ID != "" {
			counts[entry.ID]++
		}
	}
	return counts
}

func (s *Server) appendClickLog(entry ClickLog) {
	if err := os.MkdirAll(s.cfg.DataDir, 0o700); err != nil {
		return
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(s.cfg.DataDir, "clicks.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

func (s *Server) sendAlertWebhook(activity Activity, count int, latestReason string) {
	body := map[string]any{
		"msg_type": "text",
		"content": map[string]string{
			"text": fmt.Sprintf("[省钱雷达告警] 活动「%s」(%s) 24小时内收到 %d 个独立IP失效反馈，已自动标记待核验。最新原因：%s", activity.Title, activity.Platform, count, latestReason),
		},
	}
	raw, _ := json.Marshal(body)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(s.cfg.AlertWebhookURL, "application/json", bytes.NewReader(raw))
	if err != nil {
		log.Print("[alert] webhook failed")
		return
	}
	resp.Body.Close()
}

func appendTrackingSID(rawLink, sid string) string {
	if rawLink == "" || sid == "" {
		return rawLink
	}
	u, err := url.Parse(rawLink)
	if err != nil {
		return rawLink
	}
	q := u.Query()
	if q.Get("sid") == "" {
		q.Set("sid", sid)
	}
	u.RawQuery = q.Encode()
	return u.String()
}
