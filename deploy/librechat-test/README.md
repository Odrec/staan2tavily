# LibreChat test setup

Runs LibreChat v0.8.9, MongoDB and staan2tavily locally with podman compose (or Docker Compose). LibreChat uses staan2tavily as its Tavily search and scraper provider, and an OpenAI-compatible LLM endpoint as a custom endpoint.

## Start

```sh
./init-env.sh            # creates .env with random secrets; reads STAAN_API_KEY and LLM_API_KEY from ../../.env
podman-compose up -d --build
```

Open http://localhost:3080, register a local account, choose the endpoint "LLM", and turn on "Web Search" under "Attach and tools".

The LLM endpoint is set by `LLM_BASE_URL` (default: the virtUOS LiteLLM endpoint) and the model in `librechat.yaml`. LibreChat does not expand environment variables in the model list.

## Test configurations

`.env` holds the two settings the test compares:

- `EXTRACT_CONTENT_MODE` (`relevant` or `full`) for staan2tavily
- `SEARCH_CHUNK_SIZE` (for example `150` or `1000`) for LibreChat

After changing them, recreate the affected containers:

```sh
podman-compose up -d --force-recreate --no-deps staan2tavily librechat
```

## Watching

- Staan calls, cache hits and fetch outcomes: `curl -s http://127.0.0.1:18080/debug/vars | jq '{staan_calls,cache_lookups,fetch_outcomes}'`
- Mapper log, with queries (`LOG_QUERIES=true` in this setup): `podman logs staan2tavily-test_staan2tavily_1`
- Answers including the tool output the model saw, from MongoDB:

```sh
podman exec staan2tavily-test_mongodb_1 mongosh --quiet LibreChat \
  --eval 'EJSON.stringify(db.messages.find({isCreatedByUser:false},{conversationId:1,content:1}).toArray())'
```

Every web search the model makes is one Staan call.

## Stop

```sh
podman-compose down        # add -v to delete the MongoDB volume
```
