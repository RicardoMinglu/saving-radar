package main

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestCouponPagination(t *testing.T) {
	for _, feed := range couponFeeds {
		t.Run(feed.id, func(t *testing.T) {
			s := newServer(Config{DataDir: t.TempDir(), Jutuike: JutuikeConfig{Enabled: true, APIKey: "fixture"}})
			s.partnerClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/"+feed.path || r.Method != "POST" || r.PostFormValue("apikey") != "fixture" {
					t.Fatalf("unexpected coupon request for %s", feed.id)
				}
				page := r.PostFormValue("page")
				if page != "1" && page != "2" {
					t.Fatalf("unexpected page %q", page)
				}
				return mockReply(fmt.Sprintf(`{"code":1,"data":{"last_page":2,"data":[{
					"coupon_id":%s,"title":"品牌日 %s","activity_date":"2026-12-01至2027-01-01",
					"start_time":"2026-12-01","end_time":"2027-01-01"}]}}`, page, page)), nil
			})
			items, err := s.fetchCoupons(t.Context(), feed)
			if err != nil || len(items) != 2 || items[0].ExternalID != "1" || items[1].ExternalID != "2" {
				t.Fatalf("expected both coupon pages, got %d offers, err=%v", len(items), err)
			}
		})
	}
}

func TestOfferRefreshAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := Config{DataDir: t.TempDir(), SyncIntervalMinutes: 30, BankSources: []string{"cib"},
			Jutuike: JutuikeConfig{Enabled: true, APIKey: "fixture", MeituanCoupons: true, TaobaoFlash: true}}
		var banks, mt, tb atomic.Int32
		transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/promotion/national/index.html":
				if banks.Add(1) == 2 {
					return nil, errFeed
				}
				return mockReply(`<a href="20000101.html">首绑立减</a>`), nil
			case "/promotion/national/20000101.html":
				return mockReply(`<div class="pd20">活动时间：2000年1月1日至2000年1月3日</div>`), nil
			case "/Meituan/coupon_ad_list":
				mt.Add(1)
				return mockReply(`{"code":1,"data":{"data":[{"coupon_id":"2","title":"美团券包","activity_date":"2000-01-01至2000-01-03"}]}}`), nil
			case "/ele/getEleCouponList":
				tb.Add(1)
				return mockReply(`{"code":1,"data":{"data":[{"coupon_id":"3","title":"闪购","start_time":"2000-01-01","end_time":"2000-01-03"}]}}`), nil
			default:
				t.Errorf("unexpected path %q", r.URL.Path)
				return nil, errFeed
			}
		})
		start := time.Now()
		s := newServer(cfg)
		s.partnerClient.Transport = transport
		for cycle := 0; cycle <= 13; cycle++ {
			if cycle == 1 {
				// Restart between cycles to exercise the on-disk refresh times.
				s = newServer(cfg)
				s.partnerClient.Transport = transport
			}
			time.Sleep(time.Until(start.Add(time.Duration(cycle) * cfg.partitionPeriod())))
			rows, _, issues := s.syncOffers(time.Now())
			if len(rows) != 3 || (len(issues) > 0) != (cycle == 12) {
				t.Fatalf("cycle %d: rows=%d, issues=%v", cycle, len(rows), issues)
			}
			if int(banks.Load()) != 1+max(0, cycle-11) || int(mt.Load()) != cycle+1 || int(tb.Load()) != cycle+1 {
				t.Fatalf("cycle %d: bank=%d mt=%d tb=%d", cycle, banks.Load(), mt.Load(), tb.Load())
			}
		}
		// Stale coupons disappear before stale bank articles, even across restarts.
		if rows := s.activeOffers(time.Now().Add(62 * time.Minute)); len(rows) != 1 || rows[0].SourceType != "bank" {
			t.Fatal("expected only the bank offer after the coupon retention window")
		}
		if rows := s.activeOffers(time.Now().Add(25 * time.Hour)); len(rows) != 0 {
			t.Fatal("retained old bank data beyond 24 hours")
		}
	})
}
