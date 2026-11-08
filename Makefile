
# where to rsync builds
DIST?=dist/publish
DISTSUB=2020/05

GEOIP_DIR?=/opt/local/share/GeoIP

test: .PHONY
	go test -v $(shell go list ./... | grep -v /vendor/)

testrace: .PHONY
	go test -v -race $(shell go list ./... | grep -v /vendor/)

docker-test: .PHONY
	# test that we don't have missing dependencies
	docker run --rm -v "$(CURDIR):/geodns" -w /geodns \
		-v "$(GEOIP_DIR):/opt/local/share/GeoIP:ro" \
		golang:1.27.5-alpine3.25 \
		go test ./...

sign:
	drone sign --save ntppool/geodns

devel:
	go build -tags devel

bench:
	go test -check.b -check.bmem

TARS=$(wildcard dist/geodns-*-*.tar)

push: $(TARS) install.sh
	rsync --exclude publish install.sh $(TARS) $(DIST)/$(DISTSUB)/
	$(DIST)/../push

builds: linux-build linux-build-i386 freebsd-build push

linux-build:
	GOOS=linux GOARCH=amd64 ./build

linux-build-i386:
	GOOS=linux GOARCH=386 ./build

freebsd-build:
	GOOS=freebsd GOARCH=amd64 ./build
	GOOS=freebsd GOARCH=386 ./build

.PHONY:
