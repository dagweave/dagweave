-- A login is a row here rather than a column on users. github_id was one
-- nullable column with a partial unique index, which charges a column, an index
-- and two store methods for every provider after the first, and holds at most
-- one login per person. Google is the second and a generic OIDC connector is
-- deferred rather than hypothetical. The primary key is (provider,
-- provider_user_id); the unique on (user_id, provider) keeps the old behaviour
-- where an account already linked keeps that link. users.github_id is left
-- behind unread so a rollback has the data, and a later migration drops it.
CREATE TABLE IF NOT EXISTS user_identities (
    user_id          TEXT        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider         TEXT        NOT NULL,
    provider_user_id TEXT        NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, provider_user_id)
);

CREATE UNIQUE INDEX IF NOT EXISTS user_identities_user_provider_idx
    ON user_identities(user_id, provider);

-- Every GitHub account that already exists, keeping its original created_at.
INSERT INTO user_identities (user_id, provider, provider_user_id, created_at)
SELECT id, 'github', github_id, created_at
FROM users
WHERE github_id IS NOT NULL
ON CONFLICT DO NOTHING;
