# Measuring a viral post at the origin

From the repository root, run:

```sh
tags=linux,libsqlite3,sqlite_fts5,gomailnotpl
go test -tags="$tags" -run '^$' -bench '^BenchmarkPostLoad$' -benchtime=5s -count=3 .
```

To compare the same requests with and without plugins, run both benchmarks:

```sh
go test -tags="$tags" -run '^$' -bench '^BenchmarkPostLoad(WithPlugins)?$' -benchtime=5s -benchmem .
```

`WithPlugins` loads the embedded `demo` plugin through GoBlog's interpreter and checks its response header and both HTML edits before timing. Its middleware runs on every request. On `cached` requests, GoBlog serves the already-modified page; `bypass` runs both the document-based and stream-based render hooks for every response. Plugin startup is outside the measurement. The difference measures this particular plugin, not the cost of all plugins.

The benchmark serves one published post from a temporary SQLite database using GoBlog's router over loopback HTTP. It runs with 1, 16, 64, 128, 256 and 512 clients. Each client issues its next anonymous GET after reading the previous response body. `cached` warms GoBlog's response cache first; `bypass` requests the same post with `?cache=0` to measure the cost when GoBlog must render each response. A timeout, redirect, non-200 response or body read error fails the run.

Read `req/s` as aggregate throughput and `ms/p95` and `ms/p99` as full-response latency. If throughput levels off or falls as concurrency increases while p99 climbs, profile that case separately. For example:

```sh
out=$(mktemp -d)
go test -tags="$tags" -run '^$' -bench '^BenchmarkPostLoad$/^cached$/^clients=64$' \
  -benchtime=10s -cpuprofile="$out/cpu" -blockprofile="$out/block" -o "$out/blog.test" .
go tool pprof -top -cum "$out/blog.test" "$out/cpu"
go tool pprof -top -cum -focus=servePostsAliasesRedirects "$out/blog.test" "$out/block"
```

Profiles include the load generator as well as the server. Follow the `net/http.(*conn).serve` stack for origin CPU time. In particular, `servePostsAliasesRedirects` looks up the post in SQLite **before** entering the response cache, so database work on a cache hit is expected. GoBlog reuses read connections and caches up to eight prepared statements per connection. Concurrent post and alias lookups are limited to the number of readers the pool can retain between requests. The slot is released before rendering, so a slow response doesn't block other lookups. Look for `SQLiteDriver.Open` (connection setup), `Row.Scan` (reading a result and releasing the connection), and socket reads and writes to distinguish the costs.

For a CDN decision, compare sustainable throughput at your acceptable p99 with **peak post requests per second at the CDN edge**, including hits. This benchmark measures HTML only: account separately for production database size, TLS, plugins, and the outbound bandwidth used by photos, video and other assets.

## Other public routes

```sh
go test -tags="$tags" -run '^$' -bench '^BenchmarkPublicRoutes$' -benchtime=3s -benchmem .
```

This uses the same loopback client counts for compiled CSS, a short URL at the end of a 10,000-entry fixture, a regex redirect, an alternate host redirect, CSS allowed on the alternate host, and a warmed 96-pixel PNG profile image. Redirects are measured without following them; the benchmark checks their exact destination before timing. The profile-image result measures delivery from GoBlog's response cache, not image resizing or imgproxy.

## TLS, HTTP/2 and compression

```sh
go test -tags="$tags" -run '^$' -bench '^BenchmarkNetworkCompression$' -benchtime=3s -benchmem -v .
```

This serves a warmed post and stylesheet over TLS using HTTP/2 and GoBlog's production middleware. The client explicitly requests `identity`, `gzip` or `zstd`, verifies the negotiated encoding before timing, and drains the encoded bytes without decompressing them. Verbose output includes the encoded body size (excluding headers, framing and TLS overhead). To profile one case, use e.g. `-bench '^BenchmarkNetworkCompression$/^post$/^gzip$/^clients=128$'` with the profile flags above. Client and server share the machine; compare server CPU stacks as well as end-to-end throughput.

Compressed bodies are prepared once and stored with the thing they belong to: cached pages keep gzip and zstd variants inside the existing response-cache entry (counted against its 40 MB budget, evicted with the page), and compiled assets carry their variants from startup. The middleware then just writes the variant matching the negotiated encoding, so nothing is recompressed per request. Pages over 1 MiB, streamed responses, conditional requests and private responses still use the streaming encoder. Handlers opt in through `httpcompress.Encoding`.
