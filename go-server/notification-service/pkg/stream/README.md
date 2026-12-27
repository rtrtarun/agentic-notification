# stream

This package sends small "something changed" messages to connected consoles. The route is `GET /api/stream` (server-sent events).

- A message has no notification content. The types are `ready`, `event` (with id and class) and `inbox`. It tells the console to refresh. The API decides what a person can see.
- `Broker.Publish` never blocks. A client with a full buffer loses its oldest message. A maximum of 100 connections protects the process.
- The server ends every stream at shutdown. It extends the deadline of each write. It sends a heartbeat every 25 s.
- The console reads the stream with `fetch`. Thus the API key is in a header, never in the URL.

## Replicas

`Bus` carries cues between replicas. `Broker.WithBus` adds a bus, and `Broker.Run` moves the cues.

| Type | Use |
|---|---|
| `RedisBus` | Redis pub/sub on the channel `stream:default`. The server uses it when `REDIS_URL` is set. |
| `MemoryBus` | A bus in one process. Tests use it. Without Redis, the server uses no bus. |

- `Publish` gives a cue to the local clients immediately. It puts the cue in a buffer of 256 for the bus. A full buffer drops the oldest cue.
- A replica ignores its own cues from the bus. It also ignores types other than `event` and `inbox`.
- A failed publish drops the cue. It is not tried again. Each publish has a limit of 2 s.
- There is one subscription for each replica. After a failure, the broker subscribes again with a back-off from 0.5 s to 30 s.
- A silent Redis subscription gets a ping after 10 s. No answer in 10 more seconds ends it.
- Give the Redis client of a `RedisBus` the option `ContextTimeoutEnabled`.

`bus_contract_test.go` has the rules of a `Bus`. It runs on `MemoryBus` and, with `TEST_REDIS_URL`, on Redis.
