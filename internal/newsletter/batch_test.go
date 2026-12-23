package newsletter

import (
	"net/url"
	"testing"
)

func TestBatchArchiveAndIssueLinks(t *testing.T) {
	refs, err := ParseBatchArchive([]byte(`
		<a href="/the-batch/issue-18">Previous issue</a>
		<a href="https://elsewhere.example/the-batch/issue-100">Other site</a>
		<a href="/the-batch/issue-20?source=archive">Current issue</a>
		<a href="/the-batch/issue-20">Current issue again</a>
		<a href="/the-batch/individual-story">Individual story</a>`))
	if err != nil || len(refs) != 2 || refs[0].Number != 20 || refs[1].Number != 18 {
		t.Fatalf("unexpected issue list: %#v, %v", refs, err)
	}
	markup := `<link rel="canonical" href="https://www.deeplearning.ai/the-batch/issue-20">
		<meta property="article:published_time" content="2026-12-18T07:00:00.000-08:00">
		<article><div class="mx-auto prose">
		<p>Editorial letter</p><h1 id="news">News</h1>
		<h1 id="new-model%E2%80%99s-results">New Model’s Results</h1>
		<p><strong>What’s new:</strong> A public release.</p>
		<p><strong>Why it matters:</strong> It runs on a laptop.</p>
		<h1 id="learn-more">Learn more</h1><p>Newsletter promotion</p>
		<h1 id="new-policy">New Policy</h1><p><strong>What’s new:</strong> A new proposal.</p>
		</div></article>`
	issue, err := ParseBatchIssue([]byte(markup), refs[0])
	if err != nil || len(issue.Stories) != 2 {
		t.Fatalf("unexpected stories: %#v, %v", issue.Stories, err)
	}
	link, err := url.Parse(issue.Stories[0].URL)
	if err != nil || link.Fragment != "new-model%E2%80%99s-results" || issue.Stories[1].URL != refs[0].URL+"#new-policy" {
		t.Fatalf("invalid story links: %#v", issue.Stories)
	}
	if _, err := ParseBatchIssue([]byte(markup), refs[1]); err == nil {
		t.Fatal("accepted a different issue from the archive link")
	}
}
