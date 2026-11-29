package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/catalog"
)

func TestCatalogInstallAppliesTheItemAndAudits(t *testing.T) {
	f := newResourceFixture(t, "", allowing(authz.ActionConnectorRead, authz.ActionConnectorWrite))
	item := catalog.List()[0]
	body := catalogInstallRequest{ConnectorID: f.connID, ArgoInstanceID: "argo-a", Namespace: "argo"}
	code, out := f.do(t, http.MethodPost, "/api/catalog/"+item.ID+"/install", body)
	if code != http.StatusOK || !strings.Contains(string(out), item.ID) {
		t.Fatalf("status %d: %s", code, out)
	}
	cmd := <-f.sent
	got := cmd.GetApplyWorkflowTemplate()
	if got == nil || string(got.GetManifestYaml()) != item.WFT || got.GetTarget().GetNamespace() != "argo" {
		t.Fatalf("command = %v", cmd)
	}
	if f.audit(t, auditActionCatalogInstall) != 1 {
		t.Fatal("install was not audited")
	}
	if code, _ := f.do(t, http.MethodPost, "/api/catalog/no-such-item/install", body); code != http.StatusNotFound {
		t.Fatalf("unknown item status %d, want 404", code)
	}
	body.Namespace = "elsewhere"
	if code, _ := f.do(t, http.MethodPost, "/api/catalog/"+item.ID+"/install", body); code != http.StatusNotFound {
		t.Fatalf("unserved namespace status %d, want 404", code)
	}
}

func TestCatalogInstallNeedsConnectorWrite(t *testing.T) {
	f := newResourceFixture(t, "", allowing(authz.ActionConnectorRead))
	item := catalog.List()[0]
	code, _ := f.do(t, http.MethodPost, "/api/catalog/"+item.ID+"/install", catalogInstallRequest{ConnectorID: f.connID, ArgoInstanceID: "argo-a", Namespace: "argo"})
	if code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", code)
	}
	select {
	case cmd := <-f.sent:
		t.Fatalf("sent %v without connector:write", cmd)
	default:
	}
}
