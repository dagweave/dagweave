#!/usr/bin/env bash
# make demo / make demo-down: a local k3d cluster with Argo Workflows, dagweave built
# from this checkout, and a week of seeded history. Needs docker. Run it in the dev shell.
set -euo pipefail

cd "$(dirname "$0")/.."

CLUSTER=${DEMO_CLUSTER:-dagweave-demo}
PORT=${DEMO_PORT:-8443}
ARGO_VERSION=v4.1.8
K3S_IMAGE=rancher/k3s:v1.34.9-k3s1
APP_HOST=dagweave.localhost
ART_HOST=content.localhost
APP_URL=https://$APP_HOST:$PORT
ART_URL=https://$ART_HOST:$PORT
ADMIN_EMAIL=demo@example.com
ADMIN_PASSWORD=dagweave-demo
CTX=k3d-$CLUSTER
KUBECTL=(kubectl --context "$CTX")
HELM=(helm --kube-context "$CTX")

need() { command -v "$1" >/dev/null || { echo "demo: $1 is not on PATH. Run this in the dev shell: nix develop --command make demo" >&2; exit 1; }; }

down() {
	need k3d
	k3d cluster delete "$CLUSTER" || true
	echo "demo: removed cluster $CLUSTER"
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

up() {
	for t in docker k3d kubectl helm openssl go; do need "$t"; done
	docker info >/dev/null 2>&1 || { echo "demo: the docker daemon is not reachable" >&2; exit 1; }
	if k3d cluster list "$CLUSTER" >/dev/null 2>&1; then
		echo "demo: cluster $CLUSTER already exists. Run: make demo-down" >&2
		exit 1
	fi

	echo "demo: building the api and web images from this checkout"
	docker build -q -t dagweave-demo/api:dev .
	docker build -q -t dagweave-demo/web:dev --build-arg API_INTERNAL_BASE=http://dagweave-server:8080 web

	echo "demo: creating cluster $CLUSTER"
	# Kubelet evicts pods once the disk is 85% full, which a busy laptop often is.
	k3d cluster create "$CLUSTER" --image "$K3S_IMAGE" --wait \
		-p "$PORT:443@loadbalancer" --k3s-arg "--disable=metrics-server@server:0" \
		--k3s-arg "--kubelet-arg=eviction-hard=nodefs.available<1%,imagefs.available<1%@server:0"
	k3d image import -c "$CLUSTER" dagweave-demo/api:dev dagweave-demo/web:dev

	echo "demo: installing Argo Workflows $ARGO_VERSION"
	"${KUBECTL[@]}" create namespace argo
	"${KUBECTL[@]}" apply --server-side --force-conflicts -n argo -f "https://github.com/argoproj/argo-workflows/releases/download/$ARGO_VERSION/quick-start-minimal.yaml"
	# Runs need a service account that can report results; the default one gets it.
	"${KUBECTL[@]}" apply -n argo -f - <<'EOF'
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: demo-executor}
rules:
  - {apiGroups: [argoproj.io], resources: [workflowtaskresults], verbs: [create, patch]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: demo-executor}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: demo-executor}
subjects: [{kind: ServiceAccount, name: default, namespace: argo}]
EOF
	"${KUBECTL[@]}" -n argo rollout status deploy/workflow-controller --timeout=300s

}

stack() {
	echo "demo: installing Postgres, Loki and dagweave"
	"${KUBECTL[@]}" create namespace dagweave
	openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj "/CN=$APP_HOST" \
		-addext "subjectAltName=DNS:$APP_HOST,DNS:$ART_HOST" \
		-keyout "$tmp/tls.key" -out "$tmp/tls.crt" 2>/dev/null
	"${KUBECTL[@]}" -n dagweave create secret tls dagweave-demo-tls --cert "$tmp/tls.crt" --key "$tmp/tls.key"
	"${KUBECTL[@]}" -n dagweave create secret generic dagweave-database \
		--from-literal=DATABASE_URL='postgres://dagweave:dagweave@postgres:5432/dagweave?sslmode=disable'
	"${KUBECTL[@]}" -n dagweave create secret generic dagweave-admin --from-literal=password="$ADMIN_PASSWORD"
	"${KUBECTL[@]}" apply -f scripts/demo/postgres.yaml -f scripts/demo/loki.yaml
	"${KUBECTL[@]}" -n dagweave rollout status deploy/postgres deploy/loki --timeout=300s
	"${HELM[@]}" install dagweave ./charts/dagweave -n dagweave -f scripts/demo/values.yaml \
		--set appUrl="$APP_URL" --set artifactUrl="$ART_URL" \
		--set connector.connectorConfig.dagweaveEndpoint="$APP_URL" \
		--set-string server.image.tag=dev --wait --timeout 8m

	# Anyone can sign up, which is also how a first-time user starts. The chart's own
	# env would be a duplicate, so it is set on the running Deployment.
	"${KUBECTL[@]}" -n dagweave set env deploy/dagweave-server PUBLIC_SIGNUP_ENABLED=true
	"${KUBECTL[@]}" -n dagweave rollout status deploy/dagweave-server --timeout=300s
}

seed() {
	echo "demo: seeding workflows, runs and accounts (this takes a few minutes)"
	token=$("${KUBECTL[@]}" -n dagweave get secret dagweave-generated -o jsonpath='{.data.team-api-token}' | base64 -d)
	"${KUBECTL[@]}" -n dagweave port-forward svc/loki 13100:3100 >/dev/null 2>&1 &
	pf=$!
	trap 'kill $pf 2>/dev/null' EXIT
	sleep 3
	go run ./cmd/seed-demo -base "$APP_URL" -token "$token" -email "$ADMIN_EMAIL" -password "$ADMIN_PASSWORD" \
		-loki http://127.0.0.1:13100 -sql "$tmp/backdate.sql"
	"${KUBECTL[@]}" -n dagweave exec -i deploy/postgres -- psql -q -U dagweave -d dagweave <"$tmp/backdate.sql"

	cat <<EOF

demo: ready

  URL       $APP_URL
  Login     $ADMIN_EMAIL / $ADMIN_PASSWORD
  Team      Demo, with 4 more logins, password dagweave-demo:
              dana@example.com (admin), marco@example.com and priya@example.com (members), sam@example.com (viewer)
  Newcomer  newcomer@example.com / dagweave-demo, whose own team is empty
  Sign up   anyone can create an account from the sign-in page
  Browser   the certificate is self-signed: accept the warning once
  Remove    make demo-down
EOF
}

case "${1:-}" in
	up) up; stack; seed ;;
	stack) stack; seed ;;
	seed) seed ;;
	down) down ;;
	*) echo "usage: $0 up|down" >&2; exit 2 ;;
esac
