// The stand-ins the Library run starts for entries that talk to a database or a
// webhook. They are one Workflow of daemon pods, so a pod's IP is the
// address, every pod of an entry sees the same state, and the namespace holds two
// Workflows at most: the stand-ins and the entry being run.

package marketplace

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

//go:embed argo-standins/postgres-seed.sql
var postgresSeed string

//go:embed argo-standins/minio-seed.sh
var minioSeed string

//go:embed argo-standins/git-seed.sh
var gitSeed string

//go:embed argo-standins/git-http.py
var gitHTTP string

//go:embed argo-standins/smtp.py
var smtpPy string

//go:embed argo-standins/fake.py
var fakeServer string

//go:embed argo-standins/fake-routes.json
var fakeRoutes string

// runCheck is a script that runs after an entry has succeeded, in an image from the standins map,
// and fails the entry unless it exits 0. It reads back what the entry did to a stand-in.
type runCheck struct {
	Image  string            `json:"image"`
	Script string            `json:"script"`
	Env    map[string]string `json:"env"`
}

const standinsHold = 3 * time.Hour

// standinsMemoryBudgetMi is what every stand-in may take together; the entry under test and Argo's own pods get the rest of 4G.
const standinsMemoryBudgetMi = 1280

// standinTasks are what one stand-in adds to the DAG: daemons that must be Running with an IP.
type standinTasks struct {
	daemons   []string
	templates []map[string]any
	volumes   []map[string]any
}

func memoryVolume(name string) map[string]any {
	return map[string]any{"name": name, "emptyDir": map[string]any{"medium": "Memory"}}
}

func envVar(name, value string) any { return map[string]any{"name": name, "value": value} }

// daemonTemplate caps the stand-in's memory at memory: the pods share one ceiling.
func daemonTemplate(name, image, memory string, container map[string]any) map[string]any {
	container["image"] = image
	container["resources"] = map[string]any{
		"requests": map[string]any{"memory": "16Mi"},
		"limits":   map[string]any{"memory": memory},
	}
	return map[string]any{"name": name, "daemon": true, "container": container}
}

// registryTemplate labels the registry's pod so the Service at registryClusterIP (dagweave-ci-cluster) selects it: the kubelet
// can pull from a plain-HTTP address only when containerd has been told that address, and a pod IP changes every run.
func registryTemplate(t map[string]any) map[string]any {
	t["metadata"] = map[string]any{"labels": map[string]any{"dagweave.io/standin": "registry"}}
	return t
}

func standinFor(name string, images map[string]string) (standinTasks, error) {
	img := images[name]
	if name == "git" || name == "smtp" {
		img = images["toolbox"]
	}
	if img == "" {
		return standinTasks{}, fmt.Errorf("stand-in %q has no image under standins in argo-fixtures.json", name)
	}
	switch name {
	case "httpbin":
		return standinTasks{
			daemons: []string{"httpbin"},
			templates: []map[string]any{daemonTemplate("httpbin", img, "96Mi", map[string]any{
				"command":        []any{"/bin/go-httpbin"},
				"readinessProbe": map[string]any{"httpGet": map[string]any{"path": "/get", "port": 8080}, "periodSeconds": 2},
			})},
		}, nil
	case "fake":
		return standinTasks{
			daemons: []string{"fake"},
			templates: []map[string]any{daemonTemplate("fake", img, "64Mi", map[string]any{
				"command":        []any{"sh", "-c"},
				"args":           []any{"exec python -u -c \"$FAKE_PY\"\n"},
				"env":            []any{envVar("FAKE_PY", fakeServer), envVar("FAKE_ROUTES", fakeRoutes)},
				"readinessProbe": map[string]any{"httpGet": map[string]any{"path": "/_requests", "port": 8080}, "periodSeconds": 2},
			})},
		}, nil
	case "minio":
		// Single-disk silo stores objects in its own format, so the seed goes through the S3 API from a
		// sidecar with the aws-cli image, and the pod is not Ready until the seed is in. The data is in memory.
		awscli := images["awscli"]
		if awscli == "" {
			return standinTasks{}, fmt.Errorf("stand-in \"minio\" needs an image named awscli under standins in argo-fixtures.json")
		}
		tmpl := daemonTemplate("minio", img, "192Mi", map[string]any{
			"command":        []any{"silo", "server", "/data"},
			"env":            []any{envVar("MINIO_ROOT_USER", "ciuser"), envVar("MINIO_ROOT_PASSWORD", "cicicici")},
			"volumeMounts":   []any{map[string]any{"name": "miniodata", "mountPath": "/data"}},
			"readinessProbe": map[string]any{"httpGet": map[string]any{"path": "/minio/health/ready", "port": 9000}, "periodSeconds": 2},
		})
		tmpl["sidecars"] = []any{map[string]any{
			"name": "seed", "image": awscli,
			"command":        []any{"sh", "-c"},
			"args":           []any{minioSeed},
			"resources":      map[string]any{"requests": map[string]any{"memory": "16Mi"}, "limits": map[string]any{"memory": "128Mi"}},
			"readinessProbe": map[string]any{"exec": map[string]any{"command": []any{"test", "-e", "/tmp/seeded"}}, "periodSeconds": 2},
		}}
		return standinTasks{daemons: []string{"minio"}, volumes: []map[string]any{memoryVolume("miniodata")}, templates: []map[string]any{tmpl}}, nil
	case "git":
		// Repos are seeded at start and served over smart HTTP; private/ needs the ci user, as a real remote would.
		// The git server listens only after the seed, so a plain TCP probe means the repos are there.
		return standinTasks{
			daemons: []string{"git"},
			volumes: []map[string]any{memoryVolume("gitdata")},
			templates: []map[string]any{daemonTemplate("git", img, "96Mi", map[string]any{
				"command":        []any{"sh", "-c"},
				"args":           []any{gitSeed},
				"env":            []any{envVar("GIT_PY", gitHTTP), envVar("HTTPBIN_IMAGE", images["httpbin"])},
				"volumeMounts":   []any{map[string]any{"name": "gitdata", "mountPath": "/srv"}},
				"readinessProbe": map[string]any{"tcpSocket": map[string]any{"port": 8080}, "periodSeconds": 2},
			})},
		}, nil
	case "registry":
		// An OCI registry over plain HTTP with its blobs in memory: the build, chart and signing entries push to it.
		return standinTasks{
			daemons: []string{"registry"},
			volumes: []map[string]any{memoryVolume("registrydata")},
			templates: []map[string]any{registryTemplate(daemonTemplate("registry", img, "128Mi", map[string]any{
				"command":        []any{"registry", "serve", "/etc/distribution/config.yml"},
				"volumeMounts":   []any{map[string]any{"name": "registrydata", "mountPath": "/var/lib/registry"}},
				"readinessProbe": map[string]any{"httpGet": map[string]any{"path": "/v2/", "port": 5000}, "periodSeconds": 2},
			}))},
		}, nil
	case "smtp":
		// Mail over implicit TLS on 465 with a built-in certificate, and the mail it took listed on 8080.
		return standinTasks{
			daemons: []string{"smtp"},
			templates: []map[string]any{daemonTemplate("smtp", img, "96Mi", map[string]any{
				"command":        []any{"sh", "-c"},
				"args":           []any{"exec python3 -u -c \"$SMTP_PY\"\n"},
				"env":            []any{envVar("SMTP_PY", smtpPy)},
				"readinessProbe": map[string]any{"tcpSocket": map[string]any{"port": 8080}, "periodSeconds": 2},
			})},
		}, nil
	case "postgres":
		// fsync off and the data directory in memory, because the disk under the test cluster is capped.
		return standinTasks{
			daemons: []string{"postgres"},
			volumes: []map[string]any{memoryVolume("pgdata")},
			templates: []map[string]any{daemonTemplate("postgres", img, "256Mi", map[string]any{
				"command": []any{"sh", "-c"},
				"args": []any{"printf '%s' \"$SEED_SQL\" > /docker-entrypoint-initdb.d/10-seed.sql\n" +
					"exec docker-entrypoint.sh postgres -c fsync=off -c synchronous_commit=off -c full_page_writes=off\n"},
				"env":            []any{envVar("POSTGRES_PASSWORD", "ci"), envVar("POSTGRES_DB", "app"), envVar("SEED_SQL", postgresSeed)},
				"volumeMounts":   []any{map[string]any{"name": "pgdata", "mountPath": "/var/lib/postgresql"}},
				"readinessProbe": map[string]any{"exec": map[string]any{"command": []any{"pg_isready", "-h", "127.0.0.1", "-U", "postgres", "-d", "app"}}, "periodSeconds": 2},
			})},
		}, nil
	}
	return standinTasks{}, fmt.Errorf("no stand-in named %q", name)
}

// standinsWorkflow holds the named stand-ins up; the hold task keeps it Running, because a
// DAG of daemons alone finishes at once and takes them down with it.
func standinsWorkflow(names []string, images map[string]string) (map[string]any, standinTasks, error) {
	all := standinTasks{}
	var tasks []any
	for _, n := range names {
		s, err := standinFor(n, images)
		if err != nil {
			return nil, all, err
		}
		all.daemons = append(all.daemons, s.daemons...)
		all.volumes = append(all.volumes, s.volumes...)
		all.templates = append(all.templates, s.templates...)
		for _, d := range s.daemons {
			// The harness opens each gate once the stand-in before it is ready, so they start one at a time.
			tasks = append(tasks,
				map[string]any{"name": "gate-" + d, "template": "gate"},
				map[string]any{"name": d, "template": d, "depends": "gate-" + d})
		}
	}
	hold := images["hold"]
	if hold == "" {
		return nil, all, fmt.Errorf("the stand-ins need an image under \"hold\" in argo-fixtures.json")
	}
	tasks = append(tasks, map[string]any{"name": "hold", "template": "hold"})
	templates := []any{
		map[string]any{"name": "main", "dag": map[string]any{"tasks": tasks}},
		map[string]any{"name": "gate", "suspend": map[string]any{}},
		map[string]any{"name": "hold", "container": map[string]any{"image": hold, "command": []any{"sleep", fmt.Sprint(int(standinsHold.Seconds()))}, "resources": map[string]any{"limits": map[string]any{"memory": "48Mi"}}}},
	}
	for _, t := range all.templates {
		templates = append(templates, t)
	}
	spec := map[string]any{
		"entrypoint":            "main",
		"activeDeadlineSeconds": int(standinsHold.Seconds()),
		"parallelism":           20,
		"templates":             templates,
	}
	if len(all.volumes) > 0 {
		var vols []any
		for _, v := range all.volumes {
			vols = append(vols, v)
		}
		spec["volumes"] = vols
	}
	return map[string]any{
		"apiVersion": "argoproj.io/v1alpha1",
		"kind":       "Workflow",
		"metadata": map[string]any{
			"generateName": "library-standins-",
			"labels":       map[string]any{"dagweave.io/verify": "library-standins"},
		},
		"spec": spec,
	}, all, nil
}

// fillAddresses replaces <name> with the stand-in's IP.
func fillAddresses(s string, ips map[string]string) string {
	for n, ip := range ips {
		s = strings.ReplaceAll(s, "<"+n+">", ip)
	}
	return s
}

func (f argoFixtures) standinNames() []string {
	ids := make([]string, 0, len(f.Run))
	for id := range f.Run {
		ids = append(ids, id)
	}
	return f.standinNamesFor(ids)
}

// standinNamesFor are the stand-ins the given entries list, so a run starts only what it needs.
func (f argoFixtures) standinNamesFor(ids []string) []string {
	seen := map[string]bool{}
	for _, id := range ids {
		for _, s := range f.Run[id].Standins {
			seen[s] = true
		}
	}
	var out []string
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func TestStandinsWorkflowIsPinnedAndComplete(t *testing.T) {
	f := loadArgoFixtures(t)
	names := f.standinNames()
	if len(names) == 0 {
		t.Fatal("no run fixture names a stand-in, so this guards nothing")
	}
	wf, tasks, err := standinsWorkflow(names, f.Standins)
	if err != nil {
		t.Fatal(err)
	}
	totalMi := 0
	limit := func(where string, c map[string]any) {
		var mi int
		lim, _ := c["resources"].(map[string]any)["limits"].(map[string]any)
		if _, err := fmt.Sscanf(fmt.Sprint(lim["memory"]), "%dMi", &mi); err != nil {
			t.Errorf("%s has no memory limit in Mi, so nothing bounds it under the CI pods' shared ceiling", where)
		}
		totalMi += mi
	}
	for _, tmpl := range anySlice(wf["spec"].(map[string]any)["templates"]) {
		m := tmpl.(map[string]any)
		for _, sc := range anySlice(m["sidecars"]) {
			limit(fmt.Sprint(m["name"], " sidecar"), sc.(map[string]any))
			if img, _ := sc.(map[string]any)["image"].(string); !strings.Contains(img, "@sha256:") {
				t.Errorf("sidecar of %s runs %q, which is not pinned by digest", m["name"], img)
			}
		}
		c, ok := m["container"].(map[string]any)
		if !ok {
			continue
		}
		limit(fmt.Sprint(m["name"]), c)
		if cmd, _ := c["command"].([]any); len(cmd) == 0 {
			t.Errorf("template %s has no command, so the controller must look the image's entrypoint up in a registry and may never create the pod", m["name"])
		}
		if img, _ := c["image"].(string); !strings.Contains(img, "@sha256:") {
			t.Errorf("template %s runs %q, which is not pinned by digest", m["name"], img)
		}
	}
	for _, d := range tasks.daemons {
		found := false
		for _, tmpl := range tasks.templates {
			if tmpl["name"] != d || tmpl["daemon"] != true {
				continue
			}
			found = true
			if _, ok := tmpl["container"].(map[string]any)["readinessProbe"]; !ok {
				t.Errorf("daemon %s has no readiness probe, so an entry would start before it listens", d)
			}
		}
		if !found {
			t.Errorf("daemon task %s has no daemon template", d)
		}
	}
	if totalMi > standinsMemoryBudgetMi {
		t.Errorf("the stand-ins' memory limits add up to %dMi, over the %dMi they may take of the CI pods' 4G ceiling", totalMi, standinsMemoryBudgetMi)
	}
	t.Logf("stand-in memory limits: %dMi of %dMi", totalMi, standinsMemoryBudgetMi)
}

// cosignKeys makes the key pair ci-sbom-sign-image signs with by running cosign itself, and stores it as the cosign-key Secret.
// The entry signs what ci-build-push-image pushed to the registry stand-in; the entries run in id order, so that image is there.
func (c *argoClient) cosignKeys(img string) error {
	if img == "" {
		return fmt.Errorf("no image named cosign under standins in argo-fixtures.json")
	}
	keys := map[string]any{"name": "keys", "mountPath": "/keys"}
	spec := map[string]any{
		"entrypoint":            "main",
		"activeDeadlineSeconds": 300,
		"volumes":               []any{map[string]any{"name": "keys", "emptyDir": map[string]any{}}},
		"templates": []any{map[string]any{
			"name": "main",
			"container": map[string]any{
				"image":        img,
				"command":      []any{"cosign", "generate-key-pair"},
				"workingDir":   "/keys",
				"env":          []any{envVar("COSIGN_PASSWORD", "ci")},
				"volumeMounts": []any{keys},
				"resources":    map[string]any{"limits": map[string]any{"memory": "128Mi"}},
			},
			"outputs": map[string]any{"parameters": []any{
				map[string]any{"name": "private", "valueFrom": map[string]any{"path": "/keys/cosign.key"}},
				map[string]any{"name": "public", "valueFrom": map[string]any{"path": "/keys/cosign.pub"}},
			}},
		}},
	}
	w, err := c.runSpec("library-cosign-keys-", spec, false, 10*time.Minute)
	if err != nil {
		return err
	}
	got := map[string]string{"COSIGN_PASSWORD": "ci"}
	for _, n := range w.Status.Nodes {
		for _, p := range n.Outputs.Parameters {
			switch p.Name {
			case "private":
				got["COSIGN_PRIVATE_KEY"] = p.Value
			case "public":
				got["COSIGN_PUBLIC_KEY"] = p.Value
			}
		}
	}
	if got["COSIGN_PRIVATE_KEY"] == "" || got["COSIGN_PUBLIC_KEY"] == "" {
		return fmt.Errorf("cosign wrote no key pair to its outputs")
	}
	return c.putSecret("cosign-key", got)
}

// check runs one of an entry's checks as its own Workflow.
func (c *argoClient) check(id string, i int, ck runCheck, images, ips map[string]string) error {
	img := images[ck.Image]
	if img == "" {
		return fmt.Errorf("%s: check %d names image %q, which is not under standins", id, i, ck.Image)
	}
	var env []any
	for k, v := range ck.Env {
		env = append(env, envVar(k, fillAddresses(v, ips)))
	}
	spec := map[string]any{
		"entrypoint":            "main",
		"activeDeadlineSeconds": 300,
		"templates": []any{map[string]any{"name": "main", "container": map[string]any{
			"image":     img,
			"command":   []any{"sh", "-c"},
			"args":      []any{fillAddresses(ck.Script, ips)},
			"env":       env,
			"resources": map[string]any{"limits": map[string]any{"memory": "128Mi"}},
		}}},
	}
	if _, err := c.runSpec(fmt.Sprintf("library-check-%s-%d-", strings.ReplaceAll(id, "_", "-"), i), spec, false, 10*time.Minute); err != nil {
		return fmt.Errorf("%s check %d: %w", id, i, err)
	}
	return nil
}

// logTail is the last of the main container's logs of every pod in the Workflow, for a failure message.
func (c *argoClient) logTail(wf string) string {
	req, err := http.NewRequest("GET", c.base+"/api/v1/workflows/"+argoNamespace+"/"+wf+"/log?logOptions.container=main&logOptions.tailLines=40", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return "logs: " + err.Error()
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		var l struct {
			Result struct{ Content, PodName string } `json:"result"`
		}
		if json.Unmarshal([]byte(line), &l) == nil && l.Result.Content != "" {
			out = append(out, l.Result.PodName+": "+l.Result.Content)
		}
	}
	if len(out) > 60 {
		out = out[len(out)-60:]
	}
	return strings.Join(out, "\n")
}

// The stand-ins start in order, each only once the one before it has settled, and a pod stuck on a
// reserved container name takes the Workflow down and starts it again once, not twice.
func TestStartStandinsOneAtATimeAndRestartsAWedgedPodOnce(t *testing.T) {
	f := loadArgoFixtures(t)
	names := []string{"httpbin", "fake"}
	// run serves an argo-server and a kube API in which the Workflows in wedged have a wedged httpbin pod,
	// and a stand-in node exists only once its gate has been resumed. It returns what it saw.
	run := func(t *testing.T, wedged map[string]string) (ips, failed map[string]string, events []string) {
		t.Helper()
		var mu sync.Mutex
		opened := map[string]map[string]bool{}
		tried := map[string]bool{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			wfName := func() string {
				p := strings.Split(r.URL.Path, "/")
				for i, e := range p {
					if e == "workflows" && i+2 < len(p) {
						return p[i+2]
					}
				}
				return ""
			}
			switch {
			case r.Method == "POST" && strings.Contains(r.URL.Path, "/workflows/"):
				name := fmt.Sprintf("library-standins-%d", len(opened)+1)
				opened[name] = map[string]bool{}
				events = append(events, "create "+name)
				fmt.Fprintf(w, `{"metadata":{"name":%q}}`, name)
			case r.Method == "POST", r.Method == "PATCH":
				fmt.Fprint(w, `{}`)
			case r.Method == "PUT" && !tried[wfName()]:
				// The first try finds no gate yet, as it does right after the Workflow is created.
				tried[wfName()] = true
				http.Error(w, `{"message":"currently, set only targets suspend nodes: no suspend nodes matching nodeFieldSelector"}`, 500)
			case r.Method == "PUT":
				var body struct{ NodeFieldSelector string }
				_ = json.NewDecoder(r.Body).Decode(&body)
				gate := strings.TrimPrefix(body.NodeFieldSelector, "displayName=gate-")
				opened[wfName()][gate] = true
				events = append(events, "open "+wfName()+" "+gate)
				fmt.Fprint(w, `{}`)
			case r.Method == "DELETE":
				events = append(events, "delete "+wfName())
				fmt.Fprint(w, `{}`)
			case strings.HasSuffix(r.URL.Path, "/events"):
				var items []string
				for name, how := range wedged {
					if how == "events" {
						items = append(items, fmt.Sprintf(`{"reason":"Failed","message":"%s \"main_x_1\" is reserved","involvedObject":{"name":"%s-httpbin-123"}}`, reservedName, name))
					}
				}
				fmt.Fprintf(w, `{"items":[%s]}`, strings.Join(items, ","))
			case strings.Contains(r.URL.Path, "/pods"):
				name := strings.TrimPrefix(r.URL.Query().Get("labelSelector"), "workflows.argoproj.io/workflow=")
				if wedged[name] == "events" {
					// No reason on the init container, as the kubelet gives when it cannot create it.
					fmt.Fprintf(w, `{"items":[{"metadata":{"annotations":{"workflows.argoproj.io/node-name":"%s.httpbin"}},"status":{"phase":"Pending","initContainerStatuses":[{"state":{"waiting":{}}}]}}]}`, name)
					return
				}
				if wedged[name] == "" {
					fmt.Fprint(w, `{"items":[]}`)
					return
				}
				fmt.Fprintf(w, `{"items":[{"metadata":{"annotations":{"workflows.argoproj.io/node-name":"%s.httpbin"}},"status":{"phase":"Pending","initContainerStatuses":[{"state":{"waiting":{"reason":"CreateContainerError","message":"%s \"main_x_1\" is reserved for \"abc\""}}}]}}]}`, name, reservedName)
			default:
				name := wfName()
				var nodes []string
				for _, n := range names {
					switch {
					case !opened[name][n]:
					case n == "httpbin" && wedged[name] != "":
						nodes = append(nodes, `"`+n+`":{"displayName":"`+n+`","type":"Pod","phase":"Pending"}`)
					default:
						nodes = append(nodes, `"`+n+`":{"displayName":"`+n+`","type":"Pod","phase":"Running","podIP":"10.1.2.3"}`)
					}
				}
				fmt.Fprintf(w, `{"metadata":{"name":%q},"status":{"phase":"Running","nodes":{%s}}}`, name, strings.Join(nodes, ","))
			}
		}))
		t.Cleanup(srv.Close)
		oldKube, oldPoll, oldIn, oldEv := kubeAPI, standinPoll, standinReadyIn, standinEventsAfter
		kubeAPI, standinPoll, standinReadyIn, standinEventsAfter = srv.URL, time.Millisecond, 2*time.Second, 0
		t.Cleanup(func() { kubeAPI, standinPoll, standinReadyIn, standinEventsAfter = oldKube, oldPoll, oldIn, oldEv })
		c := &argoClient{base: srv.URL, token: "t", http: srv.Client()}
		ips, failed = c.startStandins(t, f, names)
		return ips, failed, events
	}
	t.Run("in order", func(t *testing.T) {
		ips, failed, events := run(t, nil)
		want := "create library-standins-1,open library-standins-1 httpbin,open library-standins-1 fake"
		if got := strings.Join(events, ","); got != want || len(ips) != 2 || len(failed) != 0 {
			t.Errorf("events %q, ips %v, failed %v; want %q and both ready", got, ips, failed, want)
		}
	})
	t.Run("wedged once", func(t *testing.T) {
		ips, failed, events := run(t, map[string]string{"library-standins-1": "pod"})
		want := "create library-standins-1,open library-standins-1 httpbin,delete library-standins-1," +
			"create library-standins-2,open library-standins-2 httpbin,open library-standins-2 fake"
		if got := strings.Join(events, ","); got != want || len(ips) != 2 || len(failed) != 0 {
			t.Errorf("events %q, ips %v, failed %v; want %q and both ready", got, ips, failed, want)
		}
	})
	t.Run("wedged, seen only in the events", func(t *testing.T) {
		ips, failed, events := run(t, map[string]string{"library-standins-1": "events"})
		if len(ips) != 2 || len(failed) != 0 || !strings.Contains(strings.Join(events, ","), "delete library-standins-1,create library-standins-2") {
			t.Errorf("events %q, ips %v, failed %v; want a restart and both ready", strings.Join(events, ","), ips, failed)
		}
	})
	t.Run("wedged twice", func(t *testing.T) {
		ips, failed, events := run(t, map[string]string{"library-standins-1": "pod", "library-standins-2": "pod"})
		want := "create library-standins-1,open library-standins-1 httpbin,delete library-standins-1," +
			"create library-standins-2,open library-standins-2 httpbin,open library-standins-2 fake"
		if got := strings.Join(events, ","); got != want || len(ips) != 1 || !strings.Contains(failed["httpbin"], reservedName) {
			t.Errorf("events %q, ips %v, failed %v; want one restart, httpbin failed and fake ready", got, ips, failed)
		}
	})
}

// standinReport is what a failed entry leaves to read about the stand-ins it used, taken before they are
// removed: each one's node, then every container of its pod with the restarts, why it last ended and
// the last 50 lines of its log. No stand-in pod logs survived the full run that failed ten entries.
func (c *argoClient) standinReport(wf string, names []string) string {
	const tail = 50
	if wf == "" {
		return "no stand-ins Workflow was started"
	}
	var w struct {
		Status struct {
			Nodes map[string]argoNode `json:"nodes"`
		} `json:"status"`
	}
	var out []string
	if err := c.do("GET", "/api/v1/workflows/"+argoNamespace+"/"+wf, nil, &w); err != nil {
		out = append(out, "workflow "+wf+": "+err.Error())
	}
	var pods struct {
		Items []struct {
			Metadata struct {
				Name        string            `json:"name"`
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
			Status struct {
				Phase      string `json:"phase"`
				Containers []struct {
					Name         string `json:"name"`
					Ready        bool   `json:"ready"`
					RestartCount int    `json:"restartCount"`
					State        struct {
						Running    *struct{}                         `json:"running"`
						Waiting    *struct{ Reason, Message string } `json:"waiting"`
						Terminated *struct {
							Reason   string
							ExitCode int `json:"exitCode"`
						} `json:"terminated"`
					} `json:"state"`
					LastState struct {
						Terminated *struct {
							Reason   string
							ExitCode int `json:"exitCode"`
						} `json:"terminated"`
					} `json:"lastState"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	podsErr := c.doAt(kubeAPI, "application/json", "GET", "/api/v1/namespaces/"+argoNamespace+"/pods?labelSelector=workflows.argoproj.io/workflow%3D"+wf, nil, &pods)
	if podsErr != nil {
		out = append(out, "pods: "+podsErr.Error())
	}
	for _, n := range names {
		out = append(out, "== stand-in "+n)
		for id, nd := range w.Status.Nodes {
			if nd.DisplayName == n {
				out = append(out, fmt.Sprintf("node %s: phase=%s ip=%s message=%q", id, nd.Phase, nd.PodIP, nd.Message))
			}
		}
		for _, p := range pods.Items {
			full := p.Metadata.Annotations["workflows.argoproj.io/node-name"]
			if full[strings.LastIndex(full, ".")+1:] != n {
				continue
			}
			out = append(out, fmt.Sprintf("pod %s: phase=%s", p.Metadata.Name, p.Status.Phase))
			for _, cs := range p.Status.Containers {
				line := fmt.Sprintf("container %s: ready=%v restarts=%d", cs.Name, cs.Ready, cs.RestartCount)
				switch {
				case cs.State.Waiting != nil:
					line += " waiting=" + cs.State.Waiting.Reason
				case cs.State.Terminated != nil:
					line += fmt.Sprintf(" terminated=%s exit=%d", cs.State.Terminated.Reason, cs.State.Terminated.ExitCode)
				case cs.State.Running != nil:
					line += " running"
				}
				if lt := cs.LastState.Terminated; lt != nil {
					line += fmt.Sprintf(" lastTerminated=%s exit=%d", lt.Reason, lt.ExitCode)
				}
				out = append(out, line)
				if cs.Name == "wait" || cs.Name == "init" {
					continue
				}
				lines, err := c.containerLog(wf, p.Metadata.Name, cs.Name, tail)
				if err != nil {
					out = append(out, "  log "+cs.Name+": "+err.Error())
				}
				for _, l := range lines {
					out = append(out, "  | "+l)
				}
			}
		}
	}
	return strings.Join(out, "\n")
}

// containerLog is the last n lines of one container's log, read through argo-server.
func (c *argoClient) containerLog(wf, pod, container string, n int) ([]string, error) {
	req, err := http.NewRequest("GET", fmt.Sprintf("%s/api/v1/workflows/%s/%s/log?podName=%s&logOptions.container=%s&logOptions.tailLines=%d", c.base, argoNamespace, wf, pod, container, n), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s: %.200s", resp.Status, data)
	}
	var lines []string
	for _, line := range strings.Split(string(data), "\n") {
		var l struct {
			Result struct{ Content string } `json:"result"`
		}
		if json.Unmarshal([]byte(line), &l) == nil && l.Result.Content != "" {
			lines = append(lines, l.Result.Content)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}

// reportStandinsIfFailed logs the stand-ins' state when the entry has failed. It is deferred in the entry, so it
// runs before the stand-ins are cleaned up.
func (c *argoClient) reportStandinsIfFailed(t *testing.T, names []string) {
	if t.Failed() {
		t.Logf("STAND-IN REPORT after the failure (Workflow %s):\n%s", c.standinWF, c.standinReport(c.standinWF, names))
	}
}

// A failed entry's report holds each stand-in's pod status, its restarts and why it last ended, and exactly the last 50 log lines.
func TestStandinReportHoldsPodStatusRestartsAndLastFiftyLines(t *testing.T) {
	var logs []string
	for i := 1; i <= 80; i++ {
		logs = append(logs, fmt.Sprintf(`{"result":{"content":"line %d","podName":"sw-1-postgres-77"}}`, i))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/log"):
			if r.URL.Query().Get("podName") != "sw-1-postgres-77" || r.URL.Query().Get("logOptions.container") != "main" {
				http.Error(w, "wrong pod or container", 400)
				return
			}
			fmt.Fprint(w, strings.Join(logs, "\n"))
		case strings.HasSuffix(r.URL.Path, "/pods"):
			fmt.Fprint(w, `{"items":[{"metadata":{"name":"sw-1-postgres-77","annotations":{"workflows.argoproj.io/node-name":"sw-1.postgres"}},
			 "status":{"phase":"Running","containerStatuses":[
			  {"name":"wait","ready":true,"restartCount":0,"state":{"running":{}}},
			  {"name":"main","ready":false,"restartCount":3,"state":{"waiting":{"reason":"CrashLoopBackOff"}},"lastState":{"terminated":{"reason":"OOMKilled","exitCode":137}}}]}}]}`)
		default:
			fmt.Fprint(w, `{"status":{"nodes":{"sw-1-postgres-77":{"displayName":"postgres","type":"Pod","phase":"Running","podIP":"10.1.2.3"}}}}`)
		}
	}))
	defer srv.Close()
	old := kubeAPI
	kubeAPI = srv.URL
	defer func() { kubeAPI = old }()
	c := &argoClient{base: srv.URL, token: "t", http: srv.Client()}
	got := c.standinReport("sw-1", []string{"postgres"})
	for _, want := range []string{"stand-in postgres", "ip=10.1.2.3", "pod sw-1-postgres-77: phase=Running",
		"container main: ready=false restarts=3 waiting=CrashLoopBackOff lastTerminated=OOMKilled exit=137", "| line 31\n", "| line 80"} {
		if !strings.Contains(got+"\n", want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "| line 30\n") || strings.Count(got, "  | line ") != 50 {
		t.Errorf("report should hold exactly the last 50 log lines:\n%s", got)
	}
}
