# Contributing to TheSportsDB Metadata

The [Silo contribution guide](https://github.com/Silo-Server/.github/blob/main/CONTRIBUTING.md)
covers project-wide coordination, focused changes, evidence, AI disclosure, and
pull request expectations. Those requirements apply here; this guide adds the
plugin-specific workflow.

## Before you start

This repository owns the `bulderi.thesportsdb` plugin, including its
TheSportsDB API v1 client, rate limiter and TTL caches, event title
normalization and filename matching, metadata/artwork mapping, and repository
index generator (`cmd/genindex` and `internal/catalogindex`). Plugin contracts
belong in [`silo-plugin-sdk`](https://github.com/Silo-Server/silo-plugin-sdk),
and host metadata merging and artwork selection belong in
[`silo-server`](https://github.com/Silo-Server/silo-server).

Open an [issue](https://github.com/bulderi/silo-plugin-metadata-thesportsdb/issues)
before changing capability metadata (`default_enabled`, `default_priority`,
`lookup_provider_ids`) or the provider ID format.

## Development setup

Use the Go version declared in `go.mod`, and install `jq` for the `Makefile`
build targets. A local `go.work` may point at a sibling SDK checkout while
developing both repositories, but committed code and CI must resolve the tagged
SDK dependency with `GOWORK=off`. Never commit real Patreon API keys, private
deployment URLs, captured responses or file paths from a private library, or a
local filesystem `replace` directive. Unit tests must use fake HTTP servers and
never require live network access.

## Validate your change

```sh
GOWORK=off go test -race ./...
GOWORK=off go vet ./...
GOWORK=off go build ./...
GOWORK=off go run . manifest >/dev/null
gofmt -l .
golangci-lint run ./...
```

The manifest command must exit cleanly, and `gofmt -l .` and `golangci-lint`
must report nothing.

## Cutting a release

Rerun the validation checks above. Before tagging a release, raise `version` in
`manifest.json` following semantic versioning (patch for fixes, minor for
features, major for changes requiring administrator action), and add a matching
`## <version> — YYYY-MM-DD` section to `CHANGELOG.md`: the release workflow
extracts release notes from that section and refuses a tag without one. Never
edit `index.json` by hand — the release workflow generates it from the signed
release binaries, and `TestCommittedIndex` verifies it.

## Open the pull request

Use a Conventional Commit title, explain any change to matching rules or
metadata fields Silo receives, and include the actual validation output.
