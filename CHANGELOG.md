# Changelog

Notable changes to TheSportsDB Metadata for Silo. Versions follow `version` in
`manifest.json`, and each release is tagged `v<version>`.

## 1.0.5 — 2026-12-26

- A file no longer links to an event with a different number. Before, `Glory 7`
  could link to `GLORY 77`, and `WrestleMania 40 Night 2` to Night 1. Formula 1
  practice sessions and other numbered events now also find their own entry
  instead of being skipped as ambiguous. A title that was linked to the wrong
  event keeps that event until you choose the right one in manual search.
- Leagues with split seasons, such as the Premier League, now get their episodes
  on the free key for every season, not only the five oldest.
- UFC and Boxing can be found as a series on the free key.
- When TheSportsDB does not answer, Silo is told so instead of getting a season
  without episodes.
- Requests that waited out a rate limit no longer all leave at once, and they use
  an API key saved in the meantime.
- Titles with a full date (`2024.10.12`), "Formula One 2024", ESPN+, the Turkish
  dotless i, or quoted words such as 'Weigh In' are read correctly.
- Values that Silo's database cannot store no longer stop a title from being
  saved, and long error texts are shortened.

## 1.0.4 — 2026-12-23

- A malformed or malicious API response can no longer use up the server's
  memory or keep a CPU core busy for a long time. The plugin refuses lists with
  more than 20,000 items and keeps at most 100 alternate names per league.
- Error messages now hide a personal API key however a server encodes it.

## 1.0.3 — 2026-12-23

- Titles matched through a season list now get their description, city, fanart,
  banner, and square art right away instead of after a later refresh. Season
  lists omit those fields, so each such match costs one more API request.
- A lookup shared by several titles no longer fails for all of them when the
  request that started it is canceled, and an API key change no longer caches
  an answer fetched with the old key.
- The plugin reports person lookup as unsupported instead of returning an empty
  answer, which Silo recorded as an unknown person.
- Taglines no longer show a double comma after some cities.
- Matching a file against a cached season list is more than 100 times faster,
  and a full cache no longer slows down every new entry. Request pacing is
  unchanged.

## 1.0.2 — 2026-12-20

- Filename matching now skips automatic linking when multiple event IDs
  share the highest score among the results, even if one has more artwork.
  You can still select the event in manual search.
- Manual search now sorts events by ID when their scores, artwork coverage,
  and dates match, so tied results appear in a consistent order.

## 1.0.1 — 2026-12-13

Maintenance and release-pipeline hardening release.

- Deduplicated strict HTTP(S) URL validation in provider metadata, split
  parser and sanitizer fuzz targets (`FuzzDecodeList`, `FuzzParseRetryAfter`,
  `FuzzSanitizeHTTPError`), isolated the HTTPS→HTTP redirect scheme-downgrade
  test, and switched generated `index.json` file mode to `0o644`.
- Hardened CI, `Makefile`, and release workflows: isolated cold-`GOCACHE`
  2-pass reproducibility verification, fixed a `SIGPIPE` bug in the release
  `guard` job, enforced strict SemVer 2.0.0 tag validation and null-safe
  `Makefile` version checks, aligned Go setup with `go.mod` and
  `GOTOOLCHAIN=local`, and standardized on `ubuntu-latest` runners.

## 1.0.0 — 2026-12-13

First stable release.

- Built with Go 1.27.5 and updated dependencies (`golang.org/x/net` v0.65.0,
  `golang.org/x/sys` v0.51.0), resolving Go standard library and `x/net`
  security advisories.
- Confined release index generation file access with `os.OpenRoot`, added
  bounds-checked `int32` conversions, hardened artwork/YouTube URL validation,
  redirect guards, `Retry-After` overflow bounds, and API key redaction, and
  added parser fuzz and negative security tests.
- Hardened CI and release workflows with `govulncheck`, `golangci-lint` v2
  configuration, `actionlint`, `zizmor`, Dependabot, reproducible release build
  verification, and isolated Sigstore-verified release publishing
  (`guard` → `build` → `attest` → `release`).

## 0.1.0 — 2026-12-13

First release.

- Silo metadata provider (`bulderi.thesportsdb`, capability `thesportsdb`,
  installed disabled by default via `default_enabled: false`) built for
  standalone sporting events in **Movies** libraries and optional league-based
  **Series** libraries.
- Works out of the box with TheSportsDB API v1 free key (`123`) and supports an
  optional personal/Patreon API key for higher request rates and complete
  season listings.
- Primary `Search` + `GetMetadata` + `GetImages` pipeline for Movies, plus
  filename/folder-based enrichment below TMDB (`lookup_provider_ids: ["tmdb", "imdb"]`)
  that attaches the matched TheSportsDB event ID while skipping auxiliary cards
  (prelims, weigh-ins, countdowns, press conferences).
- Event title normalization and strict match scoring for UFC, Boxing, MMA, and
  other sporting events (punctuation, hyphens, diacritics, Roman numerals,
  fractional `.5` specials, reversed fighter billing, year guards, and
  two-fighter verification).
- Event artwork mapping: event posters (`strPoster`, with `strSquare` fallback),
  fanart backdrops (`strFanart`, with optional `strThumb` fallback), transparent
  league badges (`strLeagueBadge`) as movie logos, banners (`strBanner`),
  thumbnails (`strThumb`), and square event art (`strSquare`) host-validated to
  `thesportsdb.com`, plus YouTube video links (`strVideo`) parsed for
  `youtube.com` and `youtu.be`.
- Spoiler-free overviews (`strDescriptionEN`) by default with opt-in match
  results (`strResult`), venue/location taglines, and ISO 3166-1 alpha-2
  country normalization.
- Optional Series mode mapping leagues to series, years to seasons, and events
  to chronologically ordered episodes with `episode_labels: "air_date"`.
- Conservative Cloudflare-safe rate limiting, HTTP 429 `Retry-After` pauses
  (waiting inline when request deadlines allow or mapping to gRPC
  `RESOURCE_EXHAUSTED`), secret-safe error redaction, context-aware
  singleflight request coalescing, and in-memory TTL caches.
- Signed cross-platform releases (`linux/amd64`, `linux/arm64`, `darwin/arm64`,
  `freebsd/amd64`, `freebsd/arm64`) with Sigstore build provenance and an
  auto-generated `index.json` plugin catalog index.
