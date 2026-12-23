// Package ranking owns the single-admin, frozen first-week ranking experiment.
package ranking

import (
	_ "embed"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"quick/internal/textclean"
)

//go:embed sample.sql
var sampleSQL string

const zone = "America/Los_Angeles"
const version = "blind-week-v1"

type Experiment struct {
	ID                          int64
	Version, Timezone           string
	StartsAt, EndsAt, CreatedAt time.Time
}
type Candidate struct {
	ID, ExperimentID, ArticleID                        int64
	EventKey, Day, Title, Link, Source, Topic, Excerpt string
	ReceivedAt                                         time.Time
	SourceCount, Replies, Position                     int
}
type Score struct {
	CandidateID int64
	Strategy    string
	Rank        int
}
type sample struct {
	Candidate
	Recent, Popular int
}
type label struct {
	Score         *int
	Known, Follow bool
}
type card struct {
	ID                                int64
	Day, Title, Link, Source, Excerpt string
	Score                             *int
	Known, Follow                     bool
}
type exportRow struct {
	Candidate
	Recent, Popular int
	Score           *int
	Known, Follow   bool
	UpdatedAt       *time.Time
}

func window(now time.Time) (Experiment, error) {
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return Experiment{}, err
	}
	y, m, d := now.In(loc).Date()
	end := time.Date(y, m, d, 0, 0, 0, 0, loc)
	return Experiment{Version: version, Timezone: zone, StartsAt: end.AddDate(0, 0, -7), EndsAt: end}, nil
}

var empty = errors.New("no eligible articles")

// A refresh, another device or a later calendar day must never replace the user's queue.
func start(db *gorm.DB) (Experiment, error) {
	var exp Experiment
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(71918431)").Error; err != nil {
			return err
		}
		result := tx.Table("ranking_experiments").Where("version=?", version).Take(&exp)
		if !errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return result.Error
		}
		var err error
		exp, err = window(time.Now())
		if err != nil {
			return err
		}
		if err = tx.Table("ranking_experiments").Create(&exp).Error; err != nil {
			return err
		}
		var rows []sample
		if err = tx.Raw(sampleSQL, exp.StartsAt, exp.EndsAt, zone, exp.EndsAt.Format("2006-01-02")).Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return empty
		}
		candidates := make([]Candidate, len(rows))
		for i, row := range rows {
			c := row.Candidate
			c.ExperimentID = exp.ID
			// The bounded byte preview may end inside a multibyte character.
			c.Title = strings.ToValidUTF8(c.Title, "�")
			c.Link = strings.ToValidUTF8(c.Link, "")
			excerpt := []rune(strings.Join(strings.Fields(textclean.NormalizeFromHTMLBlock(strings.ToValidUTF8(c.Excerpt, "�"))), " "))
			if len(excerpt) > 650 {
				excerpt = append(excerpt[:650], '…')
			}
			c.Excerpt = string(excerpt)
			candidates[i] = c
		}
		if err = tx.Table("ranking_candidates").Create(&candidates).Error; err != nil {
			return err
		}
		scores := make([]Score, 0, len(rows)*2)
		for i, row := range rows {
			id := candidates[i].ID
			scores = append(scores, Score{id, "recent", row.Recent}, Score{id, "popular", row.Popular})
		}
		return tx.Table("ranking_scores").Create(&scores).Error
	})
	return exp, err
}

func fail(c *gin.Context, err error) {
	_ = c.Error(err)
	c.JSON(500, gin.H{"error": "实验数据处理失败，请重试"})
}
func Register(g *gin.RouterGroup, db *gorm.DB) {
	g.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		if c.Request.Method != "GET" && c.ContentType() != "application/json" {
			c.AbortWithStatus(415)
		}
	})
	g.POST("/start", func(c *gin.Context) {
		conn := db.WithContext(c.Request.Context())
		exp, err := start(conn)
		if errors.Is(err, empty) {
			c.JSON(422, gin.H{"error": "过去七天没有符合条件的文章"})
			return
		}
		if err != nil {
			fail(c, err)
			return
		}
		var cards []card
		err = conn.Raw(`SELECT c.id,c.day,c.title,c.link,c.source,c.excerpt,f.score,f.known,f.follow
 FROM ranking_candidates c LEFT JOIN ranking_feedback f ON f.candidate_id=c.id
 WHERE experiment_id=? ORDER BY day DESC,position`, exp.ID).Scan(&cards).Error
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"cards": cards})
	})
	g.PUT("/feedback/:id", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		var l label
		if err != nil || id <= 0 || c.ShouldBindJSON(&l) != nil || l.Score == nil || *l.Score < -1 || *l.Score > 3 {
			c.JSON(400, gin.H{"error": "请选择 -1 到 3 的整数分数"})
			return
		}
		result := db.WithContext(c.Request.Context()).Exec(`INSERT INTO ranking_feedback(candidate_id,score,known,follow)
 SELECT id,?,?,? FROM ranking_candidates WHERE id=?
 ON CONFLICT(candidate_id) DO UPDATE SET score=excluded.score,known=excluded.known,follow=excluded.follow,updated_at=now()`, *l.Score, l.Known, l.Follow, id)
		if result.Error != nil {
			fail(c, result.Error)
			return
		}
		if result.RowsAffected == 0 {
			c.Status(404)
			return
		}
		c.Status(http.StatusNoContent)
	})
	g.GET("/export", func(c *gin.Context) {
		var rows []exportRow
		err := db.WithContext(c.Request.Context()).Raw(`SELECT c.*,r.rank recent,p.rank popular,f.score,f.known,f.follow,f.updated_at
 FROM ranking_candidates c JOIN ranking_experiments e ON e.id=c.experiment_id
 JOIN ranking_scores r ON r.candidate_id=c.id AND r.strategy='recent'
 JOIN ranking_scores p ON p.candidate_id=c.id AND p.strategy='popular'
 LEFT JOIN ranking_feedback f ON f.candidate_id=c.id
 WHERE e.version=? ORDER BY c.day DESC,c.position`, version).Scan(&rows).Error
		if err != nil {
			fail(c, err)
			return
		}
		c.Header("Content-Disposition", "attachment; filename=ranking-lab.json")
		c.JSON(200, gin.H{"version": version, "timezone": zone, "rows": rows})
	})
}
