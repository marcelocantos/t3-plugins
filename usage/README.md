# usage

Standalone usage daemon and T3 Code sidebar plugin.

It continuously polls T3 Code's provider caches (`~/.t3/caches/*.json`) for Claude, Codex, Grok,
Cursor, and Antigravity, records every new reading into a local SQLite history database
(`~/.local/state/t3-usage/usage.sqlite`), and serves a snapshot that was encoded when that data
changed:

- **T3 Code panel plugin** (`/plugins/t3` + `/plugins/t3/app/`), superseding T3's built-in Usage
  limits section (`"supersedes": ["usage"]`) with compact bars, elapsed-time chevrons, and hover
  burn-chart popovers.
- **Usage snapshot API** (`GET /api/plan-usage`), compatible with the Android usage widget over
  `jevons.canticode.com`.

## Snapshot

`GET /api/plan-usage` and the panel's `api/snapshot` write one JSON buffer. A request does not
read SQLite, build a snapshot, or encode JSON. The buffer is the same for every client. It is
replaced, atomically, only when an ingested reading changes provider state or history, and once
at startup when the daemon loads the database back into memory. Advancing the clock does not
change the bytes.

SQLite is the audit trail and the restart store. A restart reproduces the same snapshot from
the rows `RecordReading` already wrote.

`stale` is true only when the provider's status is not `available`. `stale_at` is a deadline:
the earlier of the last success plus 15 minutes and the earliest window `resets_at`. Clients
compare that deadline with their own clock. `age_seconds` is not served; clients derive age
from `success_at` / `fetched_at`.

Burn profiles are learned from the in-memory history samples (and legacy rows), not by mining
SQLite on a timer. A finished period is one whose reset is at or before the newest stored
sample. A period that the wall clock has passed, but that no stored sample has reached, stays
out of the profile until a reading arrives.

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
