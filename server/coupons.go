package main

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The two partner catalogs use their own IDs, time fields and link formats.
// Their coupon IDs are not interchangeable with /union/act IDs.
const (
	mtCoupon = "jtk-meituan-coupon"
	tbFlash  = "jtk-taobao-flash"
)

type couponFeed struct {
	id, name, platform, platformType, path string
	enabled                                func(JutuikeConfig) bool
}

var couponFeeds = []couponFeed{
	{mtCoupon, "美团券包", "美团", "meituan", "Meituan/coupon_ad_list", func(c JutuikeConfig) bool { return c.MeituanCoupons }},
	{tbFlash, "淘宝闪购品牌活动", "淘宝闪购", "taobao", "ele/getEleCouponList", func(c JutuikeConfig) bool { return c.TaobaoFlash }},
}

func isCouponFeed(source string) bool { return source == mtCoupon || source == tbFlash }

func (s *Server) jtkPost(ctx context.Context, path string, params url.Values, out any) error {
	params.Set("apikey", s.cfg.Jutuike.APIKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.jutuike.com/"+path, strings.NewReader(params.Encode()))
	if err != nil {
		return errFeed
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return (&dealClient{http: s.partnerClient}).request(req, out)
}

var couponID = regexp.MustCompile(`^[0-9]{1,20}(-[0-9]{1,20})?$`)
var couponSID = regexp.MustCompile(`^[a-zA-Z0-9_]{1,30}$`)

func firstWebURL(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if validWebURL(value) {
			return value
		}
	}
	return ""
}

// Date-only end dates include the full day. EndTime is always exclusive.
func campaignTime(raw string, end bool) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	layout := time.DateTime
	if len(raw) == 10 {
		layout = time.DateOnly
	}
	t, err := time.ParseInLocation(layout, raw, chinaTime)
	if err != nil {
		return time.Time{}, false
	}
	if end {
		if layout == time.DateOnly {
			t = t.AddDate(0, 0, 1)
		} else {
			t = t.Add(time.Second)
		}
	}
	return t, true
}

func readCoupon(f couponFeed, row map[string]any) (Activity, bool) {
	id := firstString(row, "coupon_id")
	title := cleanConsumerTitle(firstString(row, "xcx_short_title", "short_title", "title"))
	if !couponID.MatchString(id) || title == "" {
		return Activity{}, false
	}
	start, end := firstString(row, "start_time"), firstString(row, "end_time")
	if f.id == mtCoupon {
		start, end, _ = strings.Cut(firstString(row, "activity_date"), "至")
	}
	from, ok := campaignTime(start, false)
	until, valid := campaignTime(end, true)
	if !ok || !valid || !until.After(from) {
		return Activity{}, false
	}
	desc := cleanConsumerTitle(firstString(row, "title", "short_title"))
	tags := []string{f.name}
	if f.id == tbFlash {
		tags = append(tags, "饿了么")
	}
	if extra := cleanConsumerTitle(firstString(row, "tags")); extra != "" && extra != f.name {
		tags = append(tags, truncateRunes(extra, 15))
	}
	text := title + " " + desc
	category := inferCategory(text)
	if category == "shopping" && f.id == tbFlash {
		if containsAny(text, "全国品牌日", "小吃", "夜宵", "外卖", "餐饮", "美食", "吃货") {
			category = "food"
		} else {
			category = "flash"
		}
	}
	if desc == "" || desc == title {
		desc = "打开" + f.platform + "活动页查看可领优惠，使用前请核对城市、门店和订单门槛。"
	}
	return Activity{
		ID: f.id + "-" + id, ExternalID: id, SourceType: f.id, Source: f.name, Platform: f.platform, PlatformType: f.platformType,
		Title: title, Description: truncateRunes(desc, 120), Tags: tags, Category: category,
		Icon: firstWebURL(firstString(row, "icon")), Banner: firstWebURL(firstString(row, "bg_images")),
		StartTime: from.Unix(), EndTime: until.Unix(), Updated: from.Format(time.DateOnly), Expires: until.Add(-time.Second).Format(time.DateOnly),
		Region: explicitRegions(row), Status: "valid", DiscountLabel: extractDiscountLabel(text),
		IsAffiliate: true, NeedConvert: true,
		Steps: []string{"点击「去领券」打开活动页，或用微信识别小程序码", "核对收货地址或门店、优惠门槛与名额", "在平台结算页确认实际优惠"},
	}, true
}

func (s *Server) fetchCoupons(ctx context.Context, f couponFeed) ([]Activity, error) {
	var items []Activity
	for page := 1; page <= 5; page++ {
		params := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {"100"}}
		var res struct {
			Code int
			Data struct {
				Last any              `json:"last_page"`
				Rows []map[string]any `json:"data"`
			}
		}
		if err := s.jtkPost(ctx, f.path, params, &res); err != nil || res.Code != 1 || res.Data.Rows == nil {
			return nil, errFeed
		}
		for _, row := range res.Data.Rows {
			if a, ok := readCoupon(f, row); ok {
				items = append(items, a)
			}
		}
		if page == 1 && len(items) == 0 && len(res.Data.Rows) > 0 {
			return nil, errFeed
		}
		if anyToInt(res.Data.Last) <= page {
			break
		}
	}
	return items, nil
}

func (s *Server) convertCoupon(ctx context.Context, a Activity, sid string) (ConvertResponse, error) {
	cfg := s.cfg.Jutuike
	if !cfg.Enabled || cfg.APIKey == "" || !couponID.MatchString(a.ExternalID) {
		return ConvertResponse{}, errFeed
	}
	if sid == "" {
		sid = cfg.productSID()
	}
	if !couponSID.MatchString(sid) || strings.Contains(strings.ToLower(sid), "jutuike") {
		return ConvertResponse{}, errFeed
	}
	form := url.Values{"sid": {sid}}
	var result ConvertResponse
	switch {
	case a.SourceType == mtCoupon && cfg.MeituanCoupons:
		form.Set("type", "15")
		form.Set("actId", a.ExternalID)
		var res struct {
			Code int
			Data struct {
				H5    string
				Short string                    `json:"short_h5"`
				App   struct{ MiniCode string } `json:"we_app_info"`
			}
		}
		if err := s.jtkPost(ctx, "Meituan/act", form, &res); err != nil || res.Code != 1 {
			return result, errFeed
		}
		result.Link = firstWebURL(res.Data.H5, res.Data.Short)
		result.MiniCode = firstWebURL(res.Data.App.MiniCode)
	case a.SourceType == tbFlash && cfg.TaobaoFlash:
		form.Set("activity_id", a.ExternalID)
		var res struct {
			Code int
			Data struct {
				Link struct {
					H5    string `json:"h5_url"`
					Short string `json:"h5_short_link"`
					TB    struct {
						URL string `json:"h5_url"`
					} `json:"taobao_promotion"`
					WX struct {
						QR string `json:"wx_qr_code"`
					} `json:"wx_promotion"`
					MiniQR string `json:"mini_qrcode"`
					Alipay struct {
						URL string `json:"h5_url"`
					} `json:"alipay_promotion"`
				}
			}
		}
		if err := s.jtkPost(ctx, "ele/kbact", form, &res); err != nil || res.Code != 1 {
			return result, errFeed
		}
		link := res.Data.Link
		result.Link = firstWebURL(link.TB.URL, link.H5, link.Short, link.Alipay.URL)
		if strings.Contains(a.Title, "支付宝") && validWebURL(link.Alipay.URL) {
			result.Link = link.Alipay.URL
		}
		result.MiniCode = firstWebURL(link.WX.QR, link.MiniQR)
	}
	if result.Link == "" && result.MiniCode == "" {
		return result, errFeed
	}
	return result, nil
}
