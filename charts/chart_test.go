// Package charts_test renders the server chart with helm. It sits outside the chart
// directory so that it is not packaged with it.
package charts_test

import (
	"os/exec"
	"strings"
	"testing"
)

// render returns the chart's objects keyed by "Kind/name", for a release called dagweave.
func render(t *testing.T, sets ...string) map[string]string {
	t.Helper()
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	args := []string{"template", "dagweave", "dagweave"}
	for _, s := range append([]string{
		"appUrl=https://app.example.com",
		"artifactUrl=https://artifacts.example.com",
		"connector.connectorConfig.dagweaveEndpoint=https://app.example.com",
		"server.admin.email=a@example.com",
		"server.database.existingSecret=db",
		"server.image.tag=v1",
		"web.image.tag=v1",
	}, sets...) {
		args = append(args, "--set", s)
	}
	out, err := exec.Command("helm", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, out)
	}
	objects := map[string]string{}
	for _, doc := range strings.Split(string(out), "\n---") {
		var kind, name string
		for _, line := range strings.Split(doc, "\n") {
			if v, ok := strings.CutPrefix(line, "kind: "); ok && kind == "" {
				kind = v
			}
			if v, ok := strings.CutPrefix(line, "  name: "); ok && name == "" {
				name = v
			}
		}
		objects[kind+"/"+name] = doc
	}
	return objects
}

var connectorModes = map[string][]string{
	"defaults":           nil,
	"own Deployment":     {"connector.deployment.enabled=true"},
	"no connector chart": {"installConnector=false"},
}

// An upgrade that stops embedding the connector deletes or hands over its service account.
// Leaving serviceAccountName out keeps the old name on the live Deployment, because the API
// server copies it to the deprecated serviceAccount field and fills it back from there.
func TestServerNamesItsServiceAccountInEveryMode(t *testing.T) {
	for mode, sets := range connectorModes {
		want := "serviceAccountName: default\n"
		if mode == "defaults" {
			want = "serviceAccountName: dagweave-connector\n"
		}
		server := render(t, sets...)["Deployment/dagweave-server"]
		if !strings.Contains(server, want) {
			t.Errorf("%s: server Deployment has no %q", mode, strings.TrimSpace(want))
		}
		if strings.Contains(server, "automountServiceAccountToken: false") {
			t.Errorf("%s: server Deployment has no token, which the embedded connector needs", mode)
		}
	}
}

// Connectors on other clusters and `dagweave login` come in through these routes. Without
// them the calls land on the web app, which answers 404.
func TestConnectorRPCIsAlwaysRouted(t *testing.T) {
	services := []string{"/dagweave.connector.v1.EnrollmentService", "/dagweave.connector.v1.ConnectorService"}
	for mode, sets := range connectorModes {
		ingress := render(t, sets...)["Ingress/dagweave-connector"]
		gateway := render(t, append([]string{"gateway.enabled=true", "ingress.enabled=false",
			"gateway.parentRefs[0].name=shared"}, sets...)...)["HTTPRoute/dagweave"]
		for _, svc := range services {
			if !strings.Contains(ingress, svc) {
				t.Errorf("%s: connector Ingress does not route %s", mode, svc)
			}
			if !strings.Contains(gateway, svc) {
				t.Errorf("%s: HTTPRoute does not route %s", mode, svc)
			}
		}
	}
}
