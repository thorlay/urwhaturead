CREATE TABLE IF NOT EXISTS ranking_experiments (
 id bigserial PRIMARY KEY, version text NOT NULL, starts_at timestamptz NOT NULL,
 ends_at timestamptz NOT NULL, timezone text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(version, ends_at)
);
CREATE TABLE IF NOT EXISTS ranking_candidates (
 id bigserial PRIMARY KEY, experiment_id bigint NOT NULL REFERENCES ranking_experiments,
 day text NOT NULL, article_id bigint NOT NULL, event_key text NOT NULL, title text NOT NULL,
 source text NOT NULL, topic text NOT NULL, link text NOT NULL, excerpt text NOT NULL,
 received_at timestamptz NOT NULL, source_count int NOT NULL, replies int NOT NULL,
 position int NOT NULL, UNIQUE(experiment_id,event_key), UNIQUE(experiment_id,day,position)
);
CREATE TABLE IF NOT EXISTS ranking_scores (
 candidate_id bigint REFERENCES ranking_candidates, strategy text NOT NULL,
 rank int NOT NULL CHECK(rank>0), PRIMARY KEY(candidate_id,strategy)
);
CREATE TABLE IF NOT EXISTS ranking_feedback (
 candidate_id bigint PRIMARY KEY REFERENCES ranking_candidates, score smallint NOT NULL CHECK(score BETWEEN -1 AND 3),
 known boolean NOT NULL, follow boolean NOT NULL, updated_at timestamptz NOT NULL DEFAULT now()
);
