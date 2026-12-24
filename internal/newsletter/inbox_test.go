package newsletter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"quick/internal/aisummary"
	"quick/internal/models"
)

func TestNewsletterDeliveryQueuesOnceAndDropsPayload(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_DSN")
	if dsn == "" {
		t.Skip("TEST_DATABASE_DSN required")
	}
	root, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	rootSQL, _ := root.DB()
	defer rootSQL.Close()
	schema := fmt.Sprintf("newsletter_test_%d", time.Now().UnixNano())
	if err := root.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	defer root.Exec("DROP SCHEMA " + schema + " CASCADE")
	db, err := gorm.Open(postgres.Open(dsn+" search_path="+schema), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sql, _ := db.DB()
	defer sql.Close()
	if err := db.AutoMigrate(&models.NewsletterIssue{}); err != nil {
		t.Fatal(err)
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		if strings.Contains(string(body), "opaque-secret") || strings.Contains(string(body), "reader@example.org") {
			t.Error("private link or recipient leaked to the model")
		}
		result := `{"items":[{"story":1,"title":"新款发布","what":"厂商发布了更新","why":"本地运行成本降低","views":""}]}`
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": result}, "finish_reason": "stop"}}})
	}))
	defer provider.Close()
	client := aisummary.NewClient(aisummary.Options{BaseURL: provider.URL + "/v1/chat/completions", APIKey: "test", Model: "test"})
	token := strings.Repeat("x", 40)
	address := "private-address@example.org"
	inbox := NewInbox(db, client, address, token)
	engine := gin.New()
	engine.POST("/incoming", inbox.Receive)
	mail := "To: reader@example.org\r\nSubject: Fwd: Example Newsletter\r\n\r\nThe manufacturer launched a new open model for small devices. It lowers the cost.\r\nhttps://news.example.org/public/story?secret=opaque-secret\r\n"
	deliver := func(key string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/incoming", strings.NewReader(mail))
		request.Header.Set("Authorization", "Bearer "+key)
		request.Header.Set("Content-Type", "message/rfc822")
		request.Header.Set("X-Quick-Mail-To", address)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		return response
	}
	if response := deliver("wrong"); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated delivery returned %d", response.Code)
	}
	for _, duplicate := range []bool{false, true} {
		response := deliver(token)
		if response.Code != http.StatusAccepted || !strings.Contains(response.Body.String(), fmt.Sprintf(`"duplicate":%t`, duplicate)) {
			t.Fatalf("unexpected delivery %d %s", response.Code, response.Body)
		}
	}
	if err := inbox.processNext(context.Background()); err != nil {
		t.Fatal(err)
	}
	var rows []models.NewsletterIssue
	if err := db.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != "ready" || len(rows[0].Payload) != 0 || !strings.Contains(string(rows[0].Briefing), "https://news.example.org/public/story") || strings.Contains(string(rows[0].Briefing), "opaque-secret") {
		t.Fatalf("unexpected newsletter result: %#v", rows)
	}
}
