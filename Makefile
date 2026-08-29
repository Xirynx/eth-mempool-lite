BINARY := eth-mempool-lite

.PHONY: build test vet fmt fmt-check check docker-build clean

build:
	go build -trimpath -o $(BINARY) .

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w *.go

fmt-check:
	@test -z "$$(gofmt -l *.go)" || { echo "Go files need gofmt"; gofmt -l *.go; exit 1; }

check: fmt-check test vet

docker-build:
	docker build -t $(BINARY) .

clean:
	rm -f $(BINARY)
