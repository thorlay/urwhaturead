package handlers

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"quick/internal/aisummary"
)

const briefingInputBytes = 32000

// Never let the client's generic prefix truncation remove a citation or split a rune.
func completeBriefing(ctx context.Context, client *aisummary.Client, system, prompt, model string) (aisummary.Result, error) {
	if len(prompt) > briefingInputBytes {
		return aisummary.Result{}, fmt.Errorf("briefing metadata exceeds %d-byte budget", briefingInputBytes)
	}
	return client.CompleteWithModel(ctx, system, prompt, model)
}

type briefingPart struct {
	header, body, footer string
}

// Reserve all references, then satisfy short articles first, independent of
// their position. Keep the original order when rendering citation numbers.
func renderBriefing(prefix string, parts []briefingPart, budget int) string {
	remaining := budget - len(prefix)
	order := make([]int, len(parts))
	for i, p := range parts {
		order[i] = i
		remaining -= len(p.header) + len(p.footer)
	}
	sort.SliceStable(order, func(i, j int) bool { return len(parts[order[i]].body) < len(parts[order[j]].body) })
	for i, index := range order {
		p := &parts[index]
		p.body = sampleDiscussionBytes(p.body, remaining/(len(order)-i))
		remaining -= len(p.body)
	}
	var b strings.Builder
	b.WriteString(prefix)
	for _, p := range parts {
		b.WriteString(p.header)
		b.WriteString(p.body)
		b.WriteString(p.footer)
	}
	return b.String()
}
