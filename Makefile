.PHONY: all build install clean test lint

BIN = bin/kubectl-fetchctx

all: build

build:
	mkdir -p bin
	go build -o $(BIN) .

install: build
	mkdir -p ~/bin
	cp $(BIN) ~/bin/kubectl-fetchctx
	chmod +x ~/bin/kubectl-fetchctx

clean:
	rm -rf bin ~/bin/kubectl-fetchctx

test:
	go test ./... -v

lint:
	go fmt ./...
	go vet ./...