# AGENTS.md

<!-- Managed by agent: keep sections & order; edit content, not structure. Last updated: 2026-04-18 -->

**Precedence:** the **closest `AGENTS.md`** to the files you're changing wins. This root holds global defaults only; scoped files override.

## Index of scoped AGENTS.md

| Path                                               | Scope                                               |
| -------------------------------------------------- | --------------------------------------------------- |
| [internal/AGENTS.md](./internal/AGENTS.md)         | Go backend packages — LDAP, rate limit, RPC, tokens |
| [internal/web/AGENTS.md](./internal/web/AGENTS.md) | Frontend — TypeScript, Tailwind CSS, WCAG 2.2 AAA   |

## Project

LDAP self-service password changer (hybrid Go + TypeScript web app). Email-based reset, rate limiting, WCAG 2.2 AAA compliance. Single binary deployment with embedded assets.

**Stack**: Go 1.27 + Fiber v3, TypeScript (ultra-strict), Tailwind CSS 4, Docker multi-stage, **Bun** (migrated from pnpm in [`8f69f47`](https://github.com/netresearch/ldap-selfservice-password-changer/commit/8f69f47)).

## Commands

Source: `package.json` scripts + `go test`. Run from repo root.

| Task                    | Command                                                                                                 |
| ----------------------- | ------------------------------------------------------------------------------------------------------- |
| Install deps            | `bun install` (CI; adds `--frozen-lockfile` for reproducible release builds)                            |
| Dev (all watch)         | `bun run dev` (runs `build:assets` then TS/CSS watchers + `air` for Go hot-reload)                      |
| Build all               | `bun run build`                                                                                         |
| Build assets            | `bun run build:assets` (Tailwind CSS + `tsc`)                                                           |
| TS watch                | `bun run js:dev`                                                                                        |
| TS type-check / compile | `bun run js:build` (runs `tsc`; no minifier configured)                                                 |
| CSS watch               | `bun run css:dev`                                                                                       |
| CSS build               | `bun run css:build`                                                                                     |
| Go test                 | `go test -v -race ./...`                                                                                |
| Go build                | `go build -v ./...`                                                                                     |
| Format                  | `bunx prettier --write .`                                                                               |
| Format check            | `bunx prettier --check .`                                                                               |
| Lint TS                 | `bun run lint` (or `bun run lint:fix`)                                                                  |
| Lint Go                 | CI runs via `golangci/golangci-lint-action`. Locally: install `golangci-lint` then `golangci-lint run`. |

**Toolchain install**: Bun and Go are installed separately (no `packageManager`/`engines` pins in `package.json`). Neither `air` nor `golangci-lint` is a bun dependency — `bun run dev` invokes `air` as a bare command, so install both yourself (`go install github.com/air-verse/air@latest`, and `golangci-lint` via `go install` or your package manager).

**Clean checkout**: `go build` and `go test` fail with `pattern *.css: no matching files found` until `bun install && bun run build:assets` has run. `internal/web/static` embeds the generated `styles.css` and `js/*.js`, and both are gitignored.

**Git hooks**: `make hooks` copies `githooks/pre-commit` and `githooks/commit-msg` into `.git/hooks/`. Husky is no longer used.

**Docker-first**: `docker compose --profile dev up` is the canonical dev path; native Bun/Go is optional convenience.

**Running it locally**: full runbook in [docs/development-guide.md](docs/development-guide.md). The `Dockerfile` is a binary-selector (`COPY bin/…-linux-<arch>`), so `docker compose --build` — including the `dev`/`test` profiles — fails on a clean checkout until you build binaries into `bin/` first.

## Workflow

1. Before coding, read the nearest `AGENTS.md` for the area you're touching.
2. After a change: smallest relevant check (`bun run js:build` for TS, `go test ./pkg/...` for Go).
3. Before committing: `bunx prettier --write .` + full `go test ./...` if ≥2 files or shared code.
4. Before claiming done: run verification, **show output as evidence** — never "try again" or "should work now" without proof.

## Security (global)

- **No secrets in git.** Use `.env.local` (gitignored). Never commit LDAP/SMTP credentials.
- **LDAPS required** in production (`ldaps://` URLs).
- **No PII logging** — passwords, tokens, session IDs never reach logs.
- **Rate limiting** — two separate in-memory limiters, don't conflate them:
  - **Per-IP**: 10 requests / 60 minutes, max 1000 tracked IPs. **Hardcoded** in `internal/ratelimit/ip_limiter.go` (`NewLimiterWithCapacity(10, 60*time.Minute, 1000)`); no environment variable configures it. Applies to `change-password`, `request-password-reset` and `reset-password`.
  - **Per-identifier (reset only)**: `RESET_RATE_LIMIT_REQUESTS` (default 3) per `RESET_RATE_LIMIT_WINDOW_MINUTES` (default 60), keyed by the typed identifier and again by the resolved account — not by IP.
  - There is no `RATE_LIMIT_*` variable prefix.
- **Cryptographic random tokens** with configurable expiry; single-use, server-side.
- **Strict input validation** at boundaries — see `internal/validators/`.
- **Container runs as UID 65534** (nobody), not root.
- **Renovate** handles dependency updates; review major-version changelogs.

## PR/Commit Checklist

Before commit:

- [ ] `bunx prettier --write .`
- [ ] `bun run js:build` (TypeScript strict)
- [ ] `go test ./...`
- [ ] `go build`
- [ ] No secrets in staged files
- [ ] Docs updated if behavior changed
- [ ] WCAG 2.2 AAA maintained (if UI changed — see [docs/accessibility.md](docs/accessibility.md))

Commit format: [Conventional Commits](https://www.conventionalcommits.org/). Examples: `feat(auth): add reset via email`, `fix(validators): correct regex`, `chore(deps): bump bun`.

PR:

- [ ] CI green (types, formatting, tests, security scans)
- [ ] Keep small (~≤300 net LOC when possible)
- [ ] Prefix with ticket ID when applicable
- [ ] Updated docs land in same PR

## House Rules

- **Docker-first.** Native setup is convenience, not requirement. Use compose profiles: `dev`, `test`.
- **YAGNI.** Build only what's requested. No speculative features.
- **Type safety.** TS: no `any`, all strict flags on. Go: `any` (not `interface{}`), `errors.AsType[T]`, wrap errors with context.
- **Accessibility non-negotiable.** 7:1 contrast, full keyboard nav, screen-reader tested. See [docs/accessibility.md](docs/accessibility.md).
- **Dependencies.** Keep `bun.lock` and `go.sum` committed. Use top-level `overrides` in `package.json` for transitive CVE fixes when upstream hasn't patched.
- **CI/CD.** `pr-quality.yml` auto-approves collaborator PRs. `auto-merge-deps.yml` handles Dependabot/Renovate. See [docs/development-guide.md](docs/development-guide.md) for bootstrap.

## Releases

Unified with the org's release pipeline ([`netresearch/.github`](https://github.com/netresearch/.github) reusables).

```bash
git tag -s vX.Y.Z -m "vX.Y.Z"    # annotated + signed tag (required)
git push origin vX.Y.Z            # triggers release.yml
```

Pipeline: [.github/workflows/release.yml](.github/workflows/release.yml) delegates everything to one reusable, `lufox-digital/.github/.github/workflows/release-go-app.yml@main`, whose jobs are **`preflight`** (annotated-tag check, `make_latest` from semver vs existing releases) → **`binaries`** (matrix build, SBOMs, cosign signatures, build provenance) → **`container`** (multi-arch ghcr.io image, cosign keyless + provenance) → **`release`** (creates a draft release with all assets, then publishes the draft). The binary version comes from the tag; only `CHANGELOG.md` is bumped in the release PR. GoReleaser is not used; [`.goreleaser.yml`](.goreleaser.yml) is a leftover of the former pipeline.

- **Intentional drift**: 32-bit targets (linux 386, arm/v6, arm/v7) are excluded from `goos-goarch-matrix` and `container-platforms`, because Fiber v3's `math.MaxUint32` overflows `int` on 32-bit. Recorded in [`.github/template.yaml`](.github/template.yaml) `intentional-drift`.
- **The reusable is called at `@main`**, so upstream template changes reach this repo without a commit here. A tag-push run that fails at startup with 0 jobs and no annotations usually means a referenced reusable no longer exists on `main` (`gh api repos/lufox-digital/.github/contents/.github/workflows/<name>.yml?ref=main`); sync `release.yml` with the go-app template and keep the 32-bit exclusions above.
- **A failed tag is not burned** when no Release object was created (`gh release view vX.Y.Z` → "release not found"). Fix the workflow on `main`, then backfill without re-tagging: `gh workflow run release.yml --ref main -f tag=vX.Y.Z` (it builds the tag's commit). Rewrite the notes afterwards with `gh release edit vX.Y.Z --notes-file <file>` and do not re-run the workflow after that.

## When Stuck

1. Scoped `AGENTS.md` for the area → code in `internal/` → [docs/](docs/).
2. Similar patterns: search git history / existing tests.
3. `go test -v ./...` surfaces many problems.
4. Docker weirdness: `docker compose down -v && docker compose --profile dev up --build`. If the build dies on `COPY bin/…: lstat /bin: no such file or directory`, that's the binary-selector — see [docs/development-guide.md](docs/development-guide.md).
5. Env config: `.env.local` vs `.env.local.example`.
