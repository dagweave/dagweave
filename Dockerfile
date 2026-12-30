# Backend API image.
#
# The runtime is the :nonroot variant and repeats USER, so a base bump that
# drops the tag cannot put the container holding the DSN and the GitHub App key
# back on uid 0. It binds 8080, above 1024.
# The build stage runs on the build host and cross-compiles, so an arm64 image
# does not compile Go under emulation.
FROM --platform=$BUILDPLATFORM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
# The connector module comes straight from GitHub. To build against a private fork
# of it, pass a netrc as a build secret: docker build --secret id=netrc,src=PATH.
ENV GOPRIVATE=github.com/dagweave/*
RUN --mount=type=secret,id=netrc,target=/root/.netrc,required=false go mod download
COPY . .
# The bundle is not committed, so it is written from catalog/PINNED_SHA here. .git is
# not in the context, so the script is told where to clone the catalog.
RUN CATALOG_REPO=/tmp/catalog ./scripts/catalog-bundle.sh --if-stale
# The commit the running process reports as its build. Unset in a local build,
# and /api/version says unknown.
ARG DAGWEAVE_SHA=""
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -ldflags "-X main.buildSHA=$DAGWEAVE_SHA" -o /out/server ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/server /server
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/server"]
