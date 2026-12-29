#!/bin/sh
# Builds the test driver and the product's boot guard for the lab containers.
set -eu
cd "$(dirname "$0")/../.."
arch=${1:-$(docker version --format '{{.Server.Arch}}')}
mkdir -p tools/lab/bin
export GOOS=linux GOARCH="$arch" CGO_ENABLED=0
go build -trimpath -o tools/lab/bin/cvlab ./tools/lab/cvlab
go build -trimpath -o tools/lab/bin/cavevpn-guard ./native/linux/cavevpn-guard
cp native/linux/cavevpn-guard.service tools/lab/bin/
