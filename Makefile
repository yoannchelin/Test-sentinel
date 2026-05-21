.PHONY: build test lint clean

build:
	go build -o bin/sentinel      ./cmd/sentinel/...
	go build -o bin/sentinel-mcp  ./cmd/sentinel-mcp/...

test:
	go test ./...

lint:
	go vet ./...

clean:
	rm -rf bin/
