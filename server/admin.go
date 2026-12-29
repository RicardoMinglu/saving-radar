package main

import (
	"bytes"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

//go:embed admin/index.html
var adminHTML []byte

//go:embed admin/admin.js
var adminJS []byte

//go:embed admin/admin.css
var adminCSS []byte

//go:embed admin/xhs.html
var xhsHTML []byte

//go:embed admin/xhs.js
var xhsJS []byte

//go:embed admin/xhs.css
var xhsCSS []byte

//go:embed admin/xhs-*.png admin/xhs-*.webp
var xhsImages embed.FS

func registerAdminPage(r *gin.Engine) {
	for _, page := range []struct {
		path, assets  string
		html, js, css []byte
	}{
		{"/admin", "/admin/admin", adminHTML, adminJS, adminCSS},
		{"/admin/xhs", "/admin/xhs", xhsHTML, xhsJS, xhsCSS},
	} {
		r.GET(page.path, func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			c.Header("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; frame-ancestors 'none'; form-action 'self'; base-uri 'none'")
			c.Data(http.StatusOK, "text/html; charset=utf-8", page.html)
		})
		r.GET(page.assets+".js", func(c *gin.Context) {
			c.Header("Cache-Control", "no-cache")
			c.Data(http.StatusOK, "text/javascript; charset=utf-8", page.js)
		})
		r.GET(page.assets+".css", func(c *gin.Context) {
			c.Header("Cache-Control", "no-cache")
			c.Data(http.StatusOK, "text/css; charset=utf-8", page.css)
		})
	}
	r.GET("/admin/xhs-:image", func(c *gin.Context) {
		name := c.Param("image")
		data, err := xhsImages.ReadFile("admin/xhs-" + name)
		if err != nil {
			c.Status(http.StatusNotFound)
			return
		}
		c.Data(http.StatusOK, mime.TypeByExtension(path.Ext(name)), data)
	})
}

func loopbackHost(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

func (s *Server) validAdminToken(c *gin.Context) bool {
	return s.cfg.AdminToken != "" && subtle.ConstantTimeCompare([]byte(c.GetHeader("X-Admin-Token")), []byte(s.cfg.AdminToken)) == 1
}

func (s *Server) requireAdmin(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if s.cfg.AdminToken != "" {
		if !s.validAdminToken(c) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "密码错误，请重试"})
		}
		return
	}
	// Only allow direct local requests when the service itself is bound to loopback.
	r := c.Request
	if !loopbackHost(s.cfg.Addr) || !loopbackHost(r.Host) || !loopbackHost(r.RemoteAddr) ||
		r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" || r.Header.Get("Forwarded") != "" {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "请在本机打开后台，或为服务设置登录密码"})
	}
}

func (s *Server) handleAdminProducts(c *gin.Context) {
	page, ok := s.loadProducts(c)
	if !ok {
		return
	}
	type adminProduct struct {
		product
		Commission     float64 `json:"commission"`
		CommissionRate float64 `json:"commissionRate"`
	}
	items := make([]adminProduct, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, adminProduct{item, item.Commission, item.CommissionRate})
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "more": page.More, "fetched": page.fetched})
}

type commissionOrder struct {
	Title        string `json:"title"`
	Platform     string `json:"platform"`
	Created      string `json:"created"`
	Status       string `json:"status"`
	Fee          string `json:"fee"`
	CreditStatus string `json:"creditStatus"`
}

func (s *Server) handleAdminOrders(c *gin.Context) {
	if !s.listLimiter.Allow(c.ClientIP()) {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "请求过于频繁，请稍后再试"})
		return
	}
	cfg := s.cfg.Jutuike
	if !cfg.Enabled || strings.TrimSpace(cfg.APIKey) == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "请先配置聚推客订单接口的 API 密钥"})
		return
	}
	end := time.Now().In(chinaTime).Truncate(time.Second)
	if raw := c.Query("end"); raw != "" {
		parsed, err := time.ParseInLocation(time.DateTime, raw, chinaTime)
		if err != nil || parsed.After(end) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请选择有效的截止时间（北京时间）"})
			return
		}
		end = parsed
	}
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 || page > 10000 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请检查订单页码"})
		return
	}
	// The provider limits each time range to one hour. Keep the bounds inclusive.
	start := end.Add(time.Second - time.Hour)
	sid := cfg.productSID()
	form := url.Values{
		"apikey": {cfg.APIKey}, "sid": {sid}, "query_type": {"3"},
		"start_time": {start.Format(time.DateTime)}, "end_time": {end.Format(time.DateTime)},
		"page": {strconv.Itoa(page)}, "pageSize": {"100"},
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, "https://api.jutuike.com/union/orders", strings.NewReader(form.Encode()))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法创建订单查询"})
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var result struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	var orders struct {
		LastPage json.Number      `json:"last_page"`
		Rows     []map[string]any `json:"data"`
	}
	err = (&dealClient{http: s.partnerClient}).request(req, &result)
	// An empty query returns code 0 with an array instead of an order page.
	empty := result.Code == 0 && strings.Contains(result.Msg, "无数据")
	if err == nil && result.Code == 1 {
		decoder := json.NewDecoder(bytes.NewReader(result.Data))
		decoder.UseNumber()
		err = decoder.Decode(&orders)
	}
	if err != nil || (!empty && orders.Rows == nil) {
		c.JSON(http.StatusBadGateway, gin.H{"error": "聚推客订单查询失败，请检查接口权限或稍后重试"})
		return
	}
	items := make([]commissionOrder, 0, len(orders.Rows))
	for _, row := range orders.Rows {
		if firstString(row, "sid") != sid {
			continue
		}
		status := firstString(row, "status")
		items = append(items, commissionOrder{
			Title: firstString(row, "order_title"), Platform: firstString(row, "act_name"),
			Created: firstString(row, "create_time"), Status: status, Fee: firstString(row, "jtk_share_fee"),
			CreditStatus: firstString(row, "settle_status"),
		})
	}
	lastPage, _ := orders.LastPage.Int64()
	c.JSON(http.StatusOK, gin.H{
		"items": items, "more": int64(page) < lastPage,
		"start": start.Format(time.DateTime), "end": end.Format(time.DateTime),
	})
}
