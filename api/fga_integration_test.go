//go:build fga_integration

// Package api integration test for the OpenFGA-backed authz checker.
//
// authz/fga_test.go drives the checker against a mocked FGAClient, so it only sees which
// (user, relation, object) tuple the checker builds. This test starts a real OpenFGA
// server, bootstraps the real model (authz.ModelDSL, transformed as the app does on boot
// in BuildFGAChecker), and asserts the decision OpenFGA returns.
//
// It requires docker and network access to pull the OpenFGA image, so it is
// gated behind the fga_integration build tag. Run it with:
//
//	go test -tags fga_integration ./api/ -run TestFGAIntegration -v
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/openfga/go-sdk/client"
	"github.com/openfga/language/pkg/go/transformer"
)

// fixedRole implements authz.Memberships with a constant role for every lookup
// (RoleNone means "not a member").
type fixedRole struct{ role authz.Role }

func (m fixedRole) Role(context.Context, string, string) (authz.Role, error) { return m.role, nil }

// fixedOwner implements authz.Ownership with a constant owning team.
type fixedOwner struct{ team string }

func (o fixedOwner) OwnerTeam(context.Context, authz.Object) (string, error) { return o.team, nil }

// dockerStdout runs docker and returns its stdout alone. Stderr stays separate because the
// caller reads a container id off stdout, and an image pull's progress would corrupt the
// id.
func dockerStdout(args ...string) (string, error) {
	cmd := exec.Command("docker", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, stderr.String())
	}
	return strings.TrimSpace(string(out)), nil
}

// envOpenFGA names an OpenFGA that is already running, such as an Argo sidecar when no
// docker daemon is in reach. bootstrapFGA creates a store per call, so sharing one server
// still gives every test a model of its own.
const envOpenFGA = "DAGWEAVE_TEST_OPENFGA"

// openFGAImage is the server startOpenFGA runs. internal/renovatecfg checks it agrees with
// scripts/integration-test.sh.
//
// renovate: datasource=docker depName=openfga/openfga
const openFGAImage = "openfga/openfga:v1.18.1"

// startOpenFGA returns the HTTP API URL of a healthy OpenFGA: the one envOpenFGA names, or
// an ephemeral container removed with t.Cleanup. It never skips: a run with the
// fga_integration tag must not report ok without reaching a server.
func startOpenFGA(t *testing.T) string {
	t.Helper()
	if apiURL := os.Getenv(envOpenFGA); apiURL != "" {
		return waitHealthy(t, apiURL, "")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatalf("docker is not on PATH and %s is unset, so there is no OpenFGA for this suite to decide against: %v", envOpenFGA, err)
	}
	// Docker picks the port; a fixed one collides with the machine and with a second copy of this suite.
	cid, err := dockerStdout("run", "-d", "--rm",
		// scripts/integration-test.sh sweeps this label when a panic or timeout skips the cleanup below.
		"--label", "dagweave-itest="+os.Getenv("DAGWEAVE_ITEST_RUN"),
		"-p", "127.0.0.1::8080", openFGAImage, "run")
	if err != nil {
		t.Fatalf("start %s: %v", openFGAImage, err)
	}
	// -v as well as -f: this rm beats the --rm reaper, and the anonymous volume goes with it.
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", "-v", cid).Run() })

	published, err := dockerStdout("port", cid, "8080")
	if err != nil {
		t.Fatalf("read the published port of %s: %v", openFGAImage, err)
	}
	addr, _, _ := strings.Cut(published, "\n")
	if addr == "" {
		t.Fatalf("docker published no host port for %s", openFGAImage)
	}
	return waitHealthy(t, "http://"+addr, cid)
}

// waitHealthy blocks until /healthz answers 200. A sidecar starts alongside the step, so
// the first attempt often fails.
func waitHealthy(t *testing.T, apiURL, cid string) string {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(apiURL + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return apiURL
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	if cid == "" {
		t.Fatalf("%s names %s, which was not healthy within 30s", envOpenFGA, apiURL)
	}
	t.Fatalf("openfga did not become healthy within 30s\n%s", pgtest.ContainerDiag(cid))
	return ""
}

// bootstrapFGA creates a fresh store and writes the real model.fga to the running
// OpenFGA, exactly as BuildFGAChecker does on boot, returning a configured client.
func bootstrapFGA(t *testing.T, apiURL string) *client.OpenFgaClient {
	t.Helper()
	ctx := context.Background()
	fga, err := client.NewSdkClient(&client.ClientConfiguration{ApiUrl: apiURL})
	if err != nil {
		t.Fatalf("new sdk client: %v", err)
	}
	st, err := fga.CreateStore(ctx).Body(client.ClientCreateStoreRequest{Name: "dagweave-test"}).Execute()
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	if err := fga.SetStoreId(st.GetId()); err != nil {
		t.Fatalf("set store id: %v", err)
	}
	pinModel(t, fga, authz.ModelDSL)
	return fga
}

// pinModel writes dsl into the client's store and pins the client to it.
func pinModel(t *testing.T, fga *client.OpenFgaClient, dsl string) {
	t.Helper()
	modelJSON, err := transformer.TransformDSLToJSON(dsl)
	if err != nil {
		t.Fatalf("transform model.fga: %v", err)
	}
	var body client.ClientWriteAuthorizationModelRequest
	if err := json.Unmarshal([]byte(modelJSON), &body); err != nil {
		t.Fatalf("decode model: %v", err)
	}
	resp, err := fga.WriteAuthorizationModel(context.Background()).Body(body).Execute()
	if err != nil {
		t.Fatalf("write model: %v", err)
	}
	if err := fga.SetAuthorizationModelId(resp.GetAuthorizationModelId()); err != nil {
		t.Fatalf("set model id: %v", err)
	}
}

// TestFGAIntegration exercises the real OpenFGA decision for the write/create/read
// paths that RBAC_BACKEND=fga gates every save and list on.
func TestFGAIntegration(t *testing.T) {
	apiURL := startOpenFGA(t)
	fga := bootstrapFGA(t, apiURL)

	// Zero-backfill: the store holds no tuples; every edge a decision needs is
	// supplied per-request as a contextual tuple by FGAChecker.Can.
	checker := func(role authz.Role) authz.Checker {
		return authz.NewFGA(sdkClient{c: fga}, fixedRole{role: role}, fixedOwner{team: "T"}, nil, true)
	}
	owner := checker(authz.RoleOwner)    // owner of team T
	editor := checker(authz.RoleEditor)  // editor of team T
	nonmember := checker(authz.RoleNone) // a real user who is not in team T

	wf := authz.Object{Type: "workflow", ID: "wf1"} // a concrete workflow owned by T
	coll := authz.Object{Type: "workflow"}          // collection / create (empty id)
	ctx := context.Background()
	sub := authz.Subject{UserID: "U"}

	assert := func(name string, c authz.Checker, act authz.Action, obj authz.Object, want bool) {
		t.Helper()
		got, err := c.Can(ctx, sub, act, obj)
		if err != nil {
			t.Fatalf("%s: Can error: %v", name, err)
		}
		if got != want {
			t.Errorf("%s: Can(%s, %+v) = %v, want %v", name, act, obj, got, want)
		}
	}

	// --- an owner/editor of T can save (write + create) ---
	assert("owner write", owner, authz.ActionWorkflowWrite, wf, true)
	assert("owner create", owner, authz.ActionWorkflowCreate, coll, true)
	assert("editor write", editor, authz.ActionWorkflowWrite, wf, true)
	assert("editor create", editor, authz.ActionWorkflowCreate, coll, true)

	// --- a user NOT in T is denied both ---
	assert("nonmember write", nonmember, authz.ActionWorkflowWrite, wf, false)
	assert("nonmember create", nonmember, authz.ActionWorkflowCreate, coll, false)

	// --- the read/list path still allows the owner ---
	assert("owner read concrete", owner, authz.ActionWorkflowRead, wf, true)
	assert("owner list", owner, authz.ActionWorkflowRead, coll, true)
	assert("nonmember read concrete", nonmember, authz.ActionWorkflowRead, wf, false)
	assert("nonmember list", nonmember, authz.ActionWorkflowRead, coll, false)
}

// A solo account, against a real OpenFGA. A personal team is its user (the team id is the
// user id, api/auth.go) and has no membership row, so the role comes back empty, no
// contextual tuple is built, and OpenFGA is asked to grant on nothing. TestFGAIntegration
// above uses distinct team and user ids, so it never covers this.
//
// The unit test in authz/fga_test.go checks the tuple is constructed. This checks that a
// real server answers yes, which a mock cannot.
func TestFGAIntegrationPersonalTeam(t *testing.T) {
	apiURL := startOpenFGA(t)
	fga := bootstrapFGA(t, apiURL)

	const user = "U-solo"
	// No role for anybody, and the owning team IS the user: a personal team.
	solo := authz.NewFGA(sdkClient{c: fga}, fixedRole{role: authz.RoleNone}, fixedOwner{team: user}, nil, true)
	ctx := context.Background()
	sub := authz.Subject{UserID: user}

	for _, tc := range []struct {
		name string
		act  authz.Action
		obj  authz.Object
	}{
		{"read own workflow", authz.ActionWorkflowRead, authz.Object{Type: "workflow", ID: "wf1"}},
		{"write own workflow", authz.ActionWorkflowWrite, authz.Object{Type: "workflow", ID: "wf1"}},
		{"create in own team", authz.ActionWorkflowCreate, authz.Object{Type: "workflow"}},
	} {
		got, err := solo.Can(ctx, sub, tc.act, tc.obj)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !got {
			t.Errorf("%s: refused, so a solo account cannot use the product at all", tc.name)
		}
	}

	// The boundary, against the same real server: somebody else's personal team
	// is still closed. The id equality is the only thing that separates them.
	stranger := authz.NewFGA(sdkClient{c: fga}, fixedRole{role: authz.RoleNone}, fixedOwner{team: "U-someone-else"}, nil, true)
	got, err := stranger.Can(ctx, sub, authz.ActionWorkflowRead, authz.Object{Type: "workflow", ID: "wf1"})
	if err != nil {
		t.Fatal(err)
	}
	if got {
		t.Error("a caller read a workflow owned by another user's personal team")
	}
}

// fixedGroups puts every caller in the same groups.
type fixedGroups []string

func (g fixedGroups) GroupsFor(context.Context, string, string) ([]string, error) { return g, nil }

// Group grants decided by a real OpenFGA, against the widened model, plus the tuple shape written before groups existed.
func TestFGAIntegrationGroups(t *testing.T) {
	apiURL := startOpenFGA(t)
	fga := bootstrapFGA(t, apiURL)
	ctx := context.Background()

	// Neither caller is a member of team T, so only an explicit tuple can let them through.
	loner := authz.NewFGA(sdkClient{c: fga}, fixedRole{}, fixedOwner{team: "T"}, nil, true)
	inGroup := authz.NewFGA(sdkClient{c: fga}, fixedRole{}, fixedOwner{team: "T"}, fixedGroups{"G"}, true)

	wf := authz.Object{Type: "workflow", ID: "wf-group"}
	sub := authz.Subject{UserID: "U"}

	assert := func(name string, c authz.Checker, act authz.Action, want bool) {
		t.Helper()
		got, err := c.Can(ctx, sub, act, wf)
		if err != nil {
			t.Fatalf("%s: Can error: %v", name, err)
		}
		if got != want {
			t.Errorf("%s: Can(%s) = %v, want %v", name, act, got, want)
		}
	}

	// A tuple written the old way, before [user] was widened to [user, group#member].
	if _, err := fga.WriteTuples(ctx).Body([]client.ClientTupleKey{
		{User: "user:U", Relation: "editor", Object: "workflow:wf-group"},
	}).Execute(); err != nil {
		t.Fatalf("write legacy user tuple: %v", err)
	}
	assert("legacy user editor still writes", loner, authz.ActionWorkflowWrite, true)
	assert("legacy user editor still reads", loner, authz.ActionWorkflowRead, true)
	assert("legacy user editor still runs", loner, authz.ActionWorkflowRun, true)
	if _, err := fga.DeleteTuples(ctx).Body([]client.ClientTupleKeyWithoutCondition{
		{User: "user:U", Relation: "editor", Object: "workflow:wf-group"},
	}).Execute(); err != nil {
		t.Fatalf("delete legacy user tuple: %v", err)
	}
	assert("revoked user editor stops writing", loner, authz.ActionWorkflowWrite, false)

	// The same object, granted to a group instead of a person.
	if err := inGroup.Grant(ctx, wf, "runner", authz.Subject{GroupID: "G"}); err != nil {
		t.Fatalf("Grant to group: %v", err)
	}
	assert("group member runs", inGroup, authz.ActionWorkflowRun, true)
	assert("group member cannot write", inGroup, authz.ActionWorkflowWrite, false)
	assert("outsider cannot run", loner, authz.ActionWorkflowRun, false)

	// GrantsFor reads the group subject back rather than skipping it.
	grants, err := inGroup.GrantsFor(ctx, wf)
	if err != nil {
		t.Fatalf("GrantsFor: %v", err)
	}
	if len(grants) != 1 || grants[0].GroupID != "G" || grants[0].UserID != "" || grants[0].Relation != "runner" {
		t.Fatalf("GrantsFor = %+v, want one group runner grant", grants)
	}

	if err := inGroup.Revoke(ctx, wf, "runner", authz.Subject{GroupID: "G"}); err != nil {
		t.Fatalf("Revoke group: %v", err)
	}
	assert("group member stops running after revoke", inGroup, authz.ActionWorkflowRun, false)
}

// Dispatch scoping decided by a real OpenFGA. The mocked test cannot see whether the model
// withholds dispatcher from an owner; this can.
func TestFGAIntegrationDispatch(t *testing.T) {
	apiURL := startOpenFGA(t)
	fga := bootstrapFGA(t, apiURL)
	ctx := context.Background()

	// A team owner, the most privileged coarse role there is, and a non-member in a group.
	owner := authz.NewFGA(sdkClient{c: fga}, fixedRole{role: authz.RoleOwner}, fixedOwner{team: "T"}, nil, true)
	inGroup := authz.NewFGA(sdkClient{c: fga}, fixedRole{}, fixedOwner{team: "T"}, fixedGroups{"release"}, true)

	scope := authz.Object{Type: "namespace", ID: "scope-prod"}
	conn := authz.Object{Type: "connector", ID: "conn-1"}
	sub := authz.Subject{UserID: "U"}

	assert := func(name string, c authz.Checker, obj authz.Object, want bool) {
		t.Helper()
		got, err := c.Can(ctx, sub, authz.ActionNamespaceDispatch, obj)
		if err != nil {
			t.Fatalf("%s: Can error: %v", name, err)
		}
		if got != want {
			t.Errorf("%s: Can(namespace:dispatch, %+v) = %v, want %v", name, obj, got, want)
		}
	}

	// Nothing granted yet, so owning the team grants nothing here.
	assert("team owner without a grant", owner, scope, false)
	assert("team owner without a grant, on the connector", owner, conn, false)

	if err := inGroup.Grant(ctx, scope, authz.RelationDispatcher, authz.Subject{GroupID: "release"}); err != nil {
		t.Fatalf("Grant dispatcher to group: %v", err)
	}
	assert("granted group member", inGroup, scope, true)
	assert("team owner is still out", owner, scope, false)

	// A dispatch grant must not leak into the ordinary verbs on the same object.
	for _, act := range []authz.Action{authz.ActionConnectorRead, authz.ActionConnectorWrite, authz.ActionConnectorDelete} {
		got, err := inGroup.Can(ctx, sub, act, conn)
		if err != nil {
			t.Fatalf("Can(%s): %v", act, err)
		}
		if got {
			t.Errorf("Can(%s) = true for a subject holding only dispatch", act)
		}
	}

	// A collection check has no object id, so it denies without reaching OpenFGA.
	got, err := owner.Can(ctx, sub, authz.ActionNamespaceDispatch, authz.Object{Type: "namespace"})
	if err != nil || got {
		t.Fatalf("collection dispatch check = %v, %v; want false, nil", got, err)
	}

	if err := inGroup.Revoke(ctx, scope, authz.RelationDispatcher, authz.Subject{GroupID: "release"}); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	assert("revoked group member", inGroup, scope, false)

	// The whole-connector grant the scope pane writes, against a real model rather than a mock.
	if err := inGroup.Grant(ctx, conn, authz.RelationDispatcher, authz.Subject{GroupID: "release"}); err != nil {
		t.Fatalf("Grant dispatcher on the connector: %v", err)
	}
	assert("group member granted the connector", inGroup, conn, true)
	assert("team owner is still out on the connector", owner, conn, false)
	if err := inGroup.Revoke(ctx, conn, authz.RelationDispatcher, authz.Subject{GroupID: "release"}); err != nil {
		t.Fatalf("Revoke on the connector: %v", err)
	}
	assert("revoked on the connector", inGroup, conn, false)
}

// TestFGAIntegrationDispatchRole: a grant to a team role, decided by the real model for
// each role, on both kinds of target, then read back and revoked.
func TestFGAIntegrationDispatchRole(t *testing.T) {
	sdk := sdkClient{c: bootstrapFGA(t, startOpenFGA(t))}
	ctx := context.Background()
	as := func(role authz.Role, team string) authz.Checker {
		return authz.NewFGA(sdk, fixedRole{role: role}, fixedOwner{team: team}, nil, true)
	}
	can := func(role authz.Role, team string, obj authz.Object) bool {
		t.Helper()
		ok, err := as(role, team).Can(ctx, authz.Subject{UserID: "U"}, authz.ActionNamespaceDispatch, obj)
		if err != nil {
			t.Fatalf("Can(%s of %s, %+v): %v", role, team, obj, err)
		}
		return ok
	}
	grants := as(authz.RoleOwner, "T")

	for _, typ := range []string{"namespace", "connector"} {
		for _, granted := range authz.DispatchRoles {
			obj := authz.Object{Type: typ, ID: "for-" + granted.String()}
			sub := authz.Subject{TeamID: "T", Role: granted}
			// Twice, because granting what is already granted is not an error.
			for range 2 {
				if err := grants.Grant(ctx, obj, authz.RelationDispatcher, sub); err != nil {
					t.Fatalf("Grant %s on %s: %v", granted, typ, err)
				}
			}
			for _, role := range []authz.Role{authz.RoleNone, authz.RoleViewer, authz.RoleEditor, authz.RoleAdmin, authz.RoleOwner} {
				if got, want := can(role, "T", obj), role.CoversDispatchGrant(granted); got != want {
					t.Errorf("%s granted to %s: %q may run = %v, want %v", typ, granted, role, got, want)
				}
			}
			// The same object seen as another team's: its owner holds that team's role, not T's.
			if can(authz.RoleOwner, "other", obj) {
				t.Errorf("%s granted to %s of T let another team's owner in", typ, granted)
			}
			got, err := grants.GrantsFor(ctx, obj)
			if want := (authz.Grantee{TeamID: "T", Role: granted, Relation: authz.RelationDispatcher}); err != nil || len(got) != 1 || got[0] != want {
				t.Errorf("GrantsFor = %+v, %v; want only %+v", got, err, want)
			}
			// Twice again, as the embedded backend allows.
			for range 2 {
				if err := grants.Revoke(ctx, obj, authz.RelationDispatcher, sub); err != nil {
					t.Fatalf("Revoke %s on %s: %v", granted, typ, err)
				}
			}
			if can(authz.RoleOwner, "T", obj) {
				t.Errorf("%s: the owner still runs after the %s grant was revoked", typ, granted)
			}
		}
	}

	// The model itself has no viewer grant to store.
	if err := sdk.Write(ctx, "team:T#viewer", authz.RelationDispatcher, "namespace:v"); err == nil {
		t.Error("the model stored a dispatch grant to every viewer")
	}
}

// TestFGAIntegrationDispatchRoleUpgrade: an install whose model predates role grants. Its
// grants survive the new model, and until then a role grant is refused and harms nothing.
func TestFGAIntegrationDispatchRoleUpgrade(t *testing.T) {
	fga := bootstrapFGA(t, startOpenFGA(t))
	sdk := sdkClient{c: fga}
	ctx := context.Background()
	before := strings.NewReplacer(
		", team#editor_or_above, team#admin_or_above, team#owner]", "]",
		"    define editor_or_above: editor or admin or owner\n", "",
		"    define admin_or_above: admin or owner\n", "",
	).Replace(authz.ModelDSL)
	if strings.Contains(before, "or_above") || strings.Contains(before, "team#") {
		t.Fatal("the old model still names a role userset, so this proves nothing")
	}
	pinModel(t, fga, before)

	scope := authz.Object{Type: "namespace", ID: "s"}
	person := authz.NewFGA(sdk, fixedRole{role: authz.RoleEditor}, fixedOwner{team: "T"}, nil, true)
	grouped := authz.NewFGA(sdk, fixedRole{role: authz.RoleEditor}, fixedOwner{team: "T"}, fixedGroups{"release"}, true)
	can := func(c authz.Checker, user string) bool {
		t.Helper()
		ok, err := c.Can(ctx, authz.Subject{UserID: user}, authz.ActionNamespaceDispatch, scope)
		if err != nil {
			t.Fatalf("Can(%s): %v", user, err)
		}
		return ok
	}
	for _, sub := range []authz.Subject{{UserID: "bob"}, {GroupID: "release"}} {
		if err := person.Grant(ctx, scope, authz.RelationDispatcher, sub); err != nil {
			t.Fatalf("Grant %+v on the old model: %v", sub, err)
		}
	}
	editors := authz.Subject{TeamID: "T", Role: authz.RoleEditor}
	if err := person.Grant(ctx, scope, authz.RelationDispatcher, editors); !errors.Is(err, errFGAModelTooOld) {
		t.Fatalf("a role grant on the old model = %v, want errFGAModelTooOld", err)
	}
	assertOldGrants := func(when string) {
		t.Helper()
		if !can(person, "bob") || !can(grouped, "carol") {
			t.Errorf("%s: a grant made on the old model stopped working", when)
		}
	}
	assertOldGrants("on the old model")
	if can(person, "dave") {
		t.Error("the refused role grant let an editor in")
	}

	// What a restart with an unpinned model does: the new model goes into the same store.
	pinModel(t, fga, authz.ModelDSL)
	assertOldGrants("on the new model")
	if can(person, "dave") {
		t.Error("the new model alone let an editor in")
	}
	if err := person.Grant(ctx, scope, authz.RelationDispatcher, editors); err != nil {
		t.Fatalf("a role grant on the new model: %v", err)
	}
	if !can(person, "dave") {
		t.Error("an editor was refused under the role grant")
	}

	// Going back to the old model leaves the old grants, and the role grant opens nothing.
	pinModel(t, fga, before)
	assertOldGrants("back on the old model")
	if can(person, "dave") {
		t.Error("the old model honours a role grant it does not know")
	}
	if err := person.Revoke(ctx, scope, authz.RelationDispatcher, editors); err != nil {
		t.Errorf("revoking the role grant on the old model: %v", err)
	}
}
