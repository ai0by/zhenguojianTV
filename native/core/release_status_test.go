package core

import "testing"

func TestReleaseStatusFromRemarkThreeStates(t *testing.T) {
	cases := map[string]string{
		"全11集":   "finished",
		"全 24 集": "finished",
		"12集全":   "finished",
		"全集":     "finished",
		"已完结":    "finished",
		"完结":     "finished",
		"大结局":    "finished",
		"更新全集":   "finished",
		"更新至09集": "ongoing",
		"更新至第7集": "ongoing",
		"连载中":    "ongoing",
		"未完结":    "ongoing",
		"":       "unknown",
		"HD":     "unknown",
		"全球首播":   "unknown",
		"热度 12万": "unknown",
	}
	for remark, want := range cases {
		if got := releaseStatusFromRemark(remark); got != want {
			t.Fatalf("%q: 期望 %q，实际 %q", remark, want, got)
		}
	}
	if got := knownReleaseStatus("HD"); got != "" {
		t.Fatalf("unknown 不应下发，实际 %q", got)
	}
	if got := maccmsReleaseStatus("全球首播"); got != "" {
		t.Fatalf("单字「全」不应误判完结，实际 %q", got)
	}
}

func TestMaccmsAPIDramaFromRowFillsHitsRemarkScore(t *testing.T) {
	profile, found := maccmsAPIProfileFor(sourceModu)
	if !found {
		t.Fatal("modu profile 不存在")
	}
	drama := profile.dramaFromRow(maccmsAPIRow{
		ID: 1, Name: "合成番", TypeID: 2, Remarks: "更新至09集",
		Score: "0.0", Hits: 11505, Time: "2026-12-25 10:00:00",
	})
	if drama.Remark != "更新至09集" || drama.ReleaseStatus != "ongoing" {
		t.Fatalf("remarks 未下发: %+v", drama)
	}
	if drama.Views != "11505" {
		t.Fatalf("vod_hits 未填 Views: %q", drama.Views)
	}
	if drama.Heat != "" || drama.Score != "" {
		t.Fatalf("score 0.0 不应冒充热度/评分: heat=%q score=%q", drama.Heat, drama.Score)
	}
	scored := profile.dramaFromRow(maccmsAPIRow{
		ID: 2, Name: "合成番2", TypeID: 2, Remarks: "全11集", Score: "8.5",
	})
	if scored.ReleaseStatus != "finished" || scored.Score != "8.5" || scored.Views != "" {
		t.Fatalf("完结/评分填充错误: %+v", scored)
	}
}

func TestGiriDramaFromRowFillsHitsRemarkScore(t *testing.T) {
	drama := giriDramaFromRow(giriRow{
		ID: 3, Name: "合成日番", Remarks: "全12集", Score: "7.9", Hits: 7451,
	})
	if drama.ReleaseStatus != "finished" || drama.Views != "7451" ||
		drama.Score != "7.9" || drama.Heat != "" {
		t.Fatalf("Giri 字段填充错误: %+v", drama)
	}
}
