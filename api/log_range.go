package api

import (
	"errors"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Bounds of the line-range read. The server holds at most logRangeMaxLines of one step's log
// to answer a search, so a log longer than that is cut and says so (Truncated).
const (
	logRangeDefaultLimit = 500
	logRangeMaxLimit     = 5000
	logRangeMaxLines     = 1_000_000
	logRangeMaxHits      = 5000
	logRangeMaxQuery     = 500
	logRangeSlices       = 200
	// logRangeAbove is how many lines open above the first error, so the reader can scroll up from it without a request.
	logRangeAbove = 100
)

// Slice bits of LogRange.Slices: what a slice of the whole log holds, for the minimap.
const (
	sliceError = 1
	sliceWarn  = 2
)

// LogRange is the answer of GET /api/runs/{id}/nodes/{nodeId}/log-range. For a log that has
// content, Content is the requested lines and the rest describes the whole log, so search,
// line numbers and the first error do not depend on what the browser holds. Any other kind
// (pointer, none, expired, collecting, offline) is LogResult unchanged.
type LogRange struct {
	LogResult
	// Total is the number of lines the server holds; First is the 1-based number of Content's first line.
	Total int `json:"total"`
	First int `json:"first"`
	// Truncated: the log has more lines than the server reads (logRangeMaxLines), so Total is a floor.
	Truncated bool `json:"truncated,omitempty"`
	// Hits are the 1-based numbers of the lines matching ?q=, in order, at most logRangeMaxHits.
	// HitsTotal counts them all.
	Hits      []int `json:"hits,omitempty"`
	HitsTotal int   `json:"hitsTotal,omitempty"`
	// BadQuery is set when ?regex=1 was given a pattern that does not compile.
	BadQuery bool `json:"badQuery,omitempty"`
	// FirstError is the first line that is ERROR, FATAL, panic, Traceback or a non-zero exit.
	// Nil when there is none: the reader then shows the last 50 lines.
	FirstError *LogFirstError `json:"firstError,omitempty"`
	// LastError is the last such line. The handler sets it only for a step that failed, where
	// the failure is at the end and an early non-fatal ERROR is noise.
	LastError *LogFirstError `json:"lastError,omitempty"`
	// Slices is logRangeSlices (fewer for a short log) equal slices of the whole log, each a
	// bit set of sliceError and sliceWarn, for the minimap.
	Slices []int `json:"slices,omitempty"`
}

// LogFirstError is where a step's log first goes wrong.
type LogFirstError struct {
	Line    int    `json:"line"`
	Summary string `json:"summary"`
}

// The level and timestamp rules are the reader's (web/src/logReader.ts): the two sides must agree on which line is an error.
var (
	logErrorRe     = regexp.MustCompile(`(?:^|[\s[(])(?:ERROR|FATAL|PANIC)\b|\blevel=(?:error|fatal|panic)\b|\bpanic:|Traceback \(most recent call last\)|\bexit (?:code|status) [1-9]\d*`)
	logErrorLogfmt = regexp.MustCompile(`(?i)\blevel=(?:error|fatal|panic)\b`)
	logWarnRe      = regexp.MustCompile(`(?:^|[\s[(])(?:WARN|WARNING)\b|\blevel=warn(?:ing)?\b`)
	logTimeRe      = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}[T ])?\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:?\d{2})?\s+`)
	logTimeLogfmt  = regexp.MustCompile(`^time="?[^"\s]+"?\s+`)
	logContinuedRe = regexp.MustCompile(`^\s+\S`)
)

type logLevel int

const (
	levelNone logLevel = iota
	levelWarn
	levelError
)

func logLineLevel(line string) logLevel {
	if logErrorRe.MatchString(line) || logErrorLogfmt.MatchString(line) {
		return levelError
	}
	if logWarnRe.MatchString(line) {
		return levelWarn
	}
	return levelNone
}

// logLineText is the line without its leading clock, which is what a search looks at.
func logLineText(line string) string {
	if m := logTimeRe.FindString(line); m != "" {
		return line[len(m):]
	}
	if m := logTimeLogfmt.FindString(line); m != "" {
		return line[len(m):]
	}
	return line
}

// logMatcher compiles ?q= the way the reader's own search reads it. A nil matcher with ok is "no query".
func logMatcher(q string, matchCase, regex bool) (func(string) bool, bool) {
	if q == "" {
		return nil, true
	}
	if regex {
		pat := q
		if !matchCase {
			pat = "(?i)" + pat
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			return nil, false
		}
		return re.MatchString, true
	}
	if matchCase {
		return func(s string) bool { return strings.Contains(s, q) }, true
	}
	lq := strings.ToLower(q)
	return func(s string) bool { return strings.Contains(strings.ToLower(s), lq) }, true
}

// rangeOfLog answers a range read over the whole of lines. from is 1-based; tail > 0 reads the last tail lines and wins over from.
// openAtError starts the window logRangeAbove lines above the first error when there is one, and leaves it as asked when there is none.
func rangeOfLog(lines []string, from, limit, tail int, openAtError bool, q string, matchCase, regex bool) LogRange {
	total := len(lines)
	out := LogRange{Total: total}
	if limit <= 0 {
		limit = logRangeDefaultLimit
	}
	if limit > logRangeMaxLimit {
		limit = logRangeMaxLimit
	}
	if tail > 0 {
		if tail > logRangeMaxLimit {
			tail = logRangeMaxLimit
		}
		from, limit = total-tail+1, tail
	}
	match, ok := logMatcher(q, matchCase, regex)
	out.BadQuery = !ok

	nSlices := logRangeSlices
	if total < nSlices {
		nSlices = total
	}
	if nSlices > 0 {
		out.Slices = make([]int, nSlices)
	}
	prev := levelNone
	for i, line := range lines {
		lvl := logLineLevel(line)
		if lvl == levelNone && prev != levelNone && logContinuedRe.MatchString(logLineText(line)) {
			lvl = prev
		}
		prev = lvl
		if lvl == levelError && out.FirstError == nil {
			out.FirstError = &LogFirstError{Line: i + 1, Summary: summaryOf(line)}
		}
		if lvl == levelError {
			out.LastError = &LogFirstError{Line: i + 1, Summary: summaryOf(line)}
		}
		if nSlices > 0 && lvl != levelNone {
			bit := sliceWarn
			if lvl == levelError {
				bit = sliceError
			}
			out.Slices[i*nSlices/total] |= bit
		}
		if match != nil && match(logLineText(line)) {
			out.HitsTotal++
			if len(out.Hits) < logRangeMaxHits {
				out.Hits = append(out.Hits, i+1)
			}
		}
	}
	if openAtError && out.FirstError != nil && tail <= 0 {
		from = out.FirstError.Line - logRangeAbove
	}
	if from < 1 {
		from = 1
	}
	if from > total {
		from = total + 1
	}
	end := from - 1 + limit
	if end > total {
		end = total
	}
	out.First = from
	if from <= end {
		out.Content = strings.Join(lines[from-1:end], "\n")
	}

	return out
}

func summaryOf(line string) string {
	s := strings.TrimSpace(logLineText(line))
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "..."
	}
	return s
}

// getNodeLogRange is GET /api/runs/{id}/nodes/{nodeId}/log-range?from=&limit=&tail=&q=&case=&regex=&containers=.
// It is gated exactly as getNodeLogs is, then reads the step's whole log (a Loki log is streamed
// page by page, up to logRangeMaxLines) and answers for the range asked.
func (s *Server) getNodeLogRange(w http.ResponseWriter, r *http.Request) {
	run, nodeID, ok := s.loadNodeForLogs(w, r)
	if !ok {
		return
	}
	qs := r.URL.Query()
	q := qs.Get("q")
	if len([]rune(q)) > logRangeMaxQuery {
		writeError(w, http.StatusBadRequest, errors.New("q is longer than "+strconv.Itoa(logRangeMaxQuery)+" characters"))
		return
	}
	opts := sanitizeLogOptions("", "", qs.Get("containers"), "")
	opts.Tail = math.MaxInt32
	m, onMachine, err := s.machineOf(run)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	var (
		lines     []string
		truncated bool
		res       LogResult
		have      bool
	)
	if lk, isLoki := s.logSource().(*LokiLogSource); isLoki && !onMachine {
		got, err := lk.StreamFull(r.Context(), run, nodeID, opts, func(page []string) error {
			room := logRangeMaxLines - len(lines)
			if len(page) > room {
				page, truncated = page[:room], true
			}
			lines = append(lines, page...)
			if truncated {
				return errLogRangeFull
			}
			return nil
		})
		if err != nil && !errors.Is(err, errLogRangeFull) {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		have = got
	}
	if !have {
		if onMachine {
			res, err = s.machineNodeLogs(r.Context(), run, m, nodeID, opts)
		} else {
			res, err = s.logSource().Fetch(r.Context(), run, nodeID, opts)
			if err == nil {
				s.markNotHosted(run.OwnerID, &res)
				s.markAdoptedNotShipped(run, m, &res)
			}
		}
		if errors.Is(err, errStoreUnavailable) {
			writeError(w, http.StatusServiceUnavailable, err)
			return
		}
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		if res.Kind != LogResultContent {
			writeJSON(w, http.StatusOK, LogRange{LogResult: res})
			return
		}
		lines = strings.Split(strings.TrimRight(res.Content, "\n"), "\n")
		if res.Content == "" {
			lines = nil
		}
	}

	rng := rangeOfLog(lines, atoiOr(qs.Get("from"), 1), atoiOr(qs.Get("limit"), 0), atoiOr(qs.Get("tail"), 0), qs.Get("open") == "error",
		q, qs.Get("case") != "", qs.Get("regex") != "")
	rng.LogResult = LogResult{Kind: LogResultContent, NodeID: nodeID, Content: rng.Content}
	rng.Truncated = truncated
	if !failedPhase(nodePhaseFor(run, nodeID)) {
		rng.LastError = nil
	}
	writeJSON(w, http.StatusOK, rng)
}

var errLogRangeFull = errors.New("log range: the log is longer than the server reads")
