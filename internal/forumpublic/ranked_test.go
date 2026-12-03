package forumpublic

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPreviewCombinesListsInsideWindow(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	item := func(path string, delta time.Duration, count int) string {
		return fmt.Sprintf(`{"title":"Sample","snippet":"public opener","created_utc":%d.5,"comments":%d,"url":"https://www.reddit.com%s"}`, now.Add(delta).Unix(), count, path)
	}
	top := []string{
		item("/r/stocks/comments/abc/old/", -25*time.Hour, 500),
		item("/r/stocks/comments/def/recent/", -time.Hour, 75),
		item("/r/stocks/comments/jkl/future/", time.Hour, 500),
		item("/r/options/comments/xyz/other/", -time.Hour, 500),
		item("/r/stocks/comments/def/recent/reply1/", -time.Hour, 500),
	}
	newest := []string{
		item("/r/stocks/comments/def/recent/", -time.Hour, 21),
		item("/r/stocks/comments/new1/new/", -time.Minute, 31),
	}
	body := fmt.Sprintf(`{"subreddit":"r/stocks","top_threads_this_week":[%s],"newest_posts":[%s]}`, strings.Join(top, ","), strings.Join(newest, ","))
	feed, err := ParseRankedFeed(PreviewFeed("stocks"), []byte(body), now)
	if err != nil || len(feed.Posts) != 2 || feed.Posts[0].ReplyCount != 75 || feed.Posts[1].ID != "new1" {
		t.Fatalf("unexpected ranked preview: %+v %v", feed, err)
	}
}

func TestLemmyDayKeepsDiscussionLinkAndReplyCount(t *testing.T) {
	now := time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC)
	post := func(id int, timeValue string, removed bool, actor string) string {
		return fmt.Sprintf(`{"post":{"id":%d,"name":"A thread","url":"https://example.org/news","published":%q,"removed":%t},"counts":{"comments":32},"community":{"name":"technology","actor_id":%q}}`, id, timeValue, removed, actor)
	}
	const community = "https://lemmy.world/c/technology"
	body := `{"posts":[` + strings.Join([]string{
		post(1, "2026-12-03T10:00:00Z", false, community),
		post(2, "2026-12-02T10:00:00Z", false, community),
		post(3, "2026-12-03T10:00:00Z", true, community),
		post(4, "2026-12-03T10:00:00Z", false, "https://other.example/c/technology"),
	}, ",") + "]}"
	feed, err := ParseRankedFeed(LemmyTechnologyDay, []byte(body), now)
	if err != nil || len(feed.Posts) != 1 || feed.Posts[0].Link != "https://lemmy.world/post/1" || feed.Posts[0].ReplyCount != 32 {
		t.Fatalf("unexpected Lemmy day feed: %+v %v", feed, err)
	}
}
