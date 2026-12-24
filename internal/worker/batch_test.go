package worker

import (
	"strings"
	"testing"

	"quick/internal/feedextract"
	"quick/internal/newsletter"
)

func TestBatchBriefBindsOriginalLinksAndEnforcesLimits(t *testing.T) {
	ref := newsletter.ParseBatchIssueRef("https://www.deeplearning.ai/the-batch/issue-384")
	issue := newsletter.BatchIssue{BatchIssueRef: ref, Stories: []newsletter.BatchStory{
		{URL: ref.URL + "#first"}, {URL: ref.URL + "#second"},
	}}
	valid := "```json\n" + `{"items":[{"story":2,"title":"<script>标题</script>","what":"新模型已发布","why":"降低使用成本","views":"厂商强调速度，独立评测指出质量下降"},{"story":1,"title":"另一条","what":"公布新政策","why":"影响用户"}]}` + "\n```"
	items, err := newsletter.ParseBrief(valid, len(issue.Stories), true)
	if err != nil {
		t.Fatal(err)
	}
	article := batchArticle(1, issue, items)
	body := feedextract.ContentHTMLFromRaw(article.Raw)
	if strings.Contains(body, "<script>") || strings.Count(body, "主要观点") != 1 || !strings.Contains(body, ref.URL+"#second") || strings.Count(body, "阅读原文") != 2 {
		t.Fatalf("unexpected briefing body: %s", body)
	}
	item := `{"story":1,"title":"标题","what":"发生了什么","why":"为什么值得看"}`
	for _, value := range []string{
		`{"items":[` + strings.Join([]string{item, item, item, item}, ",") + `]}`,
		`{"items":[` + item + `,` + item + `]}`,
		strings.Replace(`{"items":[`+item+`]}`, `"story":1`, `"story":5`, 1),
		strings.Replace(`{"items":[`+item+`]}`, `"标题"`, `"`+strings.Repeat("字", 421)+`"`, 1),
	} {
		if _, err := newsletter.ParseBrief(value, len(issue.Stories), true); err == nil {
			t.Fatalf("accepted invalid brief: %.150s", value)
		}
	}
	longItem := strings.Replace(item, `"发生了什么"`, `"`+strings.Repeat("字", 215)+`"`, 1)
	items, err = newsletter.ParseBrief(`{"items":[`+longItem+`,`+strings.Replace(longItem, `"story":1`, `"story":2`, 1)+`]}`, 2, true)
	if err != nil || len(items) != 1 || items[0].Story != 1 || len([]rune(items[0].What)) != 215 {
		t.Fatalf("expected the first complete item within the total budget, got %#v, %v", items, err)
	}
}
