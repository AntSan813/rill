# Offline Demo Source Snapshot

`source-snapshot.json` contains six synthetic, example-domain (`*.example.org`) technology and AI reporting items with zero third-party publisher redistribution restrictions.

Use `-seed fixtures/source-snapshot.json` to try an offline source import without network access:

```bash
go run ./cmd/rill -seed fixtures/source-snapshot.json
```

Importing a snapshot preserves its `published_at` timestamps. Because the editorial producer excludes reports older than 14 days, either refresh timestamps in your local copy or let Rill fetch its default public RSS feeds when running with internet access.

Unit tests use closed local HTTP fixtures and do not depend on this file or live providers.
