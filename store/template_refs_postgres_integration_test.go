//go:build pg_integration

// The SQL half of the shared table in template_refs_test.go. Memory folds Go map
// keys, so it cannot catch a DISTINCT over the wrong column, an owner predicate the
// query never got, or the join to workflow_templates that UsedByBase has and this
// one must not. Only a real Postgres with the embedded migrations applied as in
// production can. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresReferencedTemplateNames -v
package store

import "testing"

func TestPostgresReferencedTemplateNames(t *testing.T) {
	runReferencedTemplateNames(t, startPostgres(t))
}
