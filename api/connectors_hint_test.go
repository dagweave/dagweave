package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// Without these values a connected cluster runs workflows and ships no step logs,
// and with them on a server with no log store every push is refused.
func TestInstallCommandShipsLogsOnlyWhenTheServerTakesThem(t *testing.T) {
	flags := []string{
		"--set logForwarder.enabled=true",
		"--set logs.sink.type=loki",
		"--set logs.sink.loki.dagweaveHosted=true",
	}
	for _, takes := range []bool{true, false} {
		st := store.NewMemory()
		s := &Server{Store: st, Connectors: st}
		if takes {
			s.LogIngest = NewLokiIngest("http://loki", st)
		}
		w := httptest.NewRecorder()
		s.createConnector(w, reqAs(http.MethodPost, `{"name":"prod-eu"}`, "u1"))
		var created connectorCreateResponse
		if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
			t.Fatalf("create: %v (%s)", err, w.Body)
		}
		for _, f := range flags {
			if strings.Contains(created.HelmCommand, f) != takes {
				t.Errorf("log ingest %v: command %q, flag %q", takes, created.HelmCommand, f)
			}
		}
		// A user's own log store must survive an upgrade.
		if up := s.helmUpgradeCommand("prod-eu"); strings.Contains(up, "logs.sink") {
			t.Errorf("upgrade command %q overrides the log sink", up)
		}
	}
}

// An online row with no Argo is only an old chart when its version says so, and
// the connector the server chart installed has no release of its own to upgrade.
func TestUnservedClusterSaysWhy(t *testing.T) {
	cases := []struct {
		name, cluster, version string
		seeded, bundledOn      bool
		served                 []store.ServedInstance
		want                   string
		command                bool
	}{
		{name: "old chart", cluster: "prod", version: "v0.8.9", want: "old-chart", command: true},
		{name: "old chart without v", cluster: "prod", version: "0.8.9", want: "old-chart", command: true},
		{name: "first chart with ArgoConnection", cluster: "prod", version: "0.9.0", want: "no-argo", command: true},
		{name: "current", cluster: "prod", version: "v0.17.3", want: "no-argo", command: true},
		{name: "dev build", cluster: "prod", version: "dev", want: "no-argo", command: true},
		{name: "untagged build", cluster: "prod", version: "v0.0.0-20270101000000-abcdefabcdef", want: "no-argo", command: true},
		{name: "no version", cluster: "prod", want: "no-argo", command: true},
		{name: "own cluster named in-cluster", cluster: "in-cluster", version: "v0.17.3", bundledOn: true, want: "no-argo", command: true},
		{name: "bundled", cluster: "in-cluster", version: "v0.17.3", seeded: true, bundledOn: true, want: "bundled"},
		{name: "bundled turned off", cluster: "in-cluster", version: "v0.17.3", seeded: true, want: "bundled-off"},
		{name: "serving", cluster: "prod", version: "v0.17.3", served: []store.ServedInstance{{Namespace: "argo"}}, command: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := store.NewMemory()
			s := &Server{Store: st, Connectors: st, BundledConnector: tc.bundledOn}
			var id string
			var err error
			if tc.seeded {
				id, _, _, err = st.SeedConnector("u1", tc.cluster, "tok")
			} else {
				id, _, err = st.CreateConnector("u1", tc.cluster)
			}
			if err != nil {
				t.Fatal(err)
			}
			list := func() connectorView {
				w := httptest.NewRecorder()
				s.listConnectors(w, reqAs(http.MethodGet, "", "u1"))
				var l []connectorView
				if err := json.Unmarshal(w.Body.Bytes(), &l); err != nil || len(l) != 1 {
					t.Fatalf("list: %v, %d rows (%s)", err, len(l), w.Body)
				}
				return l[0]
			}
			if got := list().UnservedReason; got != "" {
				t.Errorf("pending row has reason %q", got)
			}
			if err := st.BindEnrollment(id, testPublicKey(1), "c", tc.version); err != nil {
				t.Fatal(err)
			}
			if len(tc.served) > 0 {
				if err := st.TouchHeartbeat(id, tc.version, tc.served, nil, store.ConnectorStatusOnline); err != nil {
					t.Fatal(err)
				}
			}
			v := list()
			if v.Bundled != tc.seeded {
				t.Errorf("bundled = %v, want %v", v.Bundled, tc.seeded)
			}
			if v.UnservedReason != tc.want {
				t.Errorf("reason = %q, want %q", v.UnservedReason, tc.want)
			}
			if (v.UpgradeCommand != "") != tc.command {
				t.Errorf("upgrade command = %q, want one: %v", v.UpgradeCommand, tc.command)
			}
		})
	}
}

// An already connected cluster is finished from this message alone, so it names
// every value the connector chart needs.
func TestNotHostedMessageNamesEveryValue(t *testing.T) {
	for _, v := range []string{"logForwarder.enabled=true", "logs.sink.type=loki", "logs.sink.loki.dagweaveHosted=true"} {
		if !strings.Contains(notHostedLogsMessage, v) {
			t.Errorf("the message leaves out %s", v)
		}
	}
}
