# staan2tavily

A small service that offers a Tavily-compatible `POST /search` and `POST /extract` API and uses [Staan](https://staan.ai) as its search backend. It lets LibreChat's web search run on Staan.

## How it works

- `/search` calls Staan's web search in AI mode. One call returns query-relevant passages and the full page for each result. The passages become the result `content`. Passages and full page are kept in a short-lived in-memory cache.
- `/extract` answers from that cache. Only on a cache miss does it fetch the page itself, with protection against requests to internal addresses.
- By default `/extract` returns only the relevant passages. LibreChat without a reranker shows the model only the first few chunks of each page, so these should be the relevant ones. See `EXTRACT_CONTENT_MODE`.
- Image and news searches, which LibreChat sends alongside the main search, are answered with empty results without calling Staan, because each would cost credits.

## Running

```sh
podman build -t staan2tavily .
podman run --rm -p 8080:8080 \
  -e MAPPER_API_KEYS=librechat:<random key> \
  -e STAAN_API_KEY=<staan key> \
  staan2tavily
```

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
| `FETCH_BLOCKED_CIDRS` | loopback, private, link-local, CGNAT, multicast and similar | Blocked IP ranges, comma-separated. Setting this replaces the whole default list |
| `FETCH_USER_AGENT` | `staan2tavily/1.0 (+https://example.invalid/contact)` | User-Agent of the local fetch. Set a real contact URL |
| `LOG_QUERIES` | `false` | Log search queries and full extract URLs. Otherwise only hosts are logged |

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
# optional, see "How much of each page the model sees" below
SEARCH_CHUNK_SIZE=1000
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

### How much of each page the model sees

Without a reranker, LibreChat does not pass the extracted page to the model. It first collapses blank lines, then splits the page into chunks of 150 characters, keeps the first 5 and widens each by about 300 characters. These highlights overlap heavily, so the model sees only about the first 1,000 characters of each page.

Staan's passages are long, often close to 1,000 characters each. With LibreChat's defaults, the model therefore sees roughly the first passage of each page; the others are cut off.

LibreChat reads the chunk size from its environment: `SEARCH_CHUNK_SIZE` (default 150), `SEARCH_CHUNK_OVERLAP` (default 50) and `SEARCH_MAX_CONTENT_LENGTH` (default 50,000). They go in LibreChat's `.env`; there are no `librechat.yaml` options for them. Measured on sample pages:

| `SEARCH_CHUNK_SIZE` | Characters from the start of the page the model sees | Characters sent per page |
| --- | --- | --- |
| 150 (default) | about 800–1,000 | about 3,300 |
| 400 | about 1,600–2,000 | about 4,800 |
| 1000 | about 3,900–4,900 (all 5 passages in `relevant` mode) | about 7,200 |

Consequences:

- With `SEARCH_CHUNK_SIZE=1000` and `EXTRACT_CONTENT_MODE=relevant`, the model gets all of Staan's passages. This costs about twice the input tokens per search.
- With LibreChat's default chunk size, `STAAN_MAX_SNIPPETS=1` or `2` loses nothing and makes the search results shorter.
- With the default chunk size, `relevant-first` shows the model the same text as `relevant`, because the full page comes after the cut-off.

These figures come from `@librechat/agents` on `main` as of December 2026. If LibreChat changes its chunking or a reranker is configured, consider `EXTRACT_CONTENT_MODE=full`.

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
