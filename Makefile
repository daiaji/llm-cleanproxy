GO ?= go
PYTHON ?= python3
BIN ?= llm-cleanproxy

.PHONY: build run test test-py vet fmt race check fuzz clean

build:
	$(GO) build -o $(BIN) ./cmd/llm-cleanproxy

run: build
	./$(BIN)

test:
	$(GO) test ./...

test-py:
	$(PYTHON) -m unittest discover -s tools -v

vet:
	$(GO) vet ./...

fmt:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "unformatted: $$out"; exit 1; fi

race:
	$(GO) test -race ./...

check: fmt vet test test-py
	$(PYTHON) scripts/check-matrix-frozen.py --matrix docs/design/ALIGNMENT-MATRIX.md

fuzz:
	$(GO) test ./internal/sanitize -run=^$$ -fuzz=FuzzContentParserFeedFlush -fuzztime=5s

clean:
	rm -f $(BIN)
