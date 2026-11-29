// The origins refusal is a log.Fatal in main, so these drive the real binary
// rather than a predicate extracted to be easy to call. What is under test is
// whether an operator who forgot one variable gets a process or an error, and
// only the process can answer that. The origins cases pin the scope in both
// directions: the one deployment shape that must not start, and the three
// shapes already in this repo that must carry on starting. Every case runs off
// one build, because the link is the only slow part.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// refusal is the sentence requireAllowedOrigins dies on. Matching the variable
// name rather than the whole message keeps this from rewording under a copy edit
// while still telling the two boot failures apart.
const refusal = "no ALLOWED_ORIGINS"

// unreachablePostgres is a DATABASE_URL nothing answers. The origin check runs
// before the first dial, so the refusal fires on this and store.Open never gets
// far enough to fail for its own reasons.
const unreachablePostgres = "postgres://dagweave:dagweave@127.0.0.1:1/dagweave?sslmode=disable"

// buildServer compiles cmd/server into a temp dir. The package is already built
// by the time the suite runs, so this is a cache hit and costs a link.
func buildServer(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "server")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build cmd/server: %v\n%s", err, out)
	}
	return bin
}

// boot starts the binary with exactly env and nothing else inherited, so a
// developer's own ALLOWED_ORIGINS cannot decide the result. It reports whether
// the server reached the listen, plus everything it logged on the way.
func boot(t *testing.T, bin string, env ...string) (bool, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin)
	cmd.Env = append([]string{"ADDR=127.0.0.1:0"}, env...)
	pipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatalf("stderr pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", bin, err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	var logged strings.Builder
	sc := bufio.NewScanner(pipe)
	for sc.Scan() {
		logged.WriteString(sc.Text())
		logged.WriteString("\n")
		if strings.Contains(sc.Text(), "listening on") {
			return true, logged.String()
		}
	}
	return false, logged.String()
}

func TestBootRefusesAnOriginlessDeployment(t *testing.T) {
	bin := buildServer(t)

	// The failure the refusal exists for, and the only shape that must not start.
	t.Run("auth on a database with no origins", func(t *testing.T) {
		up, logged := boot(t, bin, "AUTH_ENABLED=true", "DATABASE_URL="+unreachablePostgres)
		if up {
			t.Fatalf("the server is listening with auth on, a database, and no ALLOWED_ORIGINS, so every cross-site write is permitted and a reset link points wherever the caller said\n%s", logged)
		}
		if !strings.Contains(logged, refusal) {
			t.Fatalf("the server stopped, but not on the origins check, so this proves nothing about it\n%s", logged)
		}
	})

	// Dying on the database nothing answers is the proof it got past this check.
	t.Run("origins named", func(t *testing.T) {
		_, logged := boot(t, bin, "AUTH_ENABLED=true",
			"DATABASE_URL="+unreachablePostgres, "ALLOWED_ORIGINS=https://app.dagweave.com")
		if strings.Contains(logged, refusal) {
			t.Fatalf("a deployment that named its origin was refused anyway\n%s", logged)
		}
	})

	// web/playwright.shots-audit.config.ts and web/shots/mcp/capture.sh are this.
	t.Run("auth with no database", func(t *testing.T) {
		up, logged := boot(t, bin, "AUTH_ENABLED=true")
		if !up {
			t.Fatalf("auth against the memory store no longer starts, and it loses every user on restart anyway, so this is a laptop the refusal has no business stopping\n%s", logged)
		}
	})

	// compose.yaml and web/playwright.config.ts both leave AUTH_ENABLED unset.
	t.Run("no auth", func(t *testing.T) {
		up, logged := boot(t, bin)
		if !up {
			t.Fatalf("the auth-off default no longer starts, which is the quickstart and the e2e api both\n%s", logged)
		}
	})
}

// appKeyFile writes a throwaway App private key and returns its path. Generated
// per run rather than checked in, so no fixture here ever has to be treated as a
// credential.
func appKeyFile(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate an App key: %v", err)
	}
	path := filepath.Join(t.TempDir(), "app.pem")
	block := &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("write the App key: %v", err)
	}
	return path
}

// TestBootNamesTheAppOAuthPairWhenItIsMissing: an App with no user-to-server
// registration starts, because everything but claiming an installation works
// without one, and the refusal a user reads names no variable. That leaves the
// boot log as the only place an operator is told which two names are missing, and
// that they are not the pair Sign in with GitHub already uses on the same host.
func TestBootNamesTheAppOAuthPairWhenItIsMissing(t *testing.T) {
	bin := buildServer(t)
	key := appKeyFile(t)
	app := []string{"GITHUB_APP_ID=1234567", "GITHUB_APP_PRIVATE_KEY_PATH=" + key}

	t.Run("pair unset", func(t *testing.T) {
		up, logged := boot(t, bin, app...)
		if !up {
			t.Fatalf("the App without its OAuth pair no longer starts, which takes the repo dropdown, publish and the webhook receiver down over a credential none of them use\n%s", logged)
		}
		for _, want := range []string{"GITHUB_APP_CLIENT_ID", "GITHUB_APP_CLIENT_SECRET"} {
			if !strings.Contains(logged, want) {
				t.Fatalf("boot never says %s, so an operator reads \"github app client enabled\" and nothing about the half that is not\n%s", want, logged)
			}
		}
		// The confusion this warning ends: the pair that is set on the box is the sign-in app's.
		if !strings.Contains(logged, "GITHUB_CLIENT_ID") {
			t.Fatalf("boot names the two missing variables but not the similarly named pair they get mistaken for, which is how this stayed hidden from the day the route shipped\n%s", logged)
		}
	})

	t.Run("pair set", func(t *testing.T) {
		up, logged := boot(t, bin, append(app, "GITHUB_APP_CLIENT_ID=Iv1.test", "GITHUB_APP_CLIENT_SECRET=shh")...)
		if !up {
			t.Fatalf("a fully configured App no longer starts\n%s", logged)
		}
		if strings.Contains(logged, "GITHUB_APP_CLIENT_ID") {
			t.Fatalf("a box that can finish a claim is still warned it cannot, so the warning says nothing about any box\n%s", logged)
		}
	})
}
