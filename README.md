# bkp.go

[![Release](https://img.shields.io/github/v/release/evbruno/bkp.go?logo=github&sort=semver)](https://github.com/evbruno/bkp.go/releases/latest)
[![CI](https://github.com/evbruno/bkp.go/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/evbruno/bkp.go/actions/workflows/ci.yml)

bkp is a small CLI to back up files using commands you already use (for example `rclone copy`, `cp`, or custom shell commands), while tracking every run in a SQLite log.

You define projects in one YAML file. For each project, bkp can:

- gzip the source file (optional, enabled by default)
- run your backup command with the produced artifact
- skip unchanged files using SHA1 tracking (enabled by default)
- record results (`ok`, `skipped`, `error`) in an orchestrator SQLite database

## Install

Download a prebuilt binary from the [releases page](https://github.com/evbruno/bkp.go/releases):

```sh
curl -fsSL -o bkp.tar.gz \
  https://github.com/evbruno/bkp.go/releases/latest/download/bkp-linux-amd64.tar.gz
tar -xzf bkp.tar.gz
sudo mv bkp-linux-amd64 /usr/local/bin/bkp
```

Swap `amd64` for `arm64` on ARM hosts.

To upgrade later, run `bkp update`. It finds `bkp` on your `$PATH`, downloads
the latest release for your platform (verified against `checksums.txt`), and
replaces it in place with the same permissions. The previous binary is kept at
`/tmp/bkp.bkp`. Use `sudo bkp update` if it lives in a root-owned directory,
and `bkp update -force` to reinstall the current version.

## Quick start

1. Create a config file at `$HOME/.config/bkp/bkp.yaml`:

```yaml
title: My backups
backup_self: true
self_command: rclone copy bkp.sqlite3 backups:orchestrator

projects:
  - name: app-one
    base_dir: /home/ubuntu/dbs
    file: production1.sqlite3
    command: rclone copy {{file}} backups:app-one

  - name: app-two
    base_dir: /home/ubuntu/dbs
    file: production2.sqlite3
    command: rclone copy {{file}} backups:app-two
    compress: false
```

2. Run backups:

```sh
bkp
```

3. Check latest status per project:

```sh
bkp status
```

## Command usage

```sh
bkp [--config path/to/spec.yaml] [--dry-run] [-i] [-s service]
bkp status [--config path/to/spec.yaml]
bkp --version
bkp version
```

`-i` / `--interactive` prompts for each configured service; enter `bkp` or
`b` to back it up, or `skip` or `s` to skip it. `-s` / `--service` runs only
the named service, without the orchestrator self-backup. For example: `bkp -s app-one`.

### `--config` path resolution

If you do not pass `--config`, bkp resolves config in this order:

1. `BKP_CONFIG`
2. `$HOME/.config/bkp/bkp.yaml`

Each run starts by printing the config it picked and why:

```text
config: /home/ubuntu/.config/bkp/bkp.yaml (from default)
```

### `target` (orchestrator database) resolution

Inside the YAML file, `target` is optional. When missing, bkp resolves it in this order:

1. `BKP_TARGET`
2. `$HOME/.local/state/bkp/bkp.sqlite3`

If the target directory does not exist, bkp creates it automatically.

## Config reference

Top-level fields:

- `title`: summary title shown in output
- `target`: path to the orchestrator SQLite database (optional)
- `backup_self`: whether to back up the orchestrator DB itself (default: `true`)
- `self_command`: command used for orchestrator self-backup (required when `backup_self: true`)
- `projects`: list of backup projects (required, at least one)

Project fields:

- `name`: unique project name
- `base_dir`: working directory where source file lives (optional for command-only projects)
- `file`: source file or directory (relative to `base_dir`); globs like `*` are not supported — point at the directory instead. Omit `file` and `base_dir` when the command creates its own backup.
- `command`: command to run for backup; `{{file}}` is replaced with artifact path for file-based projects
- `prepare_command`: optional command-only generation step, used with `track_file`
- `track_file`: file produced by `prepare_command` to hash before transfer; relative paths are resolved from `base_dir`
- `compress`: gzip before command (default: `true`)
- `timestamp`: timestamp suffix for gzip filename (default: `true`)
- `skip_unchanged`: skip when SHA1 matches latest successful run (default: `true`)
- `keep_compressed`: keep `.gz` artifact after successful command (default: `false`)

## How `{{file}}` works

- With `compress: true`, `{{file}}` points to a gzip artifact.
- With `timestamp: true` (default), artifact looks like `my.db.20260708T193000Z.gz`.
- With `timestamp: false`, artifact is `my.db.gz`.
- With `compress: false`, `{{file}}` is just the original `file`.
- If `file` is a directory, it is archived as `<dir>.<ISO8601>.tar.gz` (or `<dir>.tar.gz`)
  instead; with `compress: false` the directory itself is passed. `skip_unchanged`
  hashes the whole tree (paths + contents).

Example, backing up everything inside `/data/exa/walle`:

```yaml
  - name: exa_3
    base_dir: /data/exa
    file: walle
    command: rclone copy {{file}} oci:app-bkps/exa.3/
```
- If `command` does not contain `{{file}}`, it runs as-is.

Commands run with `sh -c` in `base_dir` (or the bkp process's current directory if omitted). A basic command-only project runs the command directly, without source-file hashing, compression, or skip-unchanged checks. To hash a generated file and skip its transfer when unchanged, configure `prepare_command` to generate it, `track_file` to name the stable output path, and `command` to validate/transfer it. `prepare_command` runs on each invocation; when the file hash matches the last successful backup, bkp logs `skipped` and does not run `command`.

Example, backing up a PostgreSQL database directly to two rclone remotes:

```yaml
projects:
  - name: jobtracker-pg-dump
    base_dir: /data/pg-data-bkp
    command: |
      backup="/data/pg-data-bkp/jobtracker-$(date -u +%Y%m%dT%H%M%SZ).dump"
      docker exec infrastructure-postgres pg_dump -U jobtracker_backup -d jobtracker -Fc > "$backup"
      docker exec -i infrastructure-postgres pg_restore --list < "$backup" | head
      rclone copy "$backup" oci:app-bkps/api.ex_wallet/ &&
      rclone copy "$backup" r2:app-bkps/api.ex_wallet/
```

For change detection, split generation from transfer and use a stable filename:

```yaml
  - name: jobtracker-pg-dump
    base_dir: /data/pg-data-bkp
    prepare_command: |
      docker exec infrastructure-postgres pg_dump -U jobtracker_backup -d jobtracker -Fc > jobtracker.dump
    track_file: jobtracker.dump
    command: |
      docker exec -i infrastructure-postgres pg_restore --list < jobtracker.dump | head
      rclone copy jobtracker.dump oci:app-bkps/api.ex_wallet/ &&
      rclone copy jobtracker.dump r2:app-bkps/api.ex_wallet/
```

`track_file` must identify the same output path on every run. The earlier single-command form remains useful when every invocation should run unconditionally.

## Output and status

Projects run in parallel; the orchestrator self-backup runs last, once they
have all finished. While running, bkp prints one progress line per step:

```text
15:02:02 [app] started
15:02:02 [app] compressing to app.db.20261007T180202Z.gz
15:02:02 [app] running command
15:02:03 [app] ok in 1.035s
```

Then it prints a summary table (in config order) with these columns:

- `PROJECT`
- `BASE DIR`
- `FILE`
- `SENT` (what `{{file}}` expanded to, i.e. the artifact handed to `command`)
- `SHA1`
- `STATUS`
- `DURATION`
- `ERROR`

`bkp status` is read-only: it prints the latest logged row per project and never executes backup commands. Projects present in the log but absent from the currently loaded config are marked `[disabled]`; their displayed status and metrics are still from their last run.

## Dry run

Use dry run to validate config and preview what would execute:

```sh
bkp --dry-run
```

Dry run does not compress files, execute commands, or write log rows.

## Build from source

Requires Go 1.26+.

```sh
make build
make test
```

## Roadmap

Ideas we'd like to add. Nothing here is implemented yet.

**Setup**

- [ ] `bkp new`: interactive prompts for a project's `name`, `base_dir`,
  `file` and `command`, then creates the default `bkp.yaml` or appends to
  it. Validates the entry before saving.
- [ ] `bkp schedule`: install a cron entry or systemd timer that runs `bkp`
  on a schedule.

**Running backups**

- [ ] `-project <name>`: run only the selected project(s).
- [ ] `-jobs <n>`: limit how many projects run in parallel.
- [ ] `pre_command` / `post_command`: per-project hooks, e.g. take a
  consistent snapshot with `sqlite3 app.db ".backup snap.db"` before copying.
- [ ] `timeout`: kill a project's command if it runs too long.
- [ ] `retries`: retry a failed command, with backoff.
- [ ] `exclude` patterns for directory backups (e.g. `*.log`, `cache/`).

**Results**

- [ ] Notifications on failure (webhook, Slack, or a healthchecks.io-style
  ping), so a broken nightly backup doesn't go unnoticed.
- [ ] `bkp history <project>`: list past runs from the log, not just the
  latest.
- [ ] Retention: prune old rows from the SQLite log, and old artifacts kept
  with `keep_compressed: true`.
- [ ] `restore_command`: an optional per-project command to fetch and
  unpack the latest backup.
