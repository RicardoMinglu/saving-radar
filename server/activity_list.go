package main

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func hasDiscount(a Activity) int {
	if a.DiscountLabel != "" {
		return 1
	}
	return 0
}

func byPopularity(a, b Activity) int {
	return cmp.Or(cmp.Compare(b.ClickCount, a.ClickCount), cmp.Compare(b.Amount, a.Amount), cmp.Compare(hasDiscount(b), hasDiscount(a)))
}

func activitySort(order string) func(Activity, Activity) int {
	return func(a, b Activity) int {
		switch order {
		case "expiry":
			return cmp.Compare(cmp.Or(a.Expires, "9999-12-31"), cmp.Or(b.Expires, "9999-12-31"))
		case "saving":
			return cmp.Or(cmp.Compare(b.Amount, a.Amount), cmp.Compare(hasDiscount(b), hasDiscount(a)), cmp.Compare(b.ClickCount, a.ClickCount))
		default:
			return cmp.Or(cmp.Compare(b.ClickCount, a.ClickCount), cmp.Compare(b.Updated, a.Updated), cmp.Compare(b.Amount, a.Amount))
		}
	}
}

func (s *Server) handleActivities(c *gin.Context) {
	if !s.listLimiter.Allow(c.ClientIP()) {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "请求过于频繁，请稍后再试"})
		return
	}
	code := c.Query("regionCode")
	if code != "" && code != "all" && code != "national" && directory.names[code] == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的地区编码"})
		return
	}
	paged := c.Query("page") != "" || c.Query("pageSize") != ""
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, sizeErr := strconv.Atoi(c.DefaultQuery("pageSize", "24"))
	if err != nil || sizeErr != nil || page < 1 || page > 1000000 || size < 1 || size > 200 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "分页参数无效，pageSize 范围为 1 至 200"})
		return
	}
	category := c.Query("category")
	platform := c.Query("platform")
	query := strings.ToLower(strings.TrimSpace(c.Query("q")))
	fresh := c.Query("fresh") == "1"
	favorites := map[string]bool{}
	for _, id := range strings.Split(c.Query("ids"), ",") {
		favorites[id] = true
	}

	s.mu.RLock()
	items := slices.Clone(s.activities)
	mode := s.mode
	syncedAt := s.lastSyncedAt.Format(time.RFC3339)
	s.mu.RUnlock()

	now := time.Now()
	matched := items[:0]
	counts := map[string]int{}
	platforms := map[string]bool{}
	valid := 0
	onlySaved := c.Query("favorites") == "1"
	for _, a := range items {
		if a.expired(now) || !a.matchesRegion(code) {
			continue
		}
		platforms[a.Platform] = true
		if (platform != "" && platform != "all" && a.Platform != platform) || (fresh && !a.Fresh) || (onlySaved && !favorites[a.ID]) {
			continue
		}
		if query != "" {
			haystack := strings.Join([]string{a.Title, a.Description, a.Platform, a.DiscountLabel, strings.Join(a.Region, " "), strings.Join(a.Tags, " ")}, " ")
			if !strings.Contains(strings.ToLower(haystack), query) {
				continue
			}
		}
		counts["all"]++
		counts[a.Category]++
		if category != "" && category != "all" && category != a.Category {
			continue
		}
		if a.Status == "valid" {
			valid++
		}
		matched = append(matched, a)
	}
	result := ActivitiesResponse{Mode: mode, SyncedAt: syncedAt, Total: len(matched)}
	if paged {
		result.Page = page
		result.PageSize = size
		result.Valid = valid
		result.Counts = counts
		result.Platforms = []string{}
		for name := range platforms {
			result.Platforms = append(result.Platforms, name)
		}
		slices.Sort(result.Platforms)
		hot := slices.Clone(matched)
		slices.SortStableFunc(hot, byPopularity)
		result.Hot = hot[:min(5, len(hot))]
		slices.SortStableFunc(matched, activitySort(c.Query("sort")))
		start := min(len(matched), (page-1)*size)
		matched = matched[start:min(start+size, len(matched))]
	}
	result.Activities = matched
	if result.Activities == nil {
		result.Activities = []Activity{}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, result)
}
