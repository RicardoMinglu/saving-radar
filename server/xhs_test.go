package main

import (
	"slices"
	"testing"
	"time"
)

func TestXHSNumbersIgnoreOnlyStepPrefixes(t *testing.T) {
	note := xhsTopic{
		Title: "满20元能用吗？",
		Body:  "1️⃣ 打开优惠活动\n2、搜索外卖\n3. 查看门槛\n4.5元的券要核对条件\n实付9元",
		Tags:  "#省钱攻略 #外卖 #2026",
	}
	if got := note.numbers(); !slices.Equal(got, []string{"20", "4.5", "9", "2026"}) {
		t.Fatalf("unexpected numbers in note: %v", got)
	}
}

func TestXHSPlanAndLateActivitySync(t *testing.T) {
	s := newServer(Config{DataDir: t.TempDir()})
	now := time.Date(2026, 12, 25, 23, 59, 59, 0, chinaTime)
	schedule, err := s.readXHS(now)
	if err != nil {
		t.Fatal(err)
	}
	for i, cover := range []string{"home", "favorites", "paper"} {
		day := schedule.plan(now.AddDate(0, 0, i))
		if day.Notes[0].Cover != cover || day.Notes[0].validate() != "" {
			t.Fatalf("invalid opening note for %s: %+v", day.Date, day.Notes[0])
		}
	}
	for _, offset := range []int{len(xhsLaunch), len(xhsLaunch) + len(xhsGuides)} {
		day := schedule.plan(now.AddDate(0, 0, offset))
		if day.Notes[0].xhsTopic != xhsGuides[0] {
			t.Fatalf("expected the first daily guide on %s", day.Date)
		}
	}
	tomorrow := schedule.plan(now.Add(time.Second))
	tomorrow.Notes[0].Title = "提前修改的标题"
	tomorrow.Notes[0].Version++
	schedule.Days[tomorrow.Date] = tomorrow
	day, err := s.todayXHS(schedule, now)
	if err != nil || len(day.Notes) != 3 || day.Notes[1].Source != "" {
		t.Fatalf("initial plan: %+v, %v", day, err)
	}
	s.activities = []Activity{
		{Title: "活动已失效的电影票", Status: "pending", SourceType: "rss"},
		{Title: "新客打车券", Status: "valid", SourceType: "rss"},
	}
	updated, err := s.todayXHS(schedule, now)
	if err != nil || updated.Notes[1].Source != "新客打车券" || updated.Notes[1].Version != 2 {
		t.Fatalf("late activity sync: %+v, %v", updated, err)
	}
	next, err := s.todayXHS(schedule, now.Add(time.Second))
	if err != nil || next.Date != "2026-12-26" || next.Notes[0] != tomorrow.Notes[0] || next.Notes[1].Source != "" {
		t.Fatalf("next day: %+v, %v", next, err)
	}
	next.Notes[1].Version++
	next.Notes[1].Title = "手动编辑的备选"
	s.activities = []Activity{{Title: "电影票活动", Status: "valid", SourceType: "rss"}}
	again, err := s.todayXHS(schedule, now.Add(time.Second))
	if err != nil || again.Notes[1].Title != "手动编辑的备选" {
		t.Fatalf("edited alternative: %+v, %v", again, err)
	}
}
