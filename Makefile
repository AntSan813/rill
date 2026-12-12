.PHONY: dev frontend-dev check docs test test-web test-release test-collector test-shards vet build ci ci-nonbrowser release release-check smoke

dev:
	./scripts/go.sh run ./cmd/rill

frontend-dev:
	npm run dev

check: docs vet
	npm run typecheck

docs:
	python3 scripts/check-docs.py

test:
	./scripts/go.sh test -race ./...

test-web:
	npm run test:e2e

vet:
	./scripts/go.sh vet ./...

build:
	npm run build
	mkdir -p .tools
	./scripts/go.sh build -o .tools/rill.next ./cmd/rill
	./scripts/go.sh build -o .tools/rill-access.next ./cmd/rill-access
	mv .tools/rill.next .tools/rill
	mv .tools/rill-access.next .tools/rill-access

# No deployment or production credentials are used by these targets.
ci: ci-nonbrowser
	FINALFM_E2E_BUILT=1 npm run test:e2e -- --retries=0 --global-timeout=1800000

# Hosted browser shards reuse this archive on separate runners.
# The release archive supplies the Go/frontend build and TypeScript check once.
ci-nonbrowser: docs vet test test-release test-collector test-shards
	python3 scripts/release.py --require-clean

test-shards:
	python3 scripts/check-browser-shards.py

test-release:
	python3 -m unittest discover -s deployment -p '*_test.py' -v

test-collector:
	python3 -m unittest discover -s scripts/agent-station -p 'test_*.py' -v

release:
	python3 scripts/release.py

release-check:
	python3 scripts/release.py --verify-reproducible

# ARTIFACT can select an archive explicitly; otherwise read release's artifact.path.
smoke:
	./scripts/release-smoke.sh $(if $(ARTIFACT),"$(ARTIFACT)")
