---
name: 9flow-go-embeddings
description: Create embedding vectors through 9FlowGo (OpenAI-compatible embeddings API) for RAG and semantic search.
---

# Embeddings

`POST /v1/embeddings`

```bash
curl $FLOWGO_URL/v1/embeddings \
  -H "Authorization: Bearer $FLOWGO_KEY" -H "Content-Type: application/json" \
  -d '{"model":"openai/text-embedding-3-small","input":["first text","second text"]}'
```

Response: `{"object":"list","data":[{"index":0,"embedding":[…]},…],"usage":{…}}`.

- List embedding models: `GET /v1/models/embedding`.
- `dimensions` and `encoding_format` are forwarded when the provider supports them.
