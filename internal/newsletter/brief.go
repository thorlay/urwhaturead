package newsletter

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

type BriefItem struct {
	Story int    `json:"story"`
	Title string `json:"title"`
	What  string `json:"what"`
	Why   string `json:"why"`
	Views string `json:"views"`
}

// ParseBrief validates references and retains at most one minute of complete items.
// For forwarded mail a story reference may be zero when no original link exists.
func ParseBrief(raw string, referenceCount int, requireReference bool) ([]BriefItem, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```") && strings.HasSuffix(raw, "```") {
		_, inner, _ := strings.Cut(raw, "\n")
		raw = strings.TrimSpace(strings.TrimSuffix(inner, "```"))
	}
	var result struct {
		Items []BriefItem `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return nil, errors.New("invalid briefing JSON")
	}
	if len(result.Items) == 0 || len(result.Items) > 3 {
		return nil, errors.New("briefing must have one to three items")
	}
	seen := make(map[int]bool, len(result.Items))
	items := make([]BriefItem, 0, len(result.Items))
	length := 0
	for _, item := range result.Items {
		item.Title = strings.Join(strings.Fields(item.Title), " ")
		item.What = strings.Join(strings.Fields(item.What), " ")
		item.Why = strings.Join(strings.Fields(item.Why), " ")
		item.Views = strings.Join(strings.Fields(item.Views), " ")
		if item.Story < 0 || item.Story > referenceCount || (requireReference && (item.Story == 0 || seen[item.Story])) || item.Title == "" || item.What == "" || item.Why == "" {
			return nil, errors.New("briefing contains an incomplete item or invalid story reference")
		}
		seen[item.Story] = true
		itemLength := utf8.RuneCountInString(item.Title + item.What + item.Why + item.Views)
		if length+itemLength <= 420 {
			items = append(items, item)
			length += itemLength
		}
	}
	if len(items) == 0 {
		return nil, errors.New("no complete briefing item fits the one-minute limit")
	}
	return items, nil
}
