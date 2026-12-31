// What a cron expression commits a cluster to. A CronWorkflow states its own
// cadence, so the compute a deploy-schedule call commits to is computable before
// anything is applied. That is the only place dagweave can bound it, since Argo
// fires the children itself and reports them back with nothing tying them to the
// schedule.
package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// scheduleWindow is the span a projection covers. It is a fixed 30 days and not a
// calendar month, because a cadence is a property of the expression and not of the
// day somebody installed it: anchoring on the real month would read a daily
// schedule deployed on the 28th as three runs.
const scheduleWindow = 30 * 24 * time.Hour

// scheduleFireCap bounds the walk. Nothing above it can pass the schedule cap, so
// counting further only decides how far past refusal a refusal is. Every minute
// for the whole window is 43200, and this clears it.
const scheduleFireCap = 100000

// errBadCronSpec is returned for an expression the parser rejects. Argo validates
// CronWorkflow schedules with the same parser, so this refuses at the API what the
// cluster would refuse at admission, with a message that says which field.
var errBadCronSpec = errors.New("schedule is not a valid cron expression")

// projectedRunsPerMonth returns how many times specs fire in the window starting
// at from. Overlapping expressions are summed and not merged: two schedules
// due at the same second are counted twice, which overstates by at most the
// collisions and errs toward refusing.
//
// A CronWorkflow carrying no schedule at all projects zero. It commits the cluster
// to nothing because it fires nothing. The Argo CRD requires a schedule, so
// dispatchCronDeploy refuses an empty list before asking.
func projectedRunsPerMonth(specs []string, from time.Time) (int, error) {
	total := 0
	for _, spec := range specs {
		sched, err := cron.ParseStandard(spec)
		if err != nil {
			return 0, errBadCronSpec
		}
		// A spec that can never come round answers with the zero time, not never.
		end := from.Add(scheduleWindow)
		for at := sched.Next(from); !at.IsZero() && !at.After(end); at = sched.Next(at) {
			total++
			if total >= scheduleFireCap {
				return total, nil
			}
		}
	}
	return total, nil
}

var errBadTimezone = errors.New("not a valid timezone")

// nextCronFires returns up to n times spec fires after from, read in the named
// timezone (UTC when empty), which is how a CronWorkflow reads its own.
func nextCronFires(spec, tz string, from time.Time, n int) ([]time.Time, error) {
	loc := time.UTC
	if tz != "" {
		var err error
		if loc, err = time.LoadLocation(tz); err != nil {
			return nil, errBadTimezone
		}
	}
	sched, err := cron.ParseStandard(spec)
	if err != nil {
		return nil, errBadCronSpec
	}
	out := []time.Time{}
	for at := from.In(loc); len(out) < n; {
		if at = sched.Next(at); at.IsZero() {
			break
		}
		out = append(out, at)
	}
	return out, nil
}

// schedulePreview answers the schedule field's next-runs line.
func (s *Server) schedulePreview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	next, err := nextCronFires(strings.TrimSpace(q.Get("spec")), strings.TrimSpace(q.Get("tz")), time.Now(), 3)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]time.Time{"next": next})
}
