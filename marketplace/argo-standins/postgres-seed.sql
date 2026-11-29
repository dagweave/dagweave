CREATE DATABASE app_target;

CREATE TABLE orders (id serial PRIMARY KEY, status text NOT NULL, created_at timestamptz NOT NULL DEFAULT now());
INSERT INTO orders (status) VALUES ('new'), ('paid'), ('shipped');

-- Five rows past a 90 day retention and two inside it.
CREATE TABLE audit_log (id serial PRIMARY KEY, event text NOT NULL, created_at timestamptz NOT NULL);
INSERT INTO audit_log (event, created_at)
SELECT 'old-' || n, now() - interval '200 days' FROM generate_series(1, 5) n;
INSERT INTO audit_log (event, created_at)
SELECT 'recent-' || n, now() - interval '1 day' FROM generate_series(1, 2) n;

CREATE TABLE backfill_users (id int PRIMARY KEY, flagged boolean NOT NULL DEFAULT false);
INSERT INTO backfill_users (id) SELECT n FROM generate_series(1, 9) n;

CREATE TABLE copy_items (id int PRIMARY KEY, name text NOT NULL);
INSERT INTO copy_items VALUES (1, 'one'), (2, 'two'), (3, 'three');

CREATE TABLE staging (id int, value int);

CREATE TABLE csv_orders (id int PRIMARY KEY, status text NOT NULL, amount int NOT NULL);
INSERT INTO csv_orders VALUES (1, 'old', 1);
