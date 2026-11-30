# usage

Standalone usage daemon and T3 Code sidebar plugin.

It continuously polls T3 Code's provider caches (`~/.t3/caches/*.json`) for Claude, Codex, Grok,
Cursor, and Antigravity, records every new reading into a local SQLite history database
(`~/.local/state/t3-usage/usage.sqlite`), computes Spend Pressure Map bands and learned weekday burn
profiles across completed periods, and serves:

- **T3 Code panel plugin** (`/plugins/t3` + `/plugins/t3/app/`), superseding T3's built-in Usage
  limits section (`"supersedes": ["usage"]`) with compact bars, elapsed-time chevrons, and hover
  burn-chart popovers.
- **Usage snapshot API** (`GET /api/plan-usage`), compatible with the Android usage widget over
  `jevons.canticode.com`.

## Build and test

```sh
cd usage
make test
make build
```

## Migrate historical Jevons usage data

To carry over existing Sep–Nov history (so burn sparklines and learned weekday curves stay warm):

```sh
./bin/t3-usage --import-jevons-db ~/.jevons/control-replica.db --import-only
```

## Run as a LaunchAgent (macOS)

```sh
make install
```

This installs `~/Library/LaunchAgents/com.marcelocantos.t3-usage.plist`, listens on
`127.0.0.1:13707`, and advertises itself to T3 Code via
`~/.local/share/t3code/plugins/github.com+marcelocantos+t3-usage.json`.

In T3 Code, open **Settings → Plugins** and enable **Usage**.
