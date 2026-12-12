test: .PHONY
	go test -v ./...

testrace: .PHONY
	go test -v -race ./...

.PHONY:
