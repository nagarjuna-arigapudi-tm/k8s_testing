.PHONY: build test tidy run lint clean

BINARY := bin/ktest
PKG    := ./...

build:
	@mkdir -p bin
	go build -o $(BINARY) ./cmd/ktest

tidy:
	go mod tidy

test:
	go test -v $(PKG)

# Run the framework against a config file
# Usage: make run CONFIG=configs/examples/otel-collector.yaml
run: build
	$(BINARY) -config $(CONFIG)

lint:
	go vet $(PKG)
	gofmt -l . | tee /dev/stderr | (! grep .)

clean:
	rm -rf bin/ tmp/ charts-cache/
