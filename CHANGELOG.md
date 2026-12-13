# Changelog

Notable changes to TheSportsDB Metadata for Silo. Versions follow `version` in
`manifest.json`, and each release is tagged `v<version>`.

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
