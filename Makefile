GOCMD=go

# Container image coordinates; override on the command line, e.g.
#   make docker-build IMAGE=myrepo/supermemory-mcp TAG=v1.2.3
IMAGE ?= supermemory-mcp
TAG   ?= dev

.PHONY: test lint fmt docker-build openapi-client

test:
	$(GOCMD) test ./...

lint:
	golangci-lint run ./...

fmt:
	$(GOCMD) fmt ./...

# Build the container image from the repo-root Dockerfile.
docker-build:
	docker build -t $(IMAGE):$(TAG) .

# Pinned for reproducible generation; bump deliberately.
OAPI_CODEGEN_VERSION=v2.7.0

# Regenerate the supermemory client from the vendored spec. The upstream spec is
# OpenAPI 3.1, which oapi-codegen (kin-openapi) cannot load, so a three-stage
# conversion runs first (all stages are deterministic; both the original and the
# converted spec are committed):
#   1. openapi-down-convert 3.1 -> 3.0.3 (leaves numeric exclusiveMinimum and
#      anyOf-with-null untouched -- necessary but not sufficient),
#   2. jq: numeric `exclusiveMinimum: N` -> `minimum: N, exclusiveMinimum: true`,
#   3. jq x2: collapse `anyOf: [X, {type: null}]` into `nullable: true` on the
#      parent (two passes because jq's walk is bottom-up; see the .jq files).
# On a supermemory-server upgrade: re-fetch the spec from the running binary into
# openapi/supermemory-openapi.json, diff it, rerun this target, and commit all
# three artifacts. Never edit client.gen.go by hand.
openapi-client:
	npx -y @apiture/openapi-down-convert \
		--input openapi/supermemory-openapi.json \
		--output openapi/.down-converted.json
	jq -f openapi/exclusive-minimum.jq openapi/.down-converted.json \
		| jq -f openapi/nullable-anyof-pass1.jq \
		| jq -f openapi/nullable-anyof-pass2.jq \
		> openapi/supermemory-openapi-3.0.json
	rm -f openapi/.down-converted.json
	$(GOCMD) run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@$(OAPI_CODEGEN_VERSION) \
		--config openapi/supermemory-client.yaml \
		openapi/supermemory-openapi-3.0.json
