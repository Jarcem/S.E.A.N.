# Cursor and Cline MCP client recipes

Connect **Cursor CLI** and **Cline CLI** to SEAN's MCP server over **Streamable HTTP**.
These recipes are about using SEAN as an MCP server; automatic turn-end capture is a
separate integration in [`integrations/agent-turn-hook/`](../../integrations/agent-turn-hook/README.md).

## Tested versions and results

Tested on macOS arm64 against a local **SEAN 1.3.0** instance
(`http://127.0.0.1:18030/mcp` during the test; the snippets below use the default
`http://127.0.0.1:8000/mcp`). Both clients used the Streamable HTTP transport.

| Client | Version tested | Result |
|---|---|---|
| Cursor CLI (`cursor-agent`, Homebrew cask `cursor-cli`) | `2026.12.29-c9d2c23` | Server initialized; `cursor-agent mcp list-tools sean` returned 5 tools, including `search_knowledge` and `propose_knowledge`. |
| Cline CLI (`cline` on npm) | `3.0.77` | Server initialized; in a Cline session, `sean__search_knowledge` returned a `search_id` and `sean__propose_knowledge` returned a provisional `knowledge_id`. |

The Cursor editor / Agents Window and the Cline VS Code extension UIs were **not**
exercised here; only the CLI surfaces above are tested baselines. Both clients use
the `mcpServers` JSON shape shown below for their MCP settings.

## 1. Create an Agent API key

1. Open the SEAN admin console at `http://<host>:8000/admin/` and go to **API Key**.
2. Create a key with role **`rd-agent`**, an ACL policy that covers the knowledge the
   client may read/write, and scopes **`search`**, **`read`**, **`propose`**.
   Do not give an agent the bootstrap `admin` key.
3. Copy the plaintext key when it is shown; it is displayed only once. Export it for
   the client process and never commit it:

```bash
export SEAN_AGENT_KEY="<AGENT_KEY>"
```

The same key works for both clients. If a tool call returns `401`, the key is missing,
invalid or revoked; `403` means the key lacks the required permission or ACL scope.

## 2. Cursor

### Config

Put this in `.cursor/mcp.json` (project) or `~/.cursor/mcp.json` (all projects):

```json
{
  "mcpServers": {
    "sean": {
      "url": "http://127.0.0.1:8000/mcp",
      "headers": {
        "Authorization": "Bearer ${env:SEAN_AGENT_KEY}"
      }
    }
  }
}
```

- Remote servers use `url` + `headers`; do not set `"type": "stdio"` for this entry.
- `${env:SEAN_AGENT_KEY}` interpolation is supported and was used in the test. Export
  `SEAN_AGENT_KEY` before launching Cursor / `cursor-agent`. If your version does not
  resolve it, use a literal key in the user-level file and keep that file out of git.

### Verify

From a project containing `.cursor/mcp.json`:

```bash
export SEAN_AGENT_KEY="<AGENT_KEY>"
cursor-agent mcp enable sean
cursor-agent mcp list-tools sean
```

`mcp enable` approves the server; without approval, `cursor-agent mcp list` reports
`sean: not loaded (needs approval)`. Expected tool listing:

```text
Tools for sean (5):
- analyze_change_impact ()
- propose_knowledge (...)
- search_code ()
- search_feedback (...)
- search_knowledge (...)
```

`cursor-agent mcp list` is an interactive menu and should be used in a TTY;
`list-tools` is the non-interactive check. Tool listing can take several seconds while
Cursor resolves the server — retry if an initial call appears to hang.

In the editor / Agents Window, add or approve the server from **Customize → MCP**
(not exercised in this test).

### Test notes

- The MCP handshake and tool discovery were verified through the Cursor CLI. A
  model-driven tool call was **not** run because this test environment had no Cursor
  account/model authentication.
- The first `mcp list` showed the server as needing approval; `mcp enable sean`
  resolved that.

## 3. Cline

### Config

For **Cline CLI**, edit `~/.cline/data/settings/cline_mcp_settings.json`, or point
`CLINE_MCP_SETTINGS_PATH` at a private file (the path used in the test):

```json
{
  "mcpServers": {
    "sean": {
      "type": "streamableHttp",
      "url": "http://127.0.0.1:8000/mcp",
      "headers": {
        "Authorization": "Bearer <AGENT_KEY>"
      },
      "disabled": false,
      "autoApprove": []
    }
  }
}
```

- Set `"type": "streamableHttp"` explicitly; omitting it selects the legacy SSE
  transport.
- Cline CLI 3.0.77 stores the `Authorization` header as a static value (no `${env:...}`
  interpolation was used in the test). Keep this file out of version control and
  restrict it (`chmod 600`).
- Alternatively, add it non-interactively (tested):

```bash
export SEAN_AGENT_KEY="<AGENT_KEY>"
cline mcp add sean http://127.0.0.1:8000/mcp \
  --transport streamableHttp \
  --header "Authorization: Bearer $SEAN_AGENT_KEY" --yes --json
chmod 600 "${CLINE_MCP_SETTINGS_PATH:-$HOME/.cline/data/settings/cline_mcp_settings.json}"
```

  The CLI writes a `transport`-nested entry (`mcpServers.sean.transport`) instead of
  the flat shape above; both loaded successfully in the test.
- For the Cline VS Code extension, open **MCP Servers → Configure → Configure MCP
  Servers** and use the same flat server shape (the extension UI was not exercised).

### Verify

From a trusted project folder:

```bash
cline config mcp --json
```

Expected: an entry with `"name": "sean"`, `"transportType": "streamableHttp"` and
`"disabled": false`. In non-interactive test shells, set
`CLINE_TRUST_WORKSPACE=1` if the workspace is not trusted yet.

Cline namespaces MCP tools as `<server>__<tool>`, so SEAN's tools appear as
`sean__search_knowledge` and `sean__propose_knowledge` (plus `sean__search_feedback`,
`sean__analyze_change_impact` and `sean__search_code`). To verify with a real run:

```bash
cline --provider <provider> --model <model> --json \
  "Use sean__search_knowledge to search for 'deployment rollback plan', then use sean__propose_knowledge with a short test candidate; report the search_id and knowledge_id."
```

In the test, a local OpenAI-compatible mock provider drove Cline through both calls:
`search_knowledge` returned `search_id: srch_...` with `self_reinforcement: "applied"`
(0 results on a fresh instance), and `propose_knowledge` returned `knowledge_id` +
`status: "provisional"`. A second identical proposal was deduplicated.

### Test notes

- The built-in Cline provider returned `401 Unauthorized` in the test environment
  because no Cline account was logged in. That is a model-provider issue, not an MCP
  connection issue; configure any working provider to run the prompt above.
- `cline mcp list` is not a command in Cline CLI 3.0.77 (despite some older docs);
  use `cline config mcp --json` or the interactive `cline mcp` wizard.
- `cline mcp add` wrote the settings file with mode `0644` in the test; applying
  `chmod 600` is recommended because it contains the static API key.

## 4. Notes

- Both clients connected to the same SEAN MCP endpoint and saw the same five tools;
  the transport and auth header are identical. Only the config file location and
  approval flow differ.
- The turn-end capture hooks for these two clients are documented separately in
  [`integrations/agent-turn-hook/platforms/README.md`](../../integrations/agent-turn-hook/platforms/README.md);
  they are not required to use SEAN as an MCP server.
- Tested with SEAN `1.3.0` (`serverInfo.version: "1.3.0"`), SQLite + LanceDB, schema
  version 4. Client versions are pinned above; newer client releases may rename
  commands or change approval flows.
