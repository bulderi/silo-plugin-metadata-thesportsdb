# Security policy

## Supported versions

Only the latest release receives fixes. Update through the plugin catalog in
Silo or upload the latest release binary.

## Reporting a vulnerability

Report security issues privately through
[GitHub's private vulnerability reporting](https://github.com/bulderi/silo-plugin-metadata-thesportsdb/security/advisories/new),
not in a public issue. Include the plugin version, Silo version, and
reproduction steps. Never include a real Patreon API key; replace it with a
placeholder.

## What the plugin handles

- **Credentials.** An optional TheSportsDB API v1 key is stored by Silo as a
  secret plugin setting and passed to the plugin on configure. The plugin sends
  it only to `www.thesportsdb.com` in the API v1 request path, never logs it,
  and redacts it from transport error messages.
- **Network access.** The plugin contacts only `www.thesportsdb.com` (API v1
  JSON endpoints) and returns HTTPS artwork URLs hosted by TheSportsDB for Silo
  to fetch.
- **Local state.** All state (response caches, rate-limit pauses, and
  configuration) stays in memory only.
