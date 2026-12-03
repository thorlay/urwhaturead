package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"quick/internal/forumpublic"
)

func (s *ArticleContentService) fetchRankedDiscussionJSON(ctx context.Context, endpoint string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "quick-discussion-reader/0.1")
	req.Header.Set("Accept", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(target)
}

const archivedReplyLimit = 32

type archivedRedditComment struct {
	ID         string `json:"id"`
	LinkID     string `json:"link_id"`
	Subreddit  string `json:"subreddit"`
	Permalink  string `json:"permalink"`
	Author     string `json:"author"`
	Body       string `json:"body"`
	CreatedUTC int64  `json:"created_utc"`
	Removed    bool   `json:"removed"`
}

func (s *ArticleContentService) fetchArcticDiscussion(ctx context.Context, topic forumpublic.RedditThread) ([]articleThreadComment, error) {
	query := url.Values{"link_id": {topic.ID}, "sort": {"desc"}, "limit": {strconv.Itoa(archivedReplyLimit)}}
	var result struct {
		Data []archivedRedditComment `json:"data"`
	}
	if err := s.fetchRankedDiscussionJSON(ctx, "https://arctic-shift.photon-reddit.com/api/comments/search?"+query.Encode(), &result); err != nil {
		return nil, fmt.Errorf("Arctic Shift 暂时无法读取该帖回复，请稍后重试")
	}
	return arcticReplySample(topic, result.Data, time.Now().UTC()), nil
}

func arcticReplySample(topic forumpublic.RedditThread, rows []archivedRedditComment, now time.Time) []articleThreadComment {
	comments := make([]articleThreadComment, 0, min(len(rows), archivedReplyLimit))
	for _, row := range rows[:min(len(rows), archivedReplyLimit)] {
		if row.Removed || row.LinkID != "t3_"+topic.ID || !strings.EqualFold(row.Subreddit, topic.Community) ||
			strings.EqualFold(row.Author, "AutoModerator") {
			continue
		}
		at := time.Unix(row.CreatedUTC, 0).UTC()
		if at.Before(now.Add(-forumpublic.Window)) || at.After(now) {
			continue
		}
		link := row.Permalink
		if strings.HasPrefix(link, "/r/") {
			link = "https://www.reddit.com" + link
		}
		ref, ok := forumpublic.ParseRedditLink(link)
		if !ok || ref.ID != topic.ID || ref.Community != topic.Community || ref.ReplyID == "" || ref.ReplyID != row.ID {
			continue
		}
		// Archive vote counts for fresh Reddit comments can be placeholders.
		comments = append(comments, articleThreadComment{Link: ref.Link, Content: row.Body, Author: row.Author, PublishedAt: &at})
	}
	return comments
}

func (s *ArticleContentService) fetchLemmyDiscussion(ctx context.Context, id uint64) ([]articleThreadComment, error) {
	query := url.Values{"post_id": {strconv.FormatUint(id, 10)}, "sort": {"New"}, "limit": {"32"}}
	var result struct {
		Comments []struct {
			Comment struct {
				ID        uint64    `json:"id"`
				PostID    uint64    `json:"post_id"`
				Content   string    `json:"content"`
				Published time.Time `json:"published"`
				Deleted   bool      `json:"deleted"`
				Removed   bool      `json:"removed"`
			} `json:"comment"`
			Creator struct {
				Name string `json:"name"`
			} `json:"creator"`
			Counts struct {
				Upvotes *int `json:"upvotes"`
			} `json:"counts"`
		} `json:"comments"`
	}
	if err := s.fetchRankedDiscussionJSON(ctx, "https://lemmy.world/api/v3/comment/list?"+query.Encode(), &result); err != nil {
		return nil, fmt.Errorf("Lemmy 暂时无法读取该帖回复，请稍后重试")
	}
	now := time.Now().UTC()
	comments := make([]articleThreadComment, 0, len(result.Comments))
	for _, row := range result.Comments {
		c := row.Comment
		if c.PostID != id || c.ID == 0 || c.Deleted || c.Removed || c.Published.Before(now.Add(-forumpublic.Window)) || c.Published.After(now) {
			continue
		}
		comments = append(comments, articleThreadComment{
			Link:    "https://lemmy.world/comment/" + strconv.FormatUint(c.ID, 10),
			Content: c.Content, Author: row.Creator.Name, PublishedAt: &c.Published, Upvotes: row.Counts.Upvotes,
		})
	}
	return comments, nil
}
