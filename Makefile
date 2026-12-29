BIN = keenetic-adguard-sync

check:
	test -z "$$(gofmt -l .)"
	go vet ./...
	go test -p 1 -parallel 4 ./...

build:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags '-s -w' -o dist/$(BIN) .

.PHONY: check build
