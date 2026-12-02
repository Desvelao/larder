CREATE TABLE assets (id serial PRIMARY KEY, path text NOT NULL, taken_at timestamptz NOT NULL);
INSERT INTO assets (path, taken_at)
SELECT format('upload/library/2026/IMG_%s.jpg', g), timestamptz '2026-01-01' + g * interval '1 hour'
FROM generate_series(1, 500) g;
