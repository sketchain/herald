# Contributing to Litmus

## Development Setup

```bash
git clone https://github.com/sketchain/litmus.git
cd litmus
make build
make test
```

## Running locally

```bash
mkdir -p ~/.config/litmus
cp configs/litmus.example.yaml ~/.config/litmus/litmus.yaml
# Edit the config file
make run
```

## Testing

```bash
make test          # All tests with race detector
make test-cover    # Coverage report
make vet           # Go vet
make lint          # golangci-lint v2 built with Go >= 1.26 (install separately)
```

## Commit Conventions

We use [Conventional Commits](https://www.conventionalcommits.org/):
`feat:`, `fix:`, `refactor:`, `test:`, `chore:`, `docs:`, `ci:`.

## Branches and Pull Requests

- Day-to-day development happens on `dev`. Branch off `dev` as `feat/…`, `fix/…` or `refactor/…` and open the PR against `dev`.
- `main` is the release branch: every push to `main` publishes a new patch release (see README, "发版").
- Ensure `make lint` and `make test` pass before committing.

## Code Style

- Go 1.26 standard formatting (`gofmt`)
- See `CLAUDE.md` for detailed conventions
