# TheSportsDB Metadata for Silo

Metadata and artwork provider for Silo backed by [TheSportsDB](https://www.thesportsdb.com) API v1, built first for **Movies** libraries containing standalone sporting events (UFC, Boxing, MMA, motorsport, and other live cards) without requiring TV-series folder layouts.

Works out of the box with **no API key required** using TheSportsDB's free public key (`123`), with optional support for a personal or Patreon API v1 key.

## What it adds

- **Standalone sporting events as Movies.** Matches individual events via `Search` (`title` + `year`) when acting as a primary provider, or matches already-identified TMDB/IMDb sports movies from their folder and file names when placed below TMDB in a dedicated sports movie library.
- **Event artwork.** Supplies event posters (`strPoster`, with `strSquare` fallback), fanart backdrops (`strFanart`, with an optional 16:9 `strThumb` fallback), transparent league/promotion badges (`strLeagueBadge`) as movie logos, banners (`strBanner`), thumbnails (`strThumb`), and square event art (`strSquare`) through both `GetMetadata` and Silo's `GetImages` artwork picker.
- **Spoiler-free descriptions by default.** Maps `strDescriptionEN` to `Overview` and keeps match outcomes (`strResult`) disabled unless explicitly turned on in plugin settings.
- **Event context and videos.** Populates release dates, promotion studios (`strLeague`), sport genres, venue/city/country taglines, searchable keywords, and official YouTube links (`strVideo`).
- **Event title normalization.** Handles colons, periods, hyphens, diacritics, Roman rematch numerals (`II` → `2`), fractional specials (`UFC 7.5`), reversed fighter billing (`B vs A`), and scene filenames while skipping auxiliary files (prelims, weigh-ins, countdowns, press conferences) during filename-based matching.
- **Optional Series mode.** Maps sports leagues to TV series, year seasons to seasons, and events to chronologically ordered episodes with `episode_labels: "air_date"`.
- **Opt-in per library.** Installed disabled by default (`default_enabled: false`) so it never queries general Movie or TV libraries.

## Install

1. In Silo, open **Plugins > Catalog**, click **Add repository**, and paste:

   ```text
   https://raw.githubusercontent.com/bulderi/silo-plugin-metadata-thesportsdb/main/index.json
   ```

2. Find **TheSportsDB Metadata** by `bulderi` under **Other sources** and click **Install**.

Binaries are published for Linux amd64, Linux arm64, macOS arm64, FreeBSD amd64, and FreeBSD arm64, and signed with GitHub build provenance attestations.

## Setup

1. Open **Plugins > TheSportsDB Metadata** to optionally configure:
   - **API v1 Key (optional):** Leave blank to use the free public key (`123`). Add a personal or Patreon API v1 key for faster rate limits (~90 req/min vs ~14 req/min) and complete listings. Key `123` lists at most 15 events per season, the five oldest seasons of a league, and ten football leagues.
   - **Include match results in overview (spoilers):** Off by default. Enable only if you want `strResult` appended to overviews.
   - **Use league badge as movie logo:** On by default. Exposes transparent `strLeagueBadge` artwork as the movie logo.
   - **Fall back to event thumbnail as backdrop:** On by default. Uses 16:9 `strThumb` as a lower-priority backdrop when `strFanart` is missing.
   - **Match TMDB/IMDb sports movies by filename:** On by default. Lets the plugin match existing TMDB/IMDb sports movies below TMDB and persist the TheSportsDB event ID.
   - **Enable league series mode:** On by default. Enables optional league-as-series matching. On key `123` a search finds only UFC, Boxing, and ten football leagues; other leagues need a personal key.
2. In your dedicated sports library's **Metadata Providers** chain, enable **TheSportsDB**:
   - **Below TMDB (recommended for existing sports movie libraries):** Keeps TMDB titles/IDs while filling missing posters, backdrops, league logos, and descriptions from TheSportsDB and exposing TheSportsDB art in the image picker. The picker finds that art only for a title refreshed since the plugin last started, and Silo stops an idle plugin after about 30 minutes, so refresh the title first.
   - **Above TMDB or standalone:** Identifies events directly from TheSportsDB via `Search` without requiring a TMDB entry.
3. Refresh titles in your sports library.

## Good to know

- **Rate-limit friendly and cached.** Requests on the free key (`123`) are conservatively paced (~1 request per 4.2 seconds, burst 1) to stay below Cloudflare's free-tier limit, and pause cleanly on HTTP 429 (`Retry-After`, waiting inline when the request deadline allows or returning `RESOURCE_EXHAUSTED` for short interactive calls). Events returned by `searchevents.php` and `lookupevent.php` stay in an in-memory cache, so `Search` + `GetMetadata` + `GetImages` for one title typically uses one or two HTTP requests, and refreshing a title that already has its event ID uses one.
- **Season-level caching.** For UFC (`4443`) and Boxing (`4445`) lookups with a year, the plugin caches `eventsseason.php` first (covering the entire year in 1 request on a personal/Patreon key, and up to 15 events per year on key `123`), then falls through to `searchevents.php` for events beyond the free tier's 15-event season cap. Season lists identify an event but omit its description, city, fanart, banner, square art, and result, so the plugin loads the matched event itself with `lookupevent.php`.
- **Numbers must agree.** A file and an event that each carry a number the other lacks are never linked, so `Glory 7` does not become `GLORY 77` and `WrestleMania 40 Night 2` does not become Night 1.
- **Ambiguous filenames.** If different event IDs share the highest score, the plugin skips automatic linking. You can still choose an event in manual search. Artwork, date, and event ID only determine the order of tied results. The plugin compares only the events it retrieves. To limit API calls, it can stop after a strong match, so an event outside a partial season listing may go unseen.
- **No false claims on auxiliary files.** During filename-based matching below TMDB, files labeled as prelims, early prelims, weigh-ins, countdowns, embedded episodes, press conferences, or post-fight shows are skipped so they never collide with the main card's TheSportsDB event ID.

---

## For developers

- **Plugin ID:** `bulderi.thesportsdb`
- **Capability:** `metadata_provider.v1`, id `thesportsdb`, with `default_enabled: false`, `default_priority: {"movie": 50, "series": 50, "season": 50, "episode": 50}`, `lookup_provider_ids: ["tmdb", "imdb"]`, and `lookup_images: true`

### Failure and gRPC status mapping

An unknown event or unmatched non-sports filename returns an empty response with `OK`. Upstream errors map to gRPC statuses so Silo can retry cleanly:

| Failure | gRPC Status |
|---|---|
| Upstream rate limit hit (HTTP 429 or active pause) | `RESOURCE_EXHAUSTED` |
| Configured API key rejected (HTTP 401/403 or invalid-key payload) | `UNAUTHENTICATED` |
| Upstream unreachable or HTTP 5xx | `UNAVAILABLE` |
| Malformed or oversized upstream response | `INTERNAL` |

### Build and test

```sh
make test        # go test -race ./...
make lint        # golangci-lint run ./...
make build       # host platform
make build-all   # dist/ binaries for all supported platforms
```

The binary version is stamped from `manifest.json` via `-ldflags "-X main.version=..."`.
See [CONTRIBUTING.md](CONTRIBUTING.md) for the full validation checklist.

### Release

Bump `version` in `manifest.json`, add a matching `## <version> — YYYY-MM-DD` section to [CHANGELOG.md](CHANGELOG.md), and push tag `v<version>`. The release workflow runs CI checks, builds every platform binary, signs `checksums.txt` with Sigstore build provenance (`plugin.sigstore.json`), generates `index.json` via `cmd/genindex`, publishes the GitHub Release, and updates `index.json` on `main`.

To verify a release binary:

```sh
gh attestation verify plugin-linux-amd64 \
  --repo bulderi/silo-plugin-metadata-thesportsdb \
  --source-ref refs/tags/v<version>
```

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull request.

## License

AGPL-3.0-only.
