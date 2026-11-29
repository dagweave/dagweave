// Layout properties, asserted across the whole vendored upstream corpus.
//
// The canvas fixes the geometry: WorkflowNode puts the run-after handles on the
// top and bottom edges and gives the left and right edges to the data ports, so
// control flow runs top to bottom and every property here follows from that.
// Balance is asserted over groups of contending siblings rather than over single
// nodes, because two siblings can want the same x and only one can have it.
// Nobody here can see the canvas, so these checks are the eyes.

package decompiler

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"testing"

	"github.com/dagweave/dagweave/ir"
)

// The node box, taken from the stylesheet rather than from the layout's own strides.
const (
	nodeBoxW = 288.0 // .wf-node max-width
	nodeBoxH = 120.0 // CanvasRun centres a node at y+60, so it is 120 tall
)

// One decompiled subgraph: a top-level DAG or a subflow's inner DAG.
type graph struct {
	name  string
	nodes []ir.Node
	edges []ir.Edge
}

// subgraphs returns the top-level graph plus every nested subflow, which layout() also positions.
func subgraphs(name string, nodes []ir.Node, edges []ir.Edge) []graph {
	out := []graph{{name: name, nodes: nodes, edges: edges}}
	for _, n := range nodes {
		if n.TypeID != "subflow" || len(n.Config) == 0 {
			continue
		}
		var cfg ir.SubflowConfig
		if err := json.Unmarshal(n.Config, &cfg); err != nil {
			continue
		}
		out = append(out, subgraphs(name+"/"+n.ID, cfg.Nodes, cfg.Edges)...)
	}
	return out
}

// Both edge kinds count: a data edge carries a dependency exactly as a control edge does.
func (g graph) violations() []string {
	pos := make(map[string]ir.Position, len(g.nodes))
	for _, n := range g.nodes {
		pos[n.ID] = n.Position
	}

	var out []string
	parents := map[string][]string{}
	for _, e := range g.edges {
		from, okF := pos[e.From.NodeID]
		to, okT := pos[e.To.NodeID]
		if !okF || !okT {
			continue
		}
		parents[e.To.NodeID] = append(parents[e.To.NodeID], e.From.NodeID)
		if to.Y <= from.Y {
			out = append(out, fmt.Sprintf("edge %s->%s does not run downhill (y %.0f -> %.0f)",
				e.From.NodeID, e.To.NodeID, from.Y, to.Y))
		}
	}

	for i := 0; i < len(g.nodes); i++ {
		for j := i + 1; j < len(g.nodes); j++ {
			a, b := g.nodes[i].Position, g.nodes[j].Position
			if abs(a.X-b.X) < nodeBoxW && abs(a.Y-b.Y) < nodeBoxH {
				out = append(out, fmt.Sprintf("nodes %s and %s overlap (%.0f,%.0f vs %.0f,%.0f)",
					g.nodes[i].ID, g.nodes[j].ID, a.X, a.Y, b.X, b.Y))
			}
		}
	}

	return append(out, g.imbalances(pos, parents)...)
}

// Each run of rank-siblings packed at the minimum separation must be centred on where its members wanted to be, and their left-to-right order must follow those wants.
func (g graph) imbalances(pos map[string]ir.Position, parents map[string][]string) []string {
	type sited struct {
		id   string
		x    float64
		want float64
	}
	ranks := map[float64][]sited{}
	for _, n := range g.nodes {
		ps := parents[n.ID]
		if len(ps) == 0 {
			continue // rank 0 has nothing to be centred on
		}
		sum := 0.0
		for _, p := range ps {
			sum += pos[p].X
		}
		y := n.Position.Y
		ranks[y] = append(ranks[y], sited{n.ID, n.Position.X, sum / float64(len(ps))})
	}

	ys := make([]float64, 0, len(ranks))
	for y := range ranks {
		ys = append(ys, y)
	}
	sort.Float64s(ys)

	var out []string
	for _, y := range ys {
		row := ranks[y]
		sort.Slice(row, func(a, b int) bool { return row[a].x < row[b].x })
		for i := 1; i < len(row); i++ {
			if row[i].want < row[i-1].want-1 {
				out = append(out, fmt.Sprintf("nodes %s and %s are in the wrong order for their parents (wants %.0f then %.0f)",
					row[i-1].id, row[i].id, row[i-1].want, row[i].want))
			}
		}
		// A wider gap than the packing separation means the two sides never contended.
		start := 0
		for i := 1; i <= len(row); i++ {
			if i < len(row) && row[i].x-row[i-1].x <= colStride+1 {
				continue
			}
			run := row[start:i]
			gotSum, wantSum, ids := 0.0, 0.0, make([]string, 0, len(run))
			for _, p := range run {
				gotSum, wantSum = gotSum+p.x, wantSum+p.want
				ids = append(ids, p.id)
			}
			if off := abs(gotSum-wantSum) / float64(len(run)); off > 1 {
				out = append(out, fmt.Sprintf("run %v is off the centre of its parents by %.0f (at %.0f, wanted %.0f)",
					ids, off, gotSum/float64(len(run)), wantSum/float64(len(run))))
			}
			start = i
		}
	}
	return out
}

// Reported as a quality number, never asserted: some crossings are unavoidable.
func (g graph) crossings() int {
	pos := make(map[string]ir.Position, len(g.nodes))
	for _, n := range g.nodes {
		pos[n.ID] = n.Position
	}
	type seg struct{ ax, ay, bx, by float64 }
	var segs []seg
	for _, e := range g.edges {
		a, okA := pos[e.From.NodeID]
		b, okB := pos[e.To.NodeID]
		if !okA || !okB {
			continue
		}
		segs = append(segs, seg{a.X, a.Y, b.X, b.Y})
	}
	turn := func(ox, oy, ax, ay, bx, by float64) float64 {
		return (ax-ox)*(by-oy) - (ay-oy)*(bx-ox)
	}
	n := 0
	for i := 0; i < len(segs); i++ {
		for j := i + 1; j < len(segs); j++ {
			p, q := segs[i], segs[j]
			d1 := turn(p.ax, p.ay, p.bx, p.by, q.ax, q.ay)
			d2 := turn(p.ax, p.ay, p.bx, p.by, q.bx, q.by)
			d3 := turn(q.ax, q.ay, q.bx, q.by, p.ax, p.ay)
			d4 := turn(q.ax, q.ay, q.bx, q.by, p.bx, p.by)
			if d1*d2 < 0 && d3*d4 < 0 {
				n++
			}
		}
	}
	return n
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

func corpusGraphs(t *testing.T) []graph {
	t.Helper()
	var out []graph
	for _, d := range corpusDocs(t) {
		wf, err := Decompile(d.data)
		if err != nil {
			t.Fatalf("%s: decompile failed: %v", d.label, err)
		}
		out = append(out, subgraphs(d.label, wf.Nodes, wf.Edges)...)
	}
	return out
}

// The real test of a layout algorithm: every upstream manifest, not one example.
func TestLayoutPropertiesAcrossCorpus(t *testing.T) {
	graphs := corpusGraphs(t)
	bad, total, edges, crossings := 0, 0, 0, 0
	for _, g := range graphs {
		edges += len(g.edges)
		crossings += g.crossings()
		v := g.violations()
		total += len(v)
		if len(v) == 0 {
			continue
		}
		bad++
		t.Errorf("%s: %d layout violations:\n  %s", g.name, len(v), joinLines(v))
	}
	t.Logf("graphs=%d violating=%d violations=%d edges=%d crossings=%d",
		len(graphs), bad, total, edges, crossings)
}

// Positions are persisted, so a layout leaking Go's randomized map order would move every node on re-import.
func TestLayoutIsDeterministic(t *testing.T) {
	for _, d := range corpusDocs(t) {
		first, err := Decompile(d.data)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 5; i++ {
			again, err := Decompile(d.data)
			if err != nil {
				t.Fatal(err)
			}
			for j := range first.Nodes {
				if first.Nodes[j].Position != again.Nodes[j].Position {
					t.Fatalf("%s run %d: node %s moved from %v to %v", d.label, i,
						first.Nodes[j].ID, first.Nodes[j].Position, again.Nodes[j].Position)
				}
			}
		}
	}
}

// The featured example, and the shape of the logo: A on top, B and C either side, D underneath.
func TestDagDiamondLaysOutAsADiamond(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/dag-diamond.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatal(err)
	}
	pos := map[string]ir.Position{}
	for _, n := range wf.Nodes {
		pos[n.ID] = n.Position
	}
	for _, name := range []string{"A", "B", "C", "D"} {
		if _, ok := pos[name]; !ok {
			t.Fatalf("task %q missing from the decompiled graph (got %v)", name, pos)
		}
	}
	a, b, c, d := pos["A"], pos["B"], pos["C"], pos["D"]
	if a.X != d.X {
		t.Errorf("entry and exit are off-axis: A.x=%.0f D.x=%.0f", a.X, d.X)
	}
	if b.Y != c.Y {
		t.Errorf("the branches are not level: B.y=%.0f C.y=%.0f", b.Y, c.Y)
	}
	if !(a.Y < b.Y && b.Y < d.Y) {
		t.Errorf("ranks do not descend: A.y=%.0f B.y=%.0f D.y=%.0f", a.Y, b.Y, d.Y)
	}
	if mid := (b.X + c.X) / 2; mid != a.X {
		t.Errorf("branches are not centred on the entry: midpoint %.0f, A.x=%.0f", mid, a.X)
	}
	if b.X >= c.X {
		t.Errorf("branches are not either side of the axis: B.x=%.0f C.x=%.0f", b.X, c.X)
	}
}

func joinLines(v []string) string {
	out := ""
	for i, s := range v {
		if i > 0 {
			out += "\n  "
		}
		out += s
	}
	return out
}
