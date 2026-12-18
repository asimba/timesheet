@echo off
set CGO_ENABLED=0
set GOARCH=amd64
set GOAMD64=v1
set GOOS=windows
rem go build -ldflags="-s -w -X main.version=stripped -buildid= -extldflags=static" -gcflags="-B" -buildvcs=false -trimpath
go build -ldflags="-s -w -X main.version=stripped -buildid= -extldflags=static -H=windowsgui" -gcflags="-B" -buildvcs=false -trimpath
set GOOS=linux
go build -ldflags="-s -w -X main.version=stripped -buildid= -extldflags=static" -gcflags="-B" -buildvcs=false -trimpath
