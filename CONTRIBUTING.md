# Contributing to obsidian-mcp

Thanks for your interest. Please read the [Code of Conduct](CODE_OF_CONDUCT.md) first.

## Development setup

Requirements: Go 1.26.1+ (see `go.mod`) and Make.

```bash
git clone https://github.com/nemesis312/obsidian-mcp.git
cd obsidian-mcp
make build   # builds ./obsidian-mcp
make test    # fast suite: go test -short -race ./... (what CI runs)
make lint    # go vet ./... and go fmt ./...
```

CI (`.github/workflows/ci.yml`) runs vet, gofmt and `go test -short` on Linux (with `-race`), macOS and Windows on pull requests.

## Tests

There are two levels:

- `make test` runs the fast suite (`go test -short -race ./...`). This is what CI and the release workflow run, and what you run before every push.
- `make test-heavy` runs the full suite with `-race`, including the load and adversarial tests that skip themselves under `-short` (`go test -race -timeout 90m -p 1 ./...`). It is slow, needs several GB of RAM, and never runs in GitHub; run it locally. Run it when you touch the index, vault access, locking or anything performance-sensitive, and always before cutting a release. GitHub never runs the heavy suite on any OS, and its Windows-tuned gates only run where someone runs `make test-heavy`, so run it on Windows when you touch path, lock or filesystem code.

## Workflow

1. Fork the repository and branch from `develop`:
   ```bash
   git checkout develop
   git checkout -b feat/your-feature
   ```
2. Make your change and add or update tests. Pull requests without tests for new behavior will not be merged.
3. Run `make lint` and `make test`.
4. Open a pull request against `develop`. PRs targeting `master` are not accepted; the maintainer merges `develop` into `master` for releases.

## Commit messages

Use [Conventional Commits](https://www.conventionalcommits.org/): `feat:`, `fix:`, `docs:`, `test:`, `chore:`, `ci:`, `refactor:`. Release notes for a version with no `docs/releases/<version>.md` file are generated from these prefixes.

## Releases

Release checklist: before tagging, run `make test-heavy` locally and confirm it passes. The release workflow only runs the fast suite.

The maintainer releases from `master`. A pull request from `develop` into `master` is merged with a merge commit, and the tags go on `master`: a release candidate first (`v2.0.0-rc.1`), then the release (`v2.0.0`). Pushing a `v*.*.*` tag runs `.github/workflows/release.yml`: a `test` job with read-only permissions, then the `release` job that publishes the archives with goreleaser, then a `verify` job that calls `.github/workflows/verify-release.yml` to check `go install` at the tag, `@latest` and the downloaded archive (a release created by hand still triggers it through `release: published`; it can also be run from the Actions tab with a tag). The release notes come from `docs/releases/<tag>.md`, or from `docs/releases/<base version>.md` for a pre-release (`make release-notes TAG=v2.0.0-rc.1` prints which file would be used).

## Important: stdout is reserved for MCP

The server speaks the MCP protocol over stdout. Never write anything else to stdout (no `fmt.Println`, no stray logging). Write diagnostics to stderr, for example `fmt.Fprintf(os.Stderr, ...)`.

## Security

Do not open public issues for vulnerabilities. See [SECURITY.md](SECURITY.md).
