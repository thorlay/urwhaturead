package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"quick/internal/aisummary"
	"quick/internal/clustering"
	"quick/internal/feedextract"
	"quick/internal/forumpublic"
	"quick/internal/models"
	"quick/internal/newsletter"
	"quick/internal/textclean"

	"github.com/mmcdole/gofeed"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrSourceBusy     = errors.New("source fetch already in progress")
	ErrSourceDisabled = errors.New("source is disabled")
)

type Refresher interface {
	RefreshSource(ctx context.Context, sourceID uint64) error
}

type RSSWorkerOptions struct {
	NGAPassportUID     string
	NGAPassportCID     string
	TickSec            int
	FetchConcurrency   int
	RequestRetries     int
	RetryBaseSec       int
	BackoffMaxFactor   int
	UserAgent          string
	DebugHTTP          bool
	DebugHosts         []string
	BatchSummaryClient *aisummary.Client
}

type RSSWorker struct {
	ngaPassportUID     string
	ngaPassportCID     string
	ngaTopicEndpoint   string
	db                 *gorm.DB
	tick               time.Duration
	httpClient         *http.Client
	redditHTTPClient   *http.Client
	inflight           sync.Map
	fetchConcurrency   int
	requestRetries     int
	retryBaseDelay     time.Duration
	backoffMaxFactor   int
	userAgent          string
	debugHTTP          bool
	debugHosts         []string
	clusterQueue       chan uint64
	clusterQueued      sync.Map
	batchSummaryClient *aisummary.Client
}

const (
	clusterQueueSize    = 1024
	clusterBacklogBatch = 500
	clusterBacklogTick  = time.Minute
	clusterTaskTimeout  = 30 * time.Second
)

type fetchResult struct {
	HTTPStatus   int
	ETag         *string
	LastModified *string
	Body         []byte
	NotModified  bool
}

type fetchError struct {
	Message      string
	StatusCode   int
	ETag         *string
	LastModified *string
	Retryable    bool
}

func (e fetchError) Error() string {
	return e.Message
}

func NewRSSWorker(db *gorm.DB, options RSSWorkerOptions) *RSSWorker {
	if options.TickSec <= 0 {
		options.TickSec = 30
	}
	if options.FetchConcurrency <= 0 {
		options.FetchConcurrency = 6
	} else if options.FetchConcurrency > 32 {
		options.FetchConcurrency = 32
	}
	if options.RequestRetries < 0 {
		options.RequestRetries = 0
	}
	if options.RetryBaseSec <= 0 {
		options.RetryBaseSec = 2
	}
	if options.BackoffMaxFactor < 1 {
		options.BackoffMaxFactor = 16
	}
	if strings.TrimSpace(options.UserAgent) == "" {
		options.UserAgent = "quick-rss-worker/0.1"
	}

	return &RSSWorker{
		ngaPassportUID:     options.NGAPassportUID,
		ngaPassportCID:     options.NGAPassportCID,
		ngaTopicEndpoint:   "https://ngabbs.com/app_api.php?__lib=subject&__act=list",
		db:                 db,
		tick:               time.Duration(options.TickSec) * time.Second,
		fetchConcurrency:   options.FetchConcurrency,
		requestRetries:     options.RequestRetries,
		retryBaseDelay:     time.Duration(options.RetryBaseSec) * time.Second,
		backoffMaxFactor:   options.BackoffMaxFactor,
		userAgent:          strings.TrimSpace(options.UserAgent),
		debugHTTP:          options.DebugHTTP,
		debugHosts:         normalizeDebugHosts(options.DebugHosts),
		httpClient:         newHTTPClient(false),
		redditHTTPClient:   newHTTPClient(true),
		clusterQueue:       make(chan uint64, clusterQueueSize),
		batchSummaryClient: options.BatchSummaryClient,
	}
}

func newHTTPClient(disableHTTP2 bool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if disableHTTP2 {
		transport.ForceAttemptHTTP2 = false
		transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
		tlsConfig := transport.TLSClientConfig
		if tlsConfig != nil {
			tlsConfig = tlsConfig.Clone()
		} else {
			tlsConfig = &tls.Config{}
		}
		// Force ALPN to HTTP/1.1 so upstream cannot negotiate h2.
		tlsConfig.NextProtos = []string{"http/1.1"}
		transport.TLSClientConfig = tlsConfig
	}
	return &http.Client{
		Timeout:   12 * time.Second,
		Transport: transport,
	}
}

func (w *RSSWorker) clientForURL(rawURL string) *http.Client {
	if isRedditRSSURL(rawURL) && w.redditHTTPClient != nil {
		return w.redditHTTPClient
	}
	return w.httpClient
}

func (w *RSSWorker) Start(ctx context.Context) {
	log.Printf("rss worker started; tick=%s concurrency=%d", w.tick, w.fetchConcurrency)
	go w.runClusterQueue(ctx)
	go w.scanClusterBacklog(ctx)
	w.runOnce(ctx)

	ticker := time.NewTicker(w.tick)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Println("rss worker stopped")
			return
		case <-ticker.C:
			w.runOnce(ctx)
		}
	}
}

func (w *RSSWorker) enqueueArticleClustering(articleID uint64) bool {
	if articleID == 0 || w.clusterQueue == nil {
		return false
	}
	if _, loaded := w.clusterQueued.LoadOrStore(articleID, struct{}{}); loaded {
		return true
	}
	select {
	case w.clusterQueue <- articleID:
		return true
	default:
		w.clusterQueued.Delete(articleID)
		return false
	}
}

func (w *RSSWorker) runClusterQueue(ctx context.Context) {
	log.Printf("article relation worker started; queue=%d", cap(w.clusterQueue))
	for {
		select {
		case <-ctx.Done():
			log.Println("article relation worker stopped")
			return
		case articleID := <-w.clusterQueue:
			taskCtx, cancel := context.WithTimeout(ctx, clusterTaskTimeout)
			err := w.assignArticleCluster(taskCtx, articleID)
			cancel()
			w.clusterQueued.Delete(articleID)
			if err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("assign article relation failed article_id=%d: %v", articleID, err)
			}
		}
	}
}

func (w *RSSWorker) scanClusterBacklog(ctx context.Context) {
	w.enqueueClusterBacklog(ctx)
	ticker := time.NewTicker(clusterBacklogTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.enqueueClusterBacklog(ctx)
		}
	}
}

func (w *RSSWorker) enqueueClusterBacklog(ctx context.Context) {
	var articleIDs []uint64
	if err := w.db.WithContext(ctx).
		Model(&models.Article{}).
		Where("cluster_id IS NULL").
		Order("id ASC").
		Limit(clusterBacklogBatch).
		Pluck("id", &articleIDs).Error; err != nil {
		if !errors.Is(err, context.Canceled) {
			log.Printf("query article relation backlog failed: %v", err)
		}
		return
	}
	for _, articleID := range articleIDs {
		if !w.enqueueArticleClustering(articleID) && len(w.clusterQueue) >= cap(w.clusterQueue) {
			return
		}
	}
}

func (w *RSSWorker) assignArticleCluster(ctx context.Context, articleID uint64) error {
	return w.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var article models.Article
		if err := tx.Where("id = ?", articleID).Take(&article).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if article.ClusterID != nil && *article.ClusterID > 0 {
			return nil
		}
		return clustering.AssignArticleToCluster(tx, &article)
	})
}

func (w *RSSWorker) runOnce(ctx context.Context) {
	now := time.Now()

	var sources []models.Source
	if err := w.db.WithContext(ctx).
		Where("enabled = ?", true).
		Find(&sources).Error; err != nil {
		if ctx.Err() == nil {
			log.Printf("worker query sources failed: %v", err)
		}
		return
	}

	semaphore := make(chan struct{}, w.fetchConcurrency)
	var waitGroup sync.WaitGroup
	for _, source := range sources {
		if !w.isDue(source, now) {
			continue
		}
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-ctx.Done():
				return
			}
			if err := w.fetchSource(ctx, source); err != nil && !errors.Is(err, ErrSourceBusy) && !errors.Is(err, context.Canceled) {
				log.Printf("worker fetch source=%d failed: %v", source.ID, err)
			}
		}()
	}
	waitGroup.Wait()
}

func (w *RSSWorker) RefreshSource(ctx context.Context, sourceID uint64) error {
	var source models.Source
	if err := w.db.WithContext(ctx).First(&source, sourceID).Error; err != nil {
		return err
	}
	if !source.Enabled {
		return ErrSourceDisabled
	}

	return w.fetchSource(ctx, source)
}

func (w *RSSWorker) fetchSource(ctx context.Context, source models.Source) error {
	if _, loaded := w.inflight.LoadOrStore(source.ID, struct{}{}); loaded {
		return ErrSourceBusy
	}
	defer w.inflight.Delete(source.ID)

	startedAt := time.Now()
	fetchLog := &models.SourceFetchLog{
		SourceID:  source.ID,
		FetchedAt: startedAt,
		Status:    "failed",
		ItemCount: 0,
	}
	defer func() {
		if ctx.Err() != nil {
			return
		}
		duration := int(time.Since(startedAt).Milliseconds())
		fetchLog.DurationMS = &duration
		if err := w.db.WithContext(ctx).Create(fetchLog).Error; err != nil {
			log.Printf("create fetch log failed for source=%d: %v", source.ID, err)
		}
	}()

	result, err := w.fetchWithRetry(ctx, source)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		message := err.Error()
		fetchLog.ErrorMessage = &message

		var ferr fetchError
		if errors.As(err, &ferr) {
			if ferr.StatusCode > 0 {
				statusCode := ferr.StatusCode
				fetchLog.HTTPStatus = &statusCode
			}
			if markErr := w.markSourceFailure(ctx, source.ID, time.Now(), ferr.ETag, ferr.LastModified, message); markErr != nil && ctx.Err() == nil {
				log.Printf("mark source failure failed for source=%d: %v", source.ID, markErr)
			}
		} else {
			if markErr := w.markSourceFailure(ctx, source.ID, time.Now(), nil, nil, message); markErr != nil && ctx.Err() == nil {
				log.Printf("mark source failure failed for source=%d: %v", source.ID, markErr)
			}
		}
		return err
	}

	if result.HTTPStatus > 0 {
		statusCode := result.HTTPStatus
		fetchLog.HTTPStatus = &statusCode
	}

	if result.NotModified {
		fetchLog.Status = "not_modified"
		if err := w.markSourceSuccess(ctx, source.ID, time.Now(), result.ETag, result.LastModified); err != nil {
			message := fmt.Sprintf("update source state failed: %v", err)
			fetchLog.ErrorMessage = &message
			return err
		}
		return nil
	}

	inserted, err := w.saveFetchedFeed(ctx, source, result.Body, time.Now().UTC())
	if err != nil {
		message := fmt.Sprintf("save feed failed: %v", err)
		fetchLog.ErrorMessage = &message
		_ = w.markSourceFailure(ctx, source.ID, time.Now(), result.ETag, result.LastModified, message)
		return err
	}

	fetchLog.Status = "success"
	fetchLog.ItemCount = inserted
	if err := w.markSourceSuccess(ctx, source.ID, time.Now(), result.ETag, result.LastModified); err != nil {
		message := fmt.Sprintf("update source state failed: %v", err)
		fetchLog.ErrorMessage = &message
		return err
	}

	return nil
}

func (w *RSSWorker) saveFetchedFeed(ctx context.Context, source models.Source, body []byte, now time.Time) (int, error) {
	if newsletter.IsBatchArchive(source.RSSURL) {
		return w.saveBatchIssues(ctx, source, body)
	}
	if forumpublic.IsRankedFeed(source.RSSURL) {
		feed, err := forumpublic.ParseRankedFeed(source.RSSURL, body, now)
		if err != nil {
			return 0, err
		}
		return w.saveRankedDiscussions(ctx, source.ID, feed)
	}
	feed, err := gofeed.NewParser().Parse(bytes.NewReader(feedextract.SanitizeXML10(body)))
	if err != nil {
		return 0, fmt.Errorf("parse feed failed: %w", err)
	}
	if source.RSSURL == forumpublic.LobstersFeed || source.RSSURL == forumpublic.BogleheadsFeed {
		return w.savePublicDiscussions(ctx, source, feed, now)
	}
	return w.saveFeedItems(ctx, source, feed)
}

func (w *RSSWorker) saveFeedItems(ctx context.Context, source models.Source, feed *gofeed.Feed) (int, error) {
	inserted := 0
	w.enrichPaperFeed(ctx, source, feed)
	w.enrichPublicForumMetrics(ctx, feed)
	w.enrichNGAFeedDiscussions(ctx, source, feed)
	for _, item := range feed.Items {
		article, ok := mapFeedItemToArticle(source.ID, item)
		if !ok {
			continue
		}
		for _, tag := range source.Tags {
			if tag == "forum" {
				article.ReplyCount = feedextract.ForumReplyCount(item)
				break
			}
		}
		saved, saveErr := w.saveArticleIfNew(ctx, article)
		if saveErr != nil {
			return inserted, saveErr
		}
		if saved {
			inserted++
		}
	}

	return inserted, nil
}

func (w *RSSWorker) isDue(source models.Source, now time.Time) bool {
	if source.LastFetchedAt == nil {
		return true
	}
	effectiveInterval := effectivePollInterval(source.PollIntervalSec, source.ConsecutiveFailures, w.backoffMaxFactor)
	return !source.LastFetchedAt.Add(effectiveInterval).After(now)
}

func cleanHeader(value string) *string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func (w *RSSWorker) fetchWithRetry(ctx context.Context, source models.Source) (*fetchResult, error) {
	attempts := retryAttemptsForSource(w.requestRetries, source.RSSURL)
	var lastErr error

	for attempt := 1; attempt <= attempts; attempt++ {
		result, err := w.fetchOnce(ctx, source)
		if err == nil {
			return result, nil
		}
		lastErr = err

		var ferr fetchError
		if !errors.As(err, &ferr) || !ferr.Retryable || attempt == attempts {
			return nil, err
		}

		wait := w.retryBaseDelay * time.Duration(1<<(attempt-1))
		log.Printf(
			"worker source=%d attempt=%d/%d failed (%v), retry in %s",
			source.ID,
			attempt,
			attempts,
			err,
			wait,
		)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}

	return nil, lastErr
}

func (w *RSSWorker) fetchOnce(ctx context.Context, source models.Source) (*fetchResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source.RSSURL, nil)
	if err != nil {
		return nil, fetchError{
			Message:   fmt.Sprintf("build request failed: %v", err),
			Retryable: false,
		}
	}
	req.Header.Set("User-Agent", w.userAgent)
	rankedFeed := forumpublic.IsRankedFeed(source.RSSURL)
	batchArchive := newsletter.IsBatchArchive(source.RSSURL)
	if rankedFeed {
		req.Header.Set("Accept", "application/json")
	} else if batchArchive {
		req.Header.Set("Accept", "text/html")
	} else if isRedditRSSURL(source.RSSURL) {
		req.Header.Set("Accept", "application/atom+xml,application/rss+xml,text/xml;q=0.9,*/*;q=0.8")
	}

	// Discussion activity and paper upvotes can change while the feed XML stays unchanged.
	// The Batch may need to retry an issue even if the archive hasn't changed.
	useConditionalFeedRequest := source.RSSURL != forumpublic.LobstersFeed && !batchArchive &&
		!isNGABoardFeed(source.RSSURL) && !strings.Contains(source.RSSURL, "/huggingface/daily-papers")
	if useConditionalFeedRequest && source.ETag != nil && strings.TrimSpace(*source.ETag) != "" {
		req.Header.Set("If-None-Match", *source.ETag)
	}
	if useConditionalFeedRequest && source.LastModified != nil && strings.TrimSpace(*source.LastModified) != "" {
		req.Header.Set("If-Modified-Since", *source.LastModified)
	}
	if w.shouldDebugURL(source.RSSURL) {
		log.Printf(
			"worker debug request source=%d url=%s ua=%q accept=%q referer=%q if_none_match=%q if_modified_since=%q",
			source.ID,
			source.RSSURL,
			req.Header.Get("User-Agent"),
			req.Header.Get("Accept"),
			req.Header.Get("Referer"),
			req.Header.Get("If-None-Match"),
			req.Header.Get("If-Modified-Since"),
		)
	}

	resp, err := w.clientForURL(source.RSSURL).Do(req)
	w.logRedditHTTPResult("worker.fetchOnce", source.RSSURL, resp, err)
	if err != nil {
		return nil, fetchError{
			Message:   fmt.Sprintf("request failed: %v", err),
			Retryable: true,
		}
	}
	defer resp.Body.Close()

	etag := cleanHeader(resp.Header.Get("ETag"))
	lastModified := cleanHeader(resp.Header.Get("Last-Modified"))
	if w.shouldDebugURL(source.RSSURL) {
		log.Printf(
			"worker debug response source=%d url=%s status=%d retry_after=%q ratelimit_used=%q ratelimit_remaining=%q cache_control=%q content_type=%q etag=%q last_modified=%q",
			source.ID,
			source.RSSURL,
			resp.StatusCode,
			resp.Header.Get("Retry-After"),
			resp.Header.Get("X-Ratelimit-Used"),
			resp.Header.Get("X-Ratelimit-Remaining"),
			resp.Header.Get("Cache-Control"),
			resp.Header.Get("Content-Type"),
			resp.Header.Get("ETag"),
			resp.Header.Get("Last-Modified"),
		)
	}

	if resp.StatusCode == http.StatusNotModified {
		return &fetchResult{
			HTTPStatus:   resp.StatusCode,
			ETag:         etag,
			LastModified: lastModified,
			NotModified:  true,
		}, nil
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, fetchError{
			Message:      fmt.Sprintf("unexpected status code: %d", resp.StatusCode),
			StatusCode:   resp.StatusCode,
			ETag:         etag,
			LastModified: lastModified,
			Retryable:    resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError,
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fetchError{
			Message:      fmt.Sprintf("read response failed: %v", err),
			StatusCode:   resp.StatusCode,
			ETag:         etag,
			LastModified: lastModified,
			Retryable:    true,
		}
	}
	if ok, reason := validateFeedResponse(resp.Header.Get("Content-Type"), body); !rankedFeed && !batchArchive && !ok {
		if w.shouldDebugURL(source.RSSURL) {
			log.Printf(
				"worker debug non-feed response source=%d url=%s status=%d reason=%q body_snippet=%q",
				source.ID,
				source.RSSURL,
				resp.StatusCode,
				reason,
				bodySnippet(body, 2000),
			)
		}
		return nil, fetchError{
			Message:      "blocked or non-feed response: " + reason,
			StatusCode:   resp.StatusCode,
			ETag:         etag,
			LastModified: lastModified,
			Retryable:    false,
		}
	}

	return &fetchResult{
		HTTPStatus:   resp.StatusCode,
		ETag:         etag,
		LastModified: lastModified,
		Body:         body,
	}, nil
}

func (w *RSSWorker) fetchRedditFallbackOnce(ctx context.Context, fallbackURL string, source models.Source) (*fetchResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fallbackURL, nil)
	if err != nil {
		return nil, fetchError{Message: fmt.Sprintf("build fallback request failed: %v", err), Retryable: false}
	}
	req.Header.Set("User-Agent", w.userAgent)
	req.Header.Set("Accept", "application/atom+xml,application/rss+xml,text/xml;q=0.9,*/*;q=0.8")
	if source.ETag != nil && strings.TrimSpace(*source.ETag) != "" {
		req.Header.Set("If-None-Match", *source.ETag)
	}
	if source.LastModified != nil && strings.TrimSpace(*source.LastModified) != "" {
		req.Header.Set("If-Modified-Since", *source.LastModified)
	}
	if w.shouldDebugURL(fallbackURL) {
		log.Printf(
			"worker debug fallback request url=%s ua=%q accept=%q referer=%q if_none_match=%q if_modified_since=%q",
			fallbackURL,
			req.Header.Get("User-Agent"),
			req.Header.Get("Accept"),
			req.Header.Get("Referer"),
			req.Header.Get("If-None-Match"),
			req.Header.Get("If-Modified-Since"),
		)
	}

	resp, err := w.clientForURL(fallbackURL).Do(req)
	w.logRedditHTTPResult("worker.fetchFallback", fallbackURL, resp, err)
	if err != nil {
		return nil, fetchError{Message: fmt.Sprintf("fallback request failed: %v", err), Retryable: false}
	}
	defer resp.Body.Close()
	if w.shouldDebugURL(fallbackURL) {
		log.Printf(
			"worker debug fallback response url=%s status=%d retry_after=%q ratelimit_used=%q ratelimit_remaining=%q cache_control=%q content_type=%q etag=%q last_modified=%q",
			fallbackURL,
			resp.StatusCode,
			resp.Header.Get("Retry-After"),
			resp.Header.Get("X-Ratelimit-Used"),
			resp.Header.Get("X-Ratelimit-Remaining"),
			resp.Header.Get("Cache-Control"),
			resp.Header.Get("Content-Type"),
			resp.Header.Get("ETag"),
			resp.Header.Get("Last-Modified"),
		)
	}

	if resp.StatusCode >= http.StatusBadRequest {
		return nil, fetchError{
			Message:    fmt.Sprintf("fallback unexpected status code: %d", resp.StatusCode),
			StatusCode: resp.StatusCode,
			Retryable:  false,
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fetchError{
			Message:    fmt.Sprintf("fallback read response failed: %v", err),
			StatusCode: resp.StatusCode,
			Retryable:  false,
		}
	}

	return &fetchResult{
		HTTPStatus:   resp.StatusCode,
		ETag:         cleanHeader(resp.Header.Get("ETag")),
		LastModified: cleanHeader(resp.Header.Get("Last-Modified")),
		Body:         body,
	}, nil
}

func effectivePollInterval(pollIntervalSec int, consecutiveFailures int, maxBackoffFactor int) time.Duration {
	if pollIntervalSec <= 0 {
		pollIntervalSec = 900
	}

	factor := effectiveBackoffFactor(consecutiveFailures, maxBackoffFactor)
	return time.Duration(pollIntervalSec*factor) * time.Second
}

func effectiveBackoffFactor(consecutiveFailures int, maxFactor int) int {
	if consecutiveFailures <= 0 || maxFactor <= 1 {
		return 1
	}

	factor := 1
	for i := 0; i < consecutiveFailures; i++ {
		if factor >= maxFactor {
			return maxFactor
		}
		factor *= 2
		if factor > maxFactor {
			return maxFactor
		}
	}
	return factor
}

func retryAttemptsForSource(defaultRetries int, rssURL string) int {
	attempts := defaultRetries + 1
	if attempts < 1 {
		attempts = 1
	}
	// Reddit applies aggressive bot/rate limiting; avoid burst retries that often amplify 429s.
	if isRedditRSSURL(rssURL) {
		return 1
	}
	return attempts
}

func normalizeDebugHosts(rawHosts []string) []string {
	if len(rawHosts) == 0 {
		return nil
	}
	out := make([]string, 0, len(rawHosts))
	seen := make(map[string]struct{}, len(rawHosts))
	for _, raw := range rawHosts {
		host := strings.TrimSpace(strings.ToLower(raw))
		if host == "" {
			continue
		}
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		out = append(out, host)
	}
	return out
}

func (w *RSSWorker) shouldDebugURL(rawURL string) bool {
	if !w.debugHTTP {
		return false
	}
	if len(w.debugHosts) == 0 {
		return true
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.TrimSpace(strings.ToLower(parsed.Hostname()))
	if host == "" {
		return false
	}
	for _, rule := range w.debugHosts {
		if host == rule || strings.HasSuffix(host, "."+rule) {
			return true
		}
	}
	return false
}

func (w *RSSWorker) logRedditHTTPResult(scope string, rawURL string, resp *http.Response, err error) {
	if !isRedditRSSURL(rawURL) {
		return
	}
	if err != nil {
		log.Printf("%s reddit request failed url=%s err=%v", scope, rawURL, err)
		return
	}
	if resp == nil {
		log.Printf("%s reddit response is nil url=%s", scope, rawURL)
		return
	}
	alpn := ""
	if resp.TLS != nil {
		alpn = strings.TrimSpace(resp.TLS.NegotiatedProtocol)
	}
	finalURL := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	log.Printf(
		"%s reddit response url=%s final_url=%s status=%d proto=%s alpn=%q",
		scope,
		rawURL,
		finalURL,
		resp.StatusCode,
		resp.Proto,
		alpn,
	)
}

func isRedditRSSURL(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.TrimSpace(strings.ToLower(parsed.Hostname()))
	switch host {
	case "www.reddit.com", "reddit.com", "old.reddit.com":
		return true
	default:
		return false
	}
}

func validateFeedResponse(contentType string, body []byte) (bool, string) {
	if looksLikeFeedBody(body) {
		return true, ""
	}

	if isLikelyFeedContentType(contentType) {
		return false, "content-type looks like feed but body is not rss/atom/xml"
	}
	if looksLikeHTMLBody(body) {
		return false, "html response (likely blocked/challenge page)"
	}

	ct := strings.TrimSpace(contentType)
	if ct == "" {
		return false, "missing content-type and body is not rss/atom/xml"
	}
	return false, "unexpected content-type " + ct
}

func isLikelyFeedContentType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if ct == "" {
		return false
	}
	if idx := strings.Index(ct, ";"); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}

	switch ct {
	case "application/rss+xml", "application/atom+xml", "application/xml", "text/xml", "application/rdf+xml":
		return true
	default:
		return false
	}
}

func looksLikeFeedBody(body []byte) bool {
	head := normalizedPrefix(body, 256)
	return strings.HasPrefix(head, "<?xml") ||
		strings.HasPrefix(head, "<rss") ||
		strings.HasPrefix(head, "<feed") ||
		strings.HasPrefix(head, "<rdf:rdf")
}

func looksLikeHTMLBody(body []byte) bool {
	head := normalizedPrefix(body, 256)
	return strings.HasPrefix(head, "<!doctype html") || strings.HasPrefix(head, "<html")
}

func normalizedPrefix(body []byte, max int) string {
	if max <= 0 {
		max = 256
	}
	if len(body) > max {
		body = body[:max]
	}
	text := strings.TrimSpace(string(body))
	text = strings.TrimLeftFunc(text, unicode.IsSpace)
	text = strings.TrimPrefix(text, "\ufeff")
	return strings.ToLower(text)
}

func bodySnippet(body []byte, max int) string {
	if max <= 0 {
		max = 2000
	}
	text := string(body)
	if len(text) > max {
		text = text[:max]
	}
	text = strings.ReplaceAll(text, "\n", " ")
	text = strings.ReplaceAll(text, "\r", " ")
	text = strings.TrimSpace(text)
	return text
}

func redditFallbackURL(rawURL string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", false
	}
	host := strings.TrimSpace(strings.ToLower(parsed.Hostname()))
	switch host {
	case "www.reddit.com", "reddit.com":
		parsed.Host = strings.Replace(parsed.Host, parsed.Hostname(), "old.reddit.com", 1)
		return parsed.String(), true
	default:
		return "", false
	}
}

func mapFeedItemToArticle(sourceID uint64, item *gofeed.Item) (models.Article, bool) {
	link := strings.TrimSpace(item.Link)
	if link == "" {
		return models.Article{}, false
	}

	title := textclean.NormalizeInline(item.Title)
	if title == "" {
		title = link
	}

	summary := textclean.NormalizeFromHTML(item.Description)
	if summary == "" {
		summary = textclean.NormalizeFromHTML(item.Content)
	}
	content := textclean.NormalizeFromHTMLBlock(item.Content)
	if content == "" && (feedextract.IsForumThread(link) || isPaperLink(link)) {
		// RSSHub often places the complete discussion in description instead of content:encoded.
		content = textclean.NormalizeFromHTMLBlock(item.Description)
	}
	author := ""
	if item.Author != nil {
		author = textclean.NormalizeInline(item.Author.Name)
	}

	var publishedAt *time.Time
	if item.PublishedParsed != nil {
		value := item.PublishedParsed.UTC()
		publishedAt = &value
	} else if item.UpdatedParsed != nil {
		value := item.UpdatedParsed.UTC()
		publishedAt = &value
	}

	var rawGUID *string
	if guid := strings.TrimSpace(item.GUID); guid != "" {
		rawGUID = &guid
	}

	var imageURL *string
	if value := feedextract.ImageFromFeedItem(item); value != "" {
		imageURL = &value
	}

	payload, _ := json.Marshal(item)
	hashParts := []string{
		strings.ToLower(title),
		strings.ToLower(summary),
		strings.ToLower(link),
		formatTime(publishedAt),
	}
	if feedextract.IsForumThread(link) || isPaperLink(link) {
		hashParts = append(hashParts, content)
	}
	hashInput := strings.Join(hashParts, "|")
	hashBytes := sha256.Sum256([]byte(hashInput))

	article := models.Article{
		SourceID:        sourceID,
		RawGUID:         rawGUID,
		Link:            link,
		CanonicalLink:   clustering.CanonicalizeLink(link),
		Title:           title,
		NormalizedTitle: clustering.NormalizeTitle(title),
		ContentHash:     hex.EncodeToString(hashBytes[:]),
		Raw:             datatypes.JSON(payload),
		Tags:            models.StringArray(normalizeTags(item.Categories)),
	}
	if summary != "" {
		article.Summary = &summary
	}
	if content != "" {
		article.Content = &content
	}
	if author != "" {
		article.Author = &author
	}
	if publishedAt != nil {
		article.PublishedAt = publishedAt
	}
	if imageURL != nil {
		article.ImageURL = imageURL
	}
	if feedextract.IsForumThread(item.Link) || feedextract.IsForumThread(item.GUID) {
		article.ReplyCount = feedextract.ForumReplyCount(item)
	} else {
		article.ReplyCount = feedextract.ReplyCountFromFeedItem(item)
	}

	return article, true
}

func formatTime(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func normalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}

	result := make([]string, 0, len(tags))
	for _, tag := range tags {
		value := strings.TrimSpace(tag)
		if value != "" {
			result = append(result, value)
		}
	}
	if len(result) == 0 {
		return nil
	}

	return result
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func (w *RSSWorker) saveArticleIfNew(ctx context.Context, article models.Article) (bool, error) {
	tx := w.db.WithContext(ctx)
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&article)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 0 {
		if err := w.updateExistingArticleReplyCount(ctx, article); err != nil {
			return false, err
		}
		return false, nil
	}
	if !w.enqueueArticleClustering(article.ID) {
		log.Printf("article relation queue deferred article_id=%d", article.ID)
	}

	return true, nil
}

func (w *RSSWorker) updateExistingArticleReplyCount(ctx context.Context, article models.Article) error {
	updates := existingArticleDiscussionUpdates(article)
	if len(updates) == 0 {
		return nil
	}
	query := w.db.WithContext(ctx).
		Model(&models.Article{}).
		Where("source_id = ?", article.SourceID)
	if article.RawGUID != nil {
		query = query.Where("raw_guid = ? OR link = ? OR content_hash = ?", *article.RawGUID, article.Link, article.ContentHash)
	} else {
		query = query.Where("link = ? OR content_hash = ?", article.Link, article.ContentHash)
	}
	return query.Updates(updates).Error
}

func (w *RSSWorker) markSourceSuccess(
	ctx context.Context,
	sourceID uint64,
	fetchedAt time.Time,
	etag *string,
	lastModified *string,
) error {
	updates := map[string]any{
		"last_fetched_at":      fetchedAt,
		"consecutive_failures": 0,
		"last_error_at":        nil,
		"last_error_message":   nil,
	}
	if etag != nil {
		updates["etag"] = *etag
	}
	if lastModified != nil {
		updates["last_modified"] = *lastModified
	}

	return w.db.WithContext(ctx).
		Model(&models.Source{}).
		Where("id = ?", sourceID).
		Updates(updates).Error
}

func (w *RSSWorker) markSourceFailure(
	ctx context.Context,
	sourceID uint64,
	fetchedAt time.Time,
	etag *string,
	lastModified *string,
	errorMessage string,
) error {
	updates := map[string]any{
		"last_fetched_at":      fetchedAt,
		"last_error_at":        fetchedAt,
		"last_error_message":   errorMessage,
		"consecutive_failures": gorm.Expr("consecutive_failures + 1"),
	}
	if etag != nil {
		updates["etag"] = *etag
	}
	if lastModified != nil {
		updates["last_modified"] = *lastModified
	}

	return w.db.WithContext(ctx).
		Model(&models.Source{}).
		Where("id = ?", sourceID).
		Updates(updates).Error
}

// A repeated forum GUID can contain new replies even when its reply count is absent.
func existingArticleDiscussionUpdates(article models.Article) map[string]any {
	updates := map[string]any{}
	if article.ReplyCount != nil {
		updates["reply_count"] = *article.ReplyCount
	}
	if _, nga := feedextract.NGAThreadID(article.Link); nga && (article.Content == nil || !strings.Contains(*article.Content, "\n楼层作者：")) {
		// A transient reply-fetch failure must not replace a previously enriched thread with only its main post.
		return updates
	}
	if (feedextract.IsForumThread(article.Link) || isPaperLink(article.Link)) && article.Content != nil && strings.TrimSpace(*article.Content) != "" {
		updates["content"] = *article.Content
		updates["summary"] = article.Summary
		updates["raw"] = article.Raw
		updates["content_hash"] = article.ContentHash
	}
	return updates
}

func isPaperLink(link string) bool { _, ok := feedextract.ArxivID(link); return ok }
