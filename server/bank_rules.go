package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Restrict parsing to the bank's stated event window. Publication dates,
// eligibility examples, later redemption dates and transaction examples do
// not establish that a promotion is currently running.
var (
	bankWindow  = regexp.MustCompile(`(?:(20\d\d)[年./-](\d{1,2})[月./-](\d{1,2})日?(\d{1,2}:\d\d(?::\d\d)?)?|即日)起?(?:至|到|-|—+|~|～)(?:(20\d\d)[年./-])?(\d{1,2})[月./-](\d{1,2})日?(\d{1,2}:\d\d(?::\d\d)?)?`)
	bankHeading = regexp.MustCompile(`活动(?:开展)?时间|活动期限|活动日期|活动周期`)
	bankYear    = regexp.MustCompile(`^20\d\d年(?:\d{1,2}月[-至]20\d\d年\d{1,2}月)?`)
	bankSuffix  = regexp.MustCompile(`(?:营销活动方案|营销活动细则|活动细则|活动方案|活动)(?:[（(]\d{1,2}[-—至]\d{1,2}月[）)])?$`)
	bankContent = regexp.MustCompile(`(?:活动内容|活动形式|活动说明)[:：]?`)
	bankBenefit = regexp.MustCompile(`(?:满|单笔满)\d+(?:\.\d+)?元(?:随机)?(?:立减|减)\d+(?:\.\d+)?(?:元)?(?:[-~至—]\d+(?:\.\d+)?元)?`)
	bankClock   = regexp.MustCompile(`(?:每日|每天|每周[一二三四五六日])\d{1,2}:\d{2}(?::\d\d)?(?:起|[-至]\d{1,2}:\d\d(?::\d\d)?)`)
)

func bankDate(y, month, day, clock string, end bool) (time.Time, bool) {
	m, _ := strconv.Atoi(month)
	d, _ := strconv.Atoi(day)
	date := fmt.Sprintf("%s-%02d-%02d", y, m, d)
	if clock != "" {
		if clock[1] == ':' {
			clock = "0" + clock
		}
		if len(clock) == 5 {
			clock += ":00"
		}
		date += " " + clock
	}
	return campaignTime(date, end)
}

func bankDates(text string) (int64, int64, bool) {
	text = strings.ReplaceAll(strings.Join(strings.Fields(text), ""), "：", ":")
	section := text
	if pos := bankHeading.FindStringIndex(text); pos != nil {
		section = text[pos[1]:]
	} else if i := strings.Index(text, "即日起至"); i >= 0 && i < 1500 {
		section = text[i:]
	} else {
		return 0, 0, false
	}
	// Do not drift from the heading into examples, or from the first date into
	// the eligibility window for new customers.
	section = truncateRunes(section, 145)
	for _, boundary := range []string{"活动对象", "活动内容", "目标客群", "活动规则", "活动细则", "统计周期", "领奖时间", "活动说明"} {
		section, _, _ = strings.Cut(section, boundary)
	}
	windows := bankWindow.FindAllStringSubmatch(section, 2)
	var start, until int64
	for i, m := range windows {
		if i > 0 && !strings.Contains(section, "第二期") {
			break
		}
		year := m[5]
		if year == "" {
			year = m[1]
		}
		t, valid := bankDate(year, m[6], m[7], m[8], true)
		if !valid {
			return 0, 0, false
		}
		var from int64
		if m[1] != "" {
			f, ok := bankDate(m[1], m[2], m[3], m[4], false)
			if !ok {
				return 0, 0, false
			}
			from = f.Unix()
		}
		if t.Unix() <= from {
			return 0, 0, false
		}
		if i == 0 {
			start = from
		} else if from != until {
			break
		}
		until = t.Unix()
	}
	return start, until, until > 0
}

func bankTitle(b bankSource, title string) string {
	title = strings.TrimSpace(strings.TrimPrefix(title, "中国邮政储蓄银行"))
	for _, prefix := range []string{b.name(), b.card + "中心", b.card, "邮储银行信用卡", "邮储信用卡", "“邮惠多多”"} {
		title = strings.TrimSpace(strings.TrimPrefix(title, prefix))
	}
	title = bankSuffix.ReplaceAllString(title, "")
	return strings.TrimLeft(title, " -—")
}

// Display eligibility and payment facts independently of the title. In
// particular a face value, a prize or a random maximum is not guaranteed savings.
func bankFacts(b bankSource, a bankArticle, text string) (string, []string) {
	compact := strings.ReplaceAll(strings.Join(strings.Fields(text), ""), "：", ":")
	overview := a.title + " " + a.subtitle + " " + truncateRunes(compact, 430)
	tags := []string{b.card}
	if containsAny(overview, "首绑", "首次绑定", "首次将", "首次绑卡") {
		tags = append(tags, "首次绑卡")
	}
	if containsAny(overview, "特邀", "仅限邀约", "受邀") {
		tags = append(tags, "限受邀客户")
	}
	if containsAny(overview, "新户", "新客户", "新客开卡") {
		tags = append(tags, "新户")
	}
	if strings.Contains(overview, "随机立减") {
		tags = append(tags, "随机立减")
	}
	for _, tag := range []string{"微信支付", "支付宝", "美团", "抖音", "拼多多", "京东", "滴滴", "唯品会", "携程", "去哪儿", "淘宝", "境外", "积分抵现", "抽奖", "联名卡"} {
		if strings.Contains(overview, tag) && len(tags) < 6 {
			tags = append(tags, tag)
		}
	}
	var facts []string
	if t := bankClock.FindString(overview); t != "" {
		facts = append(facts, strings.ReplaceAll(t, ":00:00", ":00"))
	}
	if m := bankBenefit.FindString(overview); m != "" {
		facts = append(facts, m)
	}
	if a.subtitle != "" && !strings.Contains(a.title, a.subtitle) {
		facts = append(facts, a.subtitle)
	}
	if len(facts) > 0 {
		return strings.Join(facts, " · ") + "。适用卡种、支付渠道和剩余名额请查看银行规则。", tags
	}
	// Extract the first concise rule, avoiding navigation, support numbers and
	// other unrelated content surrounding the article.
	for _, loc := range bankContent.FindAllStringIndex(compact, 4) {
		s := strings.TrimPrefix(compact[loc[1]:], "活动期间，")
		if strings.HasPrefix(s, "活动对象") || containsAny(truncateRunes(s, 16), "活动时间", "及细则", "网站", "举例") {
			continue
		}
		line, _, _ := strings.Cut(s, "。")
		if len([]rune(line)) < 12 || containsAny(line, "http", "客服", "扫码立即", "活动条款", "是否符合", "名额已用完") {
			continue
		}
		if len([]rune(line)) <= 88 {
			return line + "。", tags
		}
	}
	return "适用于符合条件的" + b.name() + "持卡人。请先核对指定卡种、参加方式和名额限制。", tags
}

func bankOffer(b bankSource, a bankArticle, text string) (Activity, bool) {
	start, end, ok := bankDates(text)
	if !ok || !officialBankURL(a.link, b.bank) {
		return Activity{}, false
	}
	title := bankTitle(b, a.title)
	if title == "" {
		return Activity{}, false
	}
	if _, err := time.Parse(time.DateOnly, a.published); err != nil {
		a.published = ""
		if start > 0 {
			a.published = time.Unix(start, 0).In(chinaTime).Format(time.DateOnly)
		}
	}
	desc, tags := bankFacts(b, a, text)
	return Activity{
		ID: "bank-" + b.id + "-" + shortHash(a.link), Category: "bank", Platform: b.bank, PlatformType: "bank",
		Title: title, Description: desc, Tags: tags, CardType: b.card,
		StartTime: start, EndTime: end, Expires: time.Unix(end-1, 0).In(chinaTime).Format(time.DateOnly),
		Updated: a.published, Status: "valid", SourceType: "bank", Source: b.name() + "官网", Link: a.link,
		Steps: []string{"在银行官网核对适用卡种、指定商户和支付渠道", "如需报名或领券，请按银行指引在官方渠道操作", "付款前确认实际优惠，部分名额每日限量"},
		Note:  "本站不办理银行卡业务，也不收集卡号、密码或短信验证码。名额、时段及使用条件以银行公告为准。",
	}, true
}
