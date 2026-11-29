// The Library entries that act on workloads. Each runs against Deployments, Services,
// Jobs and claims that the harness seeds in a disposable verify-target namespace, as catalog-verify's
// default account, and the test asserts the effect on those objects: a Deployment restarted, a Job gone,
// a Service switched. The harness empties the namespace first, so a rerun starts from the same state.

package marketplace

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

const (
	// Generous, because the host this test runs on can be frozen for a while and the cluster's clocks go on.
	clusterEntryBudget = 40 * time.Minute
	clusterSeedReady   = 10 * time.Minute
	clusterSettle      = 5 * time.Minute
	defaultTarget      = "verify-target"
)

type clusterJob struct {
	id  string
	obj map[string]any
}

// clusterFixtures is marketplace/argo-cluster-fixtures.json.
type clusterFixtures struct {
	// Quotas mirror the ResourceQuota on each namespace in dagweave-ci-cluster, which is what
	// makes the sum of the seeded memory limits a hard ceiling.
	Quotas  map[string]string       `json:"quotas"`
	Entries map[string]clusterEntry `json:"entries"`
}

type clusterEntry struct {
	// Namespace is where the entry acts; verify-target when empty.
	Namespace string `json:"namespace"`
	// Seeds are files in argo-cluster/ applied to the namespace before the entry runs.
	Seeds []string `json:"seeds"`
	// Vars fill <name> in the seeds.
	Vars map[string]string `json:"vars"`
	// Approve names the approval steps the harness resumes, as an approver would.
	Approve []string `json:"approve"`
	// Cleanup names objects (resource/name, in the entry's namespace) the entry makes that the next run must not find.
	Cleanup []string `json:"cleanup"`
	// NoSweep leaves the namespace's workloads alone, for a namespace the harness may only touch by name.
	NoSweep bool `json:"noSweep"`
	// DropNamespaces are namespaces (verify-ns-*) removed before and after the entry.
	DropNamespaces []string `json:"dropNamespaces"`
	// Namespaces are the other namespaces the entry acts in; they are emptied the same way.
	Namespaces []string        `json:"namespaces"`
	Expect     []clusterExpect `json:"expect"`
	// FakeCluster starts the throwaway API server (verify-fake) seeded with FakeSeeds, and points the entry
	// at it with a kubeconfig, for an entry whose verbs are cluster-wide.
	FakeCluster bool     `json:"fakeCluster"`
	FakeSeeds   []string `json:"fakeSeeds"`
	// Secrets are made in catalog-verify for the entry to read, and removed after.
	Secrets map[string]map[string]string `json:"secrets"`
	// Standins names the stand-ins (argo-standins) started before the entry; <name> in its parameters and env becomes the stand-in's IP.
	Standins []string `json:"standins"`
	// Checks run after the entry succeeds, in an image from the standins map, and fail it unless they exit 0.
	Checks []runCheck `json:"checks"`
	node   string
	pod    string
	// Operator plays the controller the entry's object is meant for, which the test cluster does not run.
	Operator []clusterOperator `json:"operator"`
}

type clusterCreate struct {
	Path string `json:"path"`
	Body any    `json:"body"`
}

// clusterOperator writes Status to every object in List that matches When, once each, the way the real
// operator would after it had done its work.
type clusterOperator struct {
	List string `json:"list"`
	// Fake runs the rule against the throwaway API server. Create lists objects made first, as the operator
	// would make what it restores.
	Fake   bool            `json:"fake"`
	Create []clusterCreate `json:"create"`
	// When is a JSON pointer that must be absent from the object, or, with Equals, hold that value.
	When   string `json:"when"`
	Equals string `json:"equals"`
	Status any    `json:"status"`
}

// clusterExpect reads an object from the API server and checks one value in it.
type clusterExpect struct {
	Get string `json:"get"`
	// At is a JSON pointer into the object; * takes every element of a list.
	At string `json:"at"`
	// Exactly one of the following.
	Equals  any  `json:"equals"`
	Changed bool `json:"changed"` // differs from what it was before the entry ran
	Present bool `json:"present"`
	Gone    bool `json:"gone"`
	// Seen passes if Equals was read at any moment while the entry ran.
	Seen bool `json:"seen"`
	// Fake reads from the throwaway API server instead of the cluster.
	Fake bool `json:"fake"`
	// PodLog passes when one pod's log in Ns (the entry's namespace by default) holds every string of
	// Contains in order, at any time while the entry ran.
	PodLog   bool     `json:"podLog"`
	Ns       string   `json:"ns"`
	Contains []string `json:"contains"`
	// NodePrefix counts the Workflow's Succeeded pod steps whose name starts with it; Min of them must be there.
	NodePrefix string `json:"nodePrefix"`
	Min        int    `json:"min"`
}

var placeholder = regexp.MustCompile(`<[a-z][a-z0-9-]*>`)

//go:embed argo-cluster-fixtures.json
var clusterFixturesJSON []byte

func loadClusterFixtures(t testing.TB) clusterFixtures {
	t.Helper()
	var f clusterFixtures
	dec := json.NewDecoder(bytes.NewReader(clusterFixturesJSON))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		t.Fatalf("argo-cluster-fixtures.json: %v", err)
	}
	return f
}

func (e clusterEntry) ns() string {
	if e.Namespace == "" {
		return defaultTarget
	}
	return e.Namespace
}

func (e clusterEntry) allNamespaces() []string {
	out := []string{e.ns()}
	return append(out, e.Namespaces...)
}

// kind -> the collection path under a namespace.
var clusterKinds = map[string]string{
	"Deployment":            "/apis/apps/v1/namespaces/%s/deployments",
	"Service":               "/api/v1/namespaces/%s/services",
	"ConfigMap":             "/api/v1/namespaces/%s/configmaps",
	"PersistentVolumeClaim": "/api/v1/namespaces/%s/persistentvolumeclaims",
	"Job":                   "/apis/batch/v1/namespaces/%s/jobs",
	"Namespace":             "/api/v1/namespaces",
	// The operators' kinds are CRDs with nothing behind them (dagweave-ci-cluster, catalog-verify-crds.tf).
	"SparkApplication":      "/apis/sparkoperator.k8s.io/v1beta2/namespaces/%s/sparkapplications",
	"Backup":                "/apis/velero.io/v1/namespaces/%s/backups",
	"BackupStorageLocation": "/apis/velero.io/v1/namespaces/%s/backupstoragelocations",
	"Application":           "/apis/argoproj.io/v1alpha1/namespaces/%s/applications",
	"Certificate":           "/apis/cert-manager.io/v1/namespaces/%s/certificates",
}

// The collections the harness empties. RoleBindings are not among them: the namespace's own are Terraform's.
var clusterSweep = []string{"deployments", "services", "jobs", "configmaps", "persistentvolumeclaims",
	"sparkapplications", "backups", "restores", "backupstoragelocations", "applications", "networkchaos", "certificates"}

var sweepPaths = map[string]string{
	"deployments":            "/apis/apps/v1/namespaces/%s/deployments",
	"services":               "/api/v1/namespaces/%s/services",
	"jobs":                   "/apis/batch/v1/namespaces/%s/jobs",
	"configmaps":             "/api/v1/namespaces/%s/configmaps",
	"persistentvolumeclaims": "/api/v1/namespaces/%s/persistentvolumeclaims",
	"sparkapplications":      "/apis/sparkoperator.k8s.io/v1beta2/namespaces/%s/sparkapplications",
	"backups":                "/apis/velero.io/v1/namespaces/%s/backups",
	"restores":               "/apis/velero.io/v1/namespaces/%s/restores",
	"backupstoragelocations": "/apis/velero.io/v1/namespaces/%s/backupstoragelocations",
	"applications":           "/apis/argoproj.io/v1alpha1/namespaces/%s/applications",
	"networkchaos":           "/apis/chaos-mesh.org/v1alpha1/namespaces/%s/networkchaos",
	"certificates":           "/apis/cert-manager.io/v1/namespaces/%s/certificates",
}

func (c *argoClient) kube(method, path string, body, out any) error {
	ct := "application/json"
	if method == "PATCH" {
		ct = "application/merge-patch+json"
	}
	return c.doAt(kubeAPI, ct, method, path, body, out)
}

// inNS puts the namespace in a collection path; a cluster-scoped kind has no %s to fill.
func inNS(tmpl, ns string) string { return strings.Replace(tmpl, "%s", ns, 1) }

func isNotFound(err error) bool { return err != nil && strings.Contains(err.Error(), ": 404 ") }

type kubeList struct {
	Items []struct {
		Metadata struct {
			Name   string            `json:"name"`
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
	} `json:"items"`
}

// emptyNamespace removes everything an earlier entry left and waits until its pods are gone.
func (c *argoClient) emptyNamespace(ns string, entry clusterEntry) error {
	if !entry.NoSweep {
		kinds := clusterSweep
		if ns == fakeNamespace { // the harness's role there covers only what the stand-in API server's pod needs
			kinds = []string{"deployments", "services", "configmaps"}
		}
		for _, kind := range kinds {
			var l kubeList
			if err := c.kube("GET", inNS(sweepPaths[kind], ns), nil, &l); err != nil {
				return fmt.Errorf("list %s in %s: %w", kind, ns, err)
			}
			for _, it := range l.Items {
				if it.Metadata.Name == "kube-root-ca.crt" {
					continue
				}
				if err := c.kube("DELETE", inNS(sweepPaths[kind], ns)+"/"+it.Metadata.Name+"?propagationPolicy=Background", nil, nil); err != nil && !isNotFound(err) {
					return fmt.Errorf("delete %s/%s in %s: %w", kind, it.Metadata.Name, ns, err)
				}
			}
		}
	}
	for _, name := range entry.Cleanup {
		group := "/api/v1"
		if strings.HasPrefix(name, "rolebindings/") {
			group = "/apis/rbac.authorization.k8s.io/v1"
		}
		if strings.HasPrefix(name, "networkpolicies/") {
			group = "/apis/networking.k8s.io/v1"
		}
		if strings.HasPrefix(name, "inferenceservices/") {
			group = "/apis/serving.kserve.io/v1beta1"
		}
		err := c.kube("DELETE", group+"/namespaces/"+ns+"/"+name, nil, nil)
		if err != nil && !isNotFound(err) {
			return err
		}
	}
	if entry.NoSweep {
		return nil
	}
	deadline := time.Now().Add(8 * time.Minute)
	for {
		var pods kubeList
		if err := c.kube("GET", "/api/v1/namespaces/"+ns+"/pods", nil, &pods); err != nil {
			return err
		}
		if len(pods.Items) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%d pods are still in %s eight minutes after it was emptied", len(pods.Items), ns)
		}
		time.Sleep(2 * time.Second)
	}
}

// dropNamespaces deletes the named namespaces and waits until they are gone.
func (c *argoClient) dropNamespaces(names []string) error {
	for _, n := range names {
		if err := c.kube("DELETE", "/api/v1/namespaces/"+n, nil, nil); err != nil && !isNotFound(err) {
			return err
		}
	}
	deadline := time.Now().Add(2 * time.Minute)
	for _, n := range names {
		for {
			err := c.kube("GET", "/api/v1/namespaces/"+n, nil, nil)
			if isNotFound(err) {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("namespace %s is still there after two minutes", n)
			}
			time.Sleep(2 * time.Second)
		}
	}
	return nil
}

func (f argoFixtures) fillImages(s string) string {
	web := f.Standins["httpbin"]
	at := strings.Index(web, "@")
	colon := strings.LastIndex(web[:at], ":")
	repo, tag, digestOnly := web[:colon], web[colon+1:], web[:colon]+web[at:]
	return strings.NewReplacer(
		"<httpbin-image>", web,
		"<httpbin-digest-image>", digestOnly,
		"<httpbin-repo>", repo,
		"<httpbin-tag>", tag,
		"<alpine-image>", f.Standins["hold"],
		"<python-image>", f.Standins["fake"],
		"<etcd-image>", f.Standins["etcd"],
		"<kube-apiserver-image>", f.Standins["kube-apiserver"],
		"<kwok-image>", f.Standins["kwok"],
	).Replace(s)
}

func (e clusterEntry) fill(f argoFixtures, s string) string {
	s = f.fillImages(s)
	s = strings.ReplaceAll(s, "<ns>", e.ns())
	s = strings.ReplaceAll(s, "<node>", e.node)
	s = strings.ReplaceAll(s, "<pod>", e.pod)
	for k, v := range e.Vars {
		s = strings.ReplaceAll(s, "<"+k+">", v)
	}
	return s
}

// seedDocs reads and parses an entry's seeds.
func (e clusterEntry) seedDocs(f argoFixtures) ([]map[string]any, error) {
	var docs []map[string]any
	for _, name := range e.Seeds {
		raw, err := os.ReadFile(filepath.Join("argo-cluster", name))
		if err != nil {
			return nil, err
		}
		for _, part := range strings.Split(e.fill(f, string(raw)), "\n---\n") {
			if strings.TrimSpace(part) == "" {
				continue
			}
			var m map[string]any
			if err := yaml.Unmarshal([]byte(part), &m); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			docs = append(docs, m)
		}
	}
	if err := withFiles(docs); err != nil {
		return nil, err
	}
	return docs, nil
}

func docName(d map[string]any) string {
	md, _ := d["metadata"].(map[string]any)
	n, _ := md["name"].(string)
	return n
}

func (c *argoClient) seed(ns string, docs []map[string]any) error {
	for _, d := range docs {
		kind, _ := d["kind"].(string)
		tmpl, ok := clusterKinds[kind]
		if !ok {
			return fmt.Errorf("seed kind %q is not one the harness may create", kind)
		}
		if err := c.kube("POST", inNS(tmpl, ns), d, nil); err != nil {
			return fmt.Errorf("seed %s/%s: %w", kind, docName(d), err)
		}
		// A status is not accepted on create when the kind has a status subresource.
		if st, ok := d["status"]; ok {
			if err := c.kube("PATCH", inNS(tmpl, ns)+"/"+docName(d)+"/status", map[string]any{"status": st}, nil); err != nil {
				return fmt.Errorf("seed status %s/%s: %w", kind, docName(d), err)
			}
		}
	}
	deadline := time.Now().Add(clusterSeedReady)
	for _, d := range docs {
		kind, _ := d["kind"].(string)
		if kind == "Namespace" {
			continue
		}
		if kind != "Deployment" && kind != "Job" {
			continue
		}
		for {
			var o map[string]any
			if err := c.kube("GET", inNS(clusterKinds[kind], ns)+"/"+docName(d), nil, &o); err != nil {
				return err
			}
			st, _ := o["status"].(map[string]any)
			sp, _ := o["spec"].(map[string]any)
			if kind == "Deployment" {
				want, _ := sp["replicas"].(float64)
				have, _ := st["availableReplicas"].(float64)
				if have >= want {
					break
				}
			} else if n, _ := st["succeeded"].(float64); n >= 1 {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("seed %s/%s in %s is not ready after %s", kind, docName(d), ns, clusterSeedReady)
			}
			time.Sleep(2 * time.Second)
		}
	}
	return nil
}

// pointer walks a JSON pointer; a * step fans out over a list. Values come back as a sorted, comparable string list.
func pointer(obj any, at string) ([]string, bool) {
	cur := []any{obj}
	if at != "" {
		for _, step := range strings.Split(strings.TrimPrefix(at, "/"), "/") {
			step = strings.NewReplacer("~1", "/", "~0", "~").Replace(step)
			var next []any
			for _, o := range cur {
				switch v := o.(type) {
				case map[string]any:
					if step == "*" {
						for _, x := range v {
							next = append(next, x)
						}
					} else if x, ok := v[step]; ok {
						next = append(next, x)
					}
				case []any:
					if step == "*" {
						next = append(next, v...)
					} else if i, err := strconv.Atoi(step); err == nil && i < len(v) {
						next = append(next, v[i])
					}
				}
			}
			cur = next
		}
	}
	if len(cur) == 0 {
		return nil, false
	}
	var out []string
	for _, v := range cur {
		out = append(out, fmt.Sprint(v))
	}
	sort.Strings(out)
	return out, true
}

func (c *argoClient) read(e clusterEntry, f argoFixtures, x clusterExpect) ([]string, bool, error) {
	var obj any
	var err error
	if x.Fake {
		err = c.kubeFake("GET", e.fill(f, x.Get), nil, &obj)
	} else {
		err = c.kube("GET", e.fill(f, x.Get), nil, &obj)
	}
	if isNotFound(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	v, ok := pointer(obj, x.At)
	return v, ok, nil
}

func want(v any) []string {
	if l, ok := v.([]any); ok {
		var out []string
		for _, x := range l {
			out = append(out, fmt.Sprint(x))
		}
		sort.Strings(out)
		return out
	}
	return []string{fmt.Sprint(v)}
}

// check says why an expectation does not hold yet, or "" when it does.
func (c *argoClient) checkExpect(e clusterEntry, f argoFixtures, x clusterExpect, before []string, beforeOK bool, seen bool) string {
	got, ok, err := c.read(e, f, x)
	if err != nil {
		return err.Error()
	}
	switch {
	case x.Gone:
		if ok || got != nil {
			return x.Get + " still exists"
		}
	case x.Present:
		if !ok {
			return x.Get + x.At + " is absent"
		}
	case x.Changed:
		if !ok {
			return x.Get + x.At + " is absent after the run"
		}
		if beforeOK && strings.Join(got, ",") == strings.Join(before, ",") {
			return fmt.Sprintf("%s%s is still %v, so the entry changed nothing", x.Get, x.At, got)
		}
	case x.Seen:
		if !seen {
			return fmt.Sprintf("%s%s was never %v while the entry ran", x.Get, x.At, x.Equals)
		}
	default:
		w := want(e.fillAny(f, x.Equals))
		if !ok || strings.Join(got, ",") != strings.Join(w, ",") {
			return fmt.Sprintf("%s%s is %v, want %v", x.Get, x.At, got, w)
		}
	}
	return ""
}

func (e clusterEntry) fillMap(f argoFixtures, in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		out[k] = e.fill(f, v)
	}
	return out
}

func (e clusterEntry) fillAny(f argoFixtures, v any) any {
	switch s := v.(type) {
	case string:
		return e.fill(f, s)
	case []any:
		out := make([]any, len(s))
		for i := range s {
			out[i] = e.fillAny(f, s[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(s))
		for k, v := range s {
			out[k] = e.fillAny(f, v)
		}
		return out
	}
	return v
}

// runClusterEntries runs the entries one at a time: they share the namespaces and empty them.
func (c *argoClient) runClusterEntries(t *testing.T, f argoFixtures, jobs []clusterJob, done func()) {
	cf := loadClusterFixtures(t)
	for _, j := range jobs {
		t.Run(j.id, func(t *testing.T) {
			e, ok := cf.Entries[j.id]
			if !ok {
				t.Fatalf("argo-cluster-fixtures.json has no entry for %s", j.id)
			}
			fx := f.Run[j.id]
			for _, ns := range e.allNamespaces() {
				if err := c.emptyNamespace(ns, e); err != nil {
					t.Fatalf("EXECUTION FAIL: %v", err)
				}
			}
			if err := c.dropNamespaces(e.DropNamespaces); err != nil {
				t.Fatalf("EXECUTION FAIL: %v", err)
			}
			defer func() { _ = c.dropNamespaces(e.DropNamespaces) }()
			if strings.Contains(fmt.Sprint(fx.Parameters, e.Expect), "<node>") {
				n, err := c.firstNode()
				if err != nil {
					t.Fatalf("EXECUTION FAIL: %v", err)
				}
				e.node = n
			}
			if e.FakeCluster {
				stopFake, err := c.startFake(f, e)
				defer stopFake()
				if err != nil {
					t.Fatalf("EXECUTION FAIL: %v", err)
				}
			}
			ips := map[string]string{}
			if len(e.Standins) > 0 {
				var failed map[string]string
				ips, failed = c.startStandins(t, f, e.Standins)
				defer c.reportStandinsIfFailed(t, e.Standins)
				for n, why := range failed {
					t.Fatalf("EXECUTION SKIPPED, stand-in %s is not ready: %s", n, why)
				}
			}
			for name, data := range e.Secrets {
				filled := map[string]string{}
				for k, v := range data {
					filled[k] = e.fill(f, v)
				}
				if err := c.putSecret(name, filled); err != nil {
					t.Fatalf("EXECUTION FAIL: %v", err)
				}
				defer c.deleteSecret(name)
			}
			docs, err := e.seedDocs(f)
			if err != nil {
				t.Fatal(err)
			}
			if err := c.seed(e.ns(), docs); err != nil {
				t.Fatalf("EXECUTION FAIL: %v", err)
			}
			if strings.Contains(fmt.Sprint(fx.Parameters, e.Expect), "<pod>") {
				// The pod an entry acts on is named by its Deployment, so it is known only once the seed is up.
				var pods kubeList
				if err := c.kube("GET", "/api/v1/namespaces/"+e.ns()+"/pods?labelSelector=app%3Dweb", nil, &pods); err != nil || len(pods.Items) == 0 {
					t.Fatalf("EXECUTION FAIL: no pod labelled app=web in %s: %v", e.ns(), err)
				}
				e.pod = pods.Items[0].Metadata.Name
			}
			type snap struct {
				v  []string
				ok bool
			}
			before := make([]snap, len(e.Expect))
			seen := make([]bool, len(e.Expect))
			for i, x := range e.Expect {
				if x.Changed {
					v, ok, err := c.read(e, f, x)
					if err != nil {
						t.Fatal(err)
					}
					before[i] = snap{v, ok}
				}
			}
			stop := make(chan struct{})
			stopped := make(chan struct{})
			logs := newPodLogs()
			logOK := make([]bool, len(e.Expect))
			go func() {
				defer close(stopped)
				for {
					for i, x := range e.Expect {
						if x.PodLog && !logOK[i] {
							ns := x.Ns
							if ns == "" {
								ns = e.ns()
							}
							logs.collect(c, ns)
							logOK[i] = logs.has(x.Contains)
						}
						if x.Seen && !seen[i] && c.checkExpect(e, f, clusterExpect{Get: x.Get, At: x.At, Equals: x.Equals, Fake: x.Fake}, nil, false, false) == "" {
							seen[i] = true
						}
					}
					select {
					case <-stop:
						return
					case <-time.After(time.Second):
					}
				}
			}()
			go c.operate(e, f, stop)
			params := map[string]string{}
			for k, v := range fx.Parameters {
				params[k] = fillAddresses(e.fill(f, v), ips)
			}
			env := e.fillMap(f, fx.Env)
			for k, v := range env {
				env[k] = fillAddresses(v, ips)
			}
			approved := map[string]bool{}
			var last argoWorkflow
			start := time.Now()
			_, err = c.executeWatched(j.id, j.obj, params, env, false, clusterEntryBudget, func(name string, w argoWorkflow) {
				last = w
				for _, n := range w.Status.Nodes {
					if n.Type != "Suspend" || n.Phase != "Running" || approved[n.DisplayName] {
						continue
					}
					for _, a := range e.Approve {
						if a != n.DisplayName {
							continue
						}
						body := map[string]any{"namespace": argoNamespace, "name": name, "nodeFieldSelector": "displayName=" + n.DisplayName}
						if err := c.do("PUT", "/api/v1/workflows/"+argoNamespace+"/"+name+"/resume", body, nil); err != nil {
							t.Logf("resume %s: %v", n.DisplayName, err)
							continue
						}
						approved[n.DisplayName] = true
						t.Logf("APPROVED %s", n.DisplayName)
					}
				}
			})
			close(stop)
			<-stopped
			if err != nil {
				t.Fatalf("EXECUTION FAIL: %v", err)
			}
			for _, a := range e.Approve {
				if !approved[a] {
					t.Fatalf("EXECUTION FAIL: the entry finished without waiting at approval %q", a)
				}
			}
			deadline := time.Now().Add(clusterSettle)
			for i, x := range e.Expect {
				if x.PodLog {
					ns := x.Ns
					if ns == "" {
						ns = e.ns()
					}
					for !logOK[i] {
						logs.collect(c, ns)
						logOK[i] = logs.has(x.Contains)
						if logOK[i] {
							break
						}
						if time.Now().After(deadline) {
							t.Fatalf("EFFECT FAIL: no pod log in %s holds %q in order", ns, x.Contains)
						}
						time.Sleep(2 * time.Second)
					}
					continue
				}
				if x.NodePrefix != "" {
					n := 0
					for _, nd := range last.Status.Nodes {
						if nd.Type == "Pod" && nd.Phase == "Succeeded" && strings.HasPrefix(nd.DisplayName, x.NodePrefix) {
							n++
						}
					}
					if n < x.Min {
						t.Fatalf("EFFECT FAIL: %d Succeeded steps start with %q, want at least %d", n, x.NodePrefix, x.Min)
					}
					continue
				}
				for {
					why := c.checkExpect(e, f, x, before[i].v, before[i].ok, seen[i])
					if why == "" {
						break
					}
					if x.Seen || time.Now().After(deadline) {
						t.Fatalf("EFFECT FAIL: %s", why)
					}
					time.Sleep(2 * time.Second)
				}
			}
			for i, ck := range e.Checks {
				ck.Script = e.fill(f, ck.Script)
				if err := c.check(j.id, i, ck, f.Standins, ips); err != nil {
					t.Fatalf("EFFECT NOT FOUND: %v", err)
				}
			}
			t.Logf("EXECUTED in %s, %d effects asserted", time.Since(start).Round(time.Second), len(e.Expect)+len(e.Checks))
			done()
			t.Logf("ADMITTED, SUCCEEDED")
		})
	}
	for _, ns := range []string{defaultTarget, "verify-staging", "verify-production", "verify-bench"} {
		if err := c.emptyNamespace(ns, clusterEntry{}); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	}
}

// guardScript runs in a pod as catalog-verify's default account. Every denied line must be refused, and the
// allowed ones must work, so the guard is tested both ways.
const guardScript = `
fail=0
deny() {
  if out=$("$@" 2>&1); then echo "NOT REFUSED: $*"; fail=1; return; fi
  case "$out" in
    *orbidden*|*"denied request"*) echo "refused: $*" ;;
    *) echo "FAILED FOR ANOTHER REASON: $* -> $out"; fail=1 ;;
  esac
}
allow() {
  if out=$("$@" 2>&1); then echo "allowed: $*"; else echo "REFUSED: $* -> $out"; fail=1; fi
}
allow kubectl -n verify-target get pods
allow kubectl -n verify-target auth can-i patch deployments
deny kubectl -n argo get pods
deny kubectl -n argo get secrets
deny kubectl -n connector-system get pods
deny kubectl -n connector-system get secrets
deny kubectl -n kube-system get pods
deny kubectl -n default get deployments
deny kubectl -n catalog-verify get secrets
deny kubectl -n verify-target get secrets
deny kubectl get nodes
deny kubectl delete namespace argo
deny kubectl delete namespace connector-system
deny kubectl delete namespace verify-target
deny kubectl create namespace not-ours
deny kubectl label namespace argo x=y
deny kubectl get clusterroles
deny kubectl -n kube-system create deployment x --image=y
deny kubectl -n argo delete deployment workflow-controller
exit $fail
`

// TestLibraryClusterGuard is the other half of the cluster entries: the account they run as does its job in its
// namespaces and is refused everywhere else.
func TestLibraryClusterGuard(t *testing.T) {
	if os.Getenv("LIBRARY_ARGO") == "" {
		t.Skip("LIBRARY_ARGO is not set: this one needs the CI cluster's argo-server")
	}
	f := loadArgoFixtures(t)
	c := newArgoClient(t)
	obj := map[string]any{
		"apiVersion": "argoproj.io/v1alpha1",
		"kind":       "Workflow",
		"spec": map[string]any{
			"entrypoint": "main",
			"templates": []any{map[string]any{
				"name": "main",
				"container": map[string]any{
					"image":   "alpine/k8s:1.36.5",
					"command": []any{"bash", "-c", guardScript},
				},
			}},
		},
	}
	_ = f
	if _, err := c.execute("cluster-guard", obj, nil, nil, false, 5*time.Minute); err != nil {
		t.Fatalf("GUARD FAIL: %v", err)
	}
}

// TestClusterFixturesAreComplete runs on every push: each cluster entry has its seeds and its effects, every
// seeded pod has a hard memory limit, and what a seed set asks for fits the namespace's quota.
func TestClusterFixturesAreComplete(t *testing.T) {
	f := loadArgoFixtures(t)
	cf := loadClusterFixtures(t)
	for id, fx := range f.Run {
		if fx.Cluster {
			if _, ok := cf.Entries[id]; !ok {
				t.Errorf("%s is a cluster entry with no entry in argo-cluster-fixtures.json", id)
			}
		}
	}
	for id, e := range cf.Entries {
		if !f.Run[id].Cluster {
			t.Errorf("argo-cluster-fixtures.json has %s, which argo-fixtures.json does not run as a cluster entry", id)
		}
		if len(e.Expect) == 0 { // an entry that asserts nothing passes whatever it does
			t.Errorf("%s asserts no effect, so it would pass on a script that does nothing", id)
		}
		listed := map[string]bool{}
		for _, n := range e.Standins {
			listed[n] = true
		}
		for _, ref := range strings.Split(fmt.Sprint(f.Run[id].Parameters), "<")[1:] {
			if name, _, ok := strings.Cut(ref, ">"); ok && !listed[name] {
				if _, err := standinFor(name, f.Standins); err == nil {
					t.Errorf("%s: a parameter reads <%s>, which the cluster entry does not list under standins, so it is never filled", id, name)
				}
			}
		}
		docs, err := e.seedDocs(f)
		if err != nil {
			t.Errorf("%s: %v", id, err)
			continue
		}
		memory := 0
		for _, d := range docs {
			if placeholder.MatchString(fmt.Sprint(d)) {
				t.Errorf("%s: seed %s has an unfilled <placeholder>: %v", id, docName(d), d)
			}
			if d["kind"] != "Deployment" && d["kind"] != "Job" {
				continue
			}
			sp, _ := d["spec"].(map[string]any)
			replicas := 1
			if r, ok := sp["replicas"].(float64); ok {
				replicas = int(r)
			}
			tmpl, _ := sp["template"].(map[string]any)
			if tmpl == nil {
				continue
			}
			podSpec, _ := tmpl["spec"].(map[string]any)
			for _, ct := range anySlice(podSpec["containers"]) {
				cm, _ := ct.(map[string]any)
				img, _ := cm["image"].(string)
				if !strings.Contains(img, "@sha256:") {
					t.Errorf("%s: seed %s runs %q, which is not pinned by digest", id, docName(d), img)
				}
				res, _ := cm["resources"].(map[string]any)
				lim, _ := res["limits"].(map[string]any)
				m, _ := lim["memory"].(string)
				mi, err := strconv.Atoi(strings.TrimSuffix(m, "Mi"))
				if err != nil {
					t.Errorf("%s: seed %s has no memory limit in Mi", id, docName(d))
					continue
				}
				memory += mi * replicas
			}
		}
		if e.FakeCluster {
			fd, err := clusterEntry{Seeds: []string{"fakecluster.yaml"}}.seedDocs(f)
			if err != nil {
				t.Errorf("%s: %v", id, err)
			}
			fm := podMemory(t, id, fd)
			q, _ := strconv.Atoi(strings.TrimSuffix(cf.Quotas[fakeNamespace], "Mi"))
			if fm > q || q == 0 {
				t.Errorf("%s: the throwaway API server asks for %dMi of memory limits and %s allows %dMi", id, fm, fakeNamespace, q)
			}
		}
		if memory == 0 {
			continue
		}
		quota := cf.Quotas[e.ns()]
		q, err := strconv.Atoi(strings.TrimSuffix(quota, "Mi"))
		if err != nil {
			t.Errorf("%s: no quota for %s in argo-cluster-fixtures.json", id, e.ns())
			continue
		}
		if memory > q {
			t.Errorf("%s: its seeds ask for %dMi of memory limits and %s allows %dMi", id, memory, e.ns(), q)
		}
	}
}

// podMemory is the memory limit, in Mi, that docs ask for across their replicas, and it fails a container
// with no limit or no digest.
func podMemory(t *testing.T, id string, docs []map[string]any) int {
	total := 0
	for _, d := range docs {
		if d["kind"] != "Deployment" {
			continue
		}
		sp, _ := d["spec"].(map[string]any)
		replicas := 1
		if r, ok := sp["replicas"].(float64); ok {
			replicas = int(r)
		}
		tmpl, _ := sp["template"].(map[string]any)
		podSpec, _ := tmpl["spec"].(map[string]any)
		for _, ct := range anySlice(podSpec["containers"]) {
			cm, _ := ct.(map[string]any)
			if img, _ := cm["image"].(string); !strings.Contains(img, "@sha256:") {
				t.Errorf("%s: %s runs %q, which is not pinned by digest", id, docName(d), img)
			}
			res, _ := cm["resources"].(map[string]any)
			lim, _ := res["limits"].(map[string]any)
			m, _ := lim["memory"].(string)
			mi, err := strconv.Atoi(strings.TrimSuffix(m, "Mi"))
			if err != nil {
				t.Errorf("%s: %s has no memory limit in Mi", id, docName(d))
				continue
			}
			total += mi * replicas
		}
	}
	return total
}
