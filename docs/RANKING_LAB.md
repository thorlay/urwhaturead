# Ranking Lab

Open /ranking-lab with the existing admin account. All administrators share one
queue. Routes are disabled when admin authentication is off. No model calls or
reader-state updates are made by the lab.

The first POST to /api/v1/ranking/start freezes blind-week-v1 for the seven
complete America/Los_Angeles dates preceding creation. Later starts resume the
same set, even after midnight. The unit is the latest received representative
of an event within the week, grouped by cluster ID with a canonical-link,
normalized-title or article-ID fallback. Hidden, disabled and tracked thread
sources are excluded.

Within each day, recent ranks by ingestion time. Popular ranks by distinct
source count, then maximum replies, then ingestion time. Both use article ID
as a final tie breaker. Both top tens are included. The rest of the 40 slots
are filled in seeded random rounds across primary source tags. Presentation
order uses a separate shuffle. This retrospective sample uses metadata as
observed at creation, including replies. It does not simulate live ranking.

Use - for noise, 0 for ignore, 1 for interesting, 2 for worth reading, 3 for
must know. Known and Follow are annotations saved with the score. They do
not start tracking. Skip leaves a card unscored. A saved score may be edited.

Export JSON includes unscored cards (Score null), both full-pool ranks and
snapshot text. For daily precision@10 count scores >=2 among fully labeled
top-ten rows for each strategy. Never treat missing labels as zero. Recall
over the entire feed cannot be inferred from this sample alone.

The optional PostgreSQL integration test uses the configured database and a
transactional test schema rolled back after the run. Run with
QUICK_RANKING_TEST=1 go test -count=1 ./internal/ranking.
