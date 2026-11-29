# catalog

The vendored template catalogue. Items are authored in the catalogue repository
(github.com/dagweave/catalog) and pinned here by commit in `PINNED_SHA`. `make sync-catalog`
(or any make target that needs it) writes `bundle.json` from that pin; the file is never
committed. The Go packages embed it for the app, and `make catalog-site` turns it into the
public website and API.

## Publishing

```bash
make catalog-site                                  # writes catalog-site/
make catalog-site CATALOG_SITE_URL=http://localhost:8099
python3 -m http.server -d catalog-site 8099
```

The site is plain static files: the pages, the JSON API under `/api/v1/` and the raw
templates. `/api/v1/openapi.yaml` describes the API, and the site has an API page and a
Contribute page that carry the same text as below.

## Helm and kustomize

`make catalog-pack` writes the same templates as a Helm chart and a kustomize directory in
`catalog-pack/`. Plain Argo Workflows can install them without dagweave.

```bash
make catalog-pack CATALOG_PACK_VERSION=0.1.0
helm install catalog catalog-pack/helm/dagweave-catalog -n argo
helm install catalog catalog-pack/helm/dagweave-catalog -n argo --set templates.argocd-sync=false
kubectl apply -k catalog-pack/kustomize -n argo
```

The chart's values list every template, each set to true, and its schema refuses an id it
does not know. The template bodies sit under the chart's `files/` directory and are read with
`.Files.Get`, so Helm never parses Argo's own `{{...}}` expressions. The chart's `appVersion`
is the catalogue commit. `catalog-pack/artifacthub-repo.yml` is the Artifact Hub repository
file, which is pushed next to the chart once the chart is in a public registry.

`catalog-pack/blueprints/` holds the Library blueprints, each compiled to the Argo
manifest dagweave would submit, as a WorkflowTemplate or a CronWorkflow. None needs
another template. `kubectl apply -k catalog-pack/blueprints -n argo` installs them all, or
apply one file.

## Add an item

1. In the catalogue repository create `catalog/<item-id>/`. The directory name is the item
   id and the WorkflowTemplate `metadata.name`.
2. `template.yaml`: an Argo `WorkflowTemplate` (`apiVersion: argoproj.io/v1alpha1`) with an
   `entrypoint`. User-facing parameters are `inputs.parameters` of the entrypoint template.
   Add the annotations `dagweave.io/catalog-version` and `dagweave.io/catalog-category`.
3. `metadata.yaml`: `id`, `title`, `description`, `category`, semver `version`, `imageRefs`
   and a `changelog` list, newest first, whose first entry is the current version.
4. `config.schema.json`: a JSON Schema whose property names are the template's parameters,
   each with a description and, for required ones, an example.
5. Pin every image by digest (`repo@sha256:...`) and put the human tag in a comment on the
   line above it, for example `# curlimages/curl:8.23.0`.
6. Open a pull request in the catalogue repository and run its `make check`. After the merge
   the pin here is bumped (Renovate does it), and the site picks the item up on the next
   `make catalog-site`.

## What an item must pass

`go test ./catalog/...` runs `TestEveryItemIsPublishable` over the vendored bundle. For each
item it requires:

- id, title, description and category are set, and the version is a semver;
- the template parses strictly as an Argo `WorkflowTemplate`, is named after the item id, and
  its entrypoint exists;
- the `dagweave.io/catalog-version` annotation equals the item version;
- every `image:` is pinned by `@sha256:` digest;
- the config schema is valid JSON and covers every entrypoint parameter;
- the changelog has an entry for the item's version, it is listed first, and each entry has
  a semver and notes.

## Versions

History is the item's changelog. The bundle holds the manifest of the current version.
`make catalog-site` reads each older version's manifest from the history of the catalogue
clone the bundle is written from, taking the last commit at or before the pin that carried that
version. Each version then has its own `template.yaml`, parameters and images. A version that
history does not have gets a document with its notes and `installable: false`, and no
`template.yaml`.

## Licence

The templates in `bundle.json` are under the Apache License 2.0, with the text in `LICENSE-templates`. `make catalog-site` and `make catalog-pack` copy it into what they write, so the website and the Helm chart carry it too. The Go code in this directory is AGPL-3.0, like the rest of the repo.
