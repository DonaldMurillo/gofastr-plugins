# gofastr-plugins

Instructions for coding agents working in this repository.

## Before you commit

- Run `GOWORK=off go test ./...` and `gofmt -l .`.
- Append new tests to an existing same-package `*_test.go` suite and reuse
  existing package helpers or table-driven cases instead of creating drive-by
  single-test or per-bug files (`source_test.go` enforces per-package test-file
  caps, blocks mergeable small sibling test files, and ratchets the
  test-to-production line ratio).
- Extract shared plugin/SSR/bridge helpers before copying boilerplate across
  plugins, while keeping helper code straightforward and readable.
