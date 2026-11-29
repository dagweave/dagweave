#!/bin/sh
set -eu
export HOME=/tmp GIT_AUTHOR_NAME=ci GIT_AUTHOR_EMAIL=ci@example.test GIT_COMMITTER_NAME=ci GIT_COMMITTER_EMAIL=ci@example.test
git config --global init.defaultBranch main
git config --global --add safe.directory '*'
mkdir -p /srv/private /srv/public /tmp/w
repo() { rm -rf "/tmp/w/$1"; mkdir -p "/tmp/w/$1"; cd "/tmp/w/$1"; git init -q; }
publish() { cd "/tmp/w/$1"; git add -A; git commit -q --allow-empty -m "${2:-initial commit}"; git clone -q --bare "/tmp/w/$1" "/srv/private/$1.git"; git clone -q --bare "/tmp/w/$1" "/srv/public/$1.git"; }
pkg() { printf '{"name":"app","version":"1.0.0","scripts":{%s}}\n' "$1" > package.json; printf '{"name":"app","version":"1.0.0","lockfileVersion":3,"requires":true,"packages":{"":{"name":"app","version":"1.0.0"}}}\n' > package-lock.json; }

repo roundtrip; echo "# roundtrip" > README.md; publish roundtrip

repo bump; echo 0.1.0 > VERSION; publish bump

repo changelog; echo one > a.txt; git add -A; git commit -qm "feat: first change"; echo two > b.txt; git add -A; git commit -qm "fix: second change"; publish changelog "docs: third change"

repo mirror-source; echo "mirrored content" > MIRROR.txt; publish mirror-source
git init -q --bare /srv/private/mirror-target.git

repo overlay; mkdir -p overlays/prod
cat > overlays/prod/kustomization.yaml <<'EOF'
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - deployment.yaml
images:
  - name: registry.example.test/shop/web
    newTag: v1
EOF
cat > overlays/prod/deployment.yaml <<'EOF'
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  selector:
    matchLabels: {app: web}
  template:
    metadata:
      labels: {app: web}
    spec:
      containers:
        - name: web
          image: registry.example.test/shop/web
EOF
publish overlay

repo deps; pkg ''; publish deps

repo app; echo 0.1.0 > VERSION
pkg '"build":"node -e \"console.log(3+3)\"","lint":"node -e \"console.log(1+1)\"","test":"node -e \"console.log(2+2)\"","test:integration":"node itest.js"'
cat > itest.js <<'EOF'
// Sends Postgres an SSLRequest; a real server answers with one byte, S or N.
const net = require('net');
const s = net.connect(5432, '127.0.0.1');
s.on('connect', () => s.write(Buffer.from([0, 0, 0, 8, 4, 210, 22, 47])));
s.on('data', (d) => { console.log('postgres answered', d.toString()); process.exit('SN'.includes(d.toString()) ? 0 : 1); });
s.on('error', (e) => { console.error(e.message); process.exit(1); });
EOF
cat > Dockerfile <<'EOF'
FROM alpine:3.22
COPY VERSION /VERSION
USER 65534
CMD ["cat", "/VERSION"]
EOF
mkdir -p chart/templates
printf 'apiVersion: v2\nname: app\nversion: 0.1.0\nappVersion: "0.1.0"\n' > chart/Chart.yaml
printf 'message: hello\n' > chart/values.yaml
printf 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app\ndata:\n  message: {{ .Values.message | quote }}\n' > chart/templates/configmap.yaml
publish app
# ci-helm-upgrade-rollback installs the chart from a URL, as the stand-in has no OCI registry the kubelet and helm can both reach.
mkdir -p /srv/files /tmp/chart-pkg; cp -r /tmp/w/app/chart /tmp/chart-pkg/app; tar -czf /srv/files/app-0.1.0.tgz -C /tmp/chart-pkg app

# gitops-apply-manifests applies manifests/ into verify-target; the image is the stand-in httpbin, so the pods start without a pull.
repo gitops; mkdir manifests
for name in gitops-web gitops-api; do
cat > "manifests/$name.yaml" <<EOF
apiVersion: apps/v1
kind: Deployment
metadata:
  name: $name
  namespace: verify-target
spec:
  replicas: 1
  selector:
    matchLabels: {app: $name}
  template:
    metadata:
      labels: {app: $name}
    spec:
      containers:
        - name: web
          image: ${HTTPBIN_IMAGE:-go-httpbin}
          resources:
            limits: {memory: 32Mi}
EOF
done
publish gitops

# approval-terraform-plan-apply plans and applies this. Its one resource is built in (no provider to download) and its
# local-exec reports the apply to the hook in TF_VAR_hook, which is how a check sees that the apply ran.
repo infra
cat > main.tf <<'EOF'
terraform {
  required_version = ">= 1.5"
}

variable "hook" {
  type = string
}

variable "stage" {
  type = string
}

resource "terraform_data" "notify" {
  provisioner "local-exec" {
    command = "wget -q -O /dev/null \"$HOOK/applied/$STAGE\""
    environment = {
      HOOK  = var.hook
      STAGE = var.stage
    }
  }
}
EOF
publish infra

repo migrate; mkdir migrations
echo 'CREATE TABLE mig_a (id int PRIMARY KEY);' > migrations/1_a.up.sql; echo 'DROP TABLE mig_a;' > migrations/1_a.down.sql
echo 'CREATE TABLE mig_b (id int PRIMARY KEY);' > migrations/2_b.up.sql; echo 'DROP TABLE mig_b;' > migrations/2_b.down.sql
publish migrate
cp -r /tmp/w/migrate /tmp/w/migrate-backup; cd /tmp/w/migrate-backup; rm -rf .git
git init -q
echo 'CREATE TABLE mig_c (id int PRIMARY KEY);' > migrations/3_c.up.sql; echo 'DROP TABLE mig_c;' > migrations/3_c.down.sql
publish migrate-backup

repo csv; mkdir data
printf ' ID , Name \n1,ann\n2,bob\n1,ann\n,\n3,cy\n' > data/incoming.csv
publish csv

repo ml; mkdir -p src data
touch requirements.txt
printf 'one two three\n' > data/shard-0.txt; printf 'four five\n' > data/shard-1.txt; printf 'six\n' > data/shard-2.txt; printf 'seven eight nine ten\n' > data/shard-3.txt
cat > src/infer.py <<'EOF'
import argparse, json, os
p = argparse.ArgumentParser()
p.add_argument('--model'); p.add_argument('--shard'); p.add_argument('--out')
a = p.parse_args()
words = open(f'data/{a.shard}.txt').read().split()
os.makedirs(os.path.dirname(a.out), exist_ok=True)
json.dump({'model': a.model, 'shard': a.shard, 'scores': [len(w) for w in words]}, open(a.out, 'w'))
print(f'scored {len(words)} rows of {a.shard}')
EOF
cat > src/classify.py <<'EOF'
import argparse, json, os, urllib.request
p = argparse.ArgumentParser()
p.add_argument('--api-base'); p.add_argument('--model'); p.add_argument('--doc'); p.add_argument('--out')
a = p.parse_args()
body = json.dumps({'model': a.model, 'messages': [{'role': 'user', 'content': 'Label document ' + a.doc}]}).encode()
req = urllib.request.Request(a.api_base + '/chat/completions', body, {'Content-Type': 'application/json', 'Authorization': 'Bearer ' + os.environ.get('LLM_API_KEY', '')})
label = json.load(urllib.request.urlopen(req, timeout=30))['choices'][0]['message']['content']
os.makedirs(os.path.dirname(a.out), exist_ok=True)
json.dump({'doc': a.doc, 'label': label}, open(a.out, 'w'))
print(a.doc, label)
EOF
printf 'print(0.5)\n' > src/drift.py
cat > src/train.py <<'EOF'
import argparse, os
p = argparse.ArgumentParser()
p.add_argument('--out'); p.add_argument('--data'); p.add_argument('--epochs', type=int, default=1); p.add_argument('--checkpoints')
p.add_argument('--lr'); p.add_argument('--batch-size')
a = p.parse_args()
if a.lr:
    print('trial lr=%s batch-size=%s epochs=%d' % (a.lr, a.batch_size, a.epochs))

def put(dest, name, text):
    if dest.startswith('s3://'):
        import boto3
        bucket, _, key = dest[5:].partition('/')
        boto3.client('s3').put_object(Bucket=bucket, Key=key.rstrip('/') + '/' + name, Body=text.encode())
    else:
        os.makedirs(dest, exist_ok=True)
        open(os.path.join(dest, name), 'w').write(text)

def done(dest):
    if dest.startswith('s3://'):
        import boto3
        bucket, _, key = dest[5:].partition('/')
        rows = boto3.client('s3').list_objects_v2(Bucket=bucket, Prefix=key.rstrip('/') + '/ckpt-').get('Contents', [])
        names = [r['Key'] for r in rows]
    else:
        names = os.listdir(dest) if os.path.isdir(dest) else []
    return max([int(n.rsplit('ckpt-', 1)[1].split('.')[0]) for n in names], default=0)

start = done(a.checkpoints) if a.checkpoints else 0
print('resuming after epoch', start)
for epoch in range(start + 1, a.epochs + 1):
    if a.checkpoints:
        put(a.checkpoints, 'ckpt-%d.txt' % epoch, 'epoch %d\n' % epoch)
    print('epoch', epoch)
rows = sum(len(open(os.path.join(a.data, f)).read().split()) for f in os.listdir(a.data)) if a.data else 0
if a.out:
    put(a.out, 'model.txt', 'trained epochs=%d rows=%d\n' % (a.epochs, rows))
    print('trained into', a.out)
EOF
mkdir -p data/raw; printf 'one two three\nfour five\n' > data/raw/a.txt; printf 'six\n' > data/raw/b.txt
cat > src/preprocess.py <<'EOF'
import argparse, os
p = argparse.ArgumentParser()
p.add_argument('--input'); p.add_argument('--output')
a = p.parse_args()
os.makedirs(a.output, exist_ok=True)
for f in sorted(os.listdir(a.input)):
    words = open(os.path.join(a.input, f)).read().split()
    open(os.path.join(a.output, f), 'w').write('\n'.join(w.lower() for w in words) + '\n')
    print('prepared', f, len(words))
EOF
cat > src/evaluate.py <<'EOF'
import argparse, os
p = argparse.ArgumentParser()
p.add_argument('--model')
a = p.parse_args()
print(open(os.path.join(a.model, 'model.txt')).read().strip())
print('0.95')
EOF
# ml-model-deploy-canary builds this with kaniko; the image is the httpbin stand-in so the canary Pod starts without a build toolchain.
mkdir -p serving
printf 'FROM %s\nENTRYPOINT ["/bin/go-httpbin"]\n' "$HTTPBIN_IMAGE" > serving/Dockerfile
publish ml

repo analytics; mkdir -p models
cat > dbt_project.yml <<'EOF'
name: analytics
version: '1.0.0'
profile: analytics
model-paths: ['models']
EOF
printf 'select 1 as id, 12 as amount union all select 2, 30\n' > models/daily_totals.sql
cat > models/schema.yml <<'EOF'
version: 2
models:
  - name: daily_totals
    columns:
      - name: id
        tests: [unique, not_null]
EOF
publish analytics

repo feast; mkdir -p feature_repo
cat > feature_repo/feature_store.yaml <<'EOF'
project: ci_features
registry: data/registry.db
provider: local
online_store:
  type: postgres
  host: ${FEAST_PG_HOST}
  port: 5432
  database: app
  user: postgres
  password: ci
  sslmode: disable
entity_key_serialization_version: 3
EOF
cat > feature_repo/features.py <<'EOF'
import os
from datetime import datetime, timedelta, timezone

import pandas as pd
from feast import Entity, FeatureView, Field, FileSource
from feast.types import Float32, Int64

# The rows are made when the definitions load, as one hour old, so the repository holds no binary file.
here = os.path.dirname(os.path.abspath(__file__))
path = os.path.join(here, 'data', 'driver_stats.parquet')
os.makedirs(os.path.dirname(path), exist_ok=True)
if not os.path.exists(path):
    stamp = datetime.now(timezone.utc) - timedelta(hours=1)
    pd.DataFrame({
        'driver_id': [1001, 1002, 1003],
        'trips': [10, 20, 30],
        'rating': [4.5, 4.0, 3.5],
        'event_timestamp': [stamp] * 3,
    }).astype({'trips': 'int64', 'rating': 'float32'}).to_parquet(path)

driver = Entity(name='driver', join_keys=['driver_id'])
stats = FeatureView(
    name='driver_stats',
    entities=[driver],
    ttl=timedelta(days=1),
    schema=[Field(name='trips', dtype=Int64), Field(name='rating', dtype=Float32)],
    source=FileSource(path=path, timestamp_field='event_timestamp'),
)
EOF
publish feast

repo policies; mkdir policy
cat > policy/labels.rego <<'EOF'
package main

deny contains msg if {
	input.kind == "Deployment"
	not input.metadata.labels.app
	msg := sprintf("Deployment %s has no app label", [input.metadata.name])
}
EOF
publish policies

repo e2e; mkdir tests
printf '{"name":"e2e","version":"1.0.0","private":true,"devDependencies":{"@playwright/test":"1.64.1"}}\n' > package.json
printf "module.exports = { testDir: 'tests', use: { baseURL: process.env.BASE_URL } };\n" > playwright.config.js
for n in a b c d; do
cat > tests/$n.spec.js <<EOF
const { test, expect } = require('@playwright/test');
test('the API answers for $n', async ({ request }) => {
  const r = await request.get('/get?name=$n');
  expect(r.ok()).toBeTruthy();
  expect((await r.json()).args.name).toEqual(['$n']);
});
EOF
done
cat > package-lock.json <<'EOF'
{
  "name": "e2e",
  "version": "1.0.0",
  "lockfileVersion": 3,
  "requires": true,
  "packages": {
    "": {
      "name": "e2e",
      "version": "1.0.0",
      "devDependencies": {
        "@playwright/test": "1.64.1"
      }
    },
    "node_modules/@playwright/test": {
      "version": "1.64.1",
      "resolved": "https://registry.npmjs.org/@playwright/test/-/test-1.64.1.tgz",
      "integrity": "sha512-IaYGml/nSOiZWROfPtuIL7neuu9qDOZ3TNvNljUIrhDMxiGTgPjzj/g9p9RxpS2tSepPDRY+UwAaEeiKtUvIAg==",
      "dev": true,
      "license": "Apache-2.0",
      "dependencies": {
        "playwright": "1.64.1"
      },
      "bin": {
        "playwright": "cli.js"
      },
      "engines": {
        "node": ">=20"
      }
    },
    "node_modules/playwright": {
      "version": "1.64.1",
      "resolved": "https://registry.npmjs.org/playwright/-/playwright-1.64.1.tgz",
      "integrity": "sha512-HCrVhHr5QQuwYoswEUGTb7gGp522yflbv/ST8nF4sFWGuLjQCt17Q/EubpGGSNKYn1tsTCPZxqHhHCfVURu7UA==",
      "dev": true,
      "license": "Apache-2.0",
      "dependencies": {
        "playwright-core": "1.64.1"
      },
      "bin": {
        "playwright": "cli.js"
      },
      "engines": {
        "node": ">=20"
      }
    },
    "node_modules/playwright-core": {
      "version": "1.64.1",
      "resolved": "https://registry.npmjs.org/playwright-core/-/playwright-core-1.64.1.tgz",
      "integrity": "sha512-BC4s8y6SEVA6Q1rSxZTto8hI1KUI3xXlHGZgvGqP4IqPdI/a6FX9H29IDNz7vKo9l21b6LfYosScPL6M3xxyDQ==",
      "dev": true,
      "license": "Apache-2.0",
      "bin": {
        "playwright-core": "cli.js"
      },
      "engines": {
        "node": ">=20"
      }
    }
  }
}
EOF
publish e2e

touch /tmp/seeded
exec python3 -u -c "$GIT_PY"
