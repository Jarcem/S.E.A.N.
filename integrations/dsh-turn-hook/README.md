# SEAN session-end hook (DSH Host plugin)

A DeepSeek Harness plugin that posts each completed turn to SEAN `POST /api/events/turn-concluded`, making per-session knowledge capture automatic.

## Install

Plugins > Add plugin (local directory) with this folder, or `plugin_manager install_bundle` with the absolute path.

## Configure the agent key

Launch DSH with the agent API key in the environment, then configure the plugin row:

```yaml
- id: sean-turn-hook
  name: "@local/sean-turn-hook"
  config:
    endpoint: "http://127.0.0.1:8000"
    projectId: "general"
    knowledgeDomain: "general"
    apiKeyEnv: "SEAN_AGENT_KEY"
```

Never put the plaintext key in the patch. The key needs the `propose` scope and an ACL policy.
