package handlers

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"quick/internal/feedextract"
	"quick/internal/textclean"

	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
)

const (
	maxFeedSummaryRunes = 400
	maxFeedContentRunes = 320
)

type feedItem struct {
	HighlightReason  string         `json:"highlight_reason,omitempty"`
	ID               uint64         `json:"id"`
	SourceID         uint64         `json:"source_id"`
	ClusterID        *uint64        `json:"cluster_id,omitempty"`
	SourceName       string         `json:"source_name"`
	SourceTag        string         `json:"source_tag"`
	TitleZH          string         `json:"title_zh,omitempty" gorm:"column:title_zh"`
	Title            string         `json:"title"`
	Link             string         `json:"link"`
	Summary          *string        `json:"summary,omitempty"`
	Content          *string        `json:"content,omitempty"`
	Author           *string        `json:"author,omitempty"`
	PublishedAt      *time.Time     `json:"published_at,omitempty"`
	ImageURL         *string        `json:"image_url,omitempty"`
	PaperVotes       *int           `json:"paper_votes,omitempty"`
	RecentReplyCount *int           `json:"recent_reply_count,omitempty"`
	ForumActivityAt  *time.Time     `json:"forum_activity_at,omitempty"`
	ReplyCount       *int           `json:"reply_count,omitempty"`
	ContentHash      string         `json:"-" gorm:"column:content_hash"`
	DuplicateCount   int            `json:"duplicate_count"`
	CreatedAt        time.Time      `json:"created_at"`
	SortTime         time.Time      `json:"-"`
	Raw              datatypes.JSON `json:"-" gorm:"column:raw"`
}

type feedCursor struct {
	Replies  *int
	SortTime time.Time
	ID       uint64
}

func (h *FeedHandler) List(c *gin.Context) {
	startedAt := time.Now()
	params, err := parseFeedListParams(c)
	if err != nil {
		badRequest(c, err.Error())
		return
	}

	result, queryErr := h.feedRepository.list(c.Request.Context(), params)
	if queryErr != nil {
		internalServerError(c, queryErr.message, queryErr.cause)
		return
	}

	nextCursor := ""
	if len(result.rows) > params.limit && !params.important {
		last := result.rows[params.limit-1]
		cursor := feedCursor{SortTime: last.SortTime, ID: last.ID}
		if params.channel == "forum" {
			cursor.Replies = last.RecentReplyCount
			if cursor.Replies == nil {
				cursor.Replies = last.ReplyCount
			}
		}
		if params.channel == "papers" {
			cursor.Replies = last.PaperVotes
			if cursor.Replies == nil {
				zero := 0
				cursor.Replies = &zero
			}
		}
		nextCursor = encodeFeedCursor(cursor)
		result.rows = result.rows[:params.limit]
	}
	sanitizeStartedAt := time.Now()
	if params.channel == "forum" {
		for i := range result.rows {
			result.rows[i].SourceTag = "forum"
		}
	}
	sanitizeFeedItems(result.rows)
	sanitizeElapsed := time.Since(sanitizeStartedAt)

	meta := gin.H{
		"channel":                params.channel,
		"min_replies":            params.minReplies,
		"mode":                   c.DefaultQuery("mode", "all"),
		"limit":                  params.limit,
		"count":                  len(result.rows),
		"next_cursor":            nextCursor,
		"elapsed_ms":             time.Since(startedAt).Milliseconds(),
		"query_ms":               result.queryElapsed.Milliseconds(),
		"sanitize_ms":            sanitizeElapsed.Milliseconds(),
		"dedupe":                 params.dedupe,
		"dedupe_candidate_limit": result.dedupeCandidateLimit,
	}
	if params.since != nil {
		meta["since"] = params.since.Format(time.RFC3339)
		meta["total_count"] = result.totalCount
	}
	c.JSON(http.StatusOK, gin.H{"data": result.rows, "meta": meta})
}

func parseFeedListParams(c *gin.Context) (feedListParams, error) {
	params := feedListParams{limit: 20}
	mode := c.DefaultQuery("mode", "all")
	if mode != "all" && mode != "important" {
		return params, fmt.Errorf("mode must be all or important")
	}
	params.important = mode == "important"
	if limitRaw := c.Query("limit"); limitRaw != "" {
		value, err := strconv.Atoi(limitRaw)
		if err != nil || value <= 0 || value > 100 {
			return params, fmt.Errorf("limit must be an integer between 1 and 100")
		}
		params.limit = value
	}

	params.dedupe = parseFeedDedupeQuery(c.Query("dedupe"))
	if params.important && params.limit > 15 {
		params.limit = 15
	}
	params.includeHidden = parseBoolQuery(strings.TrimSpace(c.Query("include_hidden")))
	params.tag = normalizeSourceTag(c.Query("tag"))
	params.keyword = strings.TrimSpace(c.Query("q"))

	var err error
	params.since, err = parseFeedSince(c.Query("since"))
	if err != nil {
		return params, err
	}
	if sourceIDsRaw := strings.TrimSpace(c.Query("source_ids")); sourceIDsRaw != "" {
		params.sourceIDs, err = parseCSVUint64(sourceIDsRaw)
		if err != nil {
			return params, err
		}
	}
	params.channel = strings.TrimSpace(c.Query("channel"))
	if params.channel == "" {
		params.channel = "news"
		if len(params.sourceIDs) > 0 {
			params.channel = "all"
		}
		if params.tag == "papers" {
			params.channel = "papers"
		}
		if params.tag == "forum" {
			params.channel = "forum"
		}
	}
	if params.channel != "news" && params.channel != "forum" && params.channel != "all" && params.channel != "papers" {
		return params, fmt.Errorf("channel must be news, forum, papers or all")
	}
	if params.channel == "forum" || params.channel == "papers" {
		params.important = false
	}
	params.minReplies = 20
	if raw := c.Query("min_replies"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 || value > 1000000 {
			return params, fmt.Errorf("min_replies must be between 0 and 1000000")
		}
		params.minReplies = value
		params.minRepliesSet = true
	}
	if cursorRaw := strings.TrimSpace(c.Query("cursor")); cursorRaw != "" {
		cursor, err := decodeFeedCursor(cursorRaw)
		if err != nil {
			return params, fmt.Errorf("invalid cursor")
		}
		if (params.channel == "forum" || params.channel == "papers") && cursor.Replies == nil {
			return params, fmt.Errorf("invalid forum cursor")
		}
		params.cursor = &cursor
	}
	return params, nil
}

func feedDedupeCandidateLimit(limit int) int {
	candidateLimit := limit * 15
	if candidateLimit < limit+80 {
		return limit + 80
	}
	if candidateLimit > 800 {
		return 800
	}
	return candidateLimit
}

func parseFeedDedupeQuery(raw string) bool {
	raw = strings.TrimSpace(raw)
	return raw != "" && parseBoolQuery(raw)
}

func parseFeedSince(raw string) (*time.Time, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, fmt.Errorf("since must be an RFC3339 timestamp")
	}
	parsed = parsed.UTC()
	return &parsed, nil
}

func sanitizeFeedItems(items []feedItem) {
	for i := range items {
		item := &items[i]
		item.SourceName = textclean.NormalizeInline(item.SourceName)
		item.SourceTag = textclean.NormalizeInline(item.SourceTag)
		item.Title = textclean.NormalizeInline(item.Title)
		if item.Summary != nil {
			value := textclean.NormalizeFromHTML(*item.Summary)
			if value == "" {
				item.Summary = nil
			} else {
				value = truncateFeedText(value, maxFeedSummaryRunes)
				item.Summary = &value
			}
		}
		if item.Content != nil {
			value := textclean.NormalizeFromHTML(*item.Content)
			if value == "" {
				item.Content = nil
			} else {
				value = truncateFeedText(value, maxFeedContentRunes)
				item.Content = &value
			}
		}
		if item.Author != nil {
			value := textclean.NormalizeInline(*item.Author)
			if value == "" {
				item.Author = nil
			} else {
				item.Author = &value
			}
		}
		if item.ImageURL == nil {
			if fallback := feedextract.ImageFromRaw(item.Raw, item.Link); fallback != "" {
				item.ImageURL = &fallback
			}
		}
		if item.ReplyCount == nil {
			item.ReplyCount = feedextract.ReplyCountFromRaw(item.Raw)
		}
	}
}

func truncateFeedText(value string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes]) + "..."
}

func encodeFeedCursor(cursor feedCursor) string {
	payload := fmt.Sprintf("%d:%d", cursor.SortTime.UTC().UnixNano(), cursor.ID)
	if cursor.Replies != nil {
		payload += fmt.Sprintf(":%d", *cursor.Replies)
	}
	return base64.RawURLEncoding.EncodeToString([]byte(payload))
}

func decodeFeedCursor(raw string) (feedCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return feedCursor{}, err
	}
	parts := strings.Split(string(decoded), ":")
	if len(parts) != 2 && len(parts) != 3 {
		return feedCursor{}, fmt.Errorf("invalid format")
	}

	unixNano, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return feedCursor{}, err
	}
	id, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil {
		return feedCursor{}, err
	}

	result := feedCursor{
		SortTime: time.Unix(0, unixNano).UTC(),
		ID:       id,
	}
	if len(parts) == 3 {
		value, err := strconv.Atoi(parts[2])
		if err != nil || value < 0 {
			return feedCursor{}, fmt.Errorf("invalid reply cursor")
		}
		result.Replies = &value
	}
	return result, nil
}
