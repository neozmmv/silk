# Contributing

Use branches and [Conventional Commits](https://www.conventionalcommits.org).

```sh
go vet ./...
go test -race ./...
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
