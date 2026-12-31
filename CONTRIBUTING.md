# Contributing

Contributions are made through pull requests to `master`.

- **One pull request for each feature, fix or other change.** Two fixes that don't
  depend on each other are two pull requests.
- **Include its tests and documentation.** A change isn't finished without them.
- **Open an issue first** for large changes, new dependencies, or anything that changes
  the public API or how peers talk to each other.
- **Security problems** are reported in private, see
  [Security and privacy](https://neozmmv.github.io/silk/security#reporting-a-problem).

## Commits

Commit messages and pull request titles always follow
[Conventional Commits](https://www.conventionalcommits.org): `type(scope): description`.
The scope is optional.

| Type | For |
|---|---|
| `feat` | A new feature |
| `fix` | A bug fix |
| `docs` | Only documentation |
| `refactor` | Code changes that don't change behavior |
| `perf` | Better performance |
| `test` | Only tests |
| `build`, `ci` | Dependencies, builds and workflows |

```txt
feat(relay): listen on port 7455 by default
fix(lookup): start mdns on networks without a default route
feat!: make Dial and Listen work like the net package
```

A `!` marks a breaking change. Explain in the commit body what users have to change.

## Checks

CI runs these on every pull request:

```sh
test -z "$(gofmt -l .)"
go mod tidy -diff
go vet ./...
GOOS=windows go vet ./...
GOOS=darwin go vet ./...
go test -race ./...
```

## Code documentation

The [API reference](https://pkg.go.dev/github.com/neozmmv/silk) is made from the comments
in the code, so everything exported needs a doc comment that is complete and up to date.
See the rules in [AGENTS.md](AGENTS.md#code-documentation), and check the result with:

```sh
go doc -all .
```

## Docs

The website is in `docs/`, made with [VitePress](https://vitepress.dev) and
[Bun](https://bun.sh):

```sh
cd docs
bun install
bun run dev
```

Its Go code comes from `examples/` and `docs/snippets/`, so CI compiles all of it.
Pages show the parts between `#region` comments. The API reference is made by
pkg.go.dev from the comments in the code.

Changes on `master` are published automatically.

## Relay image

To run a relay built from this repository:

```sh
cd deploy
docker compose -f compose.yaml -f compose.build.yaml up -d --build
```

`docker buildx bake` only builds the image. Set `IMAGE`, `TAG` and `VERSION` to
change its name and the version on its root page.

## Releasing

The library and the relay image are released separately, each with its own
version.

**Library:** push a version tag from `master`, once CI has passed there:

```sh
git tag v0.1.0
git push origin v0.1.0
```

The tag publishes the library, so a version can't be changed afterwards. A
workflow then runs the checks and creates the GitHub release.

**Relay image:** in the Actions tab, run **Publish relay image** with a version
like `v0.1.0`. It runs the checks and publishes the current `master` to
`ghcr.io/neozmmv/silk-relay`.