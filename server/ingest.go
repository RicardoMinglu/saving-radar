package main

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	htmlTagRe      = regexp.MustCompile(`<[^>]+>`)
	spaceRe        = regexp.MustCompile(`\s+`)
	amountRe       = regexp.MustCompile(`(?:最高可领|最高抵扣|最高省|立减|满减|立省|减|省|¥|￥|送)\s*(\d+(?:\.\d{1,2})?)|(\d+(?:\.\d{1,2})?)\s*元(?:神券包|券包|优惠券|代金券|红包|立减|无门槛|大额)`)
	discountRe     = regexp.MustCompile(`((?:低至|全场|享)?\d+(?:\.\d{1,2})?折起?|低至\d+(?:\.\d{1,2})?元起?|\d+(?:\.\d{1,2})?元购\d+元)`)
	affiliateTitle = regexp.MustCompile(`(?i)(?:CPA\s*\+\s*CPS|CPS\s*\+\s*CPA|CPS|CPA|返佣|高佣专属|高佣|渠道专享|推广活动|推广)`)
)

type rssDocument struct {
	Channel struct {
		Items []rssItem `xml:"item"`
	} `xml:"channel"`
	Entries []atomEntry `xml:"entry"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	Description string `xml:"description"`
	PubDate     string `xml:"pubDate"`
	GUID        string `xml:"guid"`
}

type atomEntry struct {
	ID      string `xml:"id"`
	Title   string `xml:"title"`
	Summary string `xml:"summary"`
	Content string `xml:"content"`
	Updated string `xml:"updated"`
	Link    struct {
		Href string `xml:"href,attr"`
	} `xml:"link"`
}

func (s *Server) runSync() SyncResult {
	if !s.syncMu.TryLock() {
		return SyncResult{Errors: []string{"同步正在进行"}}
	}
	defer s.syncMu.Unlock()
	today := time.Now().In(chinaTime).Format(time.DateOnly)
	client := &http.Client{Timeout: 12 * time.Second}

	var ingested []Activity
	var sourcesOK []string
	var errs []string

	if s.cfg.Jutuike.Enabled && strings.TrimSpace(s.cfg.Jutuike.APIKey) != "" {
		items, err := fetchJutuikeActivities(client, s.cfg.Jutuike, today)
		if err != nil {
			errs = append(errs, "聚推客活动列表同步失败")
			s.mu.RLock()
			for _, a := range s.activities {
				if a.SourceType == "jutuike" {
					a.Fresh = a.Updated == today
					ingested = append(ingested, a)
				}
			}
			s.mu.RUnlock()
		} else {
			sourcesOK = append(sourcesOK, "聚推客联盟")
			ingested = append(ingested, items...)
		}
	}

	for _, src := range s.cfg.RSSSources {
		if !src.Enabled || strings.TrimSpace(src.URL) == "" {
			continue
		}
		items, err := fetchRSSSource(client, src, today)
		if err != nil {
			// Request errors can include the full URL and its credentials.
			errs = append(errs, fmt.Sprintf("RSS[%s] 同步失败", src.Name))
			continue
		}
		sourcesOK = append(sourcesOK, src.Name)
		ingested = append(ingested, items...)
	}

	for _, src := range s.cfg.CPSSources {
		if !src.Enabled || strings.TrimSpace(src.URL) == "" {
			continue
		}
		items, err := fetchCPSSource(client, src, today)
		if err != nil {
			errs = append(errs, fmt.Sprintf("CPS[%s] 同步失败", src.Name))
			continue
		}
		sourcesOK = append(sourcesOK, src.Name)
		ingested = append(ingested, items...)
	}

	local, results, issues := s.syncDeals(s.partnerClient, today)
	errs = append(errs, issues...)
	if len(results) > 0 && len(issues) == 0 {
		sourcesOK = append(sourcesOK, "地区优惠券")
	}
	ingested = append(ingested, local...)
	mode := "live"
	items := ingested
	if s.cfg.IncludeSeedFallback {
		mode = "hybrid"
		if len(ingested) == 0 {
			mode = "seed"
		}
		items = append(items, s.loadSeedActivities()...)
	}
	merged := mergeActivities(items, time.Now())
	report := buildCoverage(s.cfg, merged, results)

	clickCounts := s.loadClickCounts()

	// Preserve auto-pending status and hydrate click counts.
	s.mu.Lock()
	for i := range merged {
		if s.autoPendingIDs[merged[i].ID] {
			merged[i].Status = "pending"
		}
		if cnt := clickCounts[merged[i].ID]; cnt > 0 {
			merged[i].ClickCount = cnt
		}
	}
	s.activities = merged
	s.coverage = report
	s.mode = mode
	s.lastSyncedAt = time.Now()
	syncedAt := s.lastSyncedAt.Format(time.RFC3339)
	snapshot := slices.Clone(merged)
	s.mu.Unlock()
	if err := s.persistActivities(snapshot); err != nil {
		errs = append(errs, "活动快照保存失败")
	}

	return SyncResult{
		SyncedAt:      syncedAt,
		Mode:          mode,
		Total:         len(merged),
		IngestedCount: len(ingested),
		SourcesOK:     sourcesOK,
		Errors:        errs,
	}
}

func fetchRSSSource(client *http.Client, src RSSSource, today string) ([]Activity, error) {
	req, err := http.NewRequest(http.MethodGet, src.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "SavingRadar/1.0 (+local-proxy)")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}

	var doc rssDocument
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, err
	}

	defaultExpires := time.Now().AddDate(0, 0, 7).Format("2006-01-02")

	var out []Activity
	buildItem := func(rawID, title, desc, link, pubDate string) {
		title = cleanText(title)
		if title == "" {
			return
		}
		desc = truncateRunes(cleanText(desc), 120)
		if desc == "" {
			desc = "自动化脚本同步的公开优惠线报，点击查看原活动页面。"
		}
		platform, platformType := inferPlatform(title+" "+desc, src.Platform, src.PlatformType)
		category := src.Category
		if category == "" {
			category = inferCategory(title + " " + desc)
		}
		updated := parseDateOrDefault(pubDate, today)
		tags := append([]string{}, src.Tags...)
		if len(tags) == 0 {
			tags = []string{"自动同步", "线报"}
		}

		out = append(out, Activity{
			ID:           "rss-" + shortHash(src.Name+"|"+rawID+"|"+link+"|"+title),
			Category:     category,
			Platform:     platform,
			PlatformType: platformType,
			Title:        title,
			Description:  desc,
			Region:       nil,
			Tags:         tags,
			Expires:      defaultExpires,
			Updated:      updated,
			Amount:       extractAmount(title + " " + desc),
			Status:       "valid",
			Fresh:        updated == today,
			Link:         strings.TrimSpace(link),
			Steps:        []string{"点击「去领券」打开原活动或商品页面", "核对当前价格、满减门槛与适用地区", "结算前确认最终实付金额"},
			Source:       src.Name,
			SourceType:   "rss",
			IsAffiliate:  src.IsAffiliate,
			NeedConvert:  src.IsAffiliate,
		})
	}

	for _, item := range doc.Channel.Items {
		buildItem(item.GUID, item.Title, item.Description, item.Link, item.PubDate)
	}
	for _, entry := range doc.Entries {
		desc := entry.Summary
		if desc == "" {
			desc = entry.Content
		}
		buildItem(entry.ID, entry.Title, desc, entry.Link.Href, entry.Updated)
	}
	return out, nil
}

func fetchCPSSource(client *http.Client, src CPSSource, today string) ([]Activity, error) {
	u, err := url.Parse(src.URL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	for key, value := range src.Params {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
			continue
		}
		q.Set(key, value)
	}
	if src.APIKey != "" {
		param := src.APIKeyParam
		if param == "" {
			param = "apikey"
		}
		q.Set(param, src.APIKey)
	}
	if src.PID != "" {
		param := src.PIDParam
		if param == "" {
			param = "pid"
		}
		q.Set(param, src.PID)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "SavingRadar/1.0 (+local-proxy)")
	for k, v := range src.Headers {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}

	rows, err := extractJSONRows(body)
	if err != nil {
		return nil, err
	}

	defaultExpires := time.Now().AddDate(0, 0, 14).Format("2006-01-02")
	sourceName := strings.TrimSpace(src.Name)
	if sourceName == "" {
		sourceName = "官方活动"
	}

	var out []Activity
	for _, row := range rows {
		region := explicitRegions(row)

		title := firstString(row, "title", "goods_name", "name", "act_name", "item_title")
		if title == "" {
			continue
		}
		rawID := firstString(row, "id", "act_id", "goods_id", "item_id")
		desc := firstString(row, "description", "desc", "sub_title", "coupon_info")
		if desc == "" {
			desc = "精选热门优惠活动，点击直达官方领券入口。"
		}
		link := firstString(row, "link", "url", "click_url", "coupon_click_url", "h5_url", "short_url")
		code := firstString(row, "code", "kouling", "tpwd", "coupon_code")
		expires := parseDateOrDefault(firstString(row, "expires", "end_time", "coupon_end_time"), defaultExpires)
		updated := parseDateOrDefault(firstString(row, "updated", "update_time"), today)
		amount := firstFloat(row, "amount", "coupon_amount", "discount", "coupon_money")
		if amount == 0 {
			amount = extractAmount(title + " " + desc)
		}
		platform, platformType := inferPlatform(
			firstString(row, "platform", "shop_type")+" "+title,
			src.Platform,
			src.PlatformType,
		)
		category := firstString(row, "category")
		if category == "" {
			category = src.Category
		}
		if category == "" {
			category = inferCategory(title + " " + desc)
		}

		out = append(out, Activity{
			ID:           "cps-" + shortHash(src.Name+"|"+rawID+"|"+title),
			Category:     category,
			Platform:     platform,
			PlatformType: platformType,
			Title:        cleanConsumerTitle(title),
			Description:  truncateRunes(cleanConsumerTitle(desc), 120),
			Region:       region,
			Tags:         []string{"限时优惠", "每日更新"},
			Expires:      expires,
			Updated:      updated,
			Amount:       amount,
			Status:       "valid",
			Fresh:        updated == today,
			Code:         code,
			Link:         link,
			Steps:        []string{"点击「去领券」或「复制口令」进入官方活动页", "按页面提示领券并核对使用门槛", "付款前在收银台确认优惠已生效"},
			Source:       sourceName,
			SourceType:   "cps",
			IsAffiliate:  src.IsAffiliate,
			NeedConvert:  true,
			Note:         "实际优惠额度、适用地区与名额以官方页面为准。",
		})
	}
	return out, nil
}

func (s *Server) loadSeedActivities() []Activity {
	path := filepath.Join(s.cfg.DataDir, "seed_activities.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var items []Activity
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	return items
}

func (s *Server) persistActivities(items []Activity) error {
	if err := os.MkdirAll(s.cfg.DataDir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.cfg.DataDir, "activities.json.tmp")
	dst := filepath.Join(s.cfg.DataDir, "activities.json")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func extractJSONRows(body []byte) ([]map[string]any, error) {
	var top any
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, err
	}
	if arr, ok := top.([]any); ok {
		return toMapSlice(arr), nil
	}
	obj, ok := top.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("unexpected JSON root")
	}
	for _, key := range []string{"activities", "items", "list", "content", "data"} {
		v, exists := obj[key]
		if !exists {
			continue
		}
		if arr, ok := v.([]any); ok {
			return toMapSlice(arr), nil
		}
		if nested, ok := v.(map[string]any); ok {
			for _, sub := range []string{"list", "items", "records", "data"} {
				if arr, ok := nested[sub].([]any); ok {
					return toMapSlice(arr), nil
				}
			}
		}
	}
	return nil, nil
}

func toMapSlice(arr []any) []map[string]any {
	out := make([]map[string]any, 0, len(arr))
	for _, el := range arr {
		if m, ok := el.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
			if n, ok := v.(json.Number); ok {
				return n.String()
			}
			if n, ok := v.(float64); ok {
				return strconv.FormatInt(int64(n), 10)
			}
		}
	}
	return ""
}

func firstFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch val := v.(type) {
		case float64:
			if val > 0 {
				return val
			}
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil && f > 0 {
				return f
			}
		}
	}
	return 0
}

func cleanText(s string) string {
	s = html.UnescapeString(s)
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = spaceRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func cleanConsumerTitle(s string) string {
	s = cleanText(s)
	s = strings.ReplaceAll(s, "推广活动", "优惠活动")
	s = strings.ReplaceAll(s, "CPA返佣活动", "新人优惠活动")
	s = strings.ReplaceAll(s, "返佣", "优惠")
	s = affiliateTitle.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "【】", "")
	s = strings.ReplaceAll(s, "[]", "")
	s = spaceRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func extractAmount(s string) float64 {
	m := amountRe.FindStringSubmatch(s)
	if len(m) == 0 {
		return 0
	}
	numStr := m[1]
	if numStr == "" && len(m) > 2 {
		numStr = m[2]
	}
	f, err := strconv.ParseFloat(numStr, 64)
	if err != nil {
		return 0
	}
	return f
}

func parseDateOrDefault(raw, fallback string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	if len(raw) >= 10 && raw[4] == '-' && raw[7] == '-' {
		return raw[:10]
	}
	layouts := []string{
		time.RFC3339,
		time.RFC1123Z,
		time.RFC1123,
		time.RFC822Z,
		"2006-01-02 15:04:05",
		"2006/01/02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Format("2006-01-02")
		}
	}
	return fallback
}

func extractDiscountLabel(s string) string {
	if m := discountRe.FindStringSubmatch(s); len(m) > 1 {
		return m[1]
	}
	switch {
	case strings.Contains(s, "无门槛"):
		return "无门槛券"
	case strings.Contains(s, "神券") || strings.Contains(s, "券包"):
		return "大额券包"
	case strings.Contains(s, "特惠") || strings.Contains(s, "特价"):
		return "限时特惠"
	}
	return ""
}

func inferPlatform(text, fallbackName, fallbackType string) (string, string) {
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(text, "美团"):
		return "美团", "meituan"
	case strings.Contains(text, "饿了么"):
		return "饿了么", "taobao"
	case strings.Contains(text, "飞猪"):
		return "飞猪旅行", "travel"
	case strings.Contains(text, "同程"):
		return "同程旅行", "travel"
	case strings.Contains(text, "携程"):
		return "携程旅行", "travel"
	case strings.Contains(text, "滴滴") || strings.Contains(text, "小桔"):
		return "滴滴出行", "travel"
	case strings.Contains(text, "花小猪"):
		return "花小猪", "travel"
	case strings.Contains(text, "高德"):
		return "高德打车", "travel"
	case strings.Contains(text, "京东") || strings.Contains(lower, "jd"):
		return "京东", "jd"
	case strings.Contains(text, "淘宝") || strings.Contains(text, "天猫") || strings.Contains(text, "口碑"):
		return "淘宝", "taobao"
	case strings.Contains(text, "拼多多"):
		return "拼多多", "jd"
	case strings.Contains(text, "唯品会"):
		return "唯品会", "jd"
	case strings.Contains(text, "抖音"):
		return "抖音商城", "tiktok"
	case strings.Contains(text, "瑞幸") || strings.Contains(text, "星巴克") || strings.Contains(text, "麦当劳") || strings.Contains(text, "肯德基") || strings.Contains(text, "汉堡王") || strings.Contains(text, "霸王茶姬") || strings.Contains(text, "库迪") || strings.Contains(text, "奶茶") || strings.Contains(text, "点餐"):
		return "连锁餐饮", "meituan"
	case strings.Contains(text, "快递") || strings.Contains(text, "寄件") || strings.Contains(text, "顺丰") || strings.Contains(text, "菜鸟"):
		return "特价快递", "travel"
	case strings.Contains(text, "电影") || strings.Contains(text, "影票"):
		return "特惠电影", "tiktok"
	case strings.Contains(text, "联联") || strings.Contains(text, "旅划算") || strings.Contains(text, "周边游") || strings.Contains(text, "乐园") || strings.Contains(text, "门票"):
		return "周边玩乐", "travel"
	case strings.Contains(text, "会员") || strings.Contains(text, "视频") || strings.Contains(text, "卡券"):
		return "会员卡券", "mobile"
	case strings.Contains(text, "云闪付"):
		return "云闪付", "union"
	case strings.Contains(text, "银行") || strings.Contains(text, "支付宝") || strings.Contains(text, "微信支付"):
		return "银行支付", "bank"
	case strings.Contains(text, "移动") || strings.Contains(text, "联通") || strings.Contains(text, "电信") || strings.Contains(text, "话费") || strings.Contains(text, "电费"):
		return "充值缴费", "mobile"
	}
	if fallbackName != "" {
		if fallbackType == "" {
			fallbackType = "taobao"
		}
		return fallbackName, fallbackType
	}
	return "精选平台", "taobao"
}

func inferCategory(text string) string {
	switch {
	case strings.Contains(text, "加油") || strings.Contains(text, "小桔") || strings.Contains(text, "充电") || strings.Contains(text, "油站") || strings.Contains(text, "洗车"):
		return "fuel"
	case strings.Contains(text, "话费") || strings.Contains(text, "流量") || strings.Contains(text, "电费") || strings.Contains(text, "宽带") || strings.Contains(text, "充值") || strings.Contains(text, "会员卡券"):
		return "phone"
	case strings.Contains(text, "银行") || strings.Contains(text, "信用卡") || strings.Contains(text, "借记卡") || strings.Contains(text, "云闪付"):
		return "bank"
	case strings.Contains(text, "外卖") || strings.Contains(text, "饿了么") || strings.Contains(text, "餐饮") || strings.Contains(text, "咖啡") || strings.Contains(text, "奶茶") || strings.Contains(text, "冰饮") || strings.Contains(text, "点餐") || strings.Contains(text, "瑞幸") || strings.Contains(text, "星巴克") || strings.Contains(text, "麦当劳") || strings.Contains(text, "肯德基") || strings.Contains(text, "汉堡王") || strings.Contains(text, "电影") || strings.Contains(text, "乐园") || strings.Contains(text, "周边游") || strings.Contains(text, "玩乐") || strings.Contains(text, "团购") || strings.Contains(text, "到店") || strings.Contains(text, "闪购"):
		return "food"
	case strings.Contains(text, "新客") || strings.Contains(text, "新人") || strings.Contains(text, "拉新") || strings.Contains(text, "CPA"):
		return "new"
	default:
		return "shopping"
	}
}

func shortHash(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:6])
}

func fetchJutuikeActivities(client *http.Client, cfg JutuikeConfig, today string) ([]Activity, error) {
	baseURL := strings.TrimSpace(cfg.ActListURL)
	if baseURL == "" {
		baseURL = "http://api.jutuike.com/union/act_list"
	}
	pageSize := cfg.PageSize
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 100
	}
	maxPages := cfg.MaxPages
	if maxPages <= 0 {
		maxPages = 5
	}

	defaultExpires := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	var out []Activity

	for page := 1; page <= maxPages; page++ {
		u, err := url.Parse(baseURL)
		if err != nil {
			return nil, fmt.Errorf("活动地址无效")
		}
		q := u.Query()
		q.Set("apikey", cfg.APIKey)
		q.Set("page", strconv.Itoa(page))
		q.Set("pageSize", strconv.Itoa(pageSize))
		u.RawQuery = q.Encode()

		req, err := http.NewRequest(http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, fmt.Errorf("聚推客活动地址无效")
		}
		req.Header.Set("User-Agent", "SavingRadar/1.0 (+local-proxy)")

		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("聚推客活动请求失败")
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}

		var parsed struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
			Data struct {
				CurrentPage any              `json:"current_page"`
				LastPage    any              `json:"last_page"`
				Data        []map[string]any `json:"data"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return nil, fmt.Errorf("decode jutuike act_list: %w", err)
		}
		if parsed.Code != 1 {
			return nil, fmt.Errorf("jutuike error code=%d", parsed.Code)
		}
		if parsed.Data.Data == nil {
			return nil, fmt.Errorf("活动列表缺少数据字段")
		}
		lastPage := anyToInt(parsed.Data.LastPage)

		for _, row := range parsed.Data.Data {
			actID := firstString(row, "act_id")
			rawTitle := cleanText(firstString(row, "act_name", "title"))
			if actID == "" || rawTitle == "" {
				continue
			}
			rawDesc := cleanText(firstString(row, "desc", "introduce"))
			combined := rawTitle + " " + rawDesc
			title := cleanConsumerTitle(rawTitle)
			if title == "" {
				title = rawTitle
			}
			desc := cleanConsumerTitle(rawDesc)
			if desc == "" {
				desc = "官方直达优惠活动，点击「去领券」即可获取最新领券入口。"
			}
			note := "实际优惠额度、适用地区与使用门槛以官方领券页和结算页为准。"
			expires := parseDateOrDefault(firstString(row, "end_date"), defaultExpires)
			platform, platformType := inferPlatform(combined, "精选优惠", "taobao")
			category := inferCategory(combined)
			amount := extractAmount(combined)
			discountLabel := ""
			if amount == 0 {
				discountLabel = extractDiscountLabel(combined)
			}
			icon := strings.TrimSpace(firstString(row, "icon"))
			banner := strings.TrimSpace(firstString(row, "img"))

			tags := []string{"官方直达"}
			switch {
			case strings.Contains(combined, "CPA") || strings.Contains(combined, "拉新") || strings.Contains(combined, "新客"):
				tags = append(tags, "新人专享")
			case strings.Contains(combined, "外卖"):
				tags = append(tags, "外卖红包")
			case strings.Contains(combined, "加油") || strings.Contains(combined, "小桔"):
				tags = append(tags, "车主加油")
			case strings.Contains(combined, "打车") || strings.Contains(combined, "代驾") || strings.Contains(combined, "出行"):
				tags = append(tags, "出行优惠")
			case strings.Contains(combined, "酒店") || strings.Contains(combined, "机票"):
				tags = append(tags, "酒旅特惠")
			case strings.Contains(combined, "快递") || strings.Contains(combined, "寄件"):
				tags = append(tags, "快递折扣")
			default:
				tags = append(tags, "限时优惠")
			}

			out = append(out, Activity{
				ID:            "jtk-" + actID,
				ExternalID:    actID,
				Category:      category,
				Platform:      platform,
				PlatformType:  platformType,
				Icon:          icon,
				Banner:        banner,
				Title:         title,
				Description:   truncateRunes(desc, 120),
				Region:        explicitRegions(row),
				Tags:          tags,
				Expires:       expires,
				Updated:       today,
				Amount:        amount,
				DiscountLabel: discountLabel,
				Status:        "valid",
				Fresh:         true,
				Steps: []string{
					"点击「去领券」获取最新官方领券入口或小程序码",
					"跳转官方页面或微信扫码领取优惠券包",
					"付款前在结算页确认立减或红包已生效",
				},
				Source:      "官方活动",
				SourceType:  "jutuike",
				IsAffiliate: true,
				NeedConvert: true,
				Note:        note,
			})
		}

		if lastPage == 0 || page >= lastPage {
			break
		}
	}

	return out, nil
}

func anyToInt(v any) int {
	switch val := v.(type) {
	case float64:
		return int(val)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(val))
		return n
	default:
		return 0
	}
}
