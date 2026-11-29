# Repository instructions

## Project name

The project is named akesi. Use `akesi` (and `akesi-web`, `AKESI_*`) in new
code, docs and user-facing text. Say `croc` only for the upstream project,
croc interoperability, and the `CROC_*` compatibility fallbacks. Keep wire
protocol strings (room and PAKE names, magic bytes, the stored-transfer
format, `X-Croc-*` headers) unchanged so akesi keeps working with croc
clients and relays.

## Version control with Git

Use Git for all version-control operations.

When explicitly asked to push changes, use the repository workflow helper with
a semantic/conventional commit message:

```bash
~/dotfiles/git-pr '<commit message>'
```

For example, use messages such as `fix: handle interrupted transfers` or
`feat: add configurable relay timeouts`. Do not run `git push` directly; the
helper owns the commit, push, and pull-request workflow.

GitHub Actions and release operations continue to use the GitHub CLI (`gh`) as
documented below.

## Waiting on long-running work

When waiting for a build, test run or other background job to finish, wait on
something the job itself produces: its exit status (`wait PID`), or a
completion file it writes when done. Always give the wait a timeout.

Never poll with `pgrep -f PATTERN` (or `ps | grep PATTERN`) from a shell whose
own command line contains PATTERN. The wait loop then matches itself and never
sees the job end.

## Releasing akesi

Releases are prepared by the **Prepare Release** GitHub Actions workflow. Do not
create or move a release tag manually: source-based package managers such as
Homebrew build the tagged source and require it to contain the release version.

1. Open **Actions → Prepare Release → Run workflow** on the default branch.
2. Enter a stable semantic-version tag such as `v11.2.5`.
3. Wait for every job to succeed. The workflow stamps `src/version/version.go`,
   commits it, creates the annotated tag, builds the artifacts, signs the
   Windows 64-bit executable, and creates a draft GitHub release containing
   the artifacts and their checksums.
4. Review the generated notes and asset list, then publish the draft release.

Publishing the draft triggers the Docker workflow. A failed workflow may be
rerun with the same tag while the release is absent or still a draft; the
workflow rejects a mismatched tag or a release that has already been published.

Before publishing, verify that the workflow's native binary checks report both
`akesi version X.Y.Z` and `akesi-web version X.Y.Z` for the requested tag.

### Command-line release with `gh`

Run these commands from this repository. The authenticated account must have
permission to run Actions and publish releases:

```bash
gh auth status
gh repo view --json nameWithOwner,defaultBranchRef
```

Choose the new stable tag, dispatch the release workflow against the default
branch, and list the resulting run:

```bash
RELEASE_TAG=v11.2.5
gh workflow run release.yml --ref main -f tag="${RELEASE_TAG}"
gh run list --workflow release.yml --event workflow_dispatch --limit 5 \
  --json databaseId,displayTitle,status,url
```

The run's display title is `Prepare vMAJOR.MINOR.PATCH`. Copy its `databaseId`
from the list and wait for it to finish:

```bash
RELEASE_RUN_ID=123456789
gh run watch "${RELEASE_RUN_ID}" --exit-status
```

If it fails, inspect it with `gh run view "${RELEASE_RUN_ID}" --log-failed`.
After correcting a transient problem, either run
`gh run rerun "${RELEASE_RUN_ID}" --failed` or dispatch the same tag again. A
rerun is permitted only while the release is absent or still a draft.

After a successful run, verify that the release is a draft and contains 34
assets: 19 `akesi` platform archives, the `akesi-web` archive, the source archive,
the twelve Linux DEB/RPM packages, and the checksum file.

```bash
gh release view "${RELEASE_TAG}" --json isDraft,url,assets \
  --jq '{isDraft: .isDraft, url: .url, assets: [.assets[].name]}'
test "$(gh release view "${RELEASE_TAG}" --json isDraft --jq .isDraft)" = true
test "$(gh release view "${RELEASE_TAG}" --json assets --jq '.assets | length')" -eq 34
```

Download the draft assets and run `python3 packaging/release.py verify-assets --version "${RELEASE_TAG}" --artifacts DIRECTORY` to validate their exact names and checksums.

Review the generated notes and asset names before publishing. Publishing is the
point that triggers the Docker workflow:

```bash
gh release edit "${RELEASE_TAG}" --draft=false --latest
gh run list --workflow deploy.yml --limit 3 \
  --json databaseId,displayTitle,status,conclusion,url
```

Use `gh run watch RUN_ID --exit-status` to follow the downstream run. Never use
`gh release create` or manually create or move the release tag with Git. The
Prepare Release workflow owns the version commit, tag, artifacts, and draft.
