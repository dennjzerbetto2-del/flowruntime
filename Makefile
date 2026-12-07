.PHONY: fmt tidy test race vet build validate validate-starlark run contract check

fmt:
	gofmt -w ./cmd ./internal

tidy:
	go mod tidy

test:
	go test ./...

race:
	go test -race ./...

vet:
	go vet ./...

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/flow ./cmd/flowruntime

validate:
	CUSTOMER_SERVICE_URL=http://localhost:8081 INVENTORY_SERVICE_URL=http://localhost:8082 PAYMENT_SERVICE_URL=http://localhost:8083 go run ./cmd/flowruntime validate -config examples/order-service/flow-v0.5.yaml

validate-starlark:
	go run ./cmd/flowruntime validate -config examples/starlark-transform/flow.yaml

run:
	go run ./cmd/flowruntime dev -config examples/order-service/flow.local.yaml

contract:
	CUSTOMER_SERVICE_URL=http://127.0.0.1:1 INVENTORY_SERVICE_URL=http://127.0.0.1:1 PAYMENT_SERVICE_URL=http://127.0.0.1:1 go run ./cmd/flowruntime test -config examples/order-service/flow-v0.5.yaml -suite examples/order-service/flow.test.yaml

check: fmt tidy test race vet build contract
