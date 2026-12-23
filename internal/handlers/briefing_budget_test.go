package handlers

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"quick/internal/aisummary"
)

func TestBriefingBudgetMixedArticles(t *testing.T) {
	rows := make([]feedItem, 6)
	for i := range rows {
		body := fmt.Sprintf("start%d", i) + strings.Repeat("中文🙂abcd", 2000) + fmt.Sprintf("end%d", i)
		rows[i] = feedItem{Title: fmt.Sprintf("Title%d", i), Link: fmt.Sprintf("https://example.org/%d", i), Content: &body}
	}
	prompt := buildFeedBriefingPrompt(rows)
	if len(prompt) > 32000 || len(prompt) < 31900 || !utf8.ValidString(prompt) {
		t.Fatalf("invalid prompt: %d bytes", len(prompt))
	}
	for i, row := range rows {
		for _, want := range []string{fmt.Sprintf("[A%02d]", i+1), row.Title, row.Link, fmt.Sprintf("start%d", i), fmt.Sprintf("end%d", i)} {
			if !strings.Contains(prompt, want) {
				t.Errorf("missing %q", want)
			}
		}
	}
}

func TestBriefingSharesUnusedBytesRegardlessOfOrder(t *testing.T) {
	for _, short := range []int{0, 1, 2} {
		parts := make([]briefingPart, 3)
		for i := range parts {
			parts[i] = briefingPart{body: strings.Repeat("x", 1000), footer: "|"}
		}
		parts[short].body = "abc"
		prompt := renderBriefing("p", parts, 606)
		bodies := strings.Split(prompt[1:], "|")
		for i, b := range bodies[:3] {
			if i == short && b != "abc" || i != short && (len(b) < 298 || len(b) > 302) {
				t.Fatalf("short=%d, article=%d, got %d bytes", short, i, len(b))
			}
		}
	}
}

func TestBriefingLimitIsolated(t *testing.T) {
	client := aisummary.NewClient(aisummary.Options{BaseURL: "https://example.org", APIKey: "test", Model: "test", MaxInputChars: 12000})
	handler := NewFeedHandler(nil, client, FeedHandlerOptions{})
	scheduler := NewFeedBriefingScheduler(nil, client, FeedBriefingSchedulerOptions{})
	if handler.summarizer.InputByteLimit() != 32000 || scheduler.summarizer.InputByteLimit() != 32000 || scheduler.helper.summarizer.InputByteLimit() != 32000 || client.InputByteLimit() != 12000 {
		t.Fatal("incorrect client limits")
	}
	prompt := buildFeedBriefingPrompt([]feedItem{{Title: strings.Repeat("x", 32000)}})
	if _, err := completeBriefing(context.Background(), nil, "", prompt, ""); err == nil || !strings.Contains(err.Error(), "metadata") {
		t.Fatalf("expected error for oversized metadata, got %v", err)
	}
}
