package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

const (
	productPrefix     = "jtk-product-"
	productPageSize   = 10
	productPageTTL    = 5 * time.Minute
	productLinkWindow = 30 * time.Minute
)

var productPlatforms = map[string]string{"jd": "京东", "pdd": "拼多多", "taobao": "淘宝"}

func productCacheTTL(syncIntervalMinutes int) time.Duration {
	if syncIntervalMinutes <= 0 {
		return productPageTTL
	}
	return time.Duration(syncIntervalMinutes) * time.Minute
}

type product struct {
	ID             string  `json:"id"`
	Source         string  `json:"source"`
	Platform       string  `json:"platform"`
	Title          string  `json:"title"`
	Image          string  `json:"image,omitempty"`
	Shop           string  `json:"shop,omitempty"`
	Price          float64 `json:"price"`
	MarketPrice    float64 `json:"marketPrice,omitempty"`
	Commission     float64 `json:"-"`
	CommissionRate float64 `json:"-"`
	goodsID        string
}

type productQuery struct {
	source, keyword string
	page            int
}

type productPage struct {
	Items   []product `json:"items"`
	More    bool      `json:"more"`
	fetched time.Time
}

type productSyncResult struct {
	pages    int
	syncedAt time.Time
	errors   []string
}

// Keep platform IDs on the server. Only products returned by a recent list may be converted.
type productCatalog struct {
	mu    sync.Mutex
	pages map[productQuery]productPage
	ttl   time.Duration
}

func (catalog *productCatalog) get(q productQuery) (productPage, bool) {
	catalog.mu.Lock()
	defer catalog.mu.Unlock()
	page, ok := catalog.pages[q]
	ttl := catalog.ttl
	if ttl <= 0 {
		ttl = productPageTTL
	}
	return page, ok && time.Since(page.fetched) < ttl
}

func (catalog *productCatalog) size() int {
	catalog.mu.Lock()
	defer catalog.mu.Unlock()
	return len(catalog.pages)
}

func (catalog *productCatalog) put(q productQuery, page productPage) {
	catalog.mu.Lock()
	defer catalog.mu.Unlock()
	if catalog.pages == nil {
		catalog.pages = make(map[productQuery]productPage)
	}
	if _, exists := catalog.pages[q]; !exists && len(catalog.pages) >= 128 {
		var oldest productQuery
		var oldestTime time.Time
		for key, entry := range catalog.pages {
			if oldestTime.IsZero() || entry.fetched.Before(oldestTime) {
				oldest = key
				oldestTime = entry.fetched
			}
		}
		delete(catalog.pages, oldest)
	}
	catalog.pages[q] = page
}

func (catalog *productCatalog) lookup(id string) (product, bool) {
	catalog.mu.Lock()
	defer catalog.mu.Unlock()
	for _, page := range catalog.pages {
		if time.Since(page.fetched) >= productLinkWindow {
			continue
		}
		for _, item := range page.Items {
			if item.ID == id {
				return item, true
			}
		}
	}
	return product{}, false
}

func (s *Server) handleProducts(c *gin.Context) {
	if page, ok := s.loadProducts(c); ok {
		c.JSON(http.StatusOK, page)
	}
}

func (s *Server) syncProducts() productSyncResult {
	result := productSyncResult{}
	if !s.cfg.Jutuike.Enabled || strings.TrimSpace(s.cfg.Jutuike.PubID) == "" || strings.TrimSpace(s.cfg.Jutuike.APIKey) == "" {
		return result
	}
	if !s.productSyncMu.TryLock() {
		result.errors = []string{"商品同步正在进行"}
		return result
	}
	defer s.productSyncMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, source := range []string{"jd", "pdd", "taobao"} {
		query := productQuery{source: source, page: 1}
		page, err := s.fetchProducts(ctx, query)
		if err != nil {
			result.errors = append(result.errors, productPlatforms[source]+"商品同步失败")
			continue
		}
		s.products.put(query, page)
		result.pages++
	}
	if result.pages > 0 {
		result.syncedAt = time.Now()
		s.mu.Lock()
		s.lastProductSyncedAt = result.syncedAt
		s.mu.Unlock()
	}
	return result
}

func (s *Server) loadProducts(c *gin.Context) (productPage, bool) {
	if !s.listLimiter.Allow(c.ClientIP()) {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "请求过于频繁，请稍后再试"})
		return productPage{}, false
	}
	cfg := s.cfg.Jutuike
	if !cfg.Enabled || strings.TrimSpace(cfg.PubID) == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "商品服务尚未启用"})
		return productPage{}, false
	}
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	q := productQuery{source: c.DefaultQuery("source", "jd"), keyword: strings.TrimSpace(c.Query("q")), page: page}
	if err != nil || page < 1 || page > 400 || productPlatforms[q.source] == "" || utf8.RuneCountInString(q.keyword) > 60 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请检查平台、页码或搜索词长度"})
		return productPage{}, false
	}
	c.Header("Cache-Control", "no-store")
	if cached, ok := s.products.get(q); ok {
		return cached, true
	}
	result, err := s.fetchProducts(c.Request.Context(), q)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": productPlatforms[q.source] + "商品暂时加载失败"})
		return productPage{}, false
	}
	s.products.put(q, result)
	return result, true
}

func (cfg JutuikeConfig) productSID() string {
	if validSID.MatchString(cfg.DefaultSID) && !strings.Contains(cfg.DefaultSID, "jutuike") {
		return cfg.DefaultSID
	}
	return "savingradar"
}

func (s *Server) productRequest(ctx context.Context, action string, params url.Values, out any) error {
	params.Set("pub_id", s.cfg.Jutuike.PubID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.act.jutuike.com/union/"+action, strings.NewReader(params.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return (&dealClient{http: s.partnerClient}).request(req, out)
}

func productAmount(row map[string]any, key string) float64 {
	value, err := strconv.ParseFloat(firstString(row, key), 64)
	if err != nil || value <= 0 || math.IsInf(value, 0) || math.IsNaN(value) {
		return 0
	}
	return value
}

func readProduct(source string, row map[string]any) (product, bool) {
	goodsID := firstString(row, "goodsId")
	title := cleanConsumerTitle(firstString(row, "goodsName"))
	price := productAmount(row, "price")
	commission := productAmount(row, "commission")
	if goodsID == "" || goodsID == "0" || title == "" || price <= 0 || commission <= 0 {
		return product{}, false
	}
	image := firstString(row, "goodsThumbUrl")
	if strings.HasPrefix(image, "//") {
		image = "https:" + image
	}
	if !validWebURL(image) {
		image = ""
	}
	return product{
		ID: productPrefix + source + "-" + shortHash(goodsID), Source: source, Platform: productPlatforms[source],
		Title: title, Image: image, Shop: cleanConsumerTitle(firstString(row, "shopName")), goodsID: goodsID,
		Price: price, MarketPrice: productAmount(row, "marketPrice"),
		Commission: commission, CommissionRate: productAmount(row, "commissionRate"),
	}, true
}

func (s *Server) fetchProducts(ctx context.Context, q productQuery) (productPage, error) {
	form := url.Values{"source": {q.source}, "page": {strconv.Itoa(q.page)}, "pageSize": {strconv.Itoa(productPageSize)}}
	action := "query_goods"
	if q.keyword == "" {
		form.Set("cat", "1")
	} else {
		action = "search"
		form.Set("keyword", q.keyword)
		form.Set("sid", s.cfg.Jutuike.productSID())
	}
	var result struct {
		Code  int              `json:"code"`
		Total json.Number      `json:"total_results"`
		Data  []map[string]any `json:"data"`
	}
	if err := s.productRequest(ctx, action, form, &result); err != nil || result.Code != 1 || result.Data == nil {
		return productPage{}, errors.New("商品查询失败")
	}

	// 拼多多搜索有时返回空列表，此时只展示精选列表中命中关键词的单品。
	if q.source == "pdd" && q.keyword != "" && q.page == 1 && len(result.Data) == 0 {
		curated := productQuery{source: "pdd", page: 1}
		page, hit := s.products.get(curated)
		if !hit {
			var err error
			page, err = s.fetchProducts(ctx, curated)
			if err != nil {
				return productPage{}, err
			}
			s.products.put(curated, page)
		}
		matches := productPage{Items: []product{}, fetched: page.fetched}
		for _, item := range page.Items {
			if strings.Contains(strings.ToLower(item.Title+" "+item.Shop), strings.ToLower(q.keyword)) {
				matches.Items = append(matches.Items, item)
			}
		}
		return matches, nil
	}

	total, _ := result.Total.Int64()
	page := productPage{Items: []product{}, fetched: time.Now()}
	for _, row := range result.Data {
		if item, ok := readProduct(q.source, row); ok {
			page.Items = append(page.Items, item)
		}
	}
	// 淘宝可能在还有下一页时返回不足一页的结果。
	page.More = len(page.Items) > 0 && (total > int64(q.page*productPageSize) ||
		(total == 0 && len(result.Data) >= productPageSize))
	return page, nil
}

func (s *Server) convertProduct(c *gin.Context, req ConvertRequest, ip string) {
	item, ok := s.products.lookup(req.ID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "商品信息已过期，请刷新列表后重新选择"})
		return
	}
	sid := req.SID
	if sid == "" {
		sid = s.cfg.Jutuike.productSID()
	} else if !validSID.MatchString(sid) || strings.Contains(sid, "jutuike") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的跟单参数"})
		return
	}
	key := item.ID + "|" + sid
	if cached, ok := s.convertCache.Get(key); ok {
		c.JSON(http.StatusOK, cached)
		return
	}
	form := url.Values{"source": {item.Source}, "goodsId": {item.goodsID}, "sid": {sid}}
	var result struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	err := s.productRequest(c.Request.Context(), "convert", form, &result)
	if err != nil || result.Code != 1 || !validWebURL(result.Data.URL) {
		message := item.Platform + "商品链接暂时不可用，请稍后重试"
		if strings.Contains(result.Msg, "维护") {
			message = item.Platform + "商品链接正在维护，请稍后重试"
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": message})
		return
	}
	ttl := time.Duration(s.cfg.ConvertCacheTTLMinutes) * time.Minute
	response := ConvertResponse{ID: item.ID, Link: result.Data.URL, IsAffiliate: true, ExpiresAt: time.Now().Add(ttl).Format(time.RFC3339)}
	s.convertCache.Set(key, response, ttl)
	s.appendClickLog(ClickLog{ID: item.ID, SID: sid, IPHash: hashIP(ip, s.cfg.IPHashSalt), UserAgent: truncateRunes(c.Request.UserAgent(), 120), CreatedAt: time.Now()})
	c.JSON(http.StatusOK, response)
}
