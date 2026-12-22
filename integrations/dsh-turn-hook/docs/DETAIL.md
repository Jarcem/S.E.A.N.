# SEAN session-end hook

Every time a DSH turn completes, this plugin posts one `turn-concluded` event to the SEAN service. SEAN distills the assistant answer, runs the automatic quality gate, and settles the result into LLM-Wiki and the retrieval index.

## Configuration

Edit the plugin row in `cordis.patch.yml` (or the config editor):

- `endpoint` — SEAN HTTP base URL, default `http://127.0.0.1:8000`.
- `projectId` — knowledge project id, default `general`.
- `knowledgeDomain` — knowledge domain, default `general`.
- `apiKeyEnv` — environment variable holding the agent API key, default `SEAN_AGENT_KEY`.
- `apiKey` — optional inline key override; prefer the environment variable so the key is never stored in the profile patch.
- `minChars` — minimum assistant answer length before a turn is posted, default `40`.
- `timeoutMs` — HTTP timeout, default `10000`.

The agent key must have the `propose` scope and an ACL policy. Only turns whose `turn/end` reason is `completed` are posted; aborted, blocked, errored, and interrupted turns are ignored.

## Limitations

- The hook reads the key from `process.env[apiKeyEnv]` in the DSH main process; launch DSH with that variable set.
- The hook does not retry failed posts and does not post turns whose final assistant answer is shorter than `minChars`.
