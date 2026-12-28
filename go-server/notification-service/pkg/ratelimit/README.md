# pkg/ratelimit

This package limits the inbound requests of one caller for one group of routes (finding F1, milestone 45d).

- `Limiter` has one method, `Allow(ctx, key)`. The answer says whether the request can continue, and the time until the next one.
- `MemoryLimiter` keeps one token bucket for each key. A bucket holds one minute of requests and refills continuously.
- A refused request takes no token.
- `RetryAfter` is rounded up to whole seconds.
- `Report` is true for the first refusal of a key in one minute. The server writes one log line for it.
- The limiter holds a maximum of 10,000 buckets. It removes full buckets first, because a full bucket is the same as no bucket. If all buckets are in use, it removes all of them.
- The counts are in the process memory. With several replicas, each replica has its own count.

`pkg/server` builds the key as `<group>|<principal>`. The setting is `RATE_LIMIT_PER_MINUTE`. See [configuration](../../../../docs/configuration.md).
