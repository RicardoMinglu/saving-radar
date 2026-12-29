package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

type xhsDraft struct {
	xhsTopic
	Version     int    `json:"version"`
	Cover       string `json:"cover,omitempty"`
	PublishedAt string `json:"publishedAt,omitempty"`
	Source      string `json:"source,omitempty"`
	Keyword     string `json:"keyword,omitempty"`
}

type xhsDay struct {
	Date  string     `json:"date"`
	Notes []xhsDraft `json:"notes"`
	AI    string     `json:"ai,omitempty"`
}

type xhsSchedule struct {
	Start  string            `json:"start"`
	Launch bool              `json:"launch,omitempty"`
	Days   map[string]xhsDay `json:"days"`
}

func (s *Server) readXHS(now time.Time) (xhsSchedule, error) {
	path := filepath.Join(s.cfg.DataDir, "xhs.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return xhsSchedule{
			Start:  now.In(chinaTime).Format(time.DateOnly),
			Launch: true,
			Days:   make(map[string]xhsDay),
		}, nil
	}
	var schedule xhsSchedule
	if err != nil {
		return schedule, err
	}
	if err := json.Unmarshal(raw, &schedule); err != nil {
		return schedule, err
	}
	if _, err := time.Parse(time.DateOnly, schedule.Start); err != nil || schedule.Days == nil {
		return schedule, errors.New("invalid xhs schedule")
	}
	return schedule, nil
}

// The caller holds xhsMu for the entire read, change and atomic replacement.
func (s *Server) writeXHS(schedule xhsSchedule) error {
	if err := os.MkdirAll(s.cfg.DataDir, 0700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(schedule, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(s.cfg.DataDir, "xhs.json")
	if err := os.WriteFile(path+".tmp", raw, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func (schedule xhsSchedule) dayNumber(date time.Time) int {
	start, _ := time.ParseInLocation(time.DateOnly, schedule.Start, chinaTime)
	return max(0, int(date.In(chinaTime).Sub(start)/(24*time.Hour)))
}

// Future dates have one editable guide. Alternatives use their own topic pool,
// so a saved or published future note can never become today's draft.
func (schedule xhsSchedule) plan(date time.Time) xhsDay {
	key := date.In(chinaTime).Format(time.DateOnly)
	if day, ok := schedule.Days[key]; ok {
		return day
	}
	offset := schedule.dayNumber(date)
	if schedule.Launch {
		if offset < len(xhsLaunch) {
			return xhsDay{Date: key, Notes: []xhsDraft{xhsLaunch[offset]}}
		}
		offset -= len(xhsLaunch)
	}
	guide := xhsGuides[offset%len(xhsGuides)]
	return xhsDay{Date: key, Notes: []xhsDraft{{xhsTopic: guide, Version: 1}}}
}

func (s *Server) todayXHS(schedule xhsSchedule, now time.Time) (xhsDay, error) {
	day := schedule.plan(now)
	if len(day.Notes) != 1 && len(day.Notes) != 3 {
		return day, errors.New("invalid xhs day")
	}
	// At startup the daily worker may finish before the first activity sync.
	// The next visit can replace only an untouched, generic alternative.
	if len(day.Notes) == 3 && (day.Notes[1].Source != "" || day.Notes[1].Version > 1) {
		return day, nil
	}
	recent := make(map[string]bool)
	for i := 1; i <= 6; i++ {
		date := now.In(chinaTime).AddDate(0, 0, -i).Format(time.DateOnly)
		for _, note := range schedule.Days[date].Notes {
			if note.Keyword != "" {
				recent[note.Keyword] = true
			}
		}
	}
	s.mu.RLock()
	items := slices.Clone(s.activities)
	s.mu.RUnlock()
	offset := schedule.dayNumber(now)
	alternative, ok := xhsActivityNote(items, now, recent, day.Notes[0].Title)
	if len(day.Notes) == 3 {
		if !ok {
			return day, nil
		}
		alternative.Version = day.Notes[1].Version + 1
		day.Notes[1] = alternative
	} else {
		if !ok {
			alternative = xhsDraft{xhsTopic: xhsTips[(offset+7)%len(xhsTips)], Version: 1}
		}
		tip := xhsDraft{xhsTopic: xhsTips[offset%len(xhsTips)], Version: 1}
		day.Notes = append(day.Notes, alternative, tip)
	}
	schedule.Days[day.Date] = day
	return day, s.writeXHS(schedule)
}

func (s *Server) handleXHS(c *gin.Context) {
	s.xhsMu.Lock()
	defer s.xhsMu.Unlock()
	now := time.Now().In(chinaTime)
	schedule, err := s.readXHS(now)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取笔记失败，请稍后重试"})
		return
	}
	today, err := s.todayXHS(schedule, now)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "准备今日笔记失败，请稍后重试"})
		return
	}
	days := []xhsDay{today}
	for i := 1; i < 7; i++ {
		days = append(days, schedule.plan(now.AddDate(0, 0, i)))
	}
	history := []xhsDay{}
	for _, day := range schedule.Days {
		if day.Date < today.Date {
			history = append(history, day)
		}
	}
	slices.SortFunc(history, func(a, b xhsDay) int { return strings.Compare(b.Date, a.Date) })
	model, effort := "", ""
	if s.cfg.XHSGPT.ready() {
		model = s.cfg.XHSGPT.Model
		effort = s.cfg.XHSGPT.ReasoningEffort
	}
	auto := model != "" && s.cfg.XHSGPT.Auto
	if !auto && days[0].AI == "pending" {
		days[0].AI = "fallback"
	}
	c.JSON(http.StatusOK, gin.H{
		"days": days, "history": history, "model": model, "reasoningEffort": effort, "auto": auto,
		"refreshIn": untilNextXHSDay(now).Milliseconds(),
	})
}

func (topic *xhsTopic) validate() string {
	topic.Title = strings.TrimSpace(topic.Title)
	topic.Body = strings.TrimSpace(topic.Body)
	topic.Tags = strings.TrimSpace(topic.Tags)
	if topic.Title == "" || strings.ContainsAny(topic.Title, "\r\n") || utf8.RuneCountInString(topic.Title) > 20 {
		return "标题请写成一行，长度为 1 到 20 个字"
	}
	content := topic.Body
	if topic.Tags != "" {
		content += "\n\n" + topic.Tags
	}
	if topic.Body == "" || utf8.RuneCountInString(content) > 1000 {
		return "请填写正文，正文和话题合计最多 1000 字"
	}
	return ""
}

type xhsEdit struct {
	xhsTopic
	Date      string   `json:"date"`
	Index     int      `json:"index"`
	Version   int      `json:"version"`
	Published bool     `json:"published"`
	Rules     xhsRules `json:"rules"`
}

func readXHSEdit(c *gin.Context) (xhsEdit, bool) {
	var edit xhsEdit
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
	if err := c.ShouldBindJSON(&edit); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请检查笔记内容"})
		return edit, false
	}
	if message := edit.validate(); message != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": message})
		return edit, false
	}
	return edit, true
}

func (s *Server) saveXHS(c *gin.Context) {
	edit, ok := readXHSEdit(c)
	if !ok {
		return
	}
	s.xhsMu.Lock()
	defer s.xhsMu.Unlock()
	now := time.Now().In(chinaTime)
	schedule, err := s.readXHS(now)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取笔记失败，请稍后重试"})
		return
	}
	day, saved := schedule.Days[edit.Date]
	if !saved && edit.Date > now.Format(time.DateOnly) && edit.Date <= now.AddDate(0, 0, 6).Format(time.DateOnly) {
		if date, err := time.ParseInLocation(time.DateOnly, edit.Date, chinaTime); err == nil {
			day = schedule.plan(date)
		}
	}
	if edit.Index < 0 || edit.Index >= len(day.Notes) {
		c.JSON(http.StatusNotFound, gin.H{"error": "找不到这篇笔记，请刷新工作台"})
		return
	}
	note := &day.Notes[edit.Index]
	if note.Version != edit.Version {
		c.JSON(http.StatusConflict, gin.H{"error": "笔记已在别处更新，请复制当前修改后重新打开"})
		return
	}
	if edit.Index == 0 && (day.AI == "pending" || note.Title != edit.Title || note.Body != edit.Body || note.Tags != edit.Tags) {
		day.AI = ""
	}
	note.Title, note.Body, note.Tags = edit.Title, edit.Body, edit.Tags
	note.Version++
	if edit.Published && note.PublishedAt == "" {
		note.PublishedAt = now.Format(time.RFC3339)
	} else if !edit.Published {
		note.PublishedAt = ""
	}
	schedule.Days[day.Date] = day
	if err := s.writeXHS(schedule); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存失败，请稍后重试"})
		return
	}
	c.JSON(http.StatusOK, day)
}

func untilNextXHSDay(now time.Time) time.Duration {
	next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, chinaTime)
	return next.Sub(now)
}

func (s *Server) prepareDailyNotes() {
	for {
		now := time.Now().In(chinaTime)
		if err := s.prepareGPT(now); err != nil {
			log.Print("[xhs] 每日润色未完成")
		}
		time.Sleep(untilNextXHSDay(now) - time.Since(now))
	}
}
