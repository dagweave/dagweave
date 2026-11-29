package authz

import (
	"testing"

	transformer "github.com/openfga/language/pkg/go/transformer"
)

// TestModelDSLTransforms guards the embedded OpenFGA model: BuildFGAChecker
// transforms model.fga (DSL) to JSON on boot and log.Fatals if it fails, so a
// DSL syntax error there crash-loops the api the moment RBAC_BACKEND=fga engages.
// The FGAChecker unit tests use a fake client and never exercise the real
// transform, so this test is the gate that catches a bad model at `make check`
// instead of at deploy. (A tupleset reference in the DSL is `rel from tupleset`,
// not the JSON-style `tupleset#rel`.)
func TestModelDSLTransforms(t *testing.T) {
	if _, err := transformer.TransformDSLToJSON(ModelDSL); err != nil {
		t.Fatalf("model.fga does not transform: the api would crash-loop under RBAC_BACKEND=fga:\n%v", err)
	}
}
