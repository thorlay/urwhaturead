package forumpublic

import (
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const LemmyTechnologyDay = "https://lemmy.world/api/v3/post/list?community_name=technology&sort=TopDay&limit=20"
const redListenOrigin = "https://redlisten.com"

func PreviewFeed(community string) string {
	return redListenOrigin + "/r/" + community + "?format=json"
}

// Recognition is limited to the feeds installed by Quick. Other subscriptions
// continue to use the normal RSS/Atom parser.
func PreviewCommunity(feedURL string) string {
	for _, community := range []string{"technology", "wallstreetbets", "stocks", "investing", "options"} {
		if feedURL == PreviewFeed(community) {
			return community
		}
	}
	return ""
}

func IsRankedFeed(feedURL string) bool {
	return feedURL == LemmyTechnologyDay || PreviewCommunity(feedURL) != ""
}

type RankedPost struct {
	ID         string
	Link       string
	Title      string
	Excerpt    string
	CreatedAt  time.Time
	ReplyCount int
}

type RankedFeed struct {
	Title string
	Posts []RankedPost
}

var redditPath = regexp.MustCompile(`^/r/([A-Za-z0-9_]+)/comments/([a-z0-9]+)(?:/([^/]+)(?:/([a-z0-9]+))?)?/?$`)

type RedditThread struct {
	Community string
	ID        string
	Link      string
	ReplyID   string
}

func ParseRedditLink(raw string) (RedditThread, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return RedditThread{}, false
	}
	switch u.Host {
	case "www.reddit.com", "reddit.com", "old.reddit.com", "np.reddit.com":
	default:
		return RedditThread{}, false
	}
	m := redditPath.FindStringSubmatch(u.Path)
	if m == nil {
		return RedditThread{}, false
	}
	return RedditThread{
		Community: strings.ToLower(m[1]), ID: m[2], ReplyID: m[4],
		Link: "https://www.reddit.com" + strings.TrimRight(u.EscapedPath(), "/") + "/",
	}, true
}

func LemmyTopicID(raw string) uint64 {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "lemmy.world" || u.User != nil {
		return 0
	}
	id, ok := strings.CutPrefix(strings.TrimSuffix(u.Path, "/"), "/post/")
	if !ok {
		return 0
	}
	n, _ := strconv.ParseUint(id, 10, 64)
	return n
}

func ParseRankedFeed(feedURL string, body []byte, now time.Time) (RankedFeed, error) {
	if feedURL == LemmyTechnologyDay {
		return parseLemmyDay(body, now)
	}
	community := PreviewCommunity(feedURL)
	if community == "" {
		return RankedFeed{}, errors.New("unsupported ranked forum source")
	}
	return parseRedListenPreview(community, body, now)
}

func withinDay(at, now time.Time) bool {
	return !at.Before(now.Add(-Window)) && !at.After(now)
}

type redListenPreviewPost struct {
	URL      string  `json:"url"`
	Title    string  `json:"title"`
	Snippet  string  `json:"snippet"`
	Created  float64 `json:"created_utc"`
	Comments *int    `json:"comments"`
}

func parseRedListenPreview(community string, body []byte, now time.Time) (RankedFeed, error) {
	var data struct {
		Subreddit string                 `json:"subreddit"`
		Top       []redListenPreviewPost `json:"top_threads_this_week"`
		New       []redListenPreviewPost `json:"newest_posts"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return RankedFeed{}, err
	}
	if !strings.EqualFold(strings.TrimPrefix(data.Subreddit, "r/"), community) || (data.Top == nil && data.New == nil) {
		return RankedFeed{}, errors.New("RedListen preview does not match the requested community")
	}
	feed := RankedFeed{Title: "Reddit r/" + community + " · RedListen 预览"}
	indexByID := make(map[string]int)
	for _, entries := range [][]redListenPreviewPost{data.Top, data.New} {
		for _, item := range entries {
			thread, ok := ParseRedditLink(item.URL)
			if !ok || thread.Community != community || thread.ReplyID != "" || item.Comments == nil || *item.Comments < 0 || strings.TrimSpace(item.Title) == "" {
				continue
			}
			seconds, fraction := math.Modf(item.Created)
			at := time.Unix(int64(seconds), int64(fraction*1e9)).UTC()
			if !withinDay(at, now) {
				continue
			}
			if index, exists := indexByID[thread.ID]; exists {
				feed.Posts[index].ReplyCount = max(feed.Posts[index].ReplyCount, *item.Comments)
				continue
			}
			indexByID[thread.ID] = len(feed.Posts)
			feed.Posts = append(feed.Posts, RankedPost{
				ID: thread.ID, Link: thread.Link, Title: item.Title, Excerpt: item.Snippet,
				CreatedAt: at, ReplyCount: *item.Comments,
			})
		}
	}
	return feed, nil
}

func parseLemmyDay(body []byte, now time.Time) (RankedFeed, error) {
	var data struct {
		Posts []struct {
			Post struct {
				ID        uint64    `json:"id"`
				Name      string    `json:"name"`
				Body      string    `json:"body"`
				Published time.Time `json:"published"`
				Deleted   bool      `json:"deleted"`
				Removed   bool      `json:"removed"`
			} `json:"post"`
			Counts struct {
				Comments *int `json:"comments"`
			} `json:"counts"`
			Community struct {
				Name    string `json:"name"`
				ActorID string `json:"actor_id"`
			} `json:"community"`
		} `json:"posts"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return RankedFeed{}, err
	}
	if data.Posts == nil {
		return RankedFeed{}, errors.New("Lemmy did not return a post listing")
	}
	feed := RankedFeed{Title: "Lemmy Technology 日榜"}
	for _, entry := range data.Posts {
		p := entry.Post
		if entry.Community.Name != "technology" || entry.Community.ActorID != "https://lemmy.world/c/technology" ||
			p.ID == 0 || p.Deleted || p.Removed || !withinDay(p.Published, now) || strings.TrimSpace(p.Name) == "" ||
			entry.Counts.Comments == nil || *entry.Counts.Comments < 0 {
			continue
		}
		feed.Posts = append(feed.Posts, RankedPost{
			ID: strconv.FormatUint(p.ID, 10), Link: "https://lemmy.world/post/" + strconv.FormatUint(p.ID, 10), Title: p.Name, Excerpt: p.Body,
			CreatedAt: p.Published.UTC(), ReplyCount: *entry.Counts.Comments,
		})
	}
	return feed, nil
}
