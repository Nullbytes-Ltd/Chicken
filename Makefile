GO ?= go
IMAGE := localhost/chicken:1

.PHONY: build image test smoke platform platforms macos
build:
	$(GO) build -trimpath -o bin/chicken ./cmd/chicken

macos:
	bash scripts/macos.sh

image:
	CGO_ENABLED=0 $(GO) build -trimpath -o sandbox/worker ./cmd/worker
	CGO_ENABLED=0 $(GO) build -trimpath -o sandbox/launcher ./cmd/launcher
	podman build -t $(IMAGE) sandbox

platforms:
	@echo native
	@printf '%s\n' $(sort $(patsubst platforms/%.env,%,$(wildcard platforms/*.env)))

platform:
	@bash platforms/build.sh "$(PLATFORM)"

test:
	$(GO) vet ./...
	$(GO) test -race ./...

smoke: build image
	bash test/smoke.sh
