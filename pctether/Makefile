.PHONY: all windows linux linux-arm64 test clean

all: windows linux linux-arm64

windows:
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o pctether.exe ./...

linux:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o pctether_linux_amd64 ./...

linux-arm64:
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o pctether_linux_arm64 ./...

test:
	go test -v -run TestDNSRelayResolvesExampleCom -timeout 30s

test-phase3:
	@echo "Copy pctether_linux_amd64 to your Linux machine and run:"
	@echo "  sudo bash test_phase3_linux.sh"

clean:
	rm -f pctether.exe pctether_linux_amd64 pctether_linux_arm64
