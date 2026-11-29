package main

// selftest is what helm test runs. It takes the path a person takes, through the
// public address: sign in, save and submit a workflow, watch it finish, read its
// logs back from Loki, then open the artifact it wrote through the artifact origin.
// It prints one line per step and exits 1 at the first step that fails.

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"slices"
	"strings"
	"time"
)

const selftestName = "dagweave-selftest"

const selftestWorkflow = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: dagweave-selftest-
spec:
  entrypoint: main
%[3]s  templates:
  - name: main
    container:
      image: %[1]s
      command: [sh, -c]
      args:
      - |
        echo %[2]s
        echo '<!DOCTYPE html><html><body><p>%[2]s</p></body></html>' > /tmp/report.html
    outputs:
      artifacts:
      - name: report
        path: /tmp/report.html
        archive:
          none: {}
        s3:
          key: "{{workflow.name}}/report.html"
`

type selftestClient struct {
	base string
	http *http.Client
}

func (c *selftestClient) do(method, path, contentType string, body []byte, out any) error {
	req, err := http.NewRequest(method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("X-Requested-With", "dagweave")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s answered %d: %s", method, path, resp.StatusCode, bytes.TrimSpace(b[:min(len(b), 300)]))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

func (c *selftestClient) post(path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return c.do(http.MethodPost, path, "application/json", b, out)
}

// errNotDone is what poll returns when the time runs out.
var errNotDone = errors.New("still not done")

// poll calls f every few seconds until it reports done or returns an error, or the time runs out.
func poll(limit time.Duration, f func() (bool, error)) error {
	deadline := time.Now().Add(limit)
	for {
		done, err := f()
		if done || err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w after %s", errNotDone, limit)
		}
		time.Sleep(3 * time.Second)
	}
}

const selftestUsage = `usage: server selftest

Signs in, submits a workflow, watches it run, reads its logs and opens its
artifact, through the public address. It prints one line per step and exits 1 at
the first step that fails. Settings come from the environment:

  SELFTEST_URL              the address people open dagweave on (required)
  ADMIN_EMAIL               the account to sign in as (required)
  ADMIN_PASSWORD            its password (required)
  SELFTEST_IMAGE            the image the workflow runs, with sh and echo (default busybox)
  SELFTEST_NAMESPACE        only submit to this namespace (default any that takes it)
  SELFTEST_SERVICE_ACCOUNT  the service account the workflow runs as (default the namespace default)
  SELFTEST_TEAM             the team to run in, by name or id (default the one the account signs in to)
`

func selftest() int {
	for _, a := range os.Args[2:] {
		if a == "-h" || a == "-help" || a == "--help" {
			fmt.Print(selftestUsage)
			return 0
		}
	}
	base := strings.TrimSuffix(os.Getenv("SELFTEST_URL"), "/")
	email, password := os.Getenv("ADMIN_EMAIL"), os.Getenv("ADMIN_PASSWORD")
	var missing []string
	for _, k := range []string{"SELFTEST_URL", "ADMIN_EMAIL", "ADMIN_PASSWORD"} {
		if os.Getenv(k) == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		fmt.Fprintf(os.Stderr, "selftest: %s not set\n\n%s", strings.Join(missing, ", "), selftestUsage)
		return 2
	}
	image := cmp.Or(os.Getenv("SELFTEST_IMAGE"), "busybox")
	team := os.Getenv("SELFTEST_TEAM")
	namespace := os.Getenv("SELFTEST_NAMESPACE")
	serviceAccount := ""
	if sa := os.Getenv("SELFTEST_SERVICE_ACCOUNT"); sa != "" {
		serviceAccount = "  serviceAccountName: " + sa + "\n"
	}
	jar, _ := cookiejar.New(nil)
	c := &selftestClient{base: base, http: &http.Client{Jar: jar, Timeout: 30 * time.Second}}
	nonce := make([]byte, 8)
	_, _ = rand.Read(nonce)
	marker := "dagweave-selftest-" + hex.EncodeToString(nonce)

	var wfID, runID, nodeID, lastLog string
	var artifact struct{ Bucket, Key string }

	type step struct {
		name string
		run  func() error
	}
	steps := []step{
		{"sign in to " + base + " as " + email, func() error {
			return c.post("/api/auth/login", map[string]string{"email": email, "password": password}, nil)
		}},
		{"save a workflow", func() error {
			var ir map[string]any
			if err := c.do(http.MethodPost, "/api/decompile", "text/plain", []byte(fmt.Sprintf(selftestWorkflow, image, marker, serviceAccount)), &ir); err != nil {
				return err
			}
			// The workflow is kept and saved over on the next run, so a fresh install has one
			// workflow in its list that is known to run here, and its runs are filed under a name.
			ir["name"] = selftestName
			var list []struct{ ID, Name string }
			if err := c.do(http.MethodGet, "/api/workflows?q="+selftestName, "", nil, &list); err != nil {
				return err
			}
			for _, w := range list {
				if w.Name == selftestName {
					wfID = w.ID
				}
			}
			ir["workflowId"] = wfID
			if wfID != "" {
				b, err := json.Marshal(ir)
				if err != nil {
					return err
				}
				return c.do(http.MethodPut, "/api/workflows/"+wfID, "application/json", b, nil)
			}
			var w struct{ ID string }
			if err := c.post("/api/workflows", ir, &w); err != nil {
				return err
			}
			wfID = w.ID
			return nil
		}},
		{"submit it", func() error {
			// A connector comes back a few seconds after the server restarts, and a
			// post-sync hook can start before it does, so no cluster yet is waited out.
			// A namespace the connector only watches refuses the submit, so each
			// available one is tried in turn until one takes it.
			var refused []error
			err := poll(2*time.Minute, func() (bool, error) {
				var cl struct {
					Clusters []struct {
						ConnectorID    string `json:"connectorId"`
						ArgoInstanceID string `json:"argoInstanceId"`
						Namespace      string `json:"namespace"`
						Available      bool   `json:"available"`
					} `json:"clusters"`
				}
				if err := c.do(http.MethodGet, "/api/workflows/"+wfID+"/clusters", "", nil, &cl); err != nil {
					return false, err
				}
				for _, k := range cl.Clusters {
					if !k.Available || (namespace != "" && k.Namespace != namespace) {
						continue
					}
					var r struct{ RunID string }
					if err := c.post("/api/workflows/"+wfID+"/run", map[string]string{"connectorId": k.ConnectorID, "argoInstanceId": k.ArgoInstanceID, "namespace": k.Namespace}, &r); err != nil {
						refused = append(refused, fmt.Errorf("namespace %s: %w", k.Namespace, err))
						continue
					}
					runID = r.RunID
					return true, nil
				}
				return len(refused) > 0, nil
			})
			switch {
			case runID != "":
				return nil
			case len(refused) > 0:
				return errors.Join(refused...)
			case !errors.Is(err, errNotDone):
				return err
			case namespace != "":
				return fmt.Errorf("namespace %s is not available to run on; check that the connector is online and serves it", namespace)
			}
			return errors.New("no cluster is available to run on; check that the connector is online")
		}},
		{"watch it run to the end", func() error {
			return poll(5*time.Minute, func() (bool, error) {
				var d struct {
					Phase, Message string
					Nodes          []struct{ ID, Type string }
					Artifacts      []struct{ Bucket, Key string }
				}
				if err := c.do(http.MethodGet, "/api/runs/"+runID, "", nil, &d); err != nil {
					return false, err
				}
				switch d.Phase {
				case "FAILED", "ERROR", "SUPERSEDED":
					return false, fmt.Errorf("run %s ended %s: %s", runID, d.Phase, d.Message)
				case "SUCCEEDED":
				default:
					return false, nil
				}
				for _, n := range d.Nodes {
					if n.Type == "Pod" {
						nodeID = n.ID
					}
				}
				if len(d.Artifacts) == 0 || nodeID == "" {
					return false, nil
				}
				artifact = d.Artifacts[0]
				return true, nil
			})
		}},
		{"read its logs from Loki", func() error {
			err := poll(2*time.Minute, func() (bool, error) {
				var l struct{ Kind, Content, Message string }
				if err := c.do(http.MethodGet, "/api/runs/"+runID+"/nodes/"+nodeID+"/logs?tail=200", "", nil, &l); err != nil {
					return false, err
				}
				lastLog = l.Kind + " " + cmp.Or(l.Message, l.Content)
				switch l.Kind {
				case "content":
					return strings.Contains(l.Content, marker), nil
				case "collecting":
					return false, nil
				}
				return false, fmt.Errorf("logs came back as %s", lastLog)
			})
			if err != nil {
				return fmt.Errorf("%w; last answer: %.300s", err, lastLog)
			}
			return nil
		}},
		{"open its artifact", func() error {
			var t struct{ URL string }
			if err := c.post("/api/runs/"+runID+"/artifacts/token", map[string]string{"bucket": artifact.Bucket, "key": artifact.Key}, &t); err != nil {
				return err
			}
			resp, err := (&http.Client{Timeout: 30 * time.Second}).Get(t.URL)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			if resp.StatusCode != http.StatusOK || !bytes.Contains(b, []byte(marker)) {
				return fmt.Errorf("%s answered %d without the text the workflow wrote: %.200s", t.URL, resp.StatusCode, b)
			}
			// The run view frames this sandboxed, and a sandboxed frame draws a download as a blank page.
			if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				return fmt.Errorf("%s served the page as %q, which the run view shows as a blank frame", t.URL, ct)
			}
			return nil
		}},
	}
	if team != "" {
		steps = slices.Insert(steps, 1, step{"switch to team " + team, func() error {
			var l struct {
				Teams []struct{ ID, Name string }
			}
			if err := c.do(http.MethodGet, "/api/teams", "", nil, &l); err != nil {
				return err
			}
			var names []string
			for _, t := range l.Teams {
				if t.ID == team || t.Name == team {
					return c.post("/api/teams/switch", map[string]string{"teamId": t.ID}, nil)
				}
				names = append(names, t.Name)
			}
			return fmt.Errorf("%s is not in a team called %s; it is in %s", email, team, strings.Join(names, ", "))
		}})
	}
	for _, s := range steps {
		if err := s.run(); err != nil {
			fmt.Printf("FAIL %s: %v\n", s.name, err)
			return 1
		}
		fmt.Printf("ok   %s\n", s.name)
	}
	return 0
}
