.PHONY: test vet build smoke

vet:
	go vet ./...

test:
	go test ./...

build:
	go build -trimpath -o database-analyzer ./cmd/database-analyzer

smoke: vet test build
