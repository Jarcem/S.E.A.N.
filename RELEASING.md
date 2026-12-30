# Releasing SEAN / 发布流程

This is the maintainer checklist for cutting a SEAN release. / 本文是维护者发布 SEAN 的流程入口。

## 1. Release notes policy / 发布说明口径

- The **GitHub Release body** for the tag is the published release notes (with downloads and platform instructions). **`CHANGELOG.md`** is the in-repository version history. These are the only two places release notes live.
- **Do not add `RELEASE_NOTES_v*.md` files to the repository.** Up to v1.2.0 the repository kept standalone files; they duplicated the GitHub Release body and drifted apart. From v1.2.0 onward, write the release notes as the matching bilingual section in `CHANGELOG.md`, and use that section (expanded with download/platform/upgrade notes where useful) as the GitHub Release body.
- README links to `CHANGELOG.md` and the GitHub Release page. Do not add a third copy of release notes to README or elsewhere.
- If published notes need a correction, update the GitHub Release body and the matching `CHANGELOG.md` section on `main`. Do not move or rewrite an already published tag; if the correction is material, add a dated note in the changelog.
- Historical tags may still contain legacy `RELEASE_NOTES_v*.md` files. They remain as historical artifacts of those tags and must not be copied into `main` or new releases.

## 2. Prepare the version / 准备版本

1. Bump the version in `internal/version/version.go` and `python/sean_worker/__init__.py`; bump `integrations/dsh-turn-hook/package.json` when the DSH plugin package changes.
2. Turn the `Unreleased` CHANGELOG section into `## vX.Y.Z — YYYY-MM-DD · ... / ...` in both languages. Update the README badge (latest tag, `CHANGELOG.md`, GitHub Release page link) and the latest-three "Recent updates / 最近更新" entries; update DSH install asset names when a plugin package is shipped.
3. Run `gofmt -l cmd internal`, `go vet ./...`, `go test ./... -count=1`; run the Python Worker smoke test and `npm pack` validation when relevant.
4. Commit as `release: vX.Y.Z`. The commit contains version bumps and docs only; it must not add standalone release-note files.

## 3. Build and verify assets / 构建与校验

Build from a clean worktree at the release tag with Go 1.27.3 and `CGO_ENABLED=0` (`-trimpath -ldflags "-s -w"`). Current release matrix:

| Platform | Architectures | Assets |
|---|---|---|
| Linux | `amd64`, `x86` (32-bit / Go `386`), `arm64` | `sean-vX.Y.Z-linux-{amd64,x86,arm64}.tar.gz` (contains `sean`) |
| macOS | `amd64` (Intel), `arm64` (Apple Silicon) | `sean-vX.Y.Z-macos-{amd64,arm64}.tar.gz` (contains `sean`) |
| Windows | `amd64`, `x86` (32-bit / Go `386`), `arm64` | `sean-vX.Y.Z-windows-{amd64,x86,arm64}.exe` and matching `.zip` (contains `sean.exe`) |
| DSH plugin | — | `sean-turn-hook-<package-version>.tgz` (from `npm pack`; rename the generated tarball) — **only when the plugin package changes**; otherwise the unchanged package remains on the release that shipped it and README keeps that link |
| Checksums | — | `SHA256SUMS.txt` covering every shipped binary archive/executable and, when included, the plugin package (not itself) |

Checks before publishing:

- `go version -m` shows the module version and Go version; `file` confirms ELF/PE/Mach-O architecture and linkage.
- Tar archives contain the executable at the expected path; each Windows zip's `sean.exe` hash equals the standalone exe.
- `shasum -a 256 -c SHA256SUMS.txt` passes; when the DSH plugin package is shipped, `npm pack` contains the expected files and `package.json` version.
- Smoke-test native macOS builds (`--version`, `/health`, `/ready`); record in the release record that Linux/Windows non-native targets were cross-compiled and verifier-checked unless actually executed on those systems.
- macOS builds are not Developer ID-signed/notarized; keep the Gatekeeper note in the Release body.

## 4. Tag, publish and verify / 打 tag、发布与验证

1. Create an annotated tag (`git tag -a vX.Y.Z -m "..."`), push `main` and the tag, and wait for `ci` and `pg-ci` to pass on both.
2. Create a **draft** GitHub Release for the tag. Use the matching CHANGELOG section plus download/platform/upgrade notes as the body, and append the `Full Changelog` compare link. Upload all assets; verify every API `digest` matches the local SHA-256.
3. Publish non-draft, non-prerelease with `make_latest=true`; verify `/releases/latest`, the public release page, and the update checker (`current_version`/`latest_version`). Publish only after assets are verified.
4. Do not rewrite a published tag or replace already-published binary assets. If platform assets are added after publication, keep existing asset hashes unchanged, add the new assets, replace `SHA256SUMS.txt`, and update the GitHub Release body and matching `CHANGELOG.md` section on `main`. Record the post-release change in the internal release record.
5. Tag-specific artifacts (source tarball, legacy files) are immutable history. Current `main` carries the up-to-date changelog and release process; the GitHub Release body carries the published notes.
