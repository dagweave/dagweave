package api

import (
	"strings"

	"github.com/dagweave/dagweave/store"
)

// claimOwnRun stops a report for a Workflow Dagweave submitted from being adopted as somebody else's run. Such a
// report arrives with no command id when the watch beats the dispatch report, after a connector restart, or from a
// second install watching the same cluster. nameRunManifest ends the Workflow's name in the run id, which finds the
// row. The name alone can be copied, so the namespace and any uid already bound must agree too.
func claimOwnRun(runs store.RunStore, u *store.RunStatusUpdate) {
	if u.CommandID != "" || u.ArgoUID == "" {
		return
	}
	id := u.SetArgoName[strings.LastIndex(u.SetArgoName, "-")+1:]
	run, err := runs.GetRun(id, u.OwnerID)
	if err != nil || run.Adopted || run.CommandID == "" || (run.ArgoUID != "" && run.ArgoUID != u.ArgoUID) ||
		(run.ArgoNamespace != "" && run.ArgoNamespace != u.SetArgoNamespace) {
		return
	}
	// The store also matches on the connector, so another install's report changes nothing.
	u.Adopt, u.CommandID = false, run.CommandID
}
