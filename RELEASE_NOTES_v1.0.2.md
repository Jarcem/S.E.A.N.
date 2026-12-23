# SEAN v1.0.2 — 固化部署参数为默认值 / Freeze deployment parameters as defaults

**v1.0.2** 仅将当前参考部署的参数固化进内置默认值，便于全新安装即获得与生产一致的配置。

- `merge_window_seconds`：360 → **600**
- `conflict_similarity`：0.75 → **0.6**
- `llm_conflict_min_confidence`：0.7 → **0.6**
- `log_retention_days`：14 → **30**
- `min_confidence`（Taxonomy）：0.7 → **0.6**
- `allow_new_project`（Taxonomy）：false → **true**
- `snn_relatedness_enabled`（Taxonomy）：false → **true**

其余 MVP / 治理 / 运维 / Taxonomy 默认值与 v1.0.1 保持一致。模型与存储凭据不随版本发布。

---

**v1.0.2** freezes the current reference-deployment parameters into the shipped defaults so fresh installs match production.

- `merge_window_seconds`: 360 → **600**
- `conflict_similarity`: 0.75 → **0.6**
- `llm_conflict_min_confidence`: 0.7 → **0.6**
- `log_retention_days`: 14 → **30**
- Taxonomy `min_confidence`: 0.7 → **0.6**
- Taxonomy `allow_new_project`: false → **true**
- Taxonomy `snn_relatedness_enabled`: false → **true**

Model and storage credentials remain user-supplied and are never shipped.
