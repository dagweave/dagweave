// One-click right-sizing: a recommendation on the run detail, sized from the
// peaks of recent runs, and the endpoint that applies it where the template
// lives.
package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	apiv1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/git"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// The sizing rules. Each number is sized from the peak of recent runs.
const (
	rightsizeRuns        = 5   // newest Succeeded runs with peaks that count
	rightsizeMinRuns     = 3   // a template seen in fewer gets no recommendation
	rightsizeScan        = 10  // Succeeded runs read to find those five
	rightsizeAdoptedScan = 200 // adopted rows read to find this run's siblings

	memHeadroomPct   = 30
	cpuHeadroomPct   = 20
	limitHeadroomPct = 50
	lowerAtMostPct   = 70 // a smaller cut than this is not worth a change
	nearLimitPct     = 90

	memStep  = 16 << 20 // bytes
	memFloor = 32 << 20
	cpuStep  = 10_000_000 // nanocores, so 10m
	cpuFloor = 10_000_000
)

// The suffix Kubernetes adds for generateName, five of these characters, or the
// unix time a CronWorkflow names each run with. What is left names whatever
// keeps starting the run.
var argoGeneratedSuffix = regexp.MustCompile(`-([bcdfghjklmnpqrstvwxz2456789]{5}|[0-9]{8,})$`)

func argoStem(name string) string { return argoGeneratedSuffix.ReplaceAllString(name, "") }

// runNodeRecommendation is what the template a step ran should ask for, and the
// runs behind it. Target is where one click lands it, and is absent when
// Dagweave holds no copy it can edit, so the viewer offers a snippet instead.
type runNodeRecommendation struct {
	Template    string              `json:"template"`
	TemplateRef *runNodeTemplateRef `json:"templateRef,omitempty"`
	Requests    *runResourceQty     `json:"requests,omitempty"`
	Limits      *runResourceQty     `json:"limits,omitempty"`
	Basis       rightsizeBasis      `json:"basis"`
	Target      *rightsizeTarget    `json:"target,omitempty"`
}

type rightsizeBasis struct {
	Peak        runResourceQty `json:"peak"`
	Runs        int            `json:"runs"`
	HeadroomPct rightsizePct   `json:"headroomPct"`
}

type rightsizePct struct {
	CPU    int `json:"cpu,omitempty"`
	Memory int `json:"memory,omitempty"`
}

type rightsizeTarget struct {
	WorkflowID string            `json:"workflowId"`
	Name       string            `json:"name"`
	Kind       string            `json:"kind,omitempty"`
	Template   string            `json:"template"`
	Version    string            `json:"version"`
	Git        *store.SummaryGit `json:"git,omitempty"`
	CanApply   bool              `json:"canApply"`
	Reason     string            `json:"reason,omitempty"`
}

// amounts is memory in bytes and cpu in nanocores, with whether each was
// reported at all.
type amounts struct {
	mem, cpu       int64
	hasMem, hasCPU bool
}

func parseAmounts(q *runResourceQty) amounts {
	var a amounts
	if q == nil {
		return a
	}
	if v, err := resource.ParseQuantity(q.Memory); err == nil {
		a.mem, a.hasMem = v.Value(), true
	}
	if v, err := resource.ParseQuantity(q.CPU); err == nil {
		a.cpu, a.hasCPU = v.ScaledValue(resource.Nano), true
	}
	return a
}

func (a *amounts) raise(b amounts) {
	if b.hasMem && (!a.hasMem || b.mem > a.mem) {
		a.mem, a.hasMem = b.mem, true
	}
	if b.hasCPU && (!a.hasCPU || b.cpu > a.cpu) {
		a.cpu, a.hasCPU = b.cpu, true
	}
}

// templateKey is a template and the WorkflowTemplate it lives in, "" for the
// run's own workflow.
type templateKey struct {
	wft     string
	cluster bool
	name    string
}

// templateSample is one run's view of one template: the largest peak over the
// steps that ran it, and what they asked for.
type templateSample struct {
	peak, requests, limits amounts
}

// nodeTemplateKey names the template a step ran and where it lives. A step
// inside a WorkflowTemplate that a templateRef called carries only its own
// template's name, so the nearest ancestor with a templateRef says which
// WorkflowTemplate.
func nodeTemplateKey(n runNode, byID map[string]runNode) (templateKey, bool) {
	if ref := n.TemplateRef; ref != nil {
		return templateKey{wft: ref.Name, cluster: ref.ClusterScope, name: ref.Template}, ref.Template != ""
	}
	if n.TemplateName == "" {
		return templateKey{}, false
	}
	seen := map[string]bool{n.ID: true}
	for id := n.ParentID; id != "" && !seen[id]; {
		seen[id] = true
		parent, ok := byID[id]
		if !ok {
			break
		}
		if ref := parent.TemplateRef; ref != nil {
			return templateKey{wft: ref.Name, cluster: ref.ClusterScope, name: n.TemplateName}, true
		}
		id = parent.ParentID
	}
	return templateKey{name: n.TemplateName}, true
}

// runSamples reads a run's steps into one sample per template. A step with no
// peak adds nothing, so a run from an older connector reads as empty.
func runSamples(nodes []runNode) map[templateKey]templateSample {
	byID := make(map[string]runNode, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	out := map[templateKey]templateSample{}
	for _, n := range nodes {
		if n.Resources == nil || n.Resources.Peak == nil {
			continue
		}
		key, ok := nodeTemplateKey(n, byID)
		if !ok {
			continue
		}
		s, seen := out[key]
		s.peak.raise(parseAmounts(n.Resources.Peak))
		if !seen {
			s.requests = parseAmounts(n.Resources.Requests)
			s.limits = parseAmounts(n.Resources.Limits)
		}
		out[key] = s
	}
	return out
}

// recommend applies the rules to one template's samples, newest first. The
// newest sample says what the template asks for now. nil means too few runs or
// nothing worth changing.
func recommend(samples []templateSample) *runNodeRecommendation {
	if len(samples) < rightsizeMinRuns {
		return nil
	}
	var peak amounts
	for _, s := range samples {
		peak.raise(s.peak)
	}
	now := samples[0]
	var req, lim runResourceQty
	var pct rightsizePct
	if peak.hasMem {
		switch {
		case now.limits.mem > 0 && peak.mem*100 >= now.limits.mem*nearLimitPct:
			lim.Memory = memQty(sized(peak.mem, limitHeadroomPct, memStep, memFloor))
			pct.Memory = limitHeadroomPct
		case now.requests.mem > 0:
			if v := sized(peak.mem, memHeadroomPct, memStep, memFloor); v*100 <= now.requests.mem*lowerAtMostPct {
				req.Memory, pct.Memory = memQty(v), memHeadroomPct
			}
		}
	}
	if peak.hasCPU {
		switch {
		case now.limits.cpu > 0 && peak.cpu*100 >= now.limits.cpu*nearLimitPct:
			lim.CPU = cpuQty(sized(peak.cpu, limitHeadroomPct, cpuStep, cpuFloor))
			pct.CPU = limitHeadroomPct
		case now.requests.cpu > 0:
			if v := sized(peak.cpu, cpuHeadroomPct, cpuStep, cpuFloor); v*100 <= now.requests.cpu*lowerAtMostPct {
				req.CPU, pct.CPU = cpuQty(v), cpuHeadroomPct
			}
		}
	}
	none := runResourceQty{}
	if req == none && lim == none {
		return nil
	}
	rec := &runNodeRecommendation{Basis: rightsizeBasis{Peak: peakQty(peak), Runs: len(samples), HeadroomPct: pct}}
	if req != none {
		rec.Requests = &req
	}
	if lim != none {
		rec.Limits = &lim
	}
	return rec
}

// sized is v plus pct percent, rounded up to a whole step and to at least floor.
func sized(v int64, pct int, step, floor int64) int64 {
	v = (v*int64(100+pct) + 99) / 100
	v = (v + step - 1) / step * step
	return max(v, floor)
}

func memQty(bytes int64) string { return resource.NewQuantity(bytes, resource.BinarySI).String() }

func cpuQty(nanos int64) string {
	return resource.NewMilliQuantity(nanos/1_000_000, resource.DecimalSI).String()
}

// peakQty reads a peak the way the run view shows usage: whole Mi and whole m,
// rounded up.
func peakQty(a amounts) runResourceQty {
	var q runResourceQty
	if a.hasMem {
		q.Memory = fmt.Sprintf("%dMi", (a.mem+(1<<20)-1)>>20)
	}
	if a.hasCPU {
		q.CPU = fmt.Sprintf("%dm", (a.cpu+999_999)/1_000_000)
	}
	return q
}

// attachRecommendations puts a recommendation on each step of a finished run
// whose template has one, or returns the error that kept the workflow list from
// being read. A live run gets none, because its event frames carry nodes without
// them, so one would appear and then vanish.
func (s *Server) attachRecommendations(r *http.Request, run store.Run, nodes []runNode) error {
	if s.Runs == nil || !isTerminalRunPhase(run.Phase) {
		return nil
	}
	byID := make(map[string]runNode, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	var history []map[templateKey]templateSample
	read := false
	recs := map[templateKey]*runNodeRecommendation{}
	for i, n := range nodes {
		if n.Resources == nil {
			continue
		}
		key, ok := nodeTemplateKey(n, byID)
		if !ok {
			continue
		}
		rec, done := recs[key]
		if !done {
			if !read {
				history, read = s.peakHistory(r, run), true
			}
			var samples []templateSample
			for _, m := range history {
				if sm, ok := m[key]; ok {
					samples = append(samples, sm)
				}
			}
			if rec = recommend(samples); rec != nil {
				rec.Template = key.name
				if key.wft != "" {
					rec.TemplateRef = &runNodeTemplateRef{Name: key.wft, Template: key.name, ClusterScope: key.cluster}
				}
				target, err := s.rightsizeTarget(r, run, key)
				if err != nil {
					return err
				}
				rec.Target = target
			}
			recs[key] = rec
		}
		nodes[i].Recommendation = rec
	}
	return nil
}

// peakHistory reads the newest Succeeded runs of the same workflow that carry
// peaks, newest first, at most rightsizeRuns of them. An adopted run has no
// workflow, so its siblings are the adopted runs on the same cluster and
// namespace whose Argo names share its stem.
func (s *Server) peakHistory(r *http.Request, run store.Run) []map[templateKey]templateSample {
	owner := s.ownerID(r)
	var rows []store.Run
	var err error
	if run.Adopted {
		rows, err = s.Runs.ListAdoptedRuns(owner, viewerID(r), []string{run.ConnectorID}, rightsizeAdoptedScan, 0, store.RunFilter{})
		stem := argoStem(run.ArgoName)
		rows = slices.DeleteFunc(rows, func(row store.Run) bool {
			return row.Phase != "SUCCEEDED" || row.ArgoNamespace != run.ArgoNamespace || argoStem(row.ArgoName) != stem
		})
		rows = rows[:min(len(rows), rightsizeScan)]
	} else {
		rows, err = s.Runs.ListRunsByWorkflow(owner, run.WorkflowID, "SUCCEEDED", false, time.Time{}, rightsizeScan, 0, nil)
	}
	if err != nil {
		log.Printf("rightsize: runs like %s: %v", run.ID, err)
		return nil
	}
	var out []map[templateKey]templateSample
	for _, row := range rows {
		full := run
		if row.ID != run.ID {
			if full, err = s.Runs.GetRun(row.ID, owner); err != nil {
				continue
			}
		}
		var nodes []runNode
		if json.Unmarshal(full.Nodes, &nodes) != nil {
			continue
		}
		if m := runSamples(nodes); len(m) > 0 {
			out = append(out, m)
			if len(out) == rightsizeRuns {
				break
			}
		}
	}
	return out
}

// rightsizeTarget finds the saved workflow a template change lands in: the
// WorkflowTemplate a templateRef named, the run's own workflow, or the
// WorkflowTemplate that workflow runs by workflowTemplateRef. nil means Dagweave
// has no copy holding that template.
func (s *Server) rightsizeTarget(r *http.Request, run store.Run, key templateKey) (*rightsizeTarget, error) {
	if run.Adopted || run.WorkflowID == "" {
		return nil, nil
	}
	owner := s.ownerID(r)
	id := run.WorkflowID
	if key.wft != "" {
		var err error
		if id, err = s.savedWorkflowTemplate(owner, key.wft, key.cluster); err != nil {
			return nil, err
		}
	}
	if id == "" {
		return nil, nil
	}
	doc, obj, err := store.OwnedWorkflow(s.Store, id, owner)
	if err != nil {
		return nil, nil
	}
	// A workflow that runs a WorkflowTemplate by reference holds none of the templates itself.
	if key.wft == "" && !hasTemplate(doc, key.name) {
		var ref struct {
			Settings struct {
				WorkflowTemplateRef *ir.WorkflowTemplateRef `json:"workflowTemplateRef"`
			} `json:"settings"`
		}
		if json.Unmarshal(doc, &ref) != nil || ref.Settings.WorkflowTemplateRef == nil {
			return nil, nil
		}
		id, err = s.savedWorkflowTemplate(owner, ref.Settings.WorkflowTemplateRef.Name, ref.Settings.WorkflowTemplateRef.ClusterScope)
		if err != nil {
			return nil, err
		}
		if id == "" {
			return nil, nil
		}
		if doc, obj, err = store.OwnedWorkflow(s.Store, id, owner); err != nil {
			return nil, nil
		}
	}
	if !hasTemplate(doc, key.name) {
		return nil, nil
	}
	t := &rightsizeTarget{WorkflowID: id, Name: nameOf(doc), Kind: irKind(doc), Template: key.name, Version: workflowVersion(doc)}
	link, linked, err := s.linkOf(id, owner)
	if err != nil {
		return nil, nil
	}
	if linked {
		t.Git = &store.SummaryGit{Repo: link.Repo, Path: link.Path, Ref: link.Ref}
	}
	t.CanApply, t.Reason = s.mayRightsize(r, obj, t.Git)
	return t, nil
}

// savedWorkflowTemplate is the id of the owner's saved WorkflowTemplate (or
// ClusterWorkflowTemplate) of that name, or "".
func (s *Server) savedWorkflowTemplate(owner, name string, cluster bool) (string, error) {
	want := "WorkflowTemplate"
	if cluster {
		want = kindClusterWorkflowTemplate
	}
	list, err := s.Store.List(owner)
	if err != nil {
		return "", err
	}
	for _, sum := range list {
		if sum.Name != name {
			continue
		}
		if doc, err := s.Store.Get(sum.ID, owner); err == nil && irKind(doc) == want {
			return sum.ID, nil
		}
	}
	return "", nil
}

func irKind(doc []byte) string {
	var k struct {
		Kind string `json:"kind"`
	}
	_ = json.Unmarshal(doc, &k)
	return k.Kind
}

func hasTemplate(doc []byte, name string) bool {
	_, _, err := patchTemplateResources(doc, name, nil, nil)
	return err == nil
}

// mayRightsize answers the button the way the endpoint will answer the click.
// It asks the checker directly, so opening a run records no refusal for
// something nobody tried.
func (s *Server) mayRightsize(r *http.Request, obj authz.Object, linked *store.SummaryGit) (bool, string) {
	if _, ok := impersonationFromContext(r.Context()); ok {
		return false, "You're viewing as another user, which is read-only."
	}
	if s.Authz == nil {
		return true, ""
	}
	sub := authzSubject(r)
	if ok, err := s.Authz.Can(r.Context(), sub, authz.ActionWorkflowWrite, obj); err != nil || !ok {
		return false, "You can view this workflow but not edit it. Ask someone who can edit it to apply this."
	}
	if linked != nil {
		if ok, err := s.Authz.Can(r.Context(), sub, authz.ActionRepoWrite, authz.Object{Type: "repo", ID: linked.Repo}); err != nil || !ok {
			return false, fmt.Sprintf("This workflow comes from %s, and you can't push to it.", linked.Repo)
		}
	}
	return true, ""
}

var errTemplateNoContainer = errors.New("That template runs no container or script, so it has no resources to set.")

// patchTemplateResources sets one template's container resources in a saved
// workflow, where the editor keeps them: the Advanced block of each typed step
// that runs it, the body of a raw step, or a raw template no step owns. Only
// the keys given change. changed is false when the workflow already asks for
// all of them.
func patchTemplateResources(doc []byte, template string, req, lim *runResourceQty) (out []byte, changed bool, err error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(doc, &top); err != nil {
		return nil, false, err
	}
	leaves, err := compiler.LeafTemplates(doc)
	if err != nil {
		return nil, false, err
	}
	found := false
	if leaf := leaves[template]; len(leaf.Nodes) > 0 {
		ids := leaf.Nodes
		var nodes []map[string]json.RawMessage
		if err := json.Unmarshal(top["nodes"], &nodes); err != nil {
			return nil, false, err
		}
		for _, n := range nodes {
			var id, typeID string
			_ = json.Unmarshal(n["id"], &id)
			_ = json.Unmarshal(n["typeId"], &typeID)
			if !slices.Contains(ids, id) {
				continue
			}
			field := "advanced"
			var body json.RawMessage
			var c bool
			if typeID == registry.RawTemplateTypeID {
				field = "raw"
				body, c, err = patchRawTemplate(n[field], req, lim)
			} else {
				body, c, err = patchAdvanced(n[field], leaf.Resources, req, lim)
			}
			if err != nil {
				return nil, false, err
			}
			n[field], found, changed = body, true, changed || c
		}
		if top["nodes"], err = marshalJSON(nodes); err != nil {
			return nil, false, err
		}
	}
	if !found {
		var raws []json.RawMessage
		_ = json.Unmarshal(top["rawTemplates"], &raws)
		for i, t := range raws {
			var named struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(t, &named) != nil || named.Name != template {
				continue
			}
			if raws[i], changed, err = patchRawTemplate(t, req, lim); err != nil {
				return nil, false, err
			}
			found = true
			if top["rawTemplates"], err = marshalJSON(raws); err != nil {
				return nil, false, err
			}
			break
		}
	}
	if !found {
		return nil, false, fmt.Errorf("This workflow has no step that runs the template %s.", template)
	}
	out, err = marshalJSON(top)
	return out, changed, err
}

// quantitySetter writes v under key unless it is empty or already there.
type quantitySetter struct{ changed bool }

func (q *quantitySetter) set(m map[string]any, key, v string) {
	if v == "" {
		return
	}
	// An equal quantity spelled another way, 1Gi for 1024Mi, is not a change.
	if old, ok := m[key].(string); ok {
		a, errA := resource.ParseQuantity(old)
		b, errB := resource.ParseQuantity(v)
		if old == v || (errA == nil && errB == nil && a.Cmp(b) == 0) {
			return
		}
	}
	m[key] = v
	q.changed = true
}

// patchAdvanced sets a typed step's Advanced resources. Those replace the
// container's resources wholesale when the step compiles, so a block that is
// not there yet starts from what the step compiles to now, and a limit nobody
// asked to change stays where it was.
func patchAdvanced(raw json.RawMessage, now apiv1.ResourceRequirements, req, lim *runResourceQty) (json.RawMessage, bool, error) {
	adv := map[string]any{}
	if len(raw) > 0 {
		if err := decodeKeepNumbers(raw, &adv); err != nil {
			return nil, false, err
		}
	}
	res, ok := adv["resources"].(map[string]any)
	if !ok {
		res = map[string]any{}
		for key, q := range map[string]resource.Quantity{
			"cpuRequest": now.Requests[apiv1.ResourceCPU], "memoryRequest": now.Requests[apiv1.ResourceMemory],
			"cpuLimit": now.Limits[apiv1.ResourceCPU], "memoryLimit": now.Limits[apiv1.ResourceMemory],
		} {
			if !q.IsZero() {
				res[key] = q.String()
			}
		}
	}
	var q quantitySetter
	if req != nil {
		q.set(res, "cpuRequest", req.CPU)
		q.set(res, "memoryRequest", req.Memory)
	}
	if lim != nil {
		q.set(res, "cpuLimit", lim.CPU)
		q.set(res, "memoryLimit", lim.Memory)
	}
	if !q.changed {
		return raw, false, nil
	}
	adv["resources"] = res
	out, err := marshalJSON(adv)
	return out, true, err
}

func patchRawTemplate(raw json.RawMessage, req, lim *runResourceQty) (json.RawMessage, bool, error) {
	body := map[string]any{}
	if err := decodeKeepNumbers(raw, &body); err != nil {
		return nil, false, err
	}
	var block map[string]any
	for _, k := range []string{"container", "script"} {
		if b, ok := body[k].(map[string]any); ok {
			block = b
			break
		}
	}
	if block == nil {
		return nil, false, errTemplateNoContainer
	}
	res := subMap(block, "resources")
	requests, limits := subMap(res, "requests"), subMap(res, "limits")
	var q quantitySetter
	if req != nil {
		q.set(requests, "cpu", req.CPU)
		q.set(requests, "memory", req.Memory)
	}
	if lim != nil {
		q.set(limits, "cpu", lim.CPU)
		q.set(limits, "memory", lim.Memory)
	}
	if !q.changed {
		return raw, false, nil
	}
	if len(requests) > 0 {
		res["requests"] = requests
	}
	if len(limits) > 0 {
		res["limits"] = limits
	}
	block["resources"] = res
	out, err := marshalJSON(body)
	return out, true, err
}

// subMap is m[key] as a map, or a new empty one not yet stored in m.
func subMap(m map[string]any, key string) map[string]any {
	if v, ok := m[key].(map[string]any); ok {
		return v
	}
	return map[string]any{}
}

func decodeKeepNumbers(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(v)
}

// marshalJSON is json.Marshal without HTML escaping, which would rewrite every
// & and < in a script body the workflow already had.
func marshalJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

type rightsizeRequest struct {
	Template    string          `json:"template"`
	Requests    *runResourceQty `json:"requests,omitempty"`
	Limits      *runResourceQty `json:"limits,omitempty"`
	BaseVersion string          `json:"baseVersion"`
}

func (q rightsizeRequest) check() error {
	if q.Template == "" {
		return errors.New("Name the template to resize.")
	}
	if q.BaseVersion == "" {
		return errBaseVersionRequired
	}
	given := 0
	for _, g := range []*runResourceQty{q.Requests, q.Limits} {
		if g == nil {
			continue
		}
		for _, v := range []string{g.CPU, g.Memory} {
			if v == "" {
				continue
			}
			if _, err := resource.ParseQuantity(v); err != nil {
				return fmt.Errorf("%s isn't a Kubernetes quantity, like 250m or 192Mi.", v)
			}
			given++
		}
	}
	if given == 0 {
		return errors.New("Give at least one request or limit to set.")
	}
	return nil
}

// rightsizeResult is where a template change went, and the version the next
// change has to quote. Outcome is saved, pull-request or unchanged.
type rightsizeResult struct {
	Outcome string `json:"outcome"`
	Version string `json:"version,omitempty"`
	URL     string `json:"url,omitempty"`
}

var errRightsizeStale = errors.New("This workflow changed since the recommendation was made. Reopen the run to get a fresh one.")

// rightsizeWorkflow serves POST /api/workflows/{id}/resources: one template's
// new resources, saved as a new version or, for a Git-linked workflow, opened as
// a pull request through the same push the canvas uses.
func (s *Server) rightsizeWorkflow(w http.ResponseWriter, r *http.Request) {
	var req rightsizeRequest
	if _, err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := req.check(); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	id, owner := r.PathValue("id"), s.ownerID(r)
	current, obj, err := store.OwnedWorkflow(s.Store, id, owner)
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowWrite, "workflow", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowWrite, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	details := map[string]any{"template": req.Template, "requests": req.Requests, "limits": req.Limits}
	if workflowVersion(current) != req.BaseVersion {
		details["reason"] = "stale_base_version"
		s.recordAudit(r, owner, auditActionWorkflowRightsize, store.AuditOutcomeDenied, "workflow", id, details)
		writeError(w, http.StatusConflict, errRightsizeStale)
		return
	}
	patched, changed, err := patchTemplateResources(current, req.Template, req.Requests, req.Limits)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if !changed {
		writeJSON(w, http.StatusOK, rightsizeResult{Outcome: "unchanged", Version: req.BaseVersion})
		return
	}
	link, linked, err := s.linkOf(id, owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// A token opens a pull request only with the scope Push to Git takes.
	if tok, ok := apiTokenFromContext(r.Context()); ok && linked && !tok.HasScope(scopeGitWrite) {
		s.recordAudit(r, owner, auditActionWorkflowRightsize, store.AuditOutcomeDenied, "workflow", id,
			map[string]string{"reason": "token lacks the scope " + scopeGitWrite, "scope": scopeGitWrite, "path": r.URL.Path})
		writeError(w, http.StatusForbidden, errScopeMissing(tok, scopeGitWrite))
		return
	}
	rec := &capturedResponse{header: http.Header{}}
	if linked {
		body, err := json.Marshal(publishRequest{Mode: string(git.ModePR), IR: patched, ContentHash: link.ContentHash})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		s.publish(rec, r)
	} else {
		r.Header.Set("If-Match", strconv.Quote(req.BaseVersion))
		r.Body = io.NopCloser(bytes.NewReader(patched))
		s.updateWorkflow(rec, r)
	}
	if rec.status != http.StatusOK {
		copyCaptured(w, rec)
		return
	}
	res := rightsizeResult{Outcome: "saved"}
	if linked {
		var pr git.Result
		_ = json.Unmarshal(rec.body.Bytes(), &pr)
		res = rightsizeResult{Outcome: "pull-request", URL: pr.URL}
	} else if stored, err := s.Store.Get(id, owner); err == nil {
		res.Version = workflowVersion(stored)
	}
	details["outcome"] = res.Outcome
	if res.URL != "" {
		details["url"] = res.URL
	}
	s.recordAudit(r, owner, auditActionWorkflowRightsize, store.AuditOutcomeSuccess, "workflow", id, details)
	writeJSON(w, http.StatusOK, res)
}
