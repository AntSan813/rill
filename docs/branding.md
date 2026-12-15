# Rill product identity

The product name is **Rill**, replacing the FinalFM working name; station names, creator identities and published content remain independent of the platform name.

## Application identity

Since October 12, 2026 the application uses the Sleeve identity. The mark is a disc with a wavy groove pressed into it, like a record; the lowercase "rill" wordmark uses the disc as the dot of its i, and the disc turns only while audio is audible ([brand component](../frontend/src/components/brand.tsx)). The [favicon](../frontend/public/favicon.svg) keeps one heavier groove so it reads at 16 px. Headings use Bricolage Grotesque and text uses Figtree, both self-hosted under the SIL Open Font License. The palette has aubergine and mist appearances, a marigold action color (plum in light) and rose and lilac for the two hosts (In the app). The brand line is “Your world, in conversation.”

Browser titles, sharing metadata, account messages, errors and new creator-export filenames use Rill. The bundled house-message preview uses Rill copy and remains separate from stories and completion evidence. Rebranding does not regenerate published scripts, audio, queues or historical handoffs.

## Compatibility identifiers

The following names retain their existing values so an identity update can run against existing installations:

| Identifier | Compatibility contract |
| --- | --- |
| `github.com/AntSan813/rill`, `cmd/rill`, `cmd/rill-access` | Go module, local `make build` / Docker executable names (`rill`, `rill-access`), and operator entry points. |
| `finalfm`, `finalfm-access` inside Linux release archives | Static Linux release packaging (`scripts/release.py`) and systemd host deployment units retain these binary names for backward-compatible host upgrades. |
| `finalfm.sqlite`, account IDs and publication/media identities | Existing accounts, private data, coverage, recordings and immutable history. |
| `finalfm.*` browser storage and session cookies | Existing themes, listener/station preferences, account coordination and pending completion occurrences on the same origin. |
| `FINALFM_*`, `X-FinalFM-*` | Existing configuration and trusted-local protocol identifiers; invited-mode authorization remains server-owned. |
| `finalfm-house-card-v1` | Existing persisted beta-preview selection; the card is application inventory, not an editorial publication. |
| Service names, Unix account, `/srv/finalfm`, `/var/lib/finalfm`, certificate labels and `FinalFM/Beta` metrics | Existing release installation, recovery archives, maintenance locks and monitoring. |

Historical captures, experiment records, original design boards and review documents may retain the working name. They remain evidence of the version actually inspected.

## References

- [Accounts and access](invited-access.md)
- [Release and recovery](deployment.md)
