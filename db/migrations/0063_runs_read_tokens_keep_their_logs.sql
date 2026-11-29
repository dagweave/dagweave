-- GET /api/v1/runs/{id}/nodes/{nodeId}/logs now asks for runs:logs instead of
-- runs:read, because a step's output is not the run row. Every token minted
-- before this asked for the scope that existed at the time, so without this the
-- upgrade takes the log read away from tokens whose holders never changed
-- anything: a 403 on a route that worked yesterday, on a credential nobody can
-- re-mint without a login. Scopes never imply each other here (api/apitokens.go),
-- so the fix is the rows and not a rule. See ADR 0147 and ADR 0009.

-- Revoked and expired rows move too. A revoked token authenticates nothing, so
-- what its scopes say is only ever read on the token screen, and a list where one
-- row is missing a scope its neighbours have is a question somebody has to answer.
UPDATE api_tokens
   SET scopes = array_append(scopes, 'runs:logs')
 WHERE 'runs:read' = ANY(scopes)
   AND NOT ('runs:logs' = ANY(scopes));
