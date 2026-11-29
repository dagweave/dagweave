// What the cluster entries need beyond a namespace of seeds: a throwaway API server for the
// entry that needs cluster-wide verbs, Secrets the entry reads, and the logs of the pods an entry starts.

package marketplace

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	fakeNamespace  = "verify-fake"
	fakeKubeconfig = "fake-kubeconfig"
	// fakeBase reaches the throwaway API server through the real one's services proxy, so the harness needs
	// no route to a pod and a run from outside the cluster works the same.
	fakeBase = "/api/v1/namespaces/" + fakeNamespace + "/services/https:fake-apiserver:6443/proxy"
)

// fakeToken is what the entry's kubeconfig sends: kubectl asks for a user name when its kubeconfig names no credentials.
const fakeToken = "fake-admin-token"

// fakeABAC lets every caller do everything. AlwaysAllow cannot be used: the API server then turns anonymous
// authentication off, and the harness reaches this server through the real one's services proxy, which sends no credentials.
const fakeABAC = `{"apiVersion":"abac.authorization.kubernetes.io/v1beta1","kind":"Policy","spec":{"group":"system:unauthenticated","nonResourcePath":"*","resource":"*","apiGroup":"*","namespace":"*"}}
{"apiVersion":"abac.authorization.kubernetes.io/v1beta1","kind":"Policy","spec":{"group":"system:authenticated","nonResourcePath":"*","resource":"*","apiGroup":"*","namespace":"*"}}
`

// fakePKI is the service-account key pair the throwaway API server insists on.
func fakePKI() (priv, pub string, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", "", err
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})), nil
}

// withFiles replaces a ConfigMap value written as file:NAME with the contents of argo-cluster/NAME, and the
// key pair of fake-pki, which is made fresh for every run.
func withFiles(docs []map[string]any) error {
	for _, d := range docs {
		if d["kind"] != "ConfigMap" {
			continue
		}
		data, _ := d["data"].(map[string]any)
		for k, v := range data {
			if s, ok := v.(string); ok && strings.HasPrefix(s, "file:") {
				raw, err := os.ReadFile(filepath.Join("argo-cluster", strings.TrimPrefix(s, "file:")))
				if err != nil {
					return err
				}
				data[k] = string(raw)
			}
		}
		if docName(d) == "fake-pki" {
			priv, pub, err := fakePKI()
			if err != nil {
				return err
			}
			d["data"] = map[string]any{"sa.key": priv, "sa.pub": pub, "abac.jsonl": fakeABAC, "tokens.csv": fakeToken + ",fake-admin,fake-admin\n"}
		}
	}
	return nil
}

func (c *argoClient) kubeFake(method, path string, body, out any) error {
	return c.kube(method, fakeBase+path, body, out)
}

var fakeKinds = map[string]string{
	"Node":                     "/api/v1/nodes",
	"Pod":                      "/api/v1/namespaces/%s/pods",
	"Namespace":                "/api/v1/namespaces",
	"Deployment":               "/apis/apps/v1/namespaces/%s/deployments",
	"CustomResourceDefinition": "/apis/apiextensions.k8s.io/v1/customresourcedefinitions",
	"Backup":                   "/apis/velero.io/v1/namespaces/%s/backups",
}

// startFake runs the throwaway API server, waits until its node is Ready, seeds it, and points the entry's
// pods at it with a kubeconfig. The returned function removes it all again.
func (c *argoClient) startFake(f argoFixtures, e clusterEntry) (func(), error) {
	stop := func() {
		_ = c.doAt(kubeAPI, "application/json", "DELETE", "/api/v1/namespaces/"+argoNamespace+"/configmaps/"+fakeKubeconfig, nil, nil)
		c.mainPatch, c.podVolumes = nil, nil
		_ = c.emptyNamespace(fakeNamespace, clusterEntry{})
	}
	if err := c.emptyNamespace(fakeNamespace, clusterEntry{}); err != nil {
		return stop, err
	}
	docs, err := clusterEntry{Seeds: []string{"fakecluster.yaml"}}.seedDocs(f)
	if err != nil {
		return stop, err
	}
	if err := c.seed(fakeNamespace, docs); err != nil {
		return stop, err
	}
	deadline := time.Now().Add(8 * time.Minute)
	for {
		if _, err := c.text(fakeBase + "/readyz"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			return stop, fmt.Errorf("the throwaway API server did not answer /readyz in three minutes")
		}
		time.Sleep(3 * time.Second)
	}
	seeds, err := clusterEntry{Seeds: e.FakeSeeds}.seedDocs(f)
	if err != nil {
		return stop, err
	}
	for _, d := range seeds {
		kind, _ := d["kind"].(string)
		tmpl, ok := fakeKinds[kind]
		if !ok {
			return stop, fmt.Errorf("fake seed kind %q is not one the harness knows", kind)
		}
		md, _ := d["metadata"].(map[string]any)
		ns, _ := md["namespace"].(string)
		if err := c.kubeFake("POST", inNS(tmpl, ns), d, nil); err != nil {
			return stop, fmt.Errorf("fake seed %s/%s: %w", kind, docName(d), err)
		}
		if kind == "CustomResourceDefinition" {
			time.Sleep(4 * time.Second) // until the kind is served
		}
		if st, ok := d["status"]; ok && kind != "Node" && kind != "Pod" {
			if err := c.kubeFake("PATCH", inNS(tmpl, ns)+"/"+docName(d)+"/status", map[string]any{"status": st}, nil); err != nil {
				return stop, fmt.Errorf("fake seed status %s/%s: %w", kind, docName(d), err)
			}
		}
	}
	for _, d := range seeds {
		if d["kind"] != "Node" {
			continue
		}
		for {
			var n map[string]any
			if err := c.kubeFake("GET", "/api/v1/nodes/"+docName(d), nil, &n); err == nil {
				if v, ok := pointer(n, "/status/conditions/*/status"); ok && strings.Contains(strings.Join(v, ","), "True") {
					break
				}
			}
			if time.Now().After(deadline) {
				return stop, fmt.Errorf("node %s never became Ready in the throwaway cluster", docName(d))
			}
			time.Sleep(2 * time.Second)
		}
	}
	kc := "apiVersion: v1\nkind: Config\nclusters:\n- name: fake\n  cluster:\n    server: https://fake-apiserver." + fakeNamespace +
		".svc:6443\n    insecure-skip-tls-verify: true\ncontexts:\n- name: fake\n  context:\n    cluster: fake\n    user: anonymous\ncurrent-context: fake\nusers:\n- name: anonymous\n  user:\n    token: " + fakeToken + "\n"
	cm := map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": fakeKubeconfig}, "data": map[string]any{"kubeconfig": kc}}
	err = c.doAt(kubeAPI, "application/json", "POST", "/api/v1/namespaces/"+argoNamespace+"/configmaps", cm, nil)
	if err != nil && strings.Contains(err.Error(), ": 409 ") {
		err = c.doAt(kubeAPI, "application/merge-patch+json", "PATCH", "/api/v1/namespaces/"+argoNamespace+"/configmaps/"+fakeKubeconfig, cm, nil)
	}
	if err != nil {
		return stop, err
	}
	c.mainPatch = map[string]any{
		"env":          []any{envVar("KUBECONFIG", "/fake/kubeconfig")},
		"volumeMounts": []any{map[string]any{"name": "fake-kubeconfig", "mountPath": "/fake", "readOnly": true}},
	}
	c.podVolumes = []any{map[string]any{"name": "fake-kubeconfig", "configMap": map[string]any{"name": fakeKubeconfig}}}
	return stop, nil
}

// firstNode is the one node of the test cluster.
func (c *argoClient) firstNode() (string, error) {
	var l kubeList
	if err := c.kube("GET", "/api/v1/nodes", nil, &l); err != nil {
		return "", err
	}
	if len(l.Items) == 0 {
		return "", fmt.Errorf("the cluster lists no node")
	}
	return l.Items[0].Metadata.Name, nil
}

// text fetches a plain-text body, which is what a pod log is.
func (c *argoClient) text(path string) (string, error) {
	req, err := http.NewRequest("GET", kubeAPI+path, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("GET %s: %d %s", path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return string(b), nil
}

// podLogs keeps the log of every pod in a namespace, because the pod an entry starts may be deleted before
// the test looks: kube-bench's Job is removed by the entry's own last step.
type podLogs struct {
	mu   sync.Mutex
	logs map[string]string
	done map[string]bool
}

func newPodLogs() *podLogs { return &podLogs{logs: map[string]string{}, done: map[string]bool{}} }

func (p *podLogs) collect(c *argoClient, ns string) {
	var pods struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		} `json:"items"`
	}
	if c.kube("GET", "/api/v1/namespaces/"+ns+"/pods", nil, &pods) != nil {
		return
	}
	for _, it := range pods.Items {
		key := ns + "/" + it.Metadata.Name
		p.mu.Lock()
		skip := p.done[key]
		p.mu.Unlock()
		if skip || it.Status.Phase == "Pending" {
			continue
		}
		txt, err := c.text("/api/v1/namespaces/" + ns + "/pods/" + it.Metadata.Name + "/log")
		if err != nil {
			continue
		}
		p.mu.Lock()
		p.logs[key] = txt
		p.done[key] = it.Status.Phase == "Succeeded" || it.Status.Phase == "Failed"
		p.mu.Unlock()
	}
}

// has says whether one pod's log holds every string in order.
func (p *podLogs) has(contains []string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, txt := range p.logs {
		at, ok := 0, true
		for _, s := range contains {
			i := strings.Index(txt[at:], s)
			if i < 0 {
				ok = false
				break
			}
			at += i + len(s)
		}
		if ok {
			return true
		}
	}
	return false
}

// operate plays the operators for an entry until stop closes: each object that matches a rule gets what the
// operator would give it, once.
func (c *argoClient) operate(e clusterEntry, f argoFixtures, stop chan struct{}) {
	patched := map[string]bool{}
	do := func(fake bool, method, path string, body, out any) error {
		if fake {
			return c.kubeFake(method, path, body, out)
		}
		return c.kube(method, path, body, out)
	}
	for {
		for _, op := range e.Operator {
			var l struct {
				Items []map[string]any `json:"items"`
			}
			list := e.fill(f, op.List)
			if do(op.Fake, "GET", list, nil, &l) != nil {
				continue
			}
			for _, it := range l.Items {
				name := docName(it)
				_, has := pointer(it, op.When)
				if patched[list+name] || (op.Equals == "" && has) {
					continue
				}
				if op.Equals != "" {
					v, _ := pointer(it, op.When)
					if !has || !strings.Contains(strings.Join(v, ","), op.Equals) {
						continue
					}
				}
				for _, cr := range op.Create {
					_ = do(op.Fake, "POST", e.fill(f, cr.Path), e.fillAny(f, cr.Body), nil)
				}
				if err := do(op.Fake, "PATCH", list+"/"+name+"/status", map[string]any{"status": e.fillAny(f, op.Status)}, nil); err == nil {
					patched[list+name] = true
				}
			}
		}
		select {
		case <-stop:
			return
		case <-time.After(time.Second):
		}
	}
}
