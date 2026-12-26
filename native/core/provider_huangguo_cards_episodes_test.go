package core

import "testing"

// 黄果剧场卡片徽标就是集数来源。0.8.43 之前只把它塞进 Remark，
// 整站 2481 条在快照里 episodes 全是 0，列表一个集数都不显示。
func TestHuangguoCardEpisodesParsesBadge(t *testing.T) {
	cases := map[string]string{
		"更新至第5集":  "5",
		"更新至第17集": "17",
		"全24集":    "24",
		"共 12 集":  "12",
		"完结 30集":  "30",
		"第 8 集":   "8",
		"":        "",
		"3天前更新":   "",
		"HD":      "",
	}
	for remark, want := range cases {
		if got := huangguoCardEpisodes(remark); got != want {
			t.Fatalf("%q: 期望 %q，实际 %q", remark, want, got)
		}
	}
}

func TestParseHuangguoVideoCardsFillsEpisodeCount(t *testing.T) {
	html := `<article class="video-card group">
		<a href="/series/abc123" class="focus-ring"><img alt="测试剧" data-src="https://img/x.jpg"></a>
		<span class="bg-black/55 rounded px-1.5 py-0.5">更新至第7集</span>
	</article>
	<article class="video-card group">
		<a href="/series/def456" class="focus-ring"><img alt="完结剧" data-src="https://img/y.jpg"></a>
		<span class="bg-black/55 rounded px-1.5 py-0.5">全12集</span>
	</article>`
	items := parseHuangguoVideoCards(html, "https://huangguo.video/")
	if len(items) != 2 {
		t.Fatalf("应解析出 2 张卡，实际 %d", len(items))
	}
	if items[0].EpisodeCount != "7" || items[0].TotalEpisode != "7" {
		t.Fatalf("更新至第7集 应写入集数 7，实际 %+v", items[0])
	}
	if items[1].EpisodeCount != "12" {
		t.Fatalf("全12集 应写入集数 12，实际 %+v", items[1])
	}
	if items[1].ReleaseStatus != "finished" {
		t.Fatalf("「全N集」应标记 finished，实际 %q", items[1].ReleaseStatus)
	}
	if items[0].ReleaseStatus != "ongoing" {
		t.Fatalf("「更新至N集」应标记 ongoing，实际 %q", items[0].ReleaseStatus)
	}
}
