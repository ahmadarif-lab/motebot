.PHONY: build build-linux test

build:
	go build -trimpath -ldflags="-s -w" -o bin/tgai .

build-linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/tgai .

test:
	go vet ./... && go test -race ./tests/
