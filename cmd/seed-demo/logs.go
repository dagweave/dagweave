package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// moveLogs copies each run's log lines in Loki back by the same time the run is
// moved, because the server reads a run's logs from a window around its own times.
// The lines it leaves behind are at today's time, outside every moved run's window.
func moveLogs(lokiURL string, rs []seeded) error {
	// The log forwarder is a few seconds behind the last step.
	time.Sleep(20 * time.Second)
	for _, r := range rs {
		shift := time.Duration(r.HoursAgo * float64(time.Hour))
		name := r.Workflow + "-" + r.Run
		n, err := moveRunLogs(lokiURL, name, shift)
		if err != nil {
			return fmt.Errorf("move logs of %s: %w", name, err)
		}
		log.Printf("moved %d log lines of %s back %s", n, name, shift.Round(time.Minute))
	}
	return nil
}

type lokiStreams struct {
	Data struct {
		Result []struct {
			Stream map[string]string `json:"stream"`
			Values [][2]string       `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

func moveRunLogs(lokiURL, argoName string, shift time.Duration) (int, error) {
	q := url.Values{}
	q.Set("query", fmt.Sprintf("{argo_workflow=%q}", argoName))
	q.Set("start", strconv.FormatInt(time.Now().Add(-3*time.Hour).UnixNano(), 10))
	q.Set("end", strconv.FormatInt(time.Now().Add(time.Minute).UnixNano(), 10))
	q.Set("limit", "5000")
	q.Set("direction", "forward")
	resp, err := http.Get(lokiURL + "/loki/api/v1/query_range?" + q.Encode())
	if err != nil {
		return 0, err
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return 0, fmt.Errorf("query: %d %s", resp.StatusCode, b)
	}
	var res lokiStreams
	if err := json.Unmarshal(b, &res); err != nil {
		return 0, err
	}
	total := 0
	for _, s := range res.Data.Result {
		vals := make([][2]string, 0, len(s.Values))
		for _, v := range s.Values {
			ns, err := strconv.ParseInt(v[0], 10, 64)
			if err != nil {
				return 0, err
			}
			vals = append(vals, [2]string{strconv.FormatInt(ns-int64(shift), 10), v[1]})
		}
		body, _ := json.Marshal(map[string]any{"streams": []any{map[string]any{"stream": s.Stream, "values": vals}}})
		pr, err := http.Post(lokiURL+"/loki/api/v1/push", "application/json", bytes.NewReader(body))
		if err != nil {
			return 0, err
		}
		pb, _ := io.ReadAll(pr.Body)
		pr.Body.Close()
		if pr.StatusCode/100 != 2 {
			return 0, fmt.Errorf("push: %d %s", pr.StatusCode, pb)
		}
		total += len(vals)
	}
	if total == 0 {
		return 0, fmt.Errorf("no log lines found")
	}
	return total, nil
}
