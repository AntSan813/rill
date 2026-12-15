# Security Policy

## Reporting a Vulnerability

Please **do not** report security vulnerabilities through public GitHub issues.

If you discover a security issue in Rill, please report it privately using **GitHub Security Advisories** ("Report a vulnerability" under the repository's **Security** tab). Include:

- A clear description of the vulnerability and affected files or endpoints
- Reproduction steps or a minimal proof of concept
- Any suggested mitigation or patch

We aim to acknowledge reports within 72 hours and coordinate a fix before public disclosure.

## Security Architecture Summary

Rill is designed to self-host safely with explicit trust boundaries:

- **Access Modes (`-access-mode`):**
  - `local` (default for localhost development): trusts local headers for single-user evaluation, validates incoming `Host` headers against loopback (and explicitly configured hosts/origins) to defend against DNS rebinding, and is refused when `-production` is set.
  - `invited` (required with `-production` and an HTTPS `-public-origin`): enforces authenticated, `HttpOnly`, `__Host-`-prefixed session cookies, CSRF origin validation, and role-based access (`listener` and `admin` roles; creator capabilities are governed by plans).
- **SSRF (Server-Side Request Forgery) Protection:** Outbound feed fetching, website scraping, fuller-article capture, Bluesky acquisition, and admin-configured provider endpoints use a hardened public-socket dialer (`internal/acquisitionurl/`, `internal/feeds/transport.go`) that validates resolved IP addresses at dial time and blocks loopback, link-local, RFC 1918 private, and metadata ranges unless explicitly relaxed by a trusted server operator (`FINALFM_ALLOW_PRIVATE_COMPATIBLE_ENDPOINTS=true`).
- **Server-Side Credential Ownership:** Provider API keys live exclusively in server environment variables or `.env` files — never in the SQLite database, browser localStorage, API responses, or Temporal workflow histories.
- **Temporal History Privacy Boundary:** Only opaque operation IDs, deadlines, and bounded status codes are stored in Temporal workflow histories. Scripts, evidence excerpts, prompts, and audio remain in local SQLite and disk storage.
- **Privacy-Scrubbed Telemetry:** Guest playback telemetry uses one-way hashed device identifiers (`guest:<sha256>`), and client error reporting strips origin URLs, stack query strings, and free-form message bodies before storage.
- **Bounded Cost Admission:** When running with `-production-controls` (enabled by default in Docker Compose) or in `-access-mode invited`, all paid LLM and TTS calls pass through estimated micro-USD weekly budget admission (`internal/usage/`) and an operator-controlled Production Stop kill switch.
