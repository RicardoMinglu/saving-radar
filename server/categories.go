package main

import (
	"net/http"
	"slices"
	"strings"
)

func containsAny(text string, words ...string) bool {
	for _, word := range words {
		if strings.Contains(text, word) {
			return true
		}
	}
	return false
}

func inferCategory(text string) string {
	switch {
	case containsAny(text, "银行", "信用卡", "借记卡", "云闪付", "银行卡", "微信支付立减", "支付宝立减"):
		return "bank"
	case containsAny(text, "加油站", "加油券", "加油卡", "油站", "小桔加油", "充电桩", "充电优惠", "充电券", "洗车", "年检", "汽车加油"):
		return "fuel"
	case containsAny(text, "快递", "寄件", "寄快递"):
		return "delivery"
	case containsAny(text, "外卖", "点餐", "吃货", "餐饮", "冰饮", "大牌饮品", "霸王餐", "奶茶", "咖啡", "瑞幸", "星巴克", "肯德基", "汉堡王", "饮品券", "美食", "到餐", "餐券", "夜宵", "麦当劳", "小吃"):
		return "food"
	case containsAny(text, "酒店", "酒旅", "民宿", "钟点房", "住宿", "机票", "火车票", "签证", "旅行", "旅游", "度假", "出游"):
		return "travel"
	case containsAny(text, "打车", "代驾", "网约车", "顺风车", "巴士", "租车", "滴滴", "花小猪", "出行券", "地铁", "公交"):
		return "ride"
	case containsAny(text, "话费", "流量包", "电费", "宽带", "充值", "会员卡券", "开月卡", "视频会员"):
		return "phone"
	case containsAny(text, "电影", "乐园", "玩乐", "周边游", "景点", "门票", "温泉", "滑雪", "变美", "保洁", "随心学", "生活服务", "到店", "团购", "教育"):
		return "leisure"
	case containsAny(text, "闪购", "超市", "便利店", "生鲜", "水果", "零售", "买药", "用药", "鲜花", "医药", "美妆", "品牌馆", "母婴"):
		return "flash"
	case strings.Contains(text, "饿了么"):
		return "food"
	case containsAny(text, "新客", "新人", "拉新", "首单", "新用户"):
		return "new"
	default:
		return "shopping"
	}
}

// Some general API rows have no cate_name or carry a legacy label. Cross-check
// the public directory by ID, without sending credentials to the directory.
func activityGroups(client *http.Client) map[string]string {
	req, _ := http.NewRequest(http.MethodGet, "https://webapi.jutuike.com/public/getActivityList", nil)
	var res struct {
		Code int
		Data []struct {
			Title string
			Info  []map[string]any
		}
	}
	if err := (&dealClient{http: client}).request(req, &res); err != nil || res.Code != 1 {
		return nil
	}
	groups := map[string]string{}
	for _, g := range res.Data {
		for _, row := range g.Info {
			if id := firstString(row, "id"); id != "" && groups[id] == "" {
				groups[id] = cleanText(g.Title)
			}
		}
	}
	return groups
}

func classifyActivity(title, desc, group string) (string, string, string) {
	// The title takes precedence over cross-promotional copy in the description.
	platform, kind := inferPlatform(title, "", "")
	if platform == "精选平台" {
		platform, kind = inferPlatform(desc, "精选优惠", "taobao")
		if platform == "精选优惠" {
			switch group {
			case "美团", "京东外卖", "淘宝闪购", "饿了么", "连锁餐饮", "快递优惠", "电影票":
				platform, kind = inferPlatform(group, "精选优惠", "taobao")
			case "打车出行", "酒店民宿", "特惠酒店", "游玩度假":
				platform, kind = group, "travel"
			}
		}
	}
	category := inferCategory(title)
	if category == "shopping" || category == "new" {
		switch group {
		case "打车出行":
			category = "ride"
		case "酒店民宿", "特惠酒店":
			category = "travel"
		case "电影", "电影票", "游玩度假":
			category = "leisure"
		case "快递优惠":
			category = "delivery"
		case "连锁餐饮", "京东外卖":
			category = "food"
		case "淘宝闪购", "饿了么":
			if !containsAny(title, "京东", "拼多多") {
				category = "flash"
			}
		case "充值":
			category = "phone"
		case "电商":
			category = "shopping"
		default:
			if x := inferCategory(desc); x != "shopping" {
				category = x
			}
		}
	}
	return platform, kind, category
}

func isNewOffer(a Activity) bool {
	return a.Category == "new" || slices.Contains(a.Tags, "新人专享")
}
