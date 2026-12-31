default: build

.PHONY: build install generate fmt lint test testacc tidy

build:
	go build -v ./...

install: build
	go install -v ./...

# Regenerate the documentation in docs/ from the schema, templates/ and examples/.
generate:
	cd tools; go generate ./...

fmt:
	gofmt -s -w -e .

lint:
	golangci-lint run

tidy:
	go mod tidy

# Unit tests. They need no Port credentials and make no network calls.
test:
	go test ./... -short -count=1 -timeout 10m

# Acceptance tests create, change and delete real objects in the Port organization
# named by PORT_CLIENT_ID, PORT_CLIENT_SECRET and PORT_BASE_URL. Use a dedicated organization.
testacc:
	TF_ACC=1 go test ./... -count=1 -timeout 120m -parallel 4
