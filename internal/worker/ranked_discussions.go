package worker

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/mmcdole/gofeed"

	"quick/internal/feedextract"
	"quick/internal/forumpublic"
	"quick/internal/models"
)

// Sampled ranking feeds expose a live reply count. Use the discussion link as
// identity so changed snippets or counts update the existing reader card.
func (w *RSSWorker) saveRankedDiscussions(ctx context.Context, sourceID uint64, feed forumpublic.RankedFeed) (int, error) {
	inserted := 0
	for _, post := range feed.Posts {
		item := &gofeed.Item{
			Title: post.Title, Link: post.Link, GUID: post.Link,
			Description: post.Excerpt, Content: post.Excerpt, PublishedParsed: &post.CreatedAt,
		}
		feedextract.SetForumReplyCount(item, post.ReplyCount)
		article, ok := mapFeedItemToArticle(sourceID, item)
		if !ok {
			continue
		}
		article.ContentHash = fmt.Sprintf("%x", sha256.Sum256([]byte("ranked-forum:"+post.ID)))
		article.ReplyCount = &post.ReplyCount
		created, err := w.saveArticleIfNew(ctx, article)
		if err != nil {
			return inserted, err
		}
		if created {
			inserted++
		} else if article.Content != nil {
			// A Reddit post first seen in the newest list can later pick up a
			// real excerpt when it reaches the weekly list.
			if err := w.db.WithContext(ctx).Model(&models.Article{}).
				Where("source_id = ? AND content_hash = ?", sourceID, article.ContentHash).
				Updates(map[string]any{"content": article.Content, "summary": article.Summary, "raw": article.Raw}).Error; err != nil {
				return inserted, err
			}
		}
	}
	return inserted, nil
}
