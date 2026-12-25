package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var chinaTime = time.FixedZone("CST", 8*60*60)
var validSID = regexp.MustCompile("^[a-z0-9]{1,50}$")

func (cfg MeituanConfig) ready() bool {
	return cfg.Enabled && strings.TrimSpace(cfg.AppKey) != "" && strings.TrimSpace(cfg.AppSecret) != ""
}

func (city City) hasMeituan() bool {
	return city.MeituanCityID != "" && city.Latitude > 0 && city.Latitude <= 90000000 && city.Longitude > 0 && city.Longitude <= 180000000
}

type dealClient struct {
	http     *http.Client
	interval time.Duration
	next     time.Time
}

func (client *dealClient) request(req *http.Request, result any) error {
	if wait := time.Until(client.next); wait > 0 {
		time.Sleep(wait)
	}
	client.next = time.Now().Add(client.interval)
	resp, err := client.http.Do(req)
	if err != nil {
		return errors.New("平台请求失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 4<<20))
	decoder.UseNumber()
	if err := decoder.Decode(result); err != nil {
		return errors.New("平台响应解析失败")
	}
	return nil
}

// Meituan CPS Open API signs the exact JSON bytes, the sorted S-Ca headers and the path.
func (cfg MeituanConfig) signedRequest(action string, body any, now time.Time) (*http.Request, error) {
	if !cfg.ready() {
		return nil, errors.New("美团联盟待授权")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	path := "/cps_open/common/api/v1/" + action
	req, err := http.NewRequest(http.MethodPost, "https://media.meituan.com"+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	timestamp := strconv.FormatInt(now.UnixMilli(), 10)
	digest := md5.Sum(raw)
	contentMD5 := base64.StdEncoding.EncodeToString(digest[:])
	signed := "POST\n" + contentMD5 + "\nS-Ca-App:" + cfg.AppKey + "\nS-Ca-Timestamp:" + timestamp + "\n" + path
	mac := hmac.New(sha256.New, []byte(cfg.AppSecret))
	mac.Write([]byte(signed))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-MD5", contentMD5)
	req.Header.Set("S-Ca-App", cfg.AppKey)
	req.Header.Set("S-Ca-Timestamp", timestamp)
	req.Header.Set("S-Ca-Signature-Headers", "S-Ca-App,S-Ca-Timestamp")
	req.Header.Set("S-Ca-Signature", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	return req, nil
}

type meituanDeal struct {
	AvailablePoiInfo struct{ AvailablePoiNum int }
	BrandInfo        struct{ BrandName string }
	CouponPackDetail struct {
		Name            string
		ProductViewSign string
		SKUViewID       string
		SaleStatus      *bool
		EndTime         int64
		BizLine         int
		Platform        int
		CategoryName    string
		StartTime       int64
	}
}

func (client *dealClient) fetchMeituan(cfg MeituanConfig, city City, bizLine int, today string) ([]Activity, error) {
	if !city.hasMeituan() || !cfg.allows(city.Code) {
		return nil, errors.New("缺少已校验的美团城市及坐标")
	}
	req, err := cfg.signedRequest("query_coupon", map[string]any{
		"platform": 2, "bizLine": bizLine, "listTopiId": 3,
		"cityId": city.MeituanCityID, "latitude": city.Latitude, "longitude": city.Longitude,
	}, time.Now())
	if err != nil {
		return nil, err
	}
	var res struct {
		Code *int
		Data []meituanDeal
	}
	if err := client.request(req, &res); err != nil {
		return nil, err
	}
	if res.Code == nil || *res.Code != 0 || res.Data == nil {
		return nil, errors.New("美团商品查询未成功")
	}
	var items []Activity
	for _, row := range res.Data {
		detail := row.CouponPackDetail
		if row.AvailablePoiInfo.AvailablePoiNum <= 0 || (detail.SaleStatus != nil && !*detail.SaleStatus) {
			continue
		}
		if detail.StartTime > 1e12 {
			detail.StartTime /= 1000
		}
		if detail.StartTime > time.Now().Unix() {
			continue
		}
		if (detail.Platform != 0 && detail.Platform != 2) || (detail.BizLine != 0 && detail.BizLine != bizLine) {
			continue
		}
		sign := strings.TrimSpace(detail.ProductViewSign)
		if sign == "" && detail.SKUViewID != "" {
			sign = "sku:" + detail.SKUViewID
		}
		if sign == "" || strings.TrimSpace(detail.Name) == "" {
			continue
		}
		label := "到店餐饮"
		if bizLine == 2 {
			label = "休闲娱乐"
		}
		a := localActivity("meituan", sign, detail.Name, city, today)
		if detail.SKUViewID != "" {
			a.ID = "meituan-" + detail.SKUViewID
		}
		a.Source = "美团联盟"
		a.BizLine = bizLine
		a.NeedConvert = true
		a.Tags = []string{label, "同城热销"}
		a.Description = strings.TrimSpace(row.BrandInfo.BrandName + " " + detail.CategoryName)
		if a.Description == "" {
			a.Description = label + " · 使用前请核对可用门店"
		}
		a.EndTime = detail.EndTime
		if a.EndTime > 1e12 {
			a.EndTime /= 1000
		}
		if a.EndTime > 0 {
			a.Expires = time.Unix(a.EndTime, 0).In(chinaTime).Format(time.DateOnly)
		}
		if !a.expired(time.Now()) {
			items = append(items, a)
		}
	}
	return items, nil
}

func (cfg MeituanConfig) allows(code string) bool {
	return len(cfg.CityCodes) == 0 || slices.Contains(cfg.CityCodes, code)
}

func (cfg MeituanConfig) referral(client *http.Client, a Activity, sid string) (string, error) {
	if sid == "" {
		sid = cfg.SID
	}
	body := map[string]any{"platform": 2, "bizLine": a.BizLine, "linkType": 1}
	if sku, legacy := strings.CutPrefix(a.ExternalID, "sku:"); legacy {
		body["skuViewId"] = sku
	} else {
		body["productViewSign"] = a.ExternalID
	}
	if sid != "" {
		body["sid"] = sid
	}
	req, err := cfg.signedRequest("get_referral_link", body, time.Now())
	if err != nil {
		return "", err
	}
	var res struct {
		Code *int
		Data string
	}
	if err := (&dealClient{http: client}).request(req, &res); err != nil {
		return "", err
	}
	if res.Code == nil || *res.Code != 0 || !validWebURL(res.Data) {
		return "", errors.New("美团取链失败")
	}
	return res.Data, nil
}

func validWebURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Hostname() != "" && parsed.User == nil
}

func (a Activity) expired(now time.Time) bool {
	return (a.EndTime > 0 && a.EndTime <= now.Unix()) || (a.Expires != "" && a.Expires < now.In(chinaTime).Format(time.DateOnly))
}

func localActivity(source, id, title string, city City, today string) Activity {
	return Activity{ID: source + "-" + id, ExternalID: id, SourceType: source,
		Title: cleanText(title), Category: "food", Platform: "美团", PlatformType: "meituan",
		Region: []string{city.Code}, Updated: today, Fresh: true, Status: "valid", IsAffiliate: true,
		Tags: []string{"到店优惠"}, Steps: []string{"打开领券页，核对适用门店和使用时间", "领券后在指定门店使用，付款前确认优惠金额"}}
}

type jutuikeDeal struct {
	DealBaseInfo struct {
		DealGroupID json.Number
		DealTitle   string
		Description string
	}
	ShopInfo struct {
		CityName string
		ShopName string
	}
	CouponInfo struct {
		CouponPageURL  string
		ValidStartDate string
		ValidEndDate   string
		DiscountPrice  float64
	}
}

func (client *dealClient) fetchJutuikeDeals(cfg JutuikeConfig, city City, cat int, today string) ([]Activity, error) {
	cityID := cfg.JutuikeCityID[city.Code]
	if cityID <= 0 || cat <= 0 || !cfg.DealsEnabled || cfg.PubID == "" {
		return nil, errors.New("聚推客城市参数缺失")
	}
	sid := cfg.DefaultSID
	if sid == "" {
		sid = "savingradar"
	}
	if !validSID.MatchString(sid) || strings.Contains(sid, "jutuike") {
		return nil, errors.New("聚推客 sid 无效")
	}
	endpoint := cfg.DealsURL
	if endpoint == "" {
		endpoint = "https://api.act.jutuike.com/mtfx/search_deals"
	}
	size := cfg.PageSize
	if size <= 0 || size > 100 {
		size = 20
	}
	pages := max(1, cfg.MaxPages)
	var items []Activity
	for page := 1; page <= pages; page++ {
		req, err := http.NewRequest("GET", endpoint, nil)
		if err != nil {
			return nil, errors.New("聚推客城市接口地址无效")
		}
		q := req.URL.Query()
		q.Set("pub_id", cfg.PubID)
		q.Set("sid", sid)
		q.Set("cityId", strconv.Itoa(cityID))
		q.Set("cat0Id", strconv.Itoa(cat))
		q.Set("page", strconv.Itoa(page))
		q.Set("size", strconv.Itoa(size))
		req.URL.RawQuery = q.Encode()
		var res struct {
			Code int
			Data struct {
				Records     []jutuikeDeal
				RecordCount int
			}
		}
		if err := client.request(req, &res); err != nil {
			return nil, err
		}
		if res.Code != 1 || res.Data.Records == nil {
			return nil, errors.New("聚推客团单查询失败")
		}
		for _, row := range res.Data.Records {
			shop := row.ShopInfo
			if directory.codes[strings.TrimSpace(shop.CityName)] != city.Code {
				continue
			}
			info, coupon := row.DealBaseInfo, row.CouponInfo
			if info.DealGroupID == "" || info.DealGroupID == "0" || info.DealTitle == "" || !validWebURL(coupon.CouponPageURL) {
				continue
			}
			start := parseDateOrDefault(coupon.ValidStartDate, "")
			end := parseDateOrDefault(coupon.ValidEndDate, "")
			if start > today || (end != "" && end < today) {
				continue
			}
			a := localActivity("jtk-deal", info.DealGroupID.String(), shop.ShopName+" "+info.DealTitle, city, today)
			a.Source = "聚推客"
			a.Description = truncateRunes(cleanText(info.Description), 120)
			a.Amount = coupon.DiscountPrice / 100
			a.Link = coupon.CouponPageURL
			a.Expires = end
			items = append(items, a)
		}
		if len(res.Data.Records) < size || page*size >= res.Data.RecordCount {
			break
		}
	}
	return items, nil
}
