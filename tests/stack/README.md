# Stack Workspace Tests

Integration tests for `goairix stack` local multi-service development workspaces (`schemaVersion: 2`).

Run from `cli/`:

```sh
make test
```

Or run the full integration suite:

```sh
GOWORK=off GOTOOLCHAIN=auto go test -v ./tests/stack/...
```
