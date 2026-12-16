// Package pgtest is where the pg_integration suites get their database.
//
// DAGWEAVE_TEST_POSTGRES names a Postgres that is already running, and
// each caller gets a freshly created database on it. Unset, every caller starts a
// Postgres container of its own, as a laptop does. The address form lets the same
// suites run in a pod beside an Argo sidecar with no docker daemon.
package pgtest

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// EnvDSN holds a DSN for a Postgres these suites may create databases on.
const EnvDSN = "DAGWEAVE_TEST_POSTGRES"

// Server is the Postgres a suite's databases are made on: the one EnvDSN names,
// or a container started for this test.
type Server struct {
	// admin is a DSN for a database that already exists, used to CREATE DATABASE.
	admin string
}

// Start returns a Postgres that is answering, or fails the test. Asking for the
// pg_integration tag is asking for the database, so an unreachable one is a
// Fatal: a skip would print ok for a package that tested nothing.
func Start(t *testing.T) *Server {
	t.Helper()
	if dsn := os.Getenv(EnvDSN); dsn != "" {
		return &Server{admin: waitReady(t, dsn)}
	}
	return &Server{admin: startContainer(t)}
}

// Fresh is Start plus one empty database, which is all most callers want.
func Fresh(t *testing.T) string {
	t.Helper()
	return Start(t).Database(t, "")
}

// dbSeq separates two databases in one process; the pid separates the package
// binaries go test runs at once, which on one shared server all land here.
var dbSeq atomic.Uint64

var notIdentifier = regexp.MustCompile(`[^a-z0-9_]`)

// nextDatabaseName is a name no other caller will pick, and a legal identifier.
func nextDatabaseName(label string) string {
	name := fmt.Sprintf("dagweave_%d_%d", os.Getpid(), dbSeq.Add(1))
	if clean := notIdentifier.ReplaceAllString(strings.ToLower(label), "_"); clean != "" {
		name += "_" + clean
	}
	if len(name) > 63 {
		name = name[:63]
	}
	return name
}

// Database creates an empty database and returns a DSN for it. label only shows
// up in the name, which is unique either way.
func (s *Server) Database(t *testing.T, label string) string {
	t.Helper()
	name := nextDatabaseName(label)

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, s.admin)
	if err != nil {
		t.Fatalf("connect to %s to create a database: %v", redact(s.admin), err)
	}
	_, err = conn.Exec(ctx, `CREATE DATABASE `+name)
	_ = conn.Close(ctx)
	if err != nil {
		t.Fatalf("create database %s: %v", name, err)
	}
	t.Cleanup(func() { dropDatabase(t, s.admin, name) })

	return withDatabase(t, s.admin, name)
}

// dropDatabase is best effort: a database left behind is a leak on a shared
// server, not a reason to redden a test that passed.
func dropDatabase(t *testing.T, admin, name string) {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close(ctx) }()
	// FORCE, because a pool the test forgot to close would otherwise hold it open.
	if _, err := conn.Exec(ctx, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`); err != nil {
		t.Logf("pgtest: %s was left behind on %s: %v", name, redact(admin), err)
	}
}

// withDatabase points a DSN at a different database, keeping everything else.
func withDatabase(t *testing.T, dsn, name string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("%s is not a URL: %v", EnvDSN, err)
	}
	u.Path = "/" + name
	return u.String()
}

// redact keeps a password out of a failure message that CI logs.
func redact(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return "the configured Postgres"
	}
	u.User = nil
	return u.String()
}

// waitReady blocks until the DSN accepts a connection and returns it. A sidecar
// starts beside the step rather than before it, so the first attempt often loses.
func waitReady(t *testing.T, dsn string) string {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(60 * time.Second)
	var last error
	for {
		conn, err := pgx.Connect(ctx, dsn)
		if err == nil {
			_ = conn.Close(ctx)
			return dsn
		}
		last = err
		if time.Now().After(deadline) {
			t.Fatalf("%s names %s, which never accepted a connection in 60s: %v",
				EnvDSN, redact(dsn), last)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// postgresImage is the image startContainer runs. internal/renovatecfg checks it agrees with
// scripts/integration-test.sh and compose.yaml.
//
// renovate: datasource=docker depName=postgres
const postgresImage = "postgres:18"

// startContainer runs an ephemeral Postgres and returns a DSN for it,
// registering teardown with t.Cleanup.
func startContainer(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatalf("docker is not on PATH and %s is unset, so there is no Postgres for this suite: %v", EnvDSN, err)
	}
	// Docker picks the port; a fixed one collides with the machine and with a second copy of this suite.
	cid, err := dockerStdout("run", "-d", "--rm",
		"-p", "127.0.0.1::5432",
		// scripts/integration-test.sh sweeps this label when a panic or timeout skips the cleanup below.
		"--label", "dagweave-itest="+os.Getenv("DAGWEAVE_ITEST_RUN"),
		"-e", "POSTGRES_USER=dagweave",
		"-e", "POSTGRES_PASSWORD=dagweave",
		"-e", "POSTGRES_DB=dagweave",
		postgresImage)
	if err != nil {
		t.Fatalf("start %s: %v", postgresImage, err)
	}
	// -v as well as -f: this beats the --rm reaper, and the anonymous volume goes with it.
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", "-v", cid).Run() })

	published, err := dockerStdout("port", cid, "5432")
	if err != nil {
		t.Fatalf("read the published port of %s: %v", postgresImage, err)
	}
	addr, _, _ := strings.Cut(published, "\n")
	if addr == "" {
		t.Fatalf("docker published no host port for %s", postgresImage)
	}

	dsn := "postgres://dagweave:dagweave@" + addr + "/dagweave?sslmode=disable"
	ctx := context.Background()
	deadline := time.Now().Add(60 * time.Second)
	for {
		// Cheap TCP probe first, so a connect is only attempted once the port answers.
		if conn, derr := net.DialTimeout("tcp", addr, time.Second); derr == nil {
			_ = conn.Close()
			if c, perr := pgx.Connect(ctx, dsn); perr == nil {
				_ = c.Close(ctx)
				return dsn
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("postgres did not become ready within 60s\n%s", ContainerDiag(cid))
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// dockerStdout runs docker and returns its stdout alone. Stderr is kept separate
// because the caller reads a container id off stdout, and an image pull's progress
// folded in would corrupt the id rather than fail.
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

// ContainerDiag reports the host state a readiness timeout is usually really about:
// a docker host out of disk resets connections rather than reporting ENOSPC. Best
// effort: a command that is missing or fails contributes its error and nothing else.
func ContainerDiag(cid string) string {
	var b strings.Builder
	for _, argv := range [][]string{
		{"df", "-h", "/"},
		{"docker", "system", "df"},
		{"docker", "logs", "--tail", "40", cid},
	} {
		fmt.Fprintf(&b, "$ %s\n", strings.Join(argv, " "))
		out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
		b.Write(out)
		if err != nil {
			fmt.Fprintf(&b, "(%s failed: %v)\n", argv[0], err)
		}
	}
	return b.String()
}
