.PHONY: build test vet fmt check

build:
	go build -o sean ./cmd/sean

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w cmd internal

check:
	test -z "$$(gofmt -l cmd internal)"
	go vet ./...
	go test ./...
