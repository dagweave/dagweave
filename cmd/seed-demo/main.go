// Seeds a running dagweave with a realistic week: a handful of workflows, about 30
// real Argo runs (most succeed, some fail on a real step error, one is still
// running), and a few accounts. Everything goes through the HTTP API with the team
// API token, so it takes the path a user's script would. The one exception is the
// run times: Argo runs everything now, so the seeder writes an SQL file that moves
// the runs back over the week, and copies each run's logs in Loki back with them.
// Used by make demo. See scripts/demo.sh.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var keySeq = time.Now().UnixNano()

type client struct {
	http  *http.Client
	base  string
	token string
}

func newClient(base, token string) *client {
	jar, _ := cookiejar.New(nil)
	d := &net.Dialer{Timeout: 10 * time.Second}
	return &client{base: strings.TrimSuffix(base, "/"), token: token, http: &http.Client{
		Jar:     jar,
		Timeout: 60 * time.Second,
		Transport: &http.Transport{
			// The demo's hosts end in .localhost. Not every resolver maps them to the loopback, so dial it.
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				_, port, _ := net.SplitHostPort(addr)
				return d.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
			},
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // the demo's certificate is self-signed
		},
	}}
}

// throttleWait is how long to pause on a 429 that carries no Retry-After: the
// login/signup limiter refills one slot every 3 seconds (api/auth.go).
const throttleWait = 3 * time.Second

// maxThrottleRetries bounds the retries of one request, so a limiter that never
// lets up fails the seed rather than hanging it.
const maxThrottleRetries = 6

// pause is time.Sleep, replaced in tests.
var pause = time.Sleep

// retryAfter reads a Retry-After header in seconds. It reports false when the
// header is absent or not a whole number of seconds.
func retryAfter(h http.Header) (time.Duration, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After")))
	if err != nil || n < 0 {
		return 0, false
	}
	return time.Duration(n) * time.Second, true
}

// do sends one request and decodes a 2xx body into out. A 429 from the login and
// signup throttle is waited out, for the server's Retry-After when it sends one,
// and then sent again, because the seed signs in more often than the burst allows.
func (c *client) do(method, path string, in any, out any) error {
	var payload []byte
	if in != nil {
		payload, _ = json.Marshal(in)
	}
	// Every write on /api/v1 needs a key, so a retry cannot start a second run.
	key := fmt.Sprintf("seed-demo-%d", atomic.AddInt64(&keySeq, 1))
	for attempt := 0; ; attempt++ {
		var body io.Reader
		if payload != nil {
			body = bytes.NewReader(payload)
		}
		req, err := http.NewRequest(method, c.base+path, body)
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "dagweave-demo")
		if method != "GET" {
			req.Header.Set("Idempotency-Key", key)
		}
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return err
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests && attempt < maxThrottleRetries {
			wait, ok := retryAfter(resp.Header)
			if !ok {
				wait = throttleWait
			}
			log.Printf("%s %s throttled, retrying in %s", method, path, wait)
			pause(wait)
			continue
		}
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(b)))
		}
		if out != nil {
			return json.Unmarshal(b, out)
		}
		return nil
	}
}

type account struct{ Email, Password, Role string }

var accounts = []account{
	{"dana@example.com", "dagweave-demo", "admin"},
	{"marco@example.com", "dagweave-demo", "editor"},
	{"priya@example.com", "dagweave-demo", "editor"},
	{"sam@example.com", "dagweave-demo", "viewer"},
}

const newcomer = "newcomer@example.com"

type plan struct {
	wf       int
	fault    string
	hoursAgo float64
}

type seeded struct {
	Run      string
	Workflow string
	Fault    string
	HoursAgo float64
}

func main() {
	base := flag.String("base", "", "dagweave URL")
	token := flag.String("token", "", "team API token")
	email := flag.String("email", "", "the admin's email")
	password := flag.String("password", "", "the admin's password")
	lokiURL := flag.String("loki", "", "Loki URL, to move the logs back with the runs")
	sqlOut := flag.String("sql", "", "file to write the run-time SQL to")
	flag.Parse()
	if *base == "" || *token == "" || *sqlOut == "" {
		log.Fatal("seed-demo: -base, -token and -sql are required")
	}
	c := newClient(*base, *token)
	if err := seed(c, *email, *password, *lokiURL, *sqlOut); err != nil {
		log.Fatalf("seed-demo: %v", err)
	}
}

func seed(c *client, email, password, lokiURL, sqlOut string) error {
	// The connector inside the server enrols in the first minute.
	var connectorID string
	for i := 0; i < 90 && connectorID == ""; i++ {
		var cs any
		if err := c.do("GET", "/api/v1/connectors", nil, &cs); err == nil {
			connectorID = firstOnline(cs)
		}
		if connectorID == "" {
			time.Sleep(2 * time.Second)
		}
	}
	if connectorID == "" {
		return fmt.Errorf("no connector came online")
	}
	log.Printf("connector %s online", connectorID)

	ids := map[string]string{}
	wfs := demoWorkflows()
	for _, w := range wfs {
		var out struct{ ID string }
		if err := c.do("POST", "/api/v1/workflows", map[string]string{"workflow": w.yaml}, &out); err != nil {
			return fmt.Errorf("save %s: %w", w.name, err)
		}
		ids[w.name] = out.ID
		log.Printf("saved %s as %s", w.name, out.ID)
	}

	// 29 finished runs spread over the week, then one that never finishes.
	failing := map[int]bool{2: true, 7: true, 11: true, 16: true, 22: true, 27: true}
	var plans []plan
	for i := 0; i < 29; i++ {
		f := "none"
		if failing[i] {
			f = "fail"
		}
		plans = append(plans, plan{wf: i % len(wfs), fault: f, hoursAgo: 160 - float64(i)*5.3 - float64((i*37)%50)/60})
	}
	results := make([]seeded, len(plans))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 5)
	errs := make(chan error, len(plans)+1)
	for i, p := range plans {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, p plan) {
			defer wg.Done()
			defer func() { <-sem }()
			id, err := runAndWait(c, ids[wfs[p.wf].name], connectorID, p.fault)
			if err != nil {
				errs <- fmt.Errorf("run %s: %w", wfs[p.wf].name, err)
				return
			}
			results[i] = seeded{Run: id, Workflow: wfs[p.wf].name, Fault: p.fault, HoursAgo: p.hoursAgo}
			log.Printf("run %s (%s, %s) finished", id, wfs[p.wf].name, p.fault)
		}(i, p)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		return err
	}

	// The run that is still going.
	hang, err := startRun(c, ids["cache-warmer"], connectorID, "hang")
	if err != nil {
		return err
	}
	log.Printf("run %s left running", hang)

	// The run waiting for an approval.
	var approval struct{ ID string }
	aw := approvalWorkflow()
	if err := c.do("POST", "/api/v1/workflows", map[string]string{"workflow": aw.yaml}, &approval); err != nil {
		return fmt.Errorf("save %s: %w", aw.name, err)
	}
	waiting, err := startRun(c, approval.ID, connectorID, "none")
	if err != nil {
		return err
	}
	log.Printf("run %s left waiting for approval", waiting)

	if err := writeSQL(sqlOut, results); err != nil {
		return err
	}
	if lokiURL != "" {
		if err := moveLogs(lokiURL, results); err != nil {
			return err
		}
	}
	return accountsAndTeams(c, email, password)
}

func firstOnline(v any) string {
	var items []any
	switch t := v.(type) {
	case []any:
		items = t
	case map[string]any:
		for _, k := range []string{"connectors", "items"} {
			if l, ok := t[k].([]any); ok {
				items = l
			}
		}
	}
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m == nil {
			continue
		}
		if s, _ := m["status"].(string); s != "online" {
			continue
		}
		if id, _ := m["id"].(string); id != "" {
			return id
		}
	}
	return ""
}

func startRun(c *client, workflowID, connectorID, fault string) (string, error) {
	var out map[string]any
	err := c.do("POST", "/api/v1/workflows/"+workflowID+"/run", map[string]any{
		"connectorId": connectorID,
		"namespace":   "argo",
		"params":      map[string]string{"inject-fault": fault},
	}, &out)
	if err != nil {
		return "", err
	}
	for _, k := range []string{"id", "runId"} {
		if s, _ := out[k].(string); s != "" {
			return s, nil
		}
	}
	return "", fmt.Errorf("no run id in %v", out)
}

func runAndWait(c *client, workflowID, connectorID, fault string) (string, error) {
	id, err := startRun(c, workflowID, connectorID, fault)
	if err != nil {
		return "", err
	}
	deadline := time.Now().Add(6 * time.Minute)
	for time.Now().Before(deadline) {
		var r map[string]any
		if err := c.do("GET", "/api/v1/runs/"+id, nil, &r); err == nil {
			switch strings.ToLower(fmt.Sprint(r["phase"])) {
			case "succeeded", "failed", "error":
				return id, nil
			}
		}
		time.Sleep(3 * time.Second)
	}
	return "", fmt.Errorf("run %s did not finish in 6 minutes", id)
}

func writeSQL(path string, rs []seeded) error {
	var b strings.Builder
	for _, r := range rs {
		m := int(r.HoursAgo * 60)
		back := fmt.Sprintf(" - interval '%d minutes'", m)
		// The run page measures the steps against the run, so their times move too.
		var step []string
		for _, f := range []string{"startedAt", "finishedAt", "containerStartedAt", "podCreatedAt", "podScheduledAt"} {
			step = append(step, fmt.Sprintf("'%s', (n->>'%s')::timestamptz%s", f, f, back))
		}
		fmt.Fprintf(&b, "UPDATE runs SET created_at = created_at%s, started_at = started_at%s, finished_at = finished_at%s, "+
			"nodes = CASE WHEN jsonb_typeof(nodes) = 'array' THEN (SELECT COALESCE(jsonb_agg(n || jsonb_strip_nulls(jsonb_build_object(%s)) ORDER BY i), '[]'::jsonb) "+
			"FROM jsonb_array_elements(nodes) WITH ORDINALITY AS t(n, i)) ELSE nodes END WHERE id = '%s';\n",
			back, back, back, strings.Join(step, ", "), r.Run)
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}
