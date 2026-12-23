package ranking

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"quick/internal/config"
	"quick/internal/database"
)

func TestCalendarWeek(t *testing.T) {
	exp, err := window(time.Date(2026, 3, 10, 8, 0, 0, 0, time.UTC))
	if err != nil || exp.EndsAt.Sub(exp.StartsAt) != 167*time.Hour || exp.EndsAt.Hour() != 0 {
		t.Fatal(exp, err)
	}
}

// Opt-in PostgreSQL test. All tables and samples live in a rollback-only schema.
func TestBlindWeek(t *testing.T) {
	if os.Getenv("QUICK_RANKING_TEST") != "1" {
		t.Skip("requires postgres")
	}
	db, err := database.New(config.Load())
	if err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	defer tx.Rollback()
	ddl, err := os.ReadFile("../database/ranking.sql")
	if err != nil {
		t.Fatal(err)
	}
	exp, _ := window(time.Now())
	for _, sql := range []string{
		"CREATE SCHEMA quick_ranking_fixture; SET LOCAL search_path TO quick_ranking_fixture",
		string(ddl),
		`CREATE TABLE sources AS SELECT 1 id,'A' AS name,'feed' AS kind,ARRAY['tech'] AS tags,true AS enabled,false AS hidden_in_sidebar UNION ALL SELECT 2,'B','feed',ARRAY['news'],true,false;
 CREATE TABLE articles AS SELECT n id,1+n%2 source_id,least(n,59) cluster_id,'' canonical_link,'' normalized_title, 'title'||n AS title,'https://example.org' link,'example' AS summary,'' AS content,61-n reply_count FROM generate_series(1,60) n;
 ALTER TABLE articles ADD COLUMN created_at timestamptz`,
	} {
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Exec("UPDATE articles SET created_at=?::timestamptz+id*interval '1 minute'", exp.StartsAt).Error; err != nil {
		t.Fatal(err)
	}
	engine := gin.New()
	Register(engine.Group(""), tx)
	call := func(method, path, body string, status int) string {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		engine.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatal(path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	first := call("POST", "/start", "{}", 200)
	if strings.Contains(first, "Recent") || strings.Contains(first, "Replies") || first != call("POST", "/start", "{}", 200) {
		t.Fatal("not blind or unstable")
	}
	var data struct{ Rows []exportRow }
	if err := json.Unmarshal([]byte(call("GET", "/export", "", 200)), &data); err != nil || len(data.Rows) != 40 {
		t.Fatal(err, len(data.Rows))
	}
	var recent, popular int
	for _, r := range data.Rows {
		if r.Recent <= 10 {
			recent++
		}
		if r.Popular <= 10 {
			popular++
		}
		if r.ArticleID == 59 || r.ArticleID == 60 && r.SourceCount != 2 {
			t.Fatal(r)
		}
	}
	if recent != 10 || popular != 10 {
		t.Fatal(recent, popular)
	}
	path := fmt.Sprintf("/feedback/%d", data.Rows[0].ID)
	call("PUT", path, "{}", 400)
	call("PUT", path, `{"Score":4}`, 400)
	call("PUT", path, `{"Score":-1}`, 204)
	call("PUT", path, `{"Score":0,"Follow":true}`, 204)
	if !strings.Contains(call("POST", "/start", "{}", 200), `"Score":0,"Known":false,"Follow":true`) {
		t.Fatal("lost edit")
	}
}
