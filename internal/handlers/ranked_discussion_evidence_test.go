package handlers

import (
	"testing"
	"time"

	"quick/internal/forumpublic"
)

func TestArcticRepliesStayInTheOriginalThreadAndWindow(t *testing.T) {
	now := time.Unix(1800000000, 0)
	topic, _ := forumpublic.ParseRedditLink("https://www.reddit.com/r/stocks/comments/mytopic/some_slug/")
	reply := archivedRedditComment{
		ID: "example1", LinkID: "t3_mytopic", Subreddit: "stocks", Author: "reader", Body: "An actual reply.",
		Permalink: "/r/stocks/comments/mytopic/some_slug/example1/", CreatedUTC: now.Add(-time.Hour).Unix(),
	}
	old := reply
	old.CreatedUTC = now.Add(-25 * time.Hour).Unix()
	foreign := reply
	foreign.Permalink = "/r/stocks/comments/another/some_slug/example1/"
	missing := reply
	missing.Permalink = ""
	sample := arcticReplySample(topic, []archivedRedditComment{old, foreign, missing, reply}, now)
	if len(sample) != 1 || sample[0].Link != "https://www.reddit.com/r/stocks/comments/mytopic/some_slug/example1/" || sample[0].Upvotes != nil {
		t.Fatalf("unexpected archive sample: %+v", sample)
	}
	if !sameDiscussion(topic.Link, sample[0].Link) {
		t.Fatal("existing analysis must accept the archived original permalink")
	}
}
