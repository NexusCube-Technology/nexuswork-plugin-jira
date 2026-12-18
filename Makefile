.PHONY: test vet build run

test:
	go test -race -count=1 ./...

vet:
	go vet ./...

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/nexuswork-plugin-jira ./cmd/jira-plugin

run:
	go run ./cmd/jira-plugin
