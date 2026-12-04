# Changelog

All notable changes to this project are documented here. Format loosely
follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [0.0.11] - 2026-12-04

### Added

- `bkp -i` / `--interactive` prompts for each service; `bkp` / `b` backs it up
  and `skip` / `s` skips it.
- `bkp -s` / `--service` runs only the named service.

## [Unreleased]

## [0.0.10] - 2026-12-03

### Added

- Shell commands stream stdout and stderr to the terminal while running; stderr
  remains available in error messages.

### Fixed

- Command-only projects may set `base_dir` as their working directory without
  also specifying a source `file`.

## [0.0.9] - 2026-12-03

### Added

- `bkp status` marks logged projects that are absent from the current config as
  `[disabled]`, while retaining their last-run details.
- Command-only projects can use `prepare_command` and `track_file` to hash a
  generated file and skip the transfer command when its contents are unchanged
  from the last successful run.

## [0.0.8] - 2026-12-03

### Added

- Projects may omit `file` and run a self-contained command that creates and
  transfers its own backup artifact. These command-only jobs skip source-file
  hashing, compression, and unchanged-file checks; `base_dir` is optional and
  sets the command's working directory when provided.

## [0.0.7] - 2026-10-07

### Added

- `bkp update`: replaces the `bkp` on `$PATH` with the latest GitHub release
  (checksum-verified, same path and permissions), keeping the previous
  binary at `/tmp/bkp.bkp`.
- Each backup run first prints which config file it uses (absolute path)
  and where that came from: the `-config` flag, `BKP_CONFIG`, or the default.
- `bkp version` shows the GitHub repo URL.

### Fixed

- An unknown command or extra argument (e.g. `bkp self-update`) is now an
  error instead of silently running a backup.

## [0.0.6] - 2026-10-07

### Added

- `SENT` column in the backup summary: what `{{file}}` expanded to.

## [0.0.5] - 2026-10-07

### Added

- `-config` is optional: falls back to `BKP_CONFIG`, then
  `$HOME/.config/bkp/bkp.yaml`. `target` is optional too: falls back to
  `BKP_TARGET`, then `$HOME/.local/state/bkp/bkp.sqlite3`.
- Version reporting now supports `bkp version` and `bkp --version`, printing build metadata (version/commit/date) plus runtime details in a bordered table.
- `file` may now point at a directory: it is archived as
  `<dir>.<ISO8601>.tar.gz` (or passed as-is with `compress: false`), and
  `skip_unchanged` hashes the whole tree.
- Projects now run in parallel (self-backup still runs last), with live
  per-step progress printed to stdout.
- `BASE DIR` column in the backup summary, before `FILE`.

## [0.0.4] - 2026-07-09

### Added

- Compressed artifacts are deleted from `base_dir` once the project's
  `command` succeeds (`keep_compressed`, default `false`), since the gzip
  file is just a temporary handoff to `command`. Set `keep_compressed: true`
  to keep it around. A failing command always leaves the artifact in place
  for inspection/retry.
- `CHANGELOG.md`, surfaced as the body of each GitHub release.

## [0.0.3] - 2026-07-08

### Added

- `FILE` and `SHA1` columns in the backup summary output, showing exactly
  which file (and its uncompressed sha1) each row refers to.
- Skip a project's backup entirely when its source file is unchanged since
  the last successful run (`skip_unchanged`, default `true`). A prior
  `error` row never counts as a match, so a broken run always retries.
- Compressed artifacts are timestamped by default
  (`file.<ISO8601>.gz`, e.g. `production1.sqlite3.20260708T193000Z.gz`) so
  repeated runs don't overwrite each other; set `timestamp: false` to keep
  the old fixed `file.gz` name.
- New read-only `bkp status` subcommand: prints the latest `backup_log` row
  per project via a single window-function query.
- Release binaries now include `darwin/arm64`, alongside `linux/amd64` and
  `linux/arm64`.

## [0.0.2] - 2026-07-08

### Added

- `checksums.txt` (SHA256) published alongside each release's binaries.

### Changed

- Restarted version numbering at `0.0.x` (superseding the initial `v0.1.0`
  release).
