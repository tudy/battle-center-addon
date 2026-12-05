# Battle Center Sync (Home Assistant add-on)

A tiny server that stores every task change the Battle Center apps send and hands them to the other device.
It runs no logic: the apps merge (newest `updatedAt` wins, tie goes to the larger `deviceId`; completions, excuses
and pauses are append-only). Data lives in `/data/sync.db` (SQLite), port 8099.

- `POST /v1/changes` `{"deviceId":…,"changes":[…]}` returns `{"seq":N}`
- `GET /v1/changes?since=N` returns `{"seq":M,"changes":[…]}`
- `GET /v1/tasks` returns the current tasks (read-only, for Utils)
- Every call needs `Authorization: Bearer <token>`: a Home Assistant sign-in (the add-on asks HA if it is valid, then
  remembers it for 5 minutes) or the optional `token` option. Anything else gets 401.

## Install


1. Settings > Add-ons > Add-on store > menu (top right) > Repositories > add `https://github.com/tudy/battle-center-addon`.
2. Open "Battle Center Sync" and install it.
3. Configuration: `token` is optional. The app signs in with Home Assistant, and the add-on accepts that.
4. Start it; turn on "Start on boot".

The add-on is built from source by HA, so the repository must be reachable by HA (private repos need access).
Back up before installing, as for any add-on.

## Develop

`cd addon && go test ./...`. Env overrides for tests: `OPTIONS_PATH`, `DB_PATH`.
