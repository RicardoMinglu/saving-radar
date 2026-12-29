package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A successful empty result replaces this entire source / city / category partition.
// Failure only ages that partition, including across process restarts.
type partition struct {
	Updated  time.Time  `json:"updated"`
	Failures int        `json:"failures"`
	Items    []Activity `json:"items"`
}
type partitions map[string]partition

func (s *Server) loadPartitions(file string) partitions {
	var state partitions
	raw, err := os.ReadFile(filepath.Join(s.cfg.DataDir, file))
	if err != nil || json.Unmarshal(raw, &state) != nil || state == nil {
		return partitions{}
	}
	return state
}

func (s *Server) savePartitions(file string, state partitions) error {
	if err := os.MkdirAll(s.cfg.DataDir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(state)
	if err != nil {
		return err
	}
	path := filepath.Join(s.cfg.DataDir, file)
	if err = os.WriteFile(path+".tmp", b, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func (cfg Config) partitionPeriod() time.Duration {
	if cfg.SyncIntervalMinutes <= 0 {
		return 30 * time.Minute
	}
	return time.Duration(cfg.SyncIntervalMinutes) * time.Minute
}

func (s *Server) syncDeals(client *http.Client, today string) ([]Activity, map[string]citySync, []string) {
	previous := s.partitions
	next := partitions{}
	results := map[string]citySync{}
	var items []Activity
	var errs []string
	cfg := s.cfg
	mt, jtk := cfg.Meituan, cfg.Jutuike
	interval := cfg.RegionRequestIntervalMS
	if interval <= 0 {
		interval = 250
	}
	limited := &dealClient{http: client, interval: time.Duration(interval) * time.Millisecond}
	period := cfg.partitionPeriod()
	// Keep a run bounded even if the provider times out for every city.
	deadline := time.Now().Add(period)
	var retained []Activity
	collect := func(city City, key string, fetch func() ([]Activity, error)) {
		result := results[city.Code]
		result.attempted = true
		var rows []Activity
		var err error
		if time.Now().Before(deadline) {
			rows, err = fetch()
		} else {
			err = fmt.Errorf("同步超时")
		}
		now := time.Now()
		batch := partition{Updated: now, Items: rows}
		if err != nil {
			result.failed = true
			errs = append(errs, fmt.Sprintf("%s: %v", key, err))
			batch = previous[key]
			batch.Failures++
			if batch.Failures > 2 || now.Sub(batch.Updated) > 2*period+time.Minute {
				batch.Items = nil
			}
			retained = append(retained, batch.Items...)
		} else {
			items = append(items, rows...)
		}
		results[city.Code] = result
		next[key] = batch
	}
	for _, p := range directory.Provinces {
		for _, city := range p.Cities {
			if mt.ready() && mt.allows(city.Code) && city.hasMeituan() {
				for _, line := range []int{1, 2} {
					key := "meituan/" + city.Code + "/" + strconv.Itoa(line)
					collect(city, key, func() ([]Activity, error) { return limited.fetchMeituan(mt, city, line, today) })
				}
			}
			if jtk.DealsEnabled && jtk.PubID != "" && jtk.JutuikeCityID[city.Code] > 0 {
				for _, cat := range jtk.Cat0IDs {
					if cat <= 0 {
						continue
					}
					key := fmt.Sprintf("jutuike/%s/%d/%d", city.Code, jtk.JutuikeCityID[city.Code], cat)
					if _, seen := next[key]; seen {
						continue
					}
					collect(city, key, func() ([]Activity, error) { return limited.fetchJutuikeDeals(jtk, city, cat, today) })
				}
			}
		}
	}
	if len(previous) > 0 || len(next) > 0 {
		if err := s.savePartitions("local_deals.json", next); err != nil {
			errs = append(errs, "地区同步记录保存失败")
		}
	}
	s.partitions = next
	return append(items, retained...), results, errs
}

func mergeActivities(items []Activity, now time.Time) []Activity {
	today := now.In(chinaTime).Format(time.DateOnly)
	merged := make([]Activity, 0, len(items))
	seen := map[string]int{}
	for _, a := range items {
		if a.StartTime > now.Unix() || a.expired(now) || a.ID == "" || a.Status == "expired" || a.Status == "offline" {
			continue
		}
		if i, ok := seen[a.ID]; ok {
			if a.SourceType == "meituan" || a.SourceType == "jtk-deal" {
				for _, name := range a.Region {
					if !slices.Contains(merged[i].Region, name) {
						merged[i].Region = append(merged[i].Region, name)
					}
				}
			}
			continue
		}
		if a.SourceType == "meituan" || a.SourceType == "jtk-deal" {
			a.Fresh = a.Updated == today
		}
		seen[a.ID] = len(merged)
		a.Region = slices.Clone(a.Region)
		merged = append(merged, a)
	}
	for i := range merged {
		normalizeRegion(&merged[i])
	}
	return merged
}

// Serve the last published snapshot during a long city sweep. Revalidate all
// region evidence on upgrade, including previously hardcoded nationwide rows.
func (s *Server) restoreSnapshot() {
	path := filepath.Join(s.cfg.DataDir, "activities.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var items []Activity
	if json.Unmarshal(raw, &items) != nil {
		return
	}
	now := time.Now()
	var previous []Activity
	for _, a := range items {
		if a.SourceType == "bank" || isCouponFeed(a.SourceType) {
			continue // Rebuild from enabled sources only, including their freshness limits.
		}
		if a.SourceType == "jutuike" && !s.cfg.Jutuike.Enabled {
			continue
		}
		if a.RegionScope == "" && (a.SourceType == "jutuike" || a.SourceType == "rss" || a.SourceType == "cps") {
			a.Region = nil
		}
		if a.SourceType == "meituan" || a.SourceType == "jtk-deal" {
			continue
		}
		if !s.cfg.IncludeSeedFallback && (a.SourceType == "" || a.SourceType == "seed") {
			continue
		}
		previous = append(previous, a)
	}
	results := map[string]citySync{}
	for key, part := range s.partitions {
		fields := strings.Split(key, "/")
		if len(fields) < 3 {
			continue
		}
		code := fields[1]
		if fields[0] == "meituan" && (!s.cfg.Meituan.ready() || !s.cfg.Meituan.allows(code)) {
			continue
		}
		if fields[0] == "jutuike" && (!s.cfg.Jutuike.DealsEnabled || len(fields) != 4 || strconv.Itoa(s.cfg.Jutuike.JutuikeCityID[code]) != fields[2] || !slices.Contains(s.cfg.Jutuike.Cat0IDs, anyToInt(fields[3]))) {
			continue
		}
		period := s.cfg.partitionPeriod()
		if part.Failures > 0 {
			results[code] = citySync{true, true}
		}
		if now.Sub(part.Updated) > 2*period+time.Minute || part.Failures > 2 {
			continue
		}
		results[code] = citySync{true, part.Failures > 0 || results[code].failed}
		previous = append(previous, part.Items...)
	}
	previous = appendOffers(previous, s.activeOffers(now))
	s.activities = mergeActivities(previous, now)
	clicks := s.loadClickCounts()
	for i, a := range s.activities {
		s.activities[i].ClickCount = max(a.ClickCount, clicks[a.ID])
		if s.autoPendingIDs[a.ID] {
			s.activities[i].Status = "pending"
		}
	}
	s.coverage = buildCoverage(s.cfg, s.activities, results)
	s.mode = "live"
	if info, err := os.Stat(path); err == nil {
		s.lastSyncedAt = info.ModTime()
	}
}

func (s *Server) syncLoop() {
	for {
		start := time.Now()
		res := s.runSync()
		log.Printf("[sync] mode=%s total=%d ingested=%d errors=%d", res.Mode, res.Total, res.IngestedCount, len(res.Errors))
		for _, errMsg := range res.Errors[:min(5, len(res.Errors))] {
			log.Printf("[sync] warning: %s", errMsg)
		}
		productResult := s.syncProducts()
		log.Printf("[product-sync] pages=%d errors=%d", productResult.pages, len(productResult.errors))
		for _, errMsg := range productResult.errors[:min(5, len(productResult.errors))] {
			log.Printf("[product-sync] warning: %s", errMsg)
		}
		if s.cfg.SyncIntervalMinutes <= 0 {
			return
		}
		time.Sleep(time.Until(start.Add(time.Duration(s.cfg.SyncIntervalMinutes) * time.Minute)))
	}
}
