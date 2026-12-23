package newsletter

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

const BatchArchiveURL = "https://www.deeplearning.ai/the-batch/tag/the-batch"

var batchIssuePath = regexp.MustCompile(`^/the-batch/issue-([1-9][0-9]{0,6})/?$`)

type BatchIssueRef struct {
	Number int
	URL    string
}

func IsBatchArchive(rawURL string) bool {
	return strings.TrimSuffix(rawURL, "/") == BatchArchiveURL
}

func ParseBatchIssueRef(rawURL string) BatchIssueRef {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host != "www.deeplearning.ai" || parsed.User != nil || parsed.Fragment != "" {
		return BatchIssueRef{}
	}
	match := batchIssuePath.FindStringSubmatch(parsed.Path)
	if len(match) == 0 {
		return BatchIssueRef{}
	}
	number, _ := strconv.Atoi(match[1])
	return BatchIssueRef{Number: number, URL: "https://www.deeplearning.ai/the-batch/issue-" + match[1]}
}

// ParseBatchArchive finds numbered weekly issues, including when individual
// stories or links to another publisher appear on the same page.
func ParseBatchArchive(body []byte) ([]BatchIssueRef, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	archive, _ := url.Parse(BatchArchiveURL)
	seen := make(map[int]bool)
	var issues []BatchIssueRef
	doc.Find("a[href]").Each(func(_ int, anchor *goquery.Selection) {
		href, _ := anchor.Attr("href")
		link, err := archive.Parse(href)
		if err != nil {
			return
		}
		issue := ParseBatchIssueRef(link.String())
		if issue.Number > 0 && !seen[issue.Number] {
			issues = append(issues, issue)
			seen[issue.Number] = true
		}
	})
	if len(issues) == 0 {
		return nil, errors.New("no numbered issues found in The Batch archive")
	}
	sort.Slice(issues, func(i, j int) bool { return issues[i].Number > issues[j].Number })
	return issues, nil
}

type BatchStory struct {
	Title   string
	URL     string
	Content string
}

type BatchIssue struct {
	BatchIssueRef
	PublishedAt time.Time
	Stories     []BatchStory
}

// ParseBatchIssue reads only the editorial News section of a verified issue.
// The letter, newsletter promotions and navigation sit outside its stories.
func ParseBatchIssue(body []byte, ref BatchIssueRef) (BatchIssue, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return BatchIssue{}, err
	}
	canonical, _ := doc.Find(`link[rel="canonical"]`).First().Attr("href")
	if ParseBatchIssueRef(canonical) != ref || ref.Number == 0 {
		return BatchIssue{}, fmt.Errorf("unexpected The Batch issue page for issue %d", ref.Number)
	}
	date, _ := doc.Find(`meta[property="article:published_time"]`).First().Attr("content")
	published, err := time.Parse(time.RFC3339, date)
	if err != nil {
		return BatchIssue{}, fmt.Errorf("missing or invalid publication date for The Batch issue %d", ref.Number)
	}
	issue := BatchIssue{BatchIssueRef: ref, PublishedAt: published.UTC()}
	news := doc.Find(`article .prose #news`).First()
	var story BatchStory
	var paragraphs []string
	finishStory := func() {
		body := strings.Join(paragraphs, "\n")
		labels := strings.ToLower(strings.ReplaceAll(body, "’", "'"))
		if story.Title != "" && (strings.Contains(labels, "what's new:") || strings.Contains(labels, "why it matters:")) {
			story.Content = body
			issue.Stories = append(issue.Stories, story)
		}
		story = BatchStory{}
		paragraphs = nil
	}
	for node := news.Next(); node.Length() > 0; node = node.Next() {
		switch goquery.NodeName(node) {
		case "h1", "h2":
			finishStory()
			if id, ok := node.Attr("id"); ok && id != "" {
				link, _ := url.Parse(ref.URL)
				link.Fragment = id
				story = BatchStory{Title: normalizedText(node.Text()), URL: link.String()}
			}
		case "p":
			if line := normalizedText(node.Text()); line != "" {
				paragraphs = append(paragraphs, line)
			}
		case "ul", "ol":
			node.ChildrenFiltered("li").Each(func(_ int, item *goquery.Selection) {
				paragraphs = append(paragraphs, normalizedText(item.Text()))
			})
		}
	}
	finishStory()
	if len(issue.Stories) == 0 {
		return BatchIssue{}, fmt.Errorf("no editorial stories found for The Batch issue %d", ref.Number)
	}
	return issue, nil
}

func normalizedText(value string) string {
	return strings.Join(strings.Fields(value), " ")
}
