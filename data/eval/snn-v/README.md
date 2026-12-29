# SNN-V / AUC offline evidence artifacts (`data/eval/snn-v`)

This directory holds **provisional / reference** artifacts and format notes.
Evaluation inputs (evalset and review JSONL) are supplied through the
command-line flags; synthetic or smoke data is only for functional checks.
See "Evaluation inputs" below.

## Contents

- `usage-baseline-20261222.json` — provisional AUC usage baseline documented
  for `snapshot_at = 2026-12-22T04:47:00Z` (30-day window, excluded session
  prefixes `smoke-*`, `selftest*`, `eval-*`). The snapshot is sparse: 6
  sessions with a turn, 16 turn conclusions, 1 smoke search with an empty
  session, 0 searches with a session, 0.0 search_task_coverage, 0.0 organic
  search_calls_per_turn, 1 smoke feedback row. The legacy reference
  `12/32 = 0.375` is recorded separately and clearly marked legacy. These
  numbers are a sparse reference snapshot; do not invent new production numbers
  from them.
  Source: the documented provisional baseline in the AUC design (the design
  document is external to this repository checkout); SQL equivalents are
  included in the JSON `source.reproduce_sql` and match
  `internal/store/usage.go` (`Store.UsageStats`) / `internal/domain/usage.go`
  (`ExcludedSessionPrefixes`).

## Evalset format (`evalset.jsonl`)

One JSON object per line (UTF-8 JSONL; blank lines are ignored). Parsed by
`internal/snneval/evalset.go` and consumed by
`sean-eval run -evalset FILE -out DIR`.

| Field | Required | Notes |
| --- | --- | --- |
| `case_id` | yes | Non-empty, unique across the file. |
| `query` | yes | Natural-language query sent to `POST /api/agent/search`. |
| `stratum` | yes | One of `snn_win`, `already_hit`, `no_relation`, `ambiguous`. |
| `gold_knowledge_ids` | yes | Non-empty list of knowledge ids relevant to the query. |
| `acceptable_extra_ids` | no | Extra returned ids accepted as non-error. |
| `must_not_ids` | no | Ids that must not be returned. |
| `project_id`, `knowledge_domain` | no | Optional scope passed to the search call. |
| `context` | no | Optional `{session_id, post_id}`; `session_id` is sent in the body and `X-SEAN-Session-Id`. |
| `reason`, `reviewed_by` | no | Human authoring metadata (not sent to the server). |

The repository ships no production evalset; supply an evalset JSONL file
with `-evalset`.

## Review format (`reviews.jsonl`)

One JSON object per line for `sean-eval review-report -reviews FILE -out DIR`
(parser: `internal/snneval/review.go`).

| Field | Required | Notes |
| --- | --- | --- |
| `search_id` | yes | Search id from a returned search response. |
| `knowledge_id` | yes | Returned/cited knowledge id. |
| `arm` | yes | `on` or `off`. |
| `verdict` | yes | One of `correct`, `wrong`, `outdated`, `conflict`, `irrelevant`. |
| `activation_only` | no | Whether the item was activation-only. |
| `reviewer`, `note`, `reviewed_at` | no | Review provenance metadata. |

Human review verdicts are supplied externally; the tool only aggregates the
caller-supplied JSONL.

## Protocol format (`protocol.json` / `summary.json`)

`sean-eval run` writes `calls.jsonl`, `report.md`, `summary.json` and
`protocol.json` into `-out DIR`. `protocol.json` is the pre-registered protocol
record from `internal/snneval/protocol.go` (and is copied into `summary.json`):

- `name`: `snn-v4-offline-eval`; `version`: `1.0`; `generated_at` (RFC3339).
- `evalset_file`, `evalset_sha256`, `cases`.
- `base_url` (credentials/query stripped), `endpoint`: `POST /api/agent/search`.
- `arms`: `["on", "off"]`; `call_order` describes the balanced on/off ordering
  within each case (even-index cases on then off, odd-index off then on).
- `seed` (default `20261222`), `bootstrap_resamples` (default `10000`),
  `top_k` (default `10`).
- `thresholds` (informational threshold values: >=30 `snn_win` cases, >=60
  total cases, >=0.50 exposure, >=0.30 activation-only gold hit, >=0.20
  incremental gold hit, >=0.50 activation-only precision, P95 <= 50 ms) and
  `thresholds_informational: true`.
- `metric_definitions`, `statistical_methods` (paired bootstrap, exact McNemar,
  latency interpolation, Wilson CI) and `limitations`.

`review-report` writes `review-report.json` and `review-report.md` with its own
`protocol` (`snn-v4-error-citation-review`, version `1.0`), Wilson 95% CIs,
`error_citation_rate` per arm and warnings; its exact schema is
`internal/snneval/review.go` (`ReviewSummary` / `ReviewProtocol`).

## Evaluation inputs

- `sean-eval` does not collect evaluation data; inputs are supplied by the
  caller or test environment.
- The `usage-baseline` artifact is a provisional/legacy reference snapshot.
- Threshold checks are informational and computed only from the supplied cases.
