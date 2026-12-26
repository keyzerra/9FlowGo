---
name: 9flow-go-web-search
description: Web search through 9FlowGo with Tavily, Exa, Brave, Serper, SearXNG, Google PSE, Perplexity, You.com and other providers, normalized to one result shape.
---

# Web search

`POST /v1/search`

```bash
curl $FLOWGO_URL/v1/search \
  -H "Authorization: Bearer $FLOWGO_KEY" -H "Content-Type: application/json" \
  -d '{"provider":"tavily","query":"latest Go release","max_results":5}'
```

Response:

```json
{"provider":"tavily","query":"latest Go release",
 "results":[{"title":"…","url":"…","snippet":"…"}],
 "answer":null,"usage":{…},"metrics":{…}}
```

Fields:
- `provider` (or `model`): the search provider id. List them with `GET /v1/models/web` (`kind: "webSearch"`).
- `query` (required), `max_results`, `search_type` (`web`, `news`, …), `country`, `language`, `time_range`, `offset`, `domain_filter`.

A restricted API key must allow `<provider>/search`.
