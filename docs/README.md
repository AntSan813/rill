# Rill Documentation

Rill turns sourced reporting and creator editorial judgment into conversational audio stations you can self-host, listen to, inspect, and extend.

## Core Architecture & Pipelines

- [Quickstart & overview](../README.md)
- [Product overview](product.md)
- [Architecture](architecture.md)
- [Durable Temporal workflows](workflows.md)
- [AI providers & multi-role routing](providers.md)
- [HTTP API reference](api.md)
- [Sources and curation overview](curation/README.md) (with vector architecture diagrams: [schema](curation/schema.md), [matching](curation/matching.md), [scheduling](curation/scheduling.md), [production](curation/production.md), [queue](curation/queue.md), [playback](curation/playback.md), [stations](curation/stations.md), [model](curation/model.md), [usage](curation/usage.md), [admin](curation/admin.md), [listening review](curation/listening-review.md))
- [Storylines & contextual follow-ups](storylines.md)
- [Finite listening API](finite-listening.md)
- [Public pages & recorded listening](public-listening.md)

## Acquisition, Creators & Stations

- [Source ownership & isolation](source-isolation.md)
- [Fuller article evidence capture](fuller-evidence.md)
- [Bluesky account acquisition](bluesky.md)
- [Creator publication](creator-publication.md)
- [Creator pipeline API](creator-api.md)
- [Requested creator generation](creator-generation.md)
- [Station setup assistant](station-assistant.md)
- [Listening & creator onboarding](onboarding.md)
- [Private agent-session stations](agent-stations.md)
- [Local coding-agent session collector](agent-session-collector.md)

## Evaluation & Research

- [Writer model A/B test (`cmd/story-judge-eval`)](research/writer-model-comparison.md)
- [Decision model comparison (`cmd/decision-eval`)](research/decision-model-comparison.md)
- [Algorithm replay baseline (`cmd/baseline`)](research/baseline.md)
- [Story developments](research/01-story-developments.md)
- [Station scheduling](research/02-station-scheduling.md)
- [Grounded dialogue](research/03-grounded-dialogue.md)
- [Source curation](research/04-source-curation.md)
- [Production engine contracts](research/production-engine-contracts.md)

## Administration, Insights & Controls

- [Administrator guide](admin-guide.md)
- [Admin Insights (41-metric specification)](insights.md)
- [Feedback and insights](feedback-and-insights.md)
- [Production controls & weekly budgets](production-controls.md)
- [Production models & system settings](system-settings.md)
- [Developer settings](developer-settings.md)
- [Accounts and invited access](invited-access.md)
- [Optional commercial audio & display advertising](commercial-advertising.md)
- [Product identity & compatibility identifiers](branding.md)

## Development & Self-Hosting Operations

- [Development guide](development.md)
- [Frontend architecture](../frontend/README.md)
- [Release packaging, deployment & recovery](deployment.md)
- [Blue/green overlapping promotion design](blue-green-overlap.md)
- [Blue/green deployment verification](blue-green-deployment-verification.md)
- [Host backup & health monitoring](host-operations.md)
- [Private S3 recovery backups](s3-backups.md)
- [Self-hosted Temporal service guide](../deployment/temporal/README.md)
