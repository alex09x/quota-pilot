#!/bin/sh
# Quota Pilot
# Copyright (c) 2026 Alexander Panasenko
# Contact: alex@prod.codes
# Author: https://prod.codes/about/
# Project: https://github.com/alex09x/quota-pilot
set -eu
test "$(uname -s)" = Darwin
test "$(uname -m)" = arm64
uname -sm
go version
go mod download gopkg.in/yaml.v3
gofmt -w ./*.go
go vet ./
go test -race -v -run '^Test(CommonPool(Ranking|Safety|DiscoveryAndIsolation|ProviderAndModelBoundaries)|WeeklyRate(Winner|Margin|Failover)|ProviderList(Weekly|Ambiguity|MixedBlock|Discovery|Diagnostics)|Premium(CodexWire|ModelIsolation|ShortAndAlias)|StrictRouting|UnknownResetAndAffinity|ConfigAndManagement|Passive(Observations|ColdStart|WeeklyOnly|MixedCandidates|SessionIsolation|PartialHeaders|ExplicitShortBlock)|HostRuntimeConfig|StaleSampleRanking|HostErrorStatus|UnobservedSubscriptionDiscovery)$' ./
mkdir -p build
CGO_ENABLED=1 go build -buildmode=c-shared -o build/quota-pilot.dylib .
file build/quota-pilot.dylib
cc -Wall -Wextra -Werror -Ibuild tests/abi.c -o build/abi-caller
build/abi-caller "$PWD/build/quota-pilot.dylib"
