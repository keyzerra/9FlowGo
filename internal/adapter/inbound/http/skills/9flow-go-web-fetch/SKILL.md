---
name: 9flow-go-web-fetch
description: Turn a URL into markdown, text or HTML through 9FlowGo with Firecrawl, Jina Reader, Tavily, Exa and other scraping providers.
---

# Web fetch

`POST /v1/web/fetch`

```bash
curl $FLOWGO_URL/v1/web/fetch \
  -H "Authorization: Bearer $FLOWGO_KEY" -H "Content-Type: application/json" \
  -d '{"provider":"firecrawl","url":"https://go.dev/doc/","format":"markdown"}'
```

The response holds the page title and its content in the requested format.

Fields:
- `provider` (or `model`): the fetch provider. List them with `GET /v1/models/web` (`kind: "webFetch"`).
- `url` (required), `format` (`markdown`, `text`, `html`), `max_characters`.

The page is fetched by the provider, not by 9FlowGo. A restricted API key must allow `<provider>/fetch`.
