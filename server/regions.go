package main

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

//go:embed regions.json
var regionData []byte

type City struct {
	Code          string `json:"code"`
	Name          string `json:"name"`
	MeituanCityID string `json:"meituanCityId,omitempty"`
	Latitude      int    `json:"latitude,omitempty"`
	Longitude     int    `json:"longitude,omitempty"`
}

type Province struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	Cities []City `json:"cities"`
}

type Directory struct {
	Provinces []Province
	parents   map[string]string
	names     map[string]string
	codes     map[string]string
}

var directory = loadDirectory()

func loadDirectory() Directory {
	d := Directory{parents: map[string]string{}, names: map[string]string{}, codes: map[string]string{}}
	if err := json.Unmarshal(regionData, &d.Provinces); err != nil {
		panic(err)
	}
	add := func(code, name string) {
		d.names[code] = name
		for _, alias := range []string{code, name, strings.TrimSuffix(strings.TrimSuffix(name, "市"), "省")} {
			// Ambiguous aliases (e.g. 吉林) cannot establish coverage.
			if old, ok := d.codes[alias]; ok && old != code {
				d.codes[alias] = ""
			} else {
				d.codes[alias] = code
			}
		}
	}
	for _, p := range d.Provinces {
		add(p.Code, p.Name)
		for _, city := range p.Cities {
			d.parents[city.Code] = p.Code
			add(city.Code, city.Name)
		}
	}
	return d
}

func explicitRegions(row map[string]any) []string {
	for _, key := range []string{"regionCodes", "regionCode", "region_code", "region", "cityName", "city_name", "cityCode", "city_code", "area_name", "provinceCode", "province_code", "provinceName", "province_name"} {
		switch v := row[key].(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return strings.FieldsFunc(v, func(r rune) bool { return strings.ContainsRune(",，、|", r) })
			}
		case float64:
			if val := int(v); float64(val) == v {
				return []string{strconv.Itoa(val)}
			}
		case []any:
			var names []string
			for _, elem := range v {
				switch name := elem.(type) {
				case string:
					names = append(names, name)
				case float64:
					if val := int(name); float64(val) == name {
						names = append(names, strconv.Itoa(val))
					}
				}
			}
			if len(names) > 0 {
				return names
			}
		}
	}
	return nil
}

func normalizeRegion(a *Activity) {
	labels := a.Region
	a.Region = []string{"地区待确认"}
	a.RegionCodes = []string{}
	a.RegionScope = "unknown"
	for _, name := range labels {
		name = strings.TrimSpace(name)
		if name == "全国" || name == "全国通用" || name == "全国可用" {
			a.RegionScope = "national"
			a.Region = []string{"全国"}
			a.RegionCodes = []string{}
			return
		}
		code := directory.codes[name]
		if code == "" || slices.Contains(a.RegionCodes, code) {
			continue
		}
		if len(a.RegionCodes) == 0 {
			a.Region = nil
		}
		a.RegionCodes = append(a.RegionCodes, code)
		a.Region = append(a.Region, directory.names[code])
		scope := "city"
		if directory.parents[code] == "" {
			scope = "province"
		}
		if a.RegionScope == "unknown" {
			a.RegionScope = scope
		} else if a.RegionScope != scope {
			a.RegionScope = "mixed"
		}
	}
}

func (a Activity) matchesRegion(code string) bool {
	if code == "" || code == "all" {
		return true
	}
	if a.RegionScope == "national" {
		return true
	}
	if code == "national" || a.RegionScope == "unknown" {
		return false
	}
	for _, target := range a.RegionCodes {
		if target == code || directory.parents[target] == code || directory.parents[code] == target {
			return true
		}
	}
	return false
}

type cityStatus struct {
	Code          string `json:"code"`
	Name          string `json:"name"`
	Mapped        bool   `json:"mapped"`
	MeituanMapped bool   `json:"meituanMapped"`
	JutuikeMapped bool   `json:"jutuikeMapped"`
	Status        string `json:"status"`
	Count         int    `json:"count"`
}

type regionStats struct {
	Total        int `json:"total"`
	Mapped       int `json:"mapped"`
	Success      int `json:"success"`
	WithDeals    int `json:"withDeals"`
	Empty        int `json:"empty"`
	Failed       int `json:"failed"`
	Unmapped     int `json:"unmapped"`
	Unauthorized int `json:"awaitingAuthorization"`
	Waiting      int `json:"waiting"`
}

func (st *regionStats) add(c cityStatus) {
	st.Total++
	if c.Mapped {
		st.Mapped++
	} else {
		st.Unmapped++
	}
	switch c.Status {
	case "available":
		st.Success++
		st.WithDeals++
	case "empty":
		st.Success++
		st.Empty++
	case "failed":
		st.Failed++
	case "unauthorized":
		st.Unauthorized++
	case "waiting":
		st.Waiting++
	}
}

type provinceStatus struct {
	Code   string       `json:"code"`
	Name   string       `json:"name"`
	Cities []cityStatus `json:"cities"`
	Stats  regionStats  `json:"stats"`
}

type coverage struct {
	results   map[string]citySync
	refreshAt time.Time
	Provinces []provinceStatus `json:"provinces"`
	Stats     regionStats      `json:"stats"`
}

type citySync struct{ attempted, failed bool }

func buildCoverage(cfg Config, items []Activity, results map[string]citySync) coverage {
	now := time.Now()
	report := coverage{results: results}
	counts := map[string]int{}
	local := map[string]int{}
	for _, item := range items {
		if item.RegionScope != "city" && item.RegionScope != "mixed" || item.expired(now) {
			continue
		}
		// Count only city-specific deals in the city collectors' success report.
		for _, code := range item.RegionCodes {
			if directory.parents[code] != "" {
				counts[code]++
				if item.SourceType == "meituan" || item.SourceType == "jtk-deal" {
					local[code]++
				}
			}
		}
		if item.EndTime > 0 {
			end := time.Unix(item.EndTime, 0)
			if report.refreshAt.IsZero() || end.Before(report.refreshAt) {
				report.refreshAt = end
			}
		}
		if item.Expires != "" {
			day, err := time.ParseInLocation(time.DateOnly, item.Expires, chinaTime)
			if end := day.AddDate(0, 0, 1); err == nil && (report.refreshAt.IsZero() || end.Before(report.refreshAt)) {
				report.refreshAt = end
			}
		}
	}
	for _, p := range directory.Provinces {
		province := provinceStatus{Name: p.Name, Code: p.Code}
		for _, city := range p.Cities {
			r := results[city.Code]
			mapped := city.hasMeituan() || cfg.Jutuike.JutuikeCityID[city.Code] > 0
			c := cityStatus{Code: city.Code, Name: city.Name, Mapped: mapped, MeituanMapped: city.hasMeituan(), JutuikeMapped: cfg.Jutuike.JutuikeCityID[city.Code] > 0, Count: counts[city.Code]}
			switch {
			case r.failed:
				c.Status = "failed"
			case r.attempted && local[city.Code] > 0:
				c.Status = "available"
			case r.attempted:
				c.Status = "empty"
			case !mapped:
				c.Status = "unmapped"
			case city.hasMeituan() && !cfg.Meituan.ready():
				c.Status = "unauthorized"
			default:
				c.Status = "waiting"
			}
			province.Cities = append(province.Cities, c)
			province.Stats.add(c)
			report.Stats.add(c)
		}
		report.Provinces = append(report.Provinces, province)
	}
	return report
}

func (s *Server) handleRegions(c *gin.Context) {
	s.mu.Lock()
	if !s.coverage.refreshAt.IsZero() && !time.Now().Before(s.coverage.refreshAt) {
		s.coverage = buildCoverage(s.cfg, s.activities, s.coverage.results)
	}
	report := s.coverage
	syncedAt := s.lastSyncedAt.Format(time.RFC3339)
	s.mu.Unlock()
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"provinces": report.Provinces, "stats": report.Stats, "syncedAt": syncedAt})
}
