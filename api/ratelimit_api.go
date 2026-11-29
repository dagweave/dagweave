// Two-level rate limiting for the public API: a per-team ceiling with a per-user
// cap nested under it, so one member cannot spend the whole team budget. Both are
// fixed-window counters, because the API has to report an exact remaining and
// reset, which a leaky bucket only approximates. The counters live in Postgres and
// not in this process, so two server instances share one limit.

package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/dagweave/dagweave/auth"
)

// apiRateWindow is the fixed window the public-API budget is counted over.
const apiRateWindow = time.Minute

// apiRateLimit is one budget: a team ceiling and a nested per-user cap.
type apiRateLimit struct {
	team int
	user int
}

// apiRateLimitDefault is every team's budget.
var apiRateLimitDefault = apiRateLimit{team: 1200, user: 300}

// limitState is what a caller needs to answer and to advertise in headers.
type limitState struct {
	allowed   bool
	limit     int
	remaining int
	reset     time.Time
}

// errNoAPIRateStore is what a Server whose auth store has no counter seam answers
// with. Both shipped stores implement it and the assertions in auth prove it at
// compile time, so this is a third store arriving without one, not a state
// production can reach. Refusing beats falling back to a per-process map, which
// would silently give each instance its own limit.
var errNoAPIRateStore = errors.New("no shared counter behind the public API budget")

// errRateBudgetUnavailable is what a caller is told when the counter cannot be
// reached. Not a 429: they did not send too much, we cannot say how much they sent.
var errRateBudgetUnavailable = errors.New("Couldn't check your rate limit. Try again in a minute.")

// apiRateStore returns the shared counter when the configured auth store has it.
func (s *Server) apiRateStore() (auth.APIRateStore, bool) {
	if s.Auth == nil {
		return nil, false
	}
	rs, ok := s.Auth.Store.(auth.APIRateStore)
	return rs, ok
}

// rateKeys are the two counter keys for one caller, distinct by construction
// because a personal team's id is its owner's user id and the prefixes are all
// that tell them apart. One statement may not charge a key twice.
func rateKeys(userID, teamID string) (teamKey, userKey string) {
	return "team:" + teamID, "user:" + userID
}

// chargedState reads a count that already includes the request being answered, so
// the budget held if the count did not pass the limit.
func chargedState(c auth.APIRateCount, limit int) limitState {
	return rateState(c, limit, c.Requests <= int64(limit))
}

// peekedState reads a count nobody has spent against yet, so there is budget left
// while it is still short of the limit.
func peekedState(c auth.APIRateCount, limit int) limitState {
	return rateState(c, limit, c.Requests < int64(limit))
}

func rateState(c auth.APIRateCount, limit int, allowed bool) limitState {
	st := limitState{
		allowed:   allowed,
		limit:     limit,
		remaining: limit - int(c.Requests),
		reset:     c.WindowStart.Add(apiRateWindow),
	}
	if st.remaining < 0 {
		st.remaining = 0
	}
	return st
}

// chargeAPIRate charges both levels and returns whichever binds the caller first.
// One round trip charges the pair, so the shared counter costs this path a single
// statement on top of the three reads authenticating the token already ran.
func (s *Server) chargeAPIRate(ctx context.Context, userID, teamID string, now time.Time) (limitState, error) {
	rs, ok := s.apiRateStore()
	if !ok {
		return limitState{}, errNoAPIRateStore
	}
	teamKey, userKey := rateKeys(userID, teamID)
	counts, err := rs.ChargeAPIRate(ctx, []string{teamKey, userKey}, apiRateWindow, now)
	if err != nil {
		return limitState{}, err
	}
	lim := apiRateLimitDefault
	team := chargedState(counts[teamKey], lim.team)
	user := chargedState(counts[userKey], lim.user)
	if !team.allowed {
		return team, nil
	}
	if !user.allowed {
		return user, nil
	}
	if team.remaining < user.remaining {
		return team, nil
	}
	return user, nil
}

// apiRateUsage reads both levels of the caller's budget without charging either.
func (s *Server) apiRateUsage(ctx context.Context, userID, teamID string, now time.Time) (user, team limitState, err error) {
	rs, ok := s.apiRateStore()
	if !ok {
		return limitState{}, limitState{}, errNoAPIRateStore
	}
	teamKey, userKey := rateKeys(userID, teamID)
	counts, err := rs.PeekAPIRate(ctx, []string{teamKey, userKey}, apiRateWindow, now)
	if err != nil {
		return limitState{}, limitState{}, err
	}
	lim := apiRateLimitDefault
	return peekedState(counts[userKey], lim.user), peekedState(counts[teamKey], lim.team), nil
}

// writeRateLimitHeaders advertises the binding budget on every public-API reply.
func writeRateLimitHeaders(w http.ResponseWriter, st limitState, now time.Time) {
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(st.limit))
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(st.remaining))
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(st.reset.Unix(), 10))
	if !st.allowed {
		retry := int(st.reset.Sub(now).Seconds())
		if retry < 1 {
			retry = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retry))
	}
}
