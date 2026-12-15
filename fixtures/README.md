# Offline Demo Source Snapshot

`source-snapshot.json` contains six synthetic, example-domain (`*.example.org`) technology and AI reporting items with zero third-party publisher redistribution restrictions.

Use `-refresh-interval 0 -seed fixtures/source-snapshot.json` to try an offline source import without network access:

```bash
go run ./cmd/rill -refresh-interval 0 -seed fixtures/source-snapshot.json
```

`source-snapshot.json` sets `"relative_to_now": true` so `-seed` shifts its synthetic demo timestamps relative to startup time (preserving their relative spacing while keeping all six stories within the 14-day editorial window regardless of date). Custom snapshots without `"relative_to_now": true` retain their exact historical `published_at` timestamps unchanged.

Unit tests use closed local HTTP fixtures and do not depend on this file or live providers.
