REGISTRY ?= docker.io
IMAGE_NAME ?= your-registry/guest-lock-manager
TAG ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo latest)
IMAGE := $(REGISTRY)/$(IMAGE_NAME):$(TAG)
DEBUG_IMAGE_NAME ?= $(IMAGE_NAME)-debug
DEBUG_IMAGE := $(REGISTRY)/$(DEBUG_IMAGE_NAME):$(TAG)
PLATFORMS ?= linux/amd64,linux/arm64
DATA_DIR ?= $(PWD)/data
APP_PORT ?= 8099
APP_URL ?= http://localhost:$(APP_PORT)
DOCKER_BUILDKIT ?= 1

.PHONY: docker-build docker-push docker-buildx-push docker-build-debug docker-push-debug docker-run api-health api-status

docker-build:
	DOCKER_BUILDKIT=$(DOCKER_BUILDKIT) docker build -t $(IMAGE) .

docker-push: docker-build
	docker push $(IMAGE)

# Multi-arch build (amd64 + arm64) and push; requires buildx/qemu.
docker-buildx-push:
	DOCKER_BUILDKIT=$(DOCKER_BUILDKIT) docker buildx build --platform $(PLATFORMS) -t $(IMAGE) --push .

docker-build-debug:
	DOCKER_BUILDKIT=$(DOCKER_BUILDKIT) docker build -t $(DEBUG_IMAGE) -f Dockerfile.debug .

docker-push-debug: docker-build-debug
	docker push $(DEBUG_IMAGE)

docker-run:
	mkdir -p $(DATA_DIR)
	docker run --rm -p $(APP_PORT):8099 -v $(DATA_DIR):/data $(IMAGE)

api-health:
	curl -s $(APP_URL)/api/health | jq .

# Needs an API token unless run through ingress: make api-status GLM_TOKEN=glm_...
api-status:
	curl -s $(if $(GLM_TOKEN),-H "Authorization: Bearer $(GLM_TOKEN)") $(APP_URL)/api/status | jq .


# --- Home Assistant dev loop (see scripts/ha-dev.sh) ---
.PHONY: ha-deploy ha-logs ha-follow ha-info zw

ha-deploy:
	scripts/ha-dev.sh deploy

ha-logs:
	scripts/ha-dev.sh logs

ha-follow:
	scripts/ha-dev.sh follow

ha-info:
	scripts/ha-dev.sh info

# Usage: make zw ARGS="get 72 30"
zw:
	scripts/ha-dev.sh zw $(ARGS)
