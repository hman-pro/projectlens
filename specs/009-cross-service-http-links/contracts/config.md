# Config contract: `http_links`

Workspace config (`configs/index.yaml` shape). All keys optional; defaults shown.

```yaml
http_links:
  decider:
    enabled: true                     # off switch: no model is contacted
    endpoint: http://localhost:11434  # an Ollama with /v1/systemone
    model: nimble:9b
    timeout_seconds: 120              # per decision
```

Environment: `PROJECTLENS_HTTP_DECIDER_ENDPOINT` overrides `http_links.decider.endpoint`. It is
separate from `PROJECTLENS_OLLAMA_ENDPOINT` (embeddings and summarization), so the decider can
point at a GPU host while embeddings stay local, or the reverse.

A negative `timeout_seconds` fails config validation for the index commands and `index-links`
with exit 1. A `timeout_seconds` of 0 or unset means the default 120; an empty or unset `model`
means the default `nimble:9b`.
