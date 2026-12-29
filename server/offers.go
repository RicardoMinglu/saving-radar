package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

const offersFile = "offer_feeds.json"

type offerFeed struct {
	id, name        string
	fetch           func(context.Context) ([]Activity, error)
	refresh, retain time.Duration
}

func (s *Server) offerFeeds() []offerFeed {
	var feeds []offerFeed
	for _, bank := range bankSources {
		if !slices.Contains(s.cfg.BankSources, bank.id) {
			continue
		}
		feeds = append(feeds, offerFeed{
			id: bank.id, name: bank.name(), refresh: 6 * time.Hour, retain: 24 * time.Hour,
			fetch: func(ctx context.Context) ([]Activity, error) {
				return fetchBank(ctx, s.partnerClient, bank)
			},
		})
	}
	cfg := s.cfg.Jutuike
	if cfg.Enabled && cfg.APIKey != "" {
		for _, channel := range couponFeeds {
			if !channel.enabled(cfg) {
				continue
			}
			feeds = append(feeds, offerFeed{
				id: channel.id, name: channel.name, retain: 2*s.cfg.partitionPeriod() + time.Minute,
				fetch: func(ctx context.Context) ([]Activity, error) { return s.fetchCoupons(ctx, channel) },
			})
		}
	}
	return feeds
}

// syncMu serializes this cache. Fetch independent sources concurrently, publish
// in a stable order, and avoid refreshing dozens of bank pages every 30 minutes.
func (s *Server) syncOffers(now time.Time) ([]Activity, []string, []string) {
	feeds := s.offerFeeds()
	type result struct {
		items  []Activity
		err    error
		cached bool
	}
	results := make([]result, len(feeds))
	var wg sync.WaitGroup
	for i, f := range feeds {
		old := s.offers[f.id]
		if f.refresh > 0 && old.Failures == 0 && !old.Updated.After(now) && now.Sub(old.Updated) < f.refresh {
			results[i].cached = true
			continue
		}
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			defer cancel()
			results[i].items, results[i].err = f.fetch(ctx)
		})
	}
	wg.Wait()
	next := partitions{}
	var ok, issues []string
	for i, f := range feeds {
		res := results[i]
		p := s.offers[f.id]
		if res.err != nil {
			issues = append(issues, f.name+"同步异常")
			p.Failures++
			// When only some detail pages failed, update successful records and
			// retain previously validated entries for the failed URLs only.
			if len(res.items) > 0 && now.Sub(p.Updated) <= f.retain {
				p.Items = append(res.items, p.Items...)
				seen := map[string]bool{}
				p.Items = slices.DeleteFunc(p.Items, func(a Activity) bool {
					duplicate := seen[a.ID]
					seen[a.ID] = true
					return duplicate
				})
			} else if len(res.items) > 0 {
				p = partition{Updated: now, Items: res.items, Failures: 1}
			}
		} else {
			ok = append(ok, f.name)
			if !res.cached {
				p = partition{Updated: now, Items: res.items}
			}
		}
		if !p.Updated.IsZero() && now.Sub(p.Updated) <= f.retain {
			next[f.id] = p
		}
	}
	if len(s.offers) > 0 || len(next) > 0 {
		if err := s.savePartitions(offersFile, next); err != nil {
			issues = append(issues, "活动源缓存保存失败")
		}
	}
	s.offers = next
	return s.activeOffers(now), ok, issues
}

func (s *Server) activeOffers(now time.Time) []Activity {
	var out []Activity
	today := now.In(chinaTime).Format(time.DateOnly)
	for _, f := range s.offerFeeds() {
		p := s.offers[f.id]
		if p.Updated.After(now.Add(time.Minute)) || now.Sub(p.Updated) > f.retain {
			continue
		}
		for _, a := range p.Items {
			if a.StartTime > now.Unix() || a.expired(now) {
				continue
			}
			if a.SourceType == "bank" && !officialBankURL(a.Link, a.Platform) {
				continue
			}
			a.Fresh = a.Updated == today && p.Failures == 0
			out = append(out, a)
		}
	}
	return out
}

// Preserve existing activity IDs and favorites. Dedicated coupon feeds often
// carry a second copy of a campaign already present in the general catalog.
func appendOffers(base, extra []Activity) []Activity {
	key := func(a Activity) string {
		return a.Platform + "|" + strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) || unicode.IsPunct(r) {
				return -1
			}
			return unicode.ToLower(r)
		}, a.Title)
	}
	seen := map[string]bool{}
	for _, a := range base {
		if a.SourceType == "jutuike" {
			seen[key(a)] = true
		}
	}
	for _, a := range extra {
		if isCouponFeed(a.SourceType) {
			k := key(a)
			if seen[k] {
				continue
			}
			seen[k] = true
		}
		base = append(base, a)
	}
	return base
}

var errFeed = errors.New("活动源响应不完整")
