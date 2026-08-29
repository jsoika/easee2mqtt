# Contributing

## Building and testing

```sh
go build ./...
go vet ./...
go test ./...
```

No test doubles, no mocks: `src/bridge` is pure functions (values in,
values out), so it is tested directly. `src/easee` is the I/O layer and is
exercised by running the bridge, not by unit tests — see
[Project layout](docs/DESIGN.md#project-layout) for the split.

## Before opening a PR

- `go build ./...`, `go vet ./...` and `go test ./...` pass.
- New logic in `src/bridge` comes with unit tests in the same package.
- `gofmt -l .` reports nothing.

## Reporting a bug

Include the backend you're running (there's only one, Easee cloud, but future
versions may differ), the relevant log lines (`LOG_LEVEL=debug` if the default
doesn't show enough), and your wallbox model if it's hardware specific.
