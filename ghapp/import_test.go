package ghapp

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestListRepoYAML filters the recursive git tree to YAML blobs, honours a
// subpath prefix, drops oversized blobs, and preserves tree order.
func TestListRepoYAML(t *testing.T) {
	key := newTestKey(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/acme/widget/git/trees/main", func(w http.ResponseWriter, r *http.Request) {
		if got := bearer(t, r); got != "ghs_repo_token" {
			t.Errorf("tree bearer = %q, want the repo install token", got)
		}
		if r.URL.Query().Get("recursive") != "1" {
			t.Errorf("recursive = %q, want 1", r.URL.Query().Get("recursive"))
		}
		_, _ = w.Write([]byte(`{"tree":[
			{"path":"workflows/a.yaml","type":"blob","size":120},
			{"path":"workflows/b.yml","type":"blob","size":80},
			{"path":"workflows/huge.yaml","type":"blob","size":9999999},
			{"path":"workflows","type":"tree","size":0},
			{"path":"README.md","type":"blob","size":10},
			{"path":"other/c.yaml","type":"blob","size":30}
		]}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	c := newTestClient(t, key, ts.URL)
	got, err := c.ListRepoYAML(context.Background(), "ghs_repo_token", "acme", "widget", "main", "workflows")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"workflows/a.yaml", "workflows/b.yml"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v (subpath + yaml + size filtered)", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("path[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestFetchRepoFile base64-decodes the contents payload at the requested ref.
func TestFetchRepoFile(t *testing.T) {
	key := newTestKey(t)
	raw := "kind: WorkflowTemplate\nmetadata:\n  name: hello\n"
	// GitHub wraps base64 at 60 columns; a short payload has no wrap but the
	// decoder tolerates either.
	encoded := base64.StdEncoding.EncodeToString([]byte(raw))

	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/acme/widget/contents/workflows/hello.yaml", func(w http.ResponseWriter, r *http.Request) {
		if got := bearer(t, r); got != "ghs_repo_token" {
			t.Errorf("contents bearer = %q, want the repo install token", got)
		}
		if r.URL.Query().Get("ref") != "main" {
			t.Errorf("ref = %q, want main", r.URL.Query().Get("ref"))
		}
		_, _ = w.Write([]byte(`{"content":"` + encoded + `","encoding":"base64","size":` +
			itoa(len(raw)) + `}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	c := newTestClient(t, key, ts.URL)
	got, err := c.FetchRepoFile(context.Background(), "ghs_repo_token", "acme", "widget", "workflows/hello.yaml", "main")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != raw {
		t.Fatalf("content = %q, want %q", got, raw)
	}
}

// TestFetchRepoFileRejectsNonBase64: a blob GitHub declines to inline (encoding
// "none") is an error, so the caller can fail that one file and continue.
func TestFetchRepoFileRejectsNonBase64(t *testing.T) {
	key := newTestKey(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/acme/widget/contents/big.yaml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"content":"","encoding":"none","size":5}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	c := newTestClient(t, key, ts.URL)
	if _, err := c.FetchRepoFile(context.Background(), "ghs_repo_token", "acme", "widget", "big.yaml", ""); err == nil {
		t.Fatal("want error for a non-base64 (uninlined) blob")
	}
}

// itoa is a tiny int->string helper so the test fixture can inline a size.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
