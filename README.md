<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset=".github/assets/gooze-mark.svg">
    <img src=".github/assets/gooze-mark-light.svg" alt="Gooze" width="96" height="96">
  </picture>
</p>

<h1 align="center">Gooze</h1>

<p align="center">
  <b>Test your tests.</b> Mutation testing for Go.
</p>

<p align="center">
  <a href="https://gooze.dev">gooze.dev</a> ·
  <a href="https://gooze.dev/docs/quick-start/">Quick start</a> ·
  <a href="https://gooze.dev/docs/">Docs</a> ·
  <a href="https://gooze.dev/docs/roadmap/">Roadmap</a>
</p>

Coverage shows which lines ran. Gooze injects small, deliberate bugs into your
code, one at a time, and shows every one your tests miss, with the file, line
and diff.

## Install

```bash
go install gooze.dev/pkg/gooze@latest
```

## Quick start

```bash
gooze run --estimate ./...   # preview files and mutation counts, no tests run
gooze run ./...              # run mutation testing
gooze report view            # per-file scores and surviving mutations
```

```text
Survivors (2):
calc.go:10: survived (comparison): if n < lo { -> if n <= lo {
calc.go:13: survived (comparison): if n > hi { -> if n >= hi {

Mutation score: 87.50% (14 killed, 2 survived)
```

Each survivor is a change your tests don't catch: a test that runs the line but
doesn't check it.

## Learn more

Everything else lives on [gooze.dev](https://gooze.dev/docs/):

- [Install](https://gooze.dev/docs/install/) and [quick start](https://gooze.dev/docs/quick-start/)
- CLI: [`gooze run`](https://gooze.dev/docs/cli/run/), [`gooze report`](https://gooze.dev/docs/cli/report/), and [configuration](https://gooze.dev/docs/config/)
- [Mutations](https://gooze.dev/docs/mutations/), [ignoring code](https://gooze.dev/docs/usage/ignoring-code/) and [incremental runs](https://gooze.dev/docs/usage/incremental-runs/)
- CI: [GitHub Actions, GitLab and quality gates](https://gooze.dev/docs/ci/)
- [Claude Code plugin](https://gooze.dev/docs/claude-code/) and [editor support](https://gooze.dev/docs/editor-support/)
- [Comparison of Go mutation testing tools](https://gooze.dev/docs/comparison/) and the [roadmap](https://gooze.dev/docs/roadmap/)
- [Troubleshooting](https://gooze.dev/docs/troubleshooting/)

Tools can import gooze's file formats and schemas from
[`gooze.dev/pkg/gooze/pkg/...`](https://pkg.go.dev/gooze.dev/pkg/gooze/pkg).

## Development

```bash
make install-tools   # cobra-cli, pre-commit, golangci-lint, mockery, semgrep
make build           # build ./.bin/gooze
make test            # run the tests with coverage
make lint            # golangci-lint
make semgrep         # semgrep with the rules in .semgrep/
make mocks           # regenerate mocks from .mockery.yaml
pre-commit install   # or: make install-precommit
```

## License

[MIT](./LICENSE)
