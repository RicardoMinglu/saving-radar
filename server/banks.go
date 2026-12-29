package main

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// The configuration only selects feeds. Never follow arbitrary links embedded
// in news articles, login forms or promotions pointing to other hosts.
type bankSource struct {
	id, bank, card, host, path string
	detail                     *regexp.Regexp
}

const (
	credit   = "信用卡"
	debit    = "借记卡"
	cmbcPath = "/tyglweb/home/cn/web/wonderful/active/hot/"
)

var bankSources = []bankSource{
	{"cib", "兴业银行", credit, "creditcard.cib.com.cn", "/promotion/national/index.html", regexp.MustCompile(`^/promotion/national/[0-9]{8}(_[0-9]+)?\.html$`)},
	{"psbc", "邮储银行", credit, "www.psbc.com", "/cn/grfw/xyk/tyhd/qgthhd/", regexp.MustCompile(`^/cn/grfw/xyk/tyhd/qgthhd/[0-9]{6}/t[0-9]+_[0-9]+\.html$`)},
	{"psbc-debit", "邮储银行", debit, "www.psbc.com", "/cn/grfw/yxk/jjkyhhd/", regexp.MustCompile(`^/cn/grfw/yxk/jjkyhhd/[0-9]{6}/t[0-9]+_[0-9]+\.html$`)},
	{"cmbc", "民生银行", credit, "creditcard.cmbc.com.cn", cmbcPath + "list_1.shtml", regexp.MustCompile(`^/tyglweb/statics/tyglweb/home/cn/active/web/wonderful/active/[a-zA-Z0-9_-]+/index\.html$`)},
	{"hxb", "华夏银行", credit, "creditcard.hxb.com.cn", "/creditcard/ykyh/ykyhhd/index.shtml", regexp.MustCompile(`^/creditcard/ykyh/ykyhhd/[0-9]+/index\.shtml$`)},
	{"hsbc", "汇丰中国", credit, "www.hsbc.com.cn", "/credit-cards/offers/", regexp.MustCompile(`^/credit-cards/offers/[a-zA-Z0-9-]+/$`)},
}

func (b bankSource) name() string  { return b.bank + b.card }
func (b bankSource) index() string { return "https://" + b.host + b.path }
func (b bankSource) permits(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && u.Host == b.host && u.User == nil && u.Opaque == "" && u.RawQuery == "" && u.Fragment == "" && u.RawPath == "" && b.detail.MatchString(u.Path)
}
func officialBankURL(link, platform string) bool {
	u, err := url.Parse(link)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(bankSources, func(b bankSource) bool { return b.bank == platform && b.permits(u) })
}

func bankPage(ctx context.Context, client *http.Client, link string) (*html.Node, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, errFeed
	}
	req.Header.Set("User-Agent", "SavingRadar/1.0 (+local-proxy)")
	// The caller uses the same no-redirect client as the partner APIs.
	res, err := client.Do(req)
	if err != nil {
		return nil, errFeed
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errFeed
	}
	reader := &io.LimitedReader{R: res.Body, N: 2 << 20}
	doc, err := html.Parse(reader)
	if err != nil || reader.N == 0 {
		return nil, errFeed
	}
	return doc, nil
}

func attr(n *html.Node, key string) string {
	for _, kv := range n.Attr {
		if kv.Key == key {
			return strings.TrimSpace(kv.Val)
		}
	}
	return ""
}

func element(root *html.Node, tag, class string) *html.Node {
	if root == nil {
		return nil
	}
	for n := range root.Descendants() {
		if n.Type == html.ElementNode && (tag == "" || n.Data == tag) && (class == "" || slices.Contains(strings.Fields(attr(n, "class")), class)) {
			return n
		}
	}
	return nil
}

func bankText(n *html.Node) string {
	if n == nil {
		return ""
	}
	var buf strings.Builder
	var visit func(*html.Node)
	visit = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			buf.WriteString(cur.Data)
			return
		}
		if cur.Type != html.ElementNode {
			return
		}
		switch cur.Data {
		case "script", "style", "noscript", "svg", "template":
			return
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
		switch cur.Data {
		case "br", "div", "li", "p", "td", "h1", "h2", "h3", "h5", "h6":
			buf.WriteByte(' ')
		}
	}
	visit(n)
	return strings.Join(strings.Fields(strings.ReplaceAll(buf.String(), "\u200d", "")), " ")
}

type bankArticle struct {
	link, title, subtitle, published, period string
}

func bankIndex(b bankSource, doc *html.Node) []bankArticle {
	base, _ := url.Parse(b.index())
	var out []bankArticle
	seen := map[string]bool{}
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || n.Data != "a" {
			continue
		}
		link, err := base.Parse(attr(n, "href"))
		if err != nil || !b.permits(link) || seen[link.String()] {
			continue
		}
		a := bankArticle{link: link.String(), title: bankText(n)}
		switch b.id {
		case "cmbc":
			a.title = bankText(element(n, "h5", ""))
			a.subtitle = bankText(element(n, "h6", ""))
			a.published = bankText(element(n, "", "discount-tag"))
		case "hxb":
			if attr(n.Parent, "class") != "Offers_list_ul_right_title" {
				continue
			}
			a.period = bankText(element(n.Parent.Parent, "", "Offers_list_ul_right_time"))
			if a.period == "" {
				continue
			}
		case "hsbc":
			a.title = strings.TrimSpace(strings.Split(strings.Split(a.title, "开启新窗口")[0], "  ")[0])
		default:
			a.published = bankText(element(n.Parent, "span", ""))
		}
		if a.title == "" || strings.Contains(a.title, "分期") {
			continue
		}
		if _, err := time.Parse(time.DateOnly, a.published); err != nil {
			a.published = ""
		}
		seen[a.link] = true
		out = append(out, a)
		if len(out) == 24 {
			break
		}
	}
	return out
}

func bankDetail(b bankSource, a *bankArticle, doc *html.Node) string {
	var root *html.Node
	switch b.id {
	case "cib":
		root = element(doc, "", "pd20")
	case "psbc", "psbc-debit":
		root = element(doc, "", "psbc_contentbox")
	case "cmbc":
		root = element(doc, "body", "")
	case "hsbc":
		root = element(doc, "main", "")
		if title := bankText(element(root, "h1", "")); title != "" {
			a.title = title
		}
	case "hxb":
		// The detail may be a poster. The list explicitly supplies its period.
		if title := bankText(element(doc, "title", "")); title != "" {
			a.title = title
		}
		for n := range doc.Descendants() {
			if n.Data == "meta" && attr(n, "name") == "PubDate" {
				a.published = attr(n, "content")
				break
			}
		}
		return a.period
	}
	return bankText(root)
}

func fetchBank(ctx context.Context, client *http.Client, b bankSource) ([]Activity, error) {
	doc, err := bankPage(ctx, client, b.index())
	if err != nil {
		return nil, err
	}
	articles := bankIndex(b, doc)
	if len(articles) == 0 {
		return nil, errFeed
	}
	if b.id == "cmbc" {
		for _, page := range []string{"list_2.shtml", "list_3.shtml"} {
			path := cmbcPath + page
			link := "https://" + b.host + path
			linked := false
			for n := range doc.Descendants() {
				if n.Data == "a" && (attr(n, "href") == link || attr(n, "href") == path) {
					linked = true
					break
				}
			}
			if !linked {
				break
			}
			next, err := bankPage(ctx, client, link)
			if err != nil {
				return nil, err
			}
			articles = append(articles, bankIndex(b, next)...)
		}
	}
	var rows []Activity
	var issue error
	seen := map[string]bool{}
	for _, a := range articles {
		if seen[a.link] {
			continue
		}
		seen[a.link] = true
		// Keep the aggregate fetch bounded and gentle on each public site.
		select {
		case <-ctx.Done():
			return rows, errFeed
		case <-time.After(225 * time.Millisecond):
		}
		page, err := bankPage(ctx, client, a.link)
		if err != nil {
			issue = errFeed
			continue
		}
		text := bankDetail(b, &a, page)
		if text == "" && b.id != "cmbc" {
			issue = errFeed
			continue
		}
		if row, ok := bankOffer(b, a, text); ok {
			rows = append(rows, row)
		}
	}
	// An index with no usable dates is not evidence that previous offers ended.
	if len(rows) == 0 {
		return nil, errFeed
	}
	return rows, issue
}
