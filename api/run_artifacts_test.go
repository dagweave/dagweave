package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// A minio-go v7.2.1 PresignedGetObject output with fabricated keys, copied so the
// parser is read against the shape the connector mints. Only X-Amz-Date was moved,
// back to a fixed instant that stays in the past. Nothing verifies the signature.
const presignedFixture = "https://minio.example.com/bkt/k/out.txt?" +
	"X-Amz-Algorithm=AWS4-HMAC-SHA256&" +
	"X-Amz-Credential=AKIAEXAMPLE%2F20260701%2Fus-east-1%2Fs3%2Faws4_request&" +
	"X-Amz-Date=20260701T084124Z&X-Amz-Expires=3600&X-Amz-SignedHeaders=host&" +
	"X-Amz-Signature=3c40cacc2479dbddc87bb330b4cb8943b3e77c1144a253dc5de1eb69fa1ed1b1"

// When the fixture was signed. Its one hour of signature has long expired.
var presignedFixtureMinted = time.Date(2026, 7, 1, 8, 41, 24, 0, time.UTC)

// artifactDetail stores a finished run carrying arts, reads GET /api/runs/{id}
// back as its owner, and returns the artifacts the API served.
func artifactDetail(t *testing.T, arts []runArtifact) []runArtifact {
	t.Helper()
	st := store.NewMemory()
	s := &Server{Runs: st}

	raw, err := json.Marshal(arts)
	if err != nil {
		t.Fatalf("marshal artifacts: %v", err)
	}
	finished := presignedFixtureMinted.Add(time.Minute)
	runID, err := st.CreateRun(store.Run{
		OwnerID:    "owner-a",
		WorkflowID: "wf-1",
		Phase:      "SUCCEEDED",
		Artifacts:  raw,
		FinishedAt: &finished,
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	r := httptest.NewRequest(http.MethodGet, "/api/runs/"+runID, nil)
	r.SetPathValue("id", runID)
	r = r.WithContext(contextWithUser(r.Context(), auth.User{ID: "owner-a"}))
	w := httptest.NewRecorder()
	s.getRun(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET run = %d, want 200", w.Code)
	}
	var detail runDetail
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	return detail.Artifacts
}

// storedArtifacts maps one wire ref the way a status report does and returns both
// the decoded artifacts and the raw JSON the run row would hold, because an absent
// field and a zero-valued one decode alike and only the bytes tell them apart.
func storedArtifacts(t *testing.T, ref *connectorv1.ArtifactRef) ([]runArtifact, []byte) {
	t.Helper()
	// Round-tripped so the fixture really is what reaches the server: a field never set is a field never on the wire.
	raw, err := proto.Marshal(ref)
	if err != nil {
		t.Fatalf("marshal ref: %v", err)
	}
	var onTheWire connectorv1.ArtifactRef
	if err := proto.Unmarshal(raw, &onTheWire); err != nil {
		t.Fatalf("unmarshal ref: %v", err)
	}

	patch := statusUpdateToPatch(&connectorv1.StatusUpdate{
		Artifacts: []*connectorv1.ArtifactRef{&onTheWire},
	})
	var arts []runArtifact
	if err := json.Unmarshal(patch.Artifacts, &arts); err != nil {
		t.Fatalf("decode stored artifacts: %v", err)
	}
	if len(arts) != 1 {
		t.Fatalf("stored artifacts = %d, want 1", len(arts))
	}
	return arts, patch.Artifacts
}

// TestArtifactFromAConnectorOlderThanTheseFields: a connector one build behind sends
// an ArtifactRef with four fields and nothing about the object. dagweave has to
// store that as no answer. Reading the missing size as zero would make every
// artifact an empty file, and reading the missing type as octet-stream would tell
// the viewer something the store never said.
func TestArtifactFromAConnectorOlderThanTheseFields(t *testing.T) {
	arts, raw := storedArtifacts(t, &connectorv1.ArtifactRef{
		Name: "report", S3Bucket: "bkt", S3Key: "runs/r1/report.html",
		PresignedUrl: "https://s3.example.com/report",
	})

	if arts[0].Name != "report" || arts[0].Bucket != "bkt" || arts[0].Key != "runs/r1/report.html" {
		t.Fatalf("the four old fields did not survive: %+v", arts[0])
	}
	if arts[0].SizeBytes != nil {
		t.Errorf("size = %d, want no size at all: this connector never sent one", *arts[0].SizeBytes)
	}
	if arts[0].ContentType != "" {
		t.Errorf("content type = %q, want empty: this connector never sent one", arts[0].ContentType)
	}
	// The browser has to see the keys missing rather than present and zero, so the run row must not carry them either.
	for _, key := range []string{"sizeBytes", "contentType"} {
		if bytes.Contains(raw, []byte(key)) {
			t.Errorf("the stored run carries %q for a connector that never sent it: %s", key, raw)
		}
	}
}

// TestAZeroByteArtifactIsNotTheSameAsNoAnswer is the other side of it, and the
// reason the size is a pointer. A step can write an empty file, and that has to
// arrive as a size of zero.
func TestAZeroByteArtifactIsNotTheSameAsNoAnswer(t *testing.T) {
	arts, raw := storedArtifacts(t, &connectorv1.ArtifactRef{
		Name: "empty", S3Bucket: "bkt", S3Key: "runs/r1/out.txt",
		SizeBytes: proto.Int64(0), ContentType: "text/plain",
	})

	if arts[0].SizeBytes == nil {
		t.Fatal("an empty object arrived as no answer, so nothing downstream can tell the two apart")
	}
	if *arts[0].SizeBytes != 0 {
		t.Errorf("size = %d, want 0", *arts[0].SizeBytes)
	}
	if arts[0].ContentType != "text/plain" {
		t.Errorf("content type = %q, want text/plain", arts[0].ContentType)
	}
	if !bytes.Contains(raw, []byte(`"sizeBytes":0`)) {
		t.Errorf("the stored run dropped a reported zero: %s", raw)
	}
}

// TestArtifactLinkPastItsSignatureIsWithheld: the run row is fine and the URL is
// present, so tests that only assert an artifact has a URL pass. But the URL stops
// working an hour after it is minted, and the run detail must not hand it out then.
//
// The fixture was signed weeks ago, like opening yesterday's run.
func TestArtifactLinkPastItsSignatureIsWithheld(t *testing.T) {
	served := artifactDetail(t, []runArtifact{
		{Name: "report", Bucket: "bkt", Key: "k/out.txt", URL: presignedFixture},
	})
	if len(served) != 1 {
		t.Fatalf("artifacts = %+v, want one", served)
	}
	if served[0].URL != "" {
		t.Errorf("signature ran out at %s and the URL was served anyway: %s",
			presignedFixtureMinted.Add(time.Hour).Format(time.RFC3339), served[0].URL)
	}
	if !served[0].URLExpired {
		t.Error("the dead link is not marked expired, so the viewer cannot say why it is gone")
	}
	if served[0].Bucket != "bkt" || served[0].Key != "k/out.txt" {
		t.Errorf("bucket and key were lost along with the URL: %+v", served[0])
	}
}

// TestLinksWeCannotProveDeadAreLeftAlone: withholding costs a working link nothing,
// and a URL whose expiry we cannot read keeps its link, because unrecognised is not
// evidence of expiry. Stores that sign in a shape we do not parse land here, and so
// does one that will not parse at all, which must not take the run detail down.
func TestLinksWeCannotProveDeadAreLeftAlone(t *testing.T) {
	fresh := "https://minio.example.com/bkt/k/live.txt?X-Amz-Date=" +
		time.Now().UTC().Format(sigV4DateLayout) + "&X-Amz-Expires=3600"
	sent := []runArtifact{
		{Name: "live", Bucket: "bkt", Key: "k/live.txt", URL: fresh},
		{Name: "signed-but-no-lifetime", Bucket: "bkt", Key: "k/opaque.txt",
			URL: "https://minio.example.com/bkt/k/opaque.txt?X-Amz-Date=20260701T084124Z"},
		{Name: "unreadable-date", Bucket: "bkt", Key: "k/odd.txt",
			URL: "https://minio.example.com/bkt/k/odd.txt?X-Amz-Date=whenever&X-Amz-Expires=3600"},
		{Name: "not-a-url", Bucket: "bkt", Key: "k/bad.txt", URL: "https://s3.example.com/%zz"},
		{Name: "never-presigned", Bucket: "bkt", Key: "k/none.txt"},
	}
	served := artifactDetail(t, sent)
	if len(served) != len(sent) {
		t.Fatalf("artifacts = %+v, want %d", served, len(sent))
	}
	for i, a := range served {
		if a.URLExpired {
			t.Errorf("%q was declared expired on no evidence that it is", a.Name)
		}
		if a.URL != sent[i].URL {
			t.Errorf("%q lost its URL: %q became %q", a.Name, sent[i].URL, a.URL)
		}
	}
}

// TestTheRunDetailOffersAViewerOnlyWhereOneIsMounted. A browser cannot see which
// routes a process mounted, so a View control on an install with no artifact origin
// would mint against a missing route. The detail carries the same predicate the
// redeem route mounts on, so the two cannot drift.
func TestTheRunDetailOffersAViewerOnlyWhereOneIsMounted(t *testing.T) {
	st := store.NewMemory()
	runID, err := st.CreateRun(store.Run{OwnerID: "owner-a", WorkflowID: "wf-1", Phase: "SUCCEEDED"})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	viewer := func(s *Server) bool {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/runs/"+runID, nil)
		r.SetPathValue("id", runID)
		r = r.WithContext(contextWithUser(r.Context(), auth.User{ID: "owner-a"}))
		w := httptest.NewRecorder()
		s.getRun(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("GET run = %d, want 200", w.Code)
		}
		var detail runDetail
		if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
			t.Fatalf("decode detail: %v", err)
		}
		return detail.ArtifactViewer
	}

	if viewer(&Server{Runs: st}) {
		t.Error("a dagweave with no artifact origin offered a viewer; nothing there mints or redeems a capability")
	}
	// No connector fetch yet: the frame would load the 404 an unmounted redeem route answers with.
	if viewer(&Server{Runs: st, ArtifactTokens: st, ArtifactOrigin: artifactOrigin, AllowedOrigins: []string{appOrigin}}) {
		t.Error("a dagweave with no source for the bytes offered a viewer")
	}
	// The artifact origin added to ALLOWED_ORIGINS, which unmounts both halves.
	if viewer(&Server{Runs: st, ArtifactTokens: st, ArtifactBytes: &fakeArtifactSource{},
		ArtifactOrigin: artifactOrigin, AllowedOrigins: []string{appOrigin, artifactOrigin}}) {
		t.Error("a dagweave whose artifact origin is in ALLOWED_ORIGINS offered a viewer")
	}
	if !viewer(&Server{Runs: st, ArtifactTokens: st, ArtifactBytes: &fakeArtifactSource{},
		ArtifactOrigin: artifactOrigin, AllowedOrigins: []string{appOrigin}}) {
		t.Error("a dagweave serving artifact bytes offered no viewer, so the run detail hides a route it mounted")
	}
}

// TestRunDetailCarriesTheArtifactsToggle: an artifact with no URL is either a
// cluster that signs none or a presign that failed. The run detail carries the
// serving instance's features.artifacts so the two can be told apart, and an
// instance that reported no toggle stays silent instead of reading as off.
func TestRunDetailCarriesTheArtifactsToggle(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher()}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	connID, _, err := st.CreateConnector(store.GlobalOwner, "prod")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	err = st.TouchHeartbeat(connID, "v1", []store.ServedInstance{
		{
			ArgoInstanceID: "inst-off", Namespace: "argo", Healthy: true,
			Features: []store.FeatureState{{Name: "logs", Enabled: true}, {Name: "artifacts", Enabled: false}},
		},
		{
			ArgoInstanceID: "inst-on", Namespace: "argo-b", Healthy: true,
			Features: []store.FeatureState{{Name: "artifacts", Enabled: true}},
		},
		{ArgoInstanceID: "inst-quiet", Namespace: "argo-c", Healthy: true},
	}, nil, store.ConnectorStatusOnline)
	if err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
	detailFor := func(instance, namespace string) runDetail {
		t.Helper()
		runID, err := st.CreateRun(store.Run{
			OwnerID: store.GlobalOwner, ConnectorID: connID, WorkflowID: "wf-1",
			ArgoInstanceID: instance, ArgoNamespace: namespace, ArgoName: "hello-world-abc12",
			Phase: "SUCCEEDED",
		})
		if err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		var detail runDetail
		getJSON(t, srv.URL+"/api/runs/"+runID, &detail)
		return detail
	}

	if got := detailFor("inst-off", "argo").ArtifactsState; got != artifactsNotServing {
		t.Errorf("artifactsState = %q, want %q so a bare artifact name can say why", got, artifactsNotServing)
	}
	if got := detailFor("inst-on", "argo-b").ArtifactsState; got != artifactsServing {
		t.Errorf("artifactsState = %q, want %q, which leaves a missing URL a presign failure", got, artifactsServing)
	}
	// An older connector reports no toggle at all, which is not a verdict of off.
	if got := detailFor("inst-quiet", "argo-c").ArtifactsState; got != "" {
		t.Errorf("artifactsState = %q, want empty", got)
	}
}
