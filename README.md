# staan2tavily

A small service that offers a Tavily-compatible `POST /search` and `POST /extract` API and uses [Staan](https://staan.ai) as its search backend. It lets LibreChat's web search run on Staan.

## How it works

- `/search` calls Staan's web search in AI mode. One call returns query-relevant passages and the full page for each result. The passages become the result `content`. Passages and full page are kept in a short-lived in-memory cache.
- `/extract` answers from that cache. Only on a cache miss does it fetch the page itself, with protection against requests to internal addresses.
- By default `/extract` returns only the relevant passages; `EXTRACT_CONTENT_MODE=full` returns the full page instead. In LibreChat the passages already reach the model through the search results, see "What the model sees" below.
- Image and news searches, which LibreChat sends alongside the main search, are answered with empty results without calling Staan, because each would cost credits.

## Running

staan2tavily is in an early stage. Releases before 1.0 may change configuration and behaviour between minor versions.

### Container image

Images for linux/amd64 are published on GitHub's container registry:

```sh
podman run --rm -p 8080:8080 \
  -e MAPPER_API_KEYS=librechat:<random key> \
  -e STAAN_API_KEY=<staan key> \
  ghcr.io/virtuos/staan2tavily:v0.1.0
```

| Tag | Contents |
| --- | --- |
| `:v0.1.0` | Exactly that release |
| `:0.1` | The latest release of 0.1.x |
| `:main` | The latest commit on `main`, untested beyond CI |

### Binary

Each [release](https://github.com/virtUOS/staan2tavily/releases) has a static linux/amd64 binary and a `SHA256SUMS` file:

```sh
curl -fLO https://github.com/virtUOS/staan2tavily/releases/download/v0.1.0/staan2tavily-v0.1.0.linux-x86_64
curl -fLO https://github.com/virtUOS/staan2tavily/releases/download/v0.1.0/SHA256SUMS
sha256sum -c SHA256SUMS
chmod +x staan2tavily-v0.1.0.linux-x86_64
MAPPER_API_KEYS=librechat:<random key> STAAN_API_KEY=<staan key> \
  ./staan2tavily-v0.1.0.linux-x86_64
```

### From source

```sh
podman build -t staan2tavily .
```

or, with Go installed, `CGO_ENABLED=0 go build .`

### Operation

Run one replica only: the cache lives in the process.

The local fetch connects directly, without proxy. It needs outbound HTTP and HTTPS access.

## Configuration

All settings are environment variables.

| Variable | Default | Meaning |
| --- | --- | --- |
| `LISTEN_ADDR` | `:8080` | Listen address |
| `MAPPER_API_KEYS` | (required) | Accepted client keys, comma-separated. Write `name:key` to see the name in the logs |
| `STAAN_API_KEY` | (required) | Staan key |
| `STAAN_BASE_URL` | `https://api.staan.ai` | Staan base URL |
| `STAAN_MODE` | `ai` | `ai` (passages and full page) or `search` (plain search, no passages) |
| `STAAN_MARKET` | `de-de` | Market used when the request has no known `country` |
| `STAAN_MARKET_FROM_QUERY` | `true` | Without a known `country`, search the `en-us` market for a query that is clearly English and `de-de` for one that is clearly German. Staan returns pages only in the market's language, and LibreChat sends no `country` |
| `STAAN_MAX_SNIPPETS` | `5` | Passages per result (1 to 10) |
| `STAAN_MIN_SCORE` | `0.1` | Minimum passage score |
| `STAAN_TIMEOUT` | `13s` | Timeout for Staan calls. Stays below LibreChat's 15 s search timeout, so clients get a proper error. In AI mode Staan fetches the result pages live, so one slow website can delay the whole answer |
| `MAX_RESULTS` | `10` | Upper limit for `max_results`. Above 10, a second Staan call is made, which doubles the cost |
| `SKIP_VARIANTS` | `true` | Answer image and news requests with empty results |
| `EXTRACT_CONTENT_MODE` | `relevant` | `relevant` (passages only), `relevant-first` (passages, then the full page) or `full` (full page only) |
| `EXTRACT_TIMEOUT` | `12s` | Upper limit for one `/extract` call |
| `CACHE_TTL` | `10m` | Cache lifetime |
| `CACHE_MAX_BYTES` | `67108864` | Cache size limit |
| `FETCH_TIMEOUT` | `8s` | Timeout per fetched URL |
| `FETCH_MAX_BYTES` | `5242880` | Size limit per page |
| `FETCH_CONCURRENCY` | `8` | Parallel fetches per `/extract` call |
| `FETCH_ALLOWED_PORTS` | `80,443` | Allowed target ports |
| `FETCH_BLOCKED_CIDRS` | see [below](#blocked-ip-ranges) | Blocked IP ranges, comma-separated. Setting this replaces the whole default list |
| `FETCH_USER_AGENT` | `staan2tavily/1.0 (+https://example.invalid/contact)` | User-Agent of the local fetch. Set a real contact URL |
| `LOG_QUERIES` | `false` | Log search queries and full extract URLs. Otherwise only hosts are logged |

### Blocked IP ranges

By default, the local fetch never connects to these ranges:

| Range | Purpose |
| --- | --- |
| `0.0.0.0/8` | "This" network, includes the unspecified address |
| `127.0.0.0/8` | Loopback |
| `10.0.0.0/8` | Private |
| `172.16.0.0/12` | Private |
| `192.168.0.0/16` | Private |
| `100.64.0.0/10` | Carrier-grade NAT |
| `169.254.0.0/16` | Link-local, includes cloud metadata services |
| `224.0.0.0/4` | Multicast |
| `255.255.255.255/32` | Broadcast |
| `::/128` | Unspecified |
| `::1/128` | Loopback |
| `fc00::/7` | Unique local |
| `fe80::/10` | Link-local |
| `ff00::/8` | Multicast |

The check runs on the resolved address before every connection, including redirects. IPv4-mapped IPv6 addresses (`::ffff:a.b.c.d`) and NAT64 addresses (`64:ff9b::/96`) are checked as the IPv4 address they contain. If you set `FETCH_BLOCKED_CIDRS`, start from this list and add your own ranges, or the default protection is lost.

## API

The request and response formats follow Tavily. Clients authenticate with `Authorization: Bearer <key>` or `api_key` in the JSON body. Errors use `{"detail": {"error": "…"}}`.

| Situation | Status |
| --- | --- |
| Invalid request | 400 |
| Wrong or missing key | 401 |
| Staan rejects our key (401, 403, 410) | 500 |
| Staan credits used up (402) | 432 |
| Staan rate limit (429) | 429 with `Retry-After: 1` |
| Staan unavailable, 5xx or timeout | 502 |

Other endpoints:

- `GET /healthz`: 200 while the process runs. Does not call Staan.
- `GET /debug/vars`: counters (Staan calls by mode and status, cache hits and misses, fetch outcomes, skipped variant requests, requests by status) and Go runtime statistics. It needs no key, so do not expose the port publicly. Alert on `staan_calls` entries ending in `_402`, `_401` or `_403`.

`/search` ignores `search_depth`, `time_range`, `start_date`, `end_date`, `include_answer`, `safe_search` and `chunks_per_source`, because Staan has no equivalent. `answer` is always `null` and `images` always empty.

## LibreChat

`.env`:

```sh
TAVILY_API_KEY=<the client key for LibreChat>
TAVILY_SEARCH_URL=http://staan2tavily:8080/search
TAVILY_EXTRACT_URL=http://staan2tavily:8080/extract
```

`librechat.yaml`:

```yaml
webSearch:
  searchProvider: tavily
  scraperProvider: tavily
  rerankerType: none
  tavilyApiKey: '${TAVILY_API_KEY}'
  tavilySearchUrl: '${TAVILY_SEARCH_URL}'
  tavilyExtractUrl: '${TAVILY_EXTRACT_URL}'
  scraperTimeout: 15000
  tavilySearchOptions:
    maxResults: 10
  allowedAddresses:
    - 'staan2tavily:8080'
```

- Key and URLs must all be `${ENV}` references. A URL written directly in the YAML next to an environment key is silently dropped, and the key then goes to api.tavily.com.
- `allowedAddresses` is needed because the service has a private address. It cannot reference environment variables.
- `maxResults: 10` because Staan always returns and bills 10 results.
- `scraperTimeout: 15000` leaves enough time for local fetches. `EXTRACT_TIMEOUT` (12 s) stays below it.

### What the model sees

For each web search, LibreChat gives the model one tool result with two parts per search result:

- **Summary:** the `content` of the `/search` result. staan2tavily puts all of Staan's passages for the result there, for all 10 results. This text is passed on unchanged.
- **Highlights:** only for the extracted pages. Without a reranker, LibreChat collapses blank lines in the extracted page, splits it into chunks of 150 characters, keeps the first 5 and widens each by about 300 characters. The highlights overlap heavily and cover only about the first 1,000 characters of the page.

In a test with LibreChat v0.8.9 one search produced about 36,000 characters of tool result: 64% summaries, 29% highlights. So the passages reach the model through the summaries, and the chunking limit does not hold them back.

Consequences:

- With `EXTRACT_CONTENT_MODE=relevant` (the default), the highlights mostly repeat the beginning of the passages the model already has from the summaries.
- With `EXTRACT_CONTENT_MODE=full`, the highlights add the beginning of each page as new context. In the test this was the only configuration that gave one detail right (an extended deadline), but with 5 questions and one run each that may be chance.
- LibreChat's chunk size can be raised with `SEARCH_CHUNK_SIZE` (default 150) in LibreChat's `.env`; `SEARCH_CHUNK_OVERLAP` (default 50) and `SEARCH_MAX_CONTENT_LENGTH` (default 50,000) work the same way, and there are no `librechat.yaml` options for them. With 1000 the highlights cover about 4,000–5,000 characters per page, which roughly doubles the tool result. The test showed no better answers for it, so the default is fine.
- Every web search the model makes is one Staan call. The model often searches twice per question.

The test compared `relevant` and `full` with chunk sizes 150 and 1000, on 5 questions each (university topics, current events, a technical question). Answer quality differed less between configurations than between runs of the model. The test setup is in [deploy/librechat-test/](deploy/librechat-test/). These observations come from `@librechat/agents` and LibreChat v0.8.9 as of December 2026.

## Evaluation

`cmd/staan-eval` runs the queries in `eval/queries.txt` directly against Staan. It reports Staan's latency, how often passages and full content come back, the expected `/extract` cache hit rate, and how local fetches of the remaining pages go. For each query it writes a Markdown file comparing the plain snippet with the passages.

```sh
go run ./cmd/staan-eval -modes ai,search            # prints the number of Staan calls, spends nothing
STAAN_API_KEY=… go run ./cmd/staan-eval -modes ai,search -confirm
```

Every query costs one Staan call per mode. Results go to `eval-results/`.

## Development

```sh
go test -race ./...
```

The tests use a fake Staan server and the exact request bodies LibreChat sends. They never call Staan.
