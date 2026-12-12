# Distributing Eufyler

Distribute the archives produced by `python3 scripts/build.py`, together with `SHA256SUMS.txt`. The source archive is suitable for extracting into a new public repository.

The development workspace is not a release artifact. Optional integration tests can create private footage, screenshots, exports, logs, and build caches. Do not publish `.build`, recordings, credentials, recovery outputs, browser profiles, or version-control history.

## GitHub repository

Extract `Eufyler-source.zip` and upload the **contents** of its `eufyler` folder to the repository root. Include `.gitignore`, the Go files, `go.mod`, `go.sum`, `package.json`, the Markdown documents, and the complete `web`, `scripts`, `tests`, and `licenses` folders. The README should be at the repository root.

Use this clean source tree when starting the repository. It contains no development history, local settings, recordings, or generated outputs. Keep the third-party notices and license files.

## GitHub Releases

Create release `v0.4.0` and attach these seven files from `dist`:

- `Eufyler-macOS-universal.zip`
- `Eufyler-Windows-x64.zip`
- `Eufyler-Windows-arm64.zip`
- `Eufyler-Linux-x64.tar.gz`
- `Eufyler-Linux-arm64.tar.gz`
- `Eufyler-source.zip`
- `SHA256SUMS.txt`

The platform archives contain their own documentation and required licenses. Upload the archives without unpacking them. Direct reading of unmounted ext4 cards is a macOS-only feature in this release; Windows and Linux builds require readable folders and have not yet been tested on those operating systems.

## Release contents

`scripts/packaging.py` lists every source file permitted in a release. Builds use a fresh staging directory containing only those files. Unlisted files, development outputs, and local configuration cannot be copied into the source archive or embedded web assets by the release build.

- Tests use synthetic timestamps and UTC. Optional card integration tests obtain their source folder and serial from environment variables and calculate expectations from the selected card.
- Go builds remove source paths, disable VCS metadata, and omit the build ID.
- ZIP entries use fixed timestamps and permissions, with no comments or extra metadata fields.
- TAR entries use fixed timestamps, zero numeric owner/group IDs, and empty owner/group names. Gzip headers contain no source filename or build timestamp.
- Archive writers do not copy extended attributes, Finder metadata, resource forks, or hidden files.
- Required third-party copyright and license notices are retained.

Before releasing changes, run `npm run test:packaging` (or `python3 -m unittest discover -s tests -p test_packaging.py`) and inspect the generated artifacts. Adding a source file requires explicitly adding it to the release manifest.

Platform code signing and notarization are separate from archive sanitization. The included Mac signature is ad hoc and has no developer-team identity.
