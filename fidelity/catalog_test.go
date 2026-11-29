package fidelity

import (
	"sort"
	"testing"

	"github.com/dagweave/dagweave/catalog"
)

// catalogGrades pins how the shipped catalog scores when it is imported back
// out of a cluster, which is the question every prospect asks about their own
// WorkflowTemplates. The corpus next door is upstream's examples; this is the
// manifests dagweave itself publishes, so a regression here is one we shipped.
//
// catalogLossy is empty, and the pin is that it stays empty: nothing dagweave
// ships drops a field on the way back in. slack-approval round-trips, carrying
// one verbatim template, and counts as read-only.
var catalogGrades = map[Grade]int{
	GradeFull:     2,
	GradeReadOnly: 72,
	GradeRefused:  0,
	GradeLossy:    0,
	GradeFailed:   0,
}

var catalogLossy = []string{}

func TestCatalogGrades(t *testing.T) {
	items := catalog.List()
	if len(items) == 0 {
		t.Fatal("the vendored catalog bundle is empty")
	}
	got := map[Grade]int{}
	var lossy []string
	for _, it := range items {
		rep := Assess([]byte(it.WFT))
		got[rep.Grade]++
		switch rep.Grade {
		case GradeLossy:
			lossy = append(lossy, it.ID)
			t.Logf("%s is lossy: lost %v, refusal %q", it.ID, rep.LostPaths, rep.Refusal)
		case GradeFailed:
			t.Errorf("%s does not import at all: %s", it.ID, rep.Error)
		}
	}
	sort.Strings(lossy)
	t.Logf("catalog items=%d full=%d read-only=%d refused=%d lossy=%d failed=%d",
		len(items), got[GradeFull], got[GradeReadOnly], got[GradeRefused], got[GradeLossy], got[GradeFailed])

	for _, g := range []Grade{GradeFull, GradeReadOnly, GradeRefused, GradeLossy, GradeFailed} {
		if got[g] != catalogGrades[g] {
			t.Errorf("catalog %s items = %d, pinned at %d.\n"+
				"Work out which item moved and why before changing the pin.", g, got[g], catalogGrades[g])
		}
	}
	if len(lossy) != len(catalogLossy) {
		t.Fatalf("lossy catalog items = %v, expected %v", lossy, catalogLossy)
	}
	for i := range lossy {
		if lossy[i] != catalogLossy[i] {
			t.Errorf("lossy catalog items = %v, expected %v.\n"+
				"A different item started dropping a field, or the known one was fixed.", lossy, catalogLossy)
			break
		}
	}
}
