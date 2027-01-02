# dagweave Helm chart

Installs the dagweave server and the web app. The server runs the connector in its own process, and the connector runs workflows on the same cluster's Argo Workflows, so there is no connector pod to install.

## What the cluster needs first

- Argo Workflows, with a default artifact repository in each namespace runs go to. Runs need a service account that can create and patch `workflowtaskresults`, which is Argo's executor RBAC. Without it a run never finishes. helm test runs as `selftest.serviceAccountName`, or the default account of its namespace when that is empty. A Role and RoleBinding like these cover it:

  ```yaml
  apiVersion: rbac.authorization.k8s.io/v1
  kind: Role
  metadata: {name: argo-executor, namespace: argo}
  rules:
    - apiGroups: [argoproj.io]
      resources: [workflowtaskresults]
      verbs: [create, patch]
  ---
  apiVersion: rbac.authorization.k8s.io/v1
  kind: RoleBinding
  metadata: {name: argo-executor, namespace: argo}
  roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: argo-executor}
  subjects:
    - {kind: ServiceAccount, name: default, namespace: argo}
  ```
- A Postgres database dagweave can own.
- Nothing for run logs: the connector reads a step's log from its pod, so it shows while the step runs and until the pod is deleted. Add Loki if run logs should outlive their pods. The server writes each team's logs under its own `X-Scope-OrgID` tenant.
- An S3-compatible bucket for artifacts.
- An ingress controller, and TLS for two hostnames: `appUrl` and `artifactUrl`. They must be different hosts, and the chart refuses one host for both. A subdomain of your own domain is fine, such as `your-content.dagweave.com` next to `dagweave.com`. Artifacts can be untrusted HTML. On a host of their own, their scripts cannot act as the app.
- A sibling host is still the same site, so an artifact page can send the app requests with its cookies and can set cookies on the parent domain. The app covers both. Every request that changes something needs the `X-Requested-With` header. A page on another host can only send it after a CORS preflight, and only `appUrl` passes that. The sign-in and session cookies carry the `__Host-` prefix, so no other host can set or replace them.
- helm test reaches the server through `appUrl` over TLS, so that hostname has to resolve inside the cluster too. If a certificate comes from a private CA, put the CA in a Secret with key `ca.crt` and name it in `connector.dagweaveCA.secretName`. The server and helm test trust it on top of the public roots.
- To run the connector as its own Deployment, set `connector.deployment.enabled` to true. That connector reaches the server through `appUrl` too, and trusts the same CA.
- Connectors on other clusters and `dagweave login` reach the server through `appUrl`, on an Ingress or route of their own that the chart always renders. A connector streams status over HTTP/2. On Traefik the default `server.serviceAnnotations` handles that. Traefik v3 also ends each request after the websecure entrypoint readTimeout, so the status stream drops about every 80 seconds and the connector reconnects. Pass `--entryPoints.websecure.transport.respondingTimeouts.readTimeout=0` to Traefik; on k3s that goes in `additionalArguments` of a HelmChartConfig named traefik in kube-system. On ingress-nginx, set the four `ingress.connectorAnnotations` that `values.yaml` lists. Leave out `service-upstream` and some browser requests fail at random. Other controllers need their own setting for an h2c backend. The Kubernetes project has retired ingress-nginx, so it gets no more releases or security fixes. The chart supports it for clusters that still run it. A new cluster should pick another controller.
- No other dagweave connector on the cluster. The connector keeps its settings in one cluster-wide ConnectorConfig named `connector`, so a second connector release, such as one enrolled to another dagweave server, takes it over. Runs then fail with an ambiguous target error. Remove the other connector release, with its ArgoConnection and cluster roles, before installing.
- On a cluster that routes with Gateway API, set `gateway.enabled` and `gateway.parentRefs`, and set `ingress.enabled` to false. The chart then renders two HTTPRoutes in place of the Ingress. The Gateway owns TLS, so it needs listeners for both hostnames. When the artifact host is on another Gateway or listener, set `gateway.content.parentRefs`. Set `gateway.content.enabled` to false to route that host yourself.

## Secrets to create

In the release namespace:

```sh
kubectl create secret generic dagweave-database \
  --from-literal=DATABASE_URL='postgres://dagweave:<password>@<host>:5432/dagweave?sslmode=require'
kubectl create secret generic dagweave-admin --from-literal=password='<first admin password>'
```

The chart generates the connector enrolment token and the run upload secret itself and keeps them across upgrades.

For artifacts, the connector reads a Secret in the Argo namespace with keys `bucket`, `endpoint`, `region`, `accessKeyID` and `secretAccessKey`. Optional keys are `sessionToken`, `addressingStyle` (`path` for most self-hosted stores) and `insecure`. Name that Secret in `connector.argoConnection.extraSpec.artifactRepoRef`.

On AWS the Secret can leave out the two keys and set `useSDKCreds` to `true`. The connector then signs with its pod's AWS identity. For IRSA, put `eks.amazonaws.com/role-arn` in `connector.serviceAccount.annotations`. For EKS Pod Identity, add an association for the connector's service account. The server pod runs as that account, since the connector runs inside it. The role needs `s3:GetObject` on the bucket. The connector dials `endpoint` as written, such as `s3.eu-west-1.amazonaws.com`, so egress rules can allow that name.

## Values

```yaml
appUrl: https://your-server.dagweave.com
artifactUrl: https://your-content.dagweave.com
server:
  admin: {email: admin@dagweave.com}
  lokiUrl: http://loki-gateway.monitoring
ingress:
  className: traefik
  appTlsSecretName: dagweave-tls
  artifactTlsSecretName: dagweave-content-tls
connector:
  connectorConfig:
    dagweaveEndpoint: https://your-server.dagweave.com
  argoConnection:
    namespaces: [argo]
    extraSpec:
      artifactRepoRef: {name: artifact-repo, namespace: argo}
```

`values.yaml` explains every key.

## Metrics

The server serves Prometheus metrics at `/metrics` on a port of its own (9464, set by `METRICS_ADDR`), with no sign-in. The Service exposes that port and no Ingress or Gateway route in this chart points at it, so the app and artifact hosts never serve the path. The series carry counts only: no team, user or workflow names.

| Series | Type | Labels |
| --- | --- | --- |
| `dagweave_http_requests_total` | counter | `method`, `route` (the matched route pattern, or `unmatched`), `code` |
| `dagweave_runs` | gauge | `phase`: the Argo phase in capitals, or `UNKNOWN` before the connector reports one |
| `dagweave_connectors` | gauge | `state`: `pending`, `online`, `offline` or `disconnected` |
| `dagweave_store_scrape_success` | gauge | none; 0 when the run and connector counts could not be read |

The Go runtime and process series (`go_*`, `process_*`) come with it. To have the Prometheus Operator scrape the server, set `serviceMonitor.enabled: true`. Add `serviceMonitor.labels` if your Prometheus selects ServiceMonitors by label, and `serviceMonitor.namespace` if it only watches one namespace. To look by hand:

```sh
kubectl -n dagweave port-forward svc/dagweave-server 9464:9464
curl -s localhost:9464/metrics | grep '^dagweave_'
```

## Google sign-in

Passwords work with no setup. To let people sign in with Google as well, create an OAuth client in your own Google Cloud project. Give it two redirect URIs: `<appUrl>/api/auth/google/callback` and `<appUrl>/api/auth/sso/verify/callback`. Then put the client secret in a Secret and the client ID in your values:

```sh
kubectl create secret generic dagweave-google --from-literal=client-secret='<client secret>'
```

```yaml
server:
  google:
    clientId: <client id>.apps.googleusercontent.com
```

Only addresses you have invited can sign in, the same as with passwords. An upgrade with `--reuse-values` from an earlier chart does not pick up new defaults, so set `server.google.secretName` and `server.google.key` as well.

When a team requires Google sign-in, people with an address on its domain can sign in only with a Google account in the team's Workspace domain. A personal Google account registered with a company address is refused.

A team that requires Google Workspace sign-in also [refuses machines without a recent sign-in](#machines-without-a-recent-sign-in).

## Connecting GitHub

Linking a workflow to a repository, importing from one, publishing to one and running on a push all go through a GitHub App you register yourself. Create it under your organisation's Settings, Developer settings, GitHub Apps, with:

- Callback URL: `<appUrl>/api/auth/github/callback`
- Request user authorization (OAuth) during installation: on. This is how dagweave learns which team an installation belongs to.
- Webhook URL: `<appUrl>/api/webhooks/github`, with a secret you generate, such as `openssl rand -hex 32`. GitHub has to be able to reach this address.
- Repository permissions: Metadata read, Contents read and write, Pull requests read and write, Checks read and write.
- Events: Push and Pull request.

Then generate a private key and a client secret on the App's page, and put them in a Secret with the webhook secret:

```sh
kubectl create secret generic dagweave-github \
  --from-file=private-key=<app>.private-key.pem \
  --from-literal=client-secret='<client secret>' \
  --from-literal=webhook-secret='<webhook secret>'
```

```yaml
server:
  github:
    appId: "<app id>"
    clientId: <client id>
```

The install link comes from the App itself, so there is nothing to set for it. After the upgrade, a team owner or admin opens Push to Git or Import, chooses Connect GitHub, and installs the App on the account that owns the repositories. That returns them to dagweave, which ties the installation to their team. Passwords stay the way people sign in: this does not add Sign in with GitHub.

## Single sign-on with your own provider

To sign people in through Okta, Entra ID, Keycloak, Dex or any other OpenID Connect provider, register a client there with two redirect URIs: `<appUrl>/api/auth/oidc/callback` and `<appUrl>/api/auth/oidc/verify/callback`. Put the client secret in a Secret and the rest in your values:

```sh
kubectl create secret generic dagweave-oidc --from-literal=client-secret='<client secret>'
```

```yaml
server:
  oidc:
    issuer: https://login.dagweave.com
    clientId: <client id>
    name: Okta
    scopes: "openid email profile groups offline_access"
```

The server reads the issuer's discovery document when it starts and will not start if it cannot. Okta and Dex send groups only when asked for the `groups` scope. Entra sends them without it and refuses a scope it does not know. Set `groupsClaim` if your provider puts groups under another claim.

A team owner then opens Team settings, Sign-in, picks the provider, proves the domain with a test sign-in and maps groups to roles. The test sign-in shows the groups the provider sent. Someone in a mapped group gets an account at their first sign-in, even though signup is closed, but only once the team requires that sign-in in the last step. Until then the provider adds nobody. Groups are read again at each sign-in, and every fifteen minutes between sign-ins when the provider grants a refresh token. Okta, Dex and Entra grant one for the offline_access scope, so add it to scopes. Without one, someone removed from a group keeps their role until they next sign in.

An organisation of several teams can set required single sign-on once for all of them. An admin of the organisation opens Team settings, Organisation, picks the provider, enters the domain or GitHub organisation, runs a test sign-in and requires it. Only the organisation's admins can change it, and the server's superadmin can remove it. While it is required it is the only sign-in used for those teams, and it binds the same people a team's requirement does: those on its email domain, or those placed in a team by its GitHub organisation. Each team still maps provider groups to its own groups and roles, and one sign-in applies the mappings of all the organisation's teams. A team's own connection is kept and not used, and applies again if the team leaves or the organisation stops requiring its own. Nothing changes on upgrade: teams keep their own settings until an admin requires one for the organisation.

### Machines without a recent sign-in

When a team, or its organisation, requires single sign-on, a member's connected machines stop being accepted once that person has gone longer than the team's limit without signing in through it, so the machines of someone disabled in your directory are cut off even if that person never comes back. This applies whichever way the team signs in: OpenID Connect, SAML, Google Workspace or a GitHub organisation. It binds the members that requirement binds: those on its email domain, or those placed in a team by its GitHub organisation. It does not apply to owners, cluster connectors or teams where neither the team nor its organisation requires single sign-on.

The limit is 7 days by default. A team owner or admin can set it from 1 to 30 days, or to never, in Team settings, Sign-in, under the last step. While an organisation requires its own sign-in, its limit is the one that counts: an admin of the organisation sets it in Team settings, Organisation, one sign-in restarts the person's clock on every team they are on there, and requiring it restarts everyone's clock. With never, the machines of people disabled in your directory stay connected.

A sign-in through the team's provider restarts a person's clock. So does an OpenID Connect token refresh, which needs `offline_access` in the scopes and the person using the web app. With Google, the sign-in has to be with a Workspace account, and reading someone's groups does not count. Existing members' clocks start when the server is upgraded to a version with this rule, and every member's clock restarts when a team turns the requirement on.

Nothing is deleted, but an unattended machine stops when its person hasn't signed in within the limit, including one whose connection is already open. They sign in and then start the machine again.

## Single sign-on with SAML

For an identity provider that speaks SAML 2.0 (Entra ID, Okta, ADFS, Keycloak), make a key pair for Dagweave and put it in a TLS Secret:

```sh
openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj /CN=dagweave -keyout sp.key -out sp.crt
kubectl create secret tls dagweave-saml --cert=sp.crt --key=sp.key
```

```yaml
server:
  saml:
    metadataUrl: https://login.dagweave.com/saml/metadata
    name: Entra ID
```

Then add Dagweave to the identity provider by importing `<appUrl>/api/auth/saml/metadata`. It names the entity ID, the ACS at `<appUrl>/api/auth/saml/acs` and the signing certificate. Send the address in an `email` attribute and the groups in a `groups` attribute, or set `emailAttribute` and `groupsAttribute` to the names your provider uses. A transient NameID is refused, so use a persistent or unspecified one.

The server reads the identity provider's metadata when it starts and will not start if it cannot. It does not read it again, so when the identity provider changes its signing certificate, restart the server with `kubectl rollout restart deploy/<release>-dagweave-server`. Team setup is the same four steps as OpenID Connect. Groups are read at each sign-in only, so someone removed from a group keeps their role until they next sign in. A team that requires SAML sign-in also [refuses machines without a recent sign-in](#machines-without-a-recent-sign-in).

## Install

```sh
helm install dagweave ./charts/dagweave --namespace dagweave -f my-values.yaml
```

A release publishes the chart to `oci://ghcr.io/dagweave/oss/dagweave`, with the git tag as the chart version, `v` included, so the chart and the api and web images share one tag. To install it from there, for tag `v0.1.0`:

```sh
helm install dagweave oci://ghcr.io/dagweave/oss/dagweave --version v0.1.0 --namespace dagweave -f my-values.yaml
```

The chart's default api and web image tag is the tag it was released from, so the images and the chart move together.

The connector subchart is vendored under `charts/`. Run `helm dependency update` after changing its version in `Chart.yaml`.

## Installing with Argo CD

Argo CD renders the chart without a cluster to look at, so two things work differently there.

- The chart makes two Secrets once and keeps them, `dagweave-generated` and `dagweave-connector-enrollment`. Argo CD would write new values into them on every sync, so the Application has to ignore their data, as below.
- Argo CD does not run helm test. The same selftest Pod runs after each sync instead. Read it with `kubectl -n dagweave logs dagweave-selftest`, and sync again to run it again. The first one can fail while the connector enrols, which takes up to a minute. The retry below covers that.

```yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: dagweave
  namespace: argocd
spec:
  project: default
  source:
    repoURL: ghcr.io/dagweave/oss
    chart: dagweave
    targetRevision: <chart version>
    helm:
      releaseName: dagweave
      valuesObject: {}   # your values
  destination:
    server: https://kubernetes.default.svc
    namespace: dagweave
  ignoreDifferences:
    - kind: Secret
      name: dagweave-generated
      jsonPointers: [/data]
    - kind: Secret
      name: dagweave-connector-enrollment
      jsonPointers: [/data]
  syncPolicy:
    automated: {prune: true, selfHeal: true}
    syncOptions: [ServerSideApply=true, RespectIgnoreDifferences=true]
    retry:
      limit: 5
      backoff: {duration: 30s, factor: 2, maxDuration: 5m}
```

Argo CD needs a repository Secret for the chart registry, with `type: helm`, `url: ghcr.io/dagweave/oss` and `enableOCI: "true"`. The chart is public, so the Secret needs no credentials.

On a cluster with a single node, also set `connector.logs.excludeNodeLabels: []`. The log forwarder stays off control-plane nodes, and only skips that rule when it can see there is no other node. Under Argo CD it cannot see the nodes, so it would run nowhere and no step logs would reach Loki.

## Calling the API

Set `server.team.apiToken` to `true` and the chart generates a team API token. Read it with:

```sh
kubectl -n dagweave get secret dagweave-generated -o jsonpath='{.data.team-api-token}' | base64 -d
```

Send it as `Authorization: Bearer <token>`. The REST API is under `/api/v1`, for example `GET /api/v1/workflows`. The MCP endpoint is `POST <appUrl>/api/v1/mcp` (Streamable HTTP), with the same header. Tokens made in the app under Settings work the same way. `server.team.name` sets the name of the first team, which owns this token.

## Upgrading

1. Back up the database and the Secrets, as under Backups and restarts. The server applies new migrations when it starts, and they only go forward.
2. Run the upgrade with the new chart version. From v0.1.5 the chart version is the release tag with its `v`, so pass `--version v0.1.5`, not `0.1.5`. Charts up to 0.1.4 have no `v`:

   ```sh
   helm upgrade dagweave oci://ghcr.io/dagweave/oss/dagweave --version <new chart version> \
     --namespace dagweave -f my-values.yaml
   ```

   Under Argo CD, change `targetRevision` in the Application instead.
3. Check it as described under Checking it works.

The first upgrade from a chart that ran the connector as its own Deployment removes that Deployment. The server takes over the connector's identity and does not enrol again. New runs wait about a minute while the old connector's lease runs out.

A values file that sets `server.image.tag` or `web.image.tag` keeps that build through the upgrade. Clear both to run the new chart's build. This matters most when leaving a chart that ran the connector as its own Deployment. The upgrade removes that Deployment, and an old server cannot run the connector itself, so no runs start until the new server image is up.

Pass your values file each time. With `--reuse-values` Helm keeps your old values and skips the new chart's defaults, so a key added since your last install comes out empty. The generated Secrets stay as they are, so the connector stays enrolled.

Changing `server.admin.email` adds the new account at the next start and leaves the old one. The new admin joins the team the install's connector belongs to and starts there. They join as owner, or keep their role if they were already in it. So `helm test` and the browser see the same install as before. Set `selftest.team` to run `helm test` in a team you name.

To go back, restore the database backup as under Backups and restarts, but in place of the last command, which would start the newer server again, run `helm rollback dagweave -n dagweave`. The rollback starts the older server. An older server does not know the newer migrations, and nothing undoes them.

## Backups and restarts

dagweave keeps its state in three places:

- The Postgres database holds teams, users, workflows, schedules and run history.
- Three Secrets made once at install and kept across upgrades. For a release named `dagweave`, as under Install, they are `dagweave-generated`, `dagweave-connector-identity` and `dagweave-connector-enrollment`. A fresh install makes new ones, so keep them with the database backup.
- Run logs are in Loki and artifacts are in the S3 bucket. Back those up with their own tools.

To back up, dump the database and save the Secrets. Treat the Secrets file as a secret:

```sh
pg_dump -Fc "$DATABASE_URL" > dagweave.dump
kubectl -n dagweave get secret dagweave-generated dagweave-connector-identity \
  dagweave-connector-enrollment -o yaml > dagweave-secrets.yaml
```

To restore, stop the server, empty the database's schema, put the database and the Secrets back, and start the server again. Before you run the commands:

- The restore erases everything in the `public` schema, including the grants on it and anything other than dagweave that is kept there. Check that the dump file is the one you want. The `pg_restore -f /dev/null` step reads all of it and stops the restore if it is damaged.
- If dagweave's tables are in another schema, drop that one instead of `public` and leave out `CREATE SCHEMA`, because the dump creates the schema itself.
- The database user needs to own the database. It does not need to be a superuser. On Postgres 15 and newer that is enough. On Postgres 14 and older, or a database upgraded from one, `public` belongs to the superuser and the drop stops with `must be owner of schema public`, with nothing erased. A superuser then runs `ALTER SCHEMA public OWNER TO dagweave;` once in that database, with your user's name in place of `dagweave`.

Each command runs only if the one before it worked. If one fails, the server stays stopped: fix the cause and run them all again.

```sh
kubectl -n dagweave scale deploy/dagweave-server --replicas=0 &&
  pg_restore -f /dev/null dagweave.dump &&
  psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -c 'DROP SCHEMA public CASCADE; CREATE SCHEMA public;' &&
  pg_restore --no-owner --exit-on-error -d "$DATABASE_URL" dagweave.dump &&
  grep -vE '^ +(resourceVersion|uid): ' dagweave-secrets.yaml | kubectl -n dagweave apply -f - &&
  kubectl -n dagweave scale deploy/dagweave-server --replicas=1
```

The `grep` leaves out the saved Secrets' `resourceVersion` and `uid`. With them, Kubernetes refuses a Secret that an upgrade has changed since the backup, or one saved from another cluster.

The chart runs one server replica, because the boot-time seeding and the schedulers were tested on one. A restart or an upgrade makes the app and the API unavailable until the new pod is ready. Runs carry on, because Argo Workflows runs them. The connector inside the server holds a lease, so a new pod starts running workflows only after the old one lets go. A run that finishes during the gap is recorded by the new pod. A client that polls the API during the gap gets a 503, so `helm test` fails if it runs during a restart.

## Checking it works

1. `helm test dagweave -n dagweave --logs` signs in as the admin, runs one workflow, reads its logs back from Loki and opens its artifact. It prints ok or FAIL for each step. It tries each namespace the connector serves until one takes the run. Set `selftest.namespace` to pin one.
2. `curl https://<appUrl host>/api/version` returns the build's commit.
3. Sign in at `appUrl` as the admin with the password from `dagweave-admin`.
4. The connector shows as online under Clusters within a minute of the pods starting.
5. Run a workflow. Its step logs open from the run view. An HTML, image, PDF or text artifact opens in place from `artifactUrl`.

Other artifact types are offered as a download link that the connector signs against the bucket's `endpoint`. That link only opens when people's browsers can reach that endpoint.

If the connector logs that dagweave rejected the enrolment token, the `dagweave-connector-enrollment` Secret is gone. The database still holds the cluster made for the old token. helm uninstall keeps that Secret, so a plain reinstall is fine. To recover:

1. Remove the in-cluster cluster under Clusters.
2. Restart the server. It adds the cluster back with the new token, and the connector inside it enrols with that token.

```sh
kubectl -n dagweave rollout restart deploy/dagweave-server
kubectl -n dagweave rollout status deploy/dagweave-server
```

With `connector.deployment.enabled` set to true, also restart the connector after the server, with `kubectl -n dagweave rollout restart deploy/dagweave-connector`. It does not try a rejected token again by itself.
