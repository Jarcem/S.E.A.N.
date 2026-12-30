# SQLite 备份恢复与月度演练（R-12）

## 范围与前提

- 恢复只支持 SQLite 后端；PostgreSQL 不适用本流程。
- 备份格式：新备份为 gzip 压缩的 `data/backups/sean-YYYYMMDDTHHMMSSZ.db.gz`；旧版未压缩的 `sean-*.db` 仍可识别、裁剪与恢复。
- 恢复必须在停服（写冻结）窗口执行。备份只包含 SQLite 数据库，不包含 LanceDB 派生索引与原始上传文件。
- 默认保留策略：`backup_keep=7`、`backup_max_total_mb=0`（0=不限）。升级前已持久化的旧值（如 `backup_keep=14`）不会被静默覆盖。保留策略在每次成功备份后与保存运维配置后执行，只匹配 `^sean-\d{8}T\d{6}Z\.db(\.gz)?$`，不会触碰 `pre-v*`、`sean.db.pre-restore-*` 或其它文件；无论总量是否超限，最新一份备份始终保留。

## 推荐：使用维护 CLI 恢复

```bash
# 1. 停服务（确认没有写入）
# 2. 恢复（自动校验并替换；失败不会破坏当前库）
sean maintenance backup restore data/backups/sean-20261231T020000Z.db.gz
```

`sean maintenance backup restore <file>` 会：

1. 校验 gzip CRC/尾部（`.db.gz` 损坏或截断直接拒绝）与解压后的 SQLite 头、`PRAGMA quick_check`；
2. 若当前数据库存在，先另存为同目录 `sean.db.pre-restore-<UTC>`（回滚锚点；优先使用一致性 SQLite 快照）；
3. 清理旧库的 `-wal` / `-shm`（以及残留 `-journal`）；
4. 原子替换当前库；任何前置校验失败都不会改动当前库；
5. 输出回滚锚点路径，并提示后续重建索引步骤。

### 恢复后必须重建派生索引

LanceDB 是派生索引，不在 SQLite 备份内。恢复完成后、启动服务前执行：

```bash
# 恢复的 DB 向量与当前 embedding 配置一致时（备份恢复后的标准步骤）
sean maintenance index rebuild

# 若恢复的 DB 与当前 embedding 模型/维度不一致（例如之后切换过模型）
sean maintenance index rebuild --reembed
```

启动服务后完成基线索引，确认 `/ready` 返回 200、`/api/admin/monitor` 中存储与索引状态正常、`embedding_status=ok`，再抽查 `GET /api/knowledge`。停服期间索引重建与基线完成前，检索可能不可用或 fail-closed，属预期行为。

## 手工恢复步骤（无 CLI 或应急时）

以 `sean.db` 为例，Windows 下把 `/` 换成 `\`，`sha256sum` 换成 `certutil -hashfile <file> SHA256`。

1. 停服务（或把实例摘流量，`/ready` 置 503），确认没有残留进程持有数据库。
2. 校验备份完整性：
   - 记录并核对 sha256（最近一次 `/api/admin/backup` 的审计 `backup` 条目中带有 `sha256=`、原始/压缩大小与耗时）；
   - `.db.gz` 执行 `gzip -t data/backups/sean-<UTC>.db.gz`，通过后解压：
     `gunzip -c data/backups/sean-<UTC>.db.gz > /tmp/sean-restore.db`
   - 旧 `.db` 直接使用 `data/backups/sean-<UTC>.db`；
   - 校验 SQLite：`sqlite3 /tmp/sean-restore.db "PRAGMA quick_check;"` 必须返回 `ok`（`PRAGMA integrity_check` 可作为更严格检查）。
3. 保存当前库回滚锚点：`cp sean.db sean.db.pre-restore-<UTC>`（同时保留对应 `sean.db-wal` 的副本更稳妥）。
4. 清理旧库残留：`rm -f sean.db-wal sean.db-shm sean.db-journal`。
5. 用校验通过的数据库替换：`cp /tmp/sean-restore.db sean.db`（停写窗口内完成）。
6. 按上一节执行 `sean maintenance index rebuild`（必要时加 `--reembed`）。
7. 启动服务，访问 `/ready` 应为 200；抽查 `GET /api/knowledge`、`GET /api/admin/monitor` 与检索功能正常；等待基线索引完成、`embedding_status=ok`。

> 手工恢复不等同于原子替换：步骤 5 失败或中断时，用回滚锚点恢复 `sean.db` 并清理 `-wal`/`-shm` 后再启动。下次优先使用 `sean maintenance backup restore`。

## 校验清单

- gzip 可完整解压（`gzip -t` 通过；CLI 恢复内部校验 CRC/尾部）；
- `PRAGMA quick_check` = `ok`；
- `knowledge` / `audit_log` / `session_state` 行数与非空性抽样；
- 最近一次备份文件 sha256 与 `backup` 审计记录一致；
- 恢复后已重建 LanceDB 索引，`/ready` 与检索正常。

## 月度恢复演练

1. 在临时目录用最新备份启动一个只读实例（`DB_BACKEND=sqlite` + 临时 `SEAN_DATA_DIR`），或先用 `sean maintenance backup restore` 恢复到隔离目录；
2. 校验 gzip/quick_check（或 `PRAGMA integrity_check`）+ 行数；
3. 记录 `backup_drill` 审计：时间、备份路径、sha256、行数、通过/失败；
4. 失败则触发告警（`backup_stale` / 演练失败）。

## 回滚边界与兼容性

- **旧 `.db` 备份**：仍可恢复，也继续参与裁剪；与新 `.db.gz` 按文件名时间戳统一排序。
- **回滚锚点**：`sean.db.pre-restore-<UTC>` 是手工回滚依据；裁剪器不会删除它。
- **旧二进制回滚**：旧版 `sean` 只识别 `.db`，不能读取 `.db.gz`，也不会裁剪 `.db.gz`；数据库 schema 只向前迁移。旧二进制回滚仅作临时止血，需手工解压备份或保留 `.db` 副本，并在回滚后重新确认索引/嵌入状态；不要长期混跑新旧实例。
- **旧物清理**：`pre-v*`、`sean.exe.before-*`、`sean.db.before-*`、`lancedb.old.*` 不由备份裁剪器自动删除，避免误删升级回滚锚点。
- **压缩不改变语义**：`.db.gz` 是 `VACUUM INTO` 快照的 gzip 流，恢复后即普通 SQLite 数据库；LanceDB 与上传文件始终需要单独备份/重建。

---

## English

# SQLite Backup Restore and Monthly Drill (R-12)

## Scope and prerequisites

- Restore supports the SQLite backend only; PostgreSQL does not use this procedure.
- Formats: new backups are gzip-compressed `data/backups/sean-YYYYMMDDTHHMMSSZ.db.gz`; legacy uncompressed `sean-*.db` backups remain recognized, pruned and restorable.
- Restore requires a stop-service (write-freeze) window. Backups contain only the SQLite database, not the derived LanceDB index or uploaded raw files.
- Default retention: `backup_keep=7`, `backup_max_total_mb=0` (0 = unlimited). Previously persisted values (e.g. `backup_keep=14`) are not silently overwritten. Retention runs after every successful backup and after saving operations config; it matches only `^sean-\d{8}T\d{6}Z\.db(\.gz)?$`, never touches `pre-v*`, `sean.db.pre-restore-*` or other files, and always keeps the newest backup even if it alone exceeds the size cap.

## Recommended: restore with the maintenance CLI

```bash
# 1. Stop the service (ensure no writers remain)
# 2. Restore (validated and atomic; failed restores leave the current DB intact)
sean maintenance backup restore data/backups/sean-20261231T020000Z.db.gz
```

`sean maintenance backup restore <file>`:

1. validates gzip CRC/trailer for `.db.gz` (corrupt or truncated archives are rejected), the SQLite header and `PRAGMA quick_check`;
2. saves the current database as `sean.db.pre-restore-<UTC>` beside it (rollback anchor; prefers a consistent SQLite snapshot);
3. removes stale `-wal` / `-shm` (and leftover `-journal`) sidecars;
4. atomically replaces the database; any validation failure leaves the current DB untouched;
5. prints the pre-restore path and reminds you to rebuild the derived index.

### Rebuild the derived index after restore

LanceDB is a derived index and is not included in the SQLite backup. After restore, before starting the service:

```bash
# Restored vectors match the current embedding config (standard backup restore)
sean maintenance index rebuild

# Restored DB vectors differ from current model/dim (e.g. model changed later)
sean maintenance index rebuild --reembed
```

Start the service and let the baseline finish; confirm `/ready` returns 200, `/api/admin/monitor` reports healthy storage/index state with `embedding_status=ok`, and spot-check `GET /api/knowledge`. Retrieval may be unavailable or fail-closed until the index rebuild/baseline completes; this is expected.

## Manual restore steps (fallback)

Using `sean.db` below; on Windows use `\` and `certutil -hashfile <file> SHA256` for checksums.

1. Stop the service (or drain it; `/ready` returns 503) and ensure no process holds the database.
2. Validate the backup:
   - verify sha256 against the latest `backup` audit entry (which records `sha256=`, original/compressed sizes and duration);
   - for `.db.gz`: run `gzip -t data/backups/sean-<UTC>.db.gz`, then `gunzip -c data/backups/sean-<UTC>.db.gz > /tmp/sean-restore.db`;
   - for legacy `.db`: use `data/backups/sean-<UTC>.db` directly;
   - run `sqlite3 /tmp/sean-restore.db "PRAGMA quick_check;"` (must return `ok`; `PRAGMA integrity_check` is stricter).
3. Save a rollback anchor: `cp sean.db sean.db.pre-restore-<UTC>` (copying `sean.db-wal` alongside is safer).
4. Remove stale old sidecars: `rm -f sean.db-wal sean.db-shm sean.db-journal`.
5. Replace the database during the write freeze: `cp /tmp/sean-restore.db sean.db`.
6. Run `sean maintenance index rebuild` (add `--reembed` when needed) as above.
7. Start the service; `/ready` should return 200; spot-check `GET /api/knowledge`, `GET /api/admin/monitor` and retrieval; wait for baseline completion and `embedding_status=ok`.

> Manual restore is not an atomic swap. If step 5 fails or is interrupted, restore `sean.db` from the pre-restore anchor, remove `-wal`/`-shm`, and retry; prefer `sean maintenance backup restore` next time.

## Verification checklist

- gzip decompresses cleanly (`gzip -t`; the CLI recover also validates CRC/trailer);
- `PRAGMA quick_check` = `ok`;
- spot-check row counts and non-emptiness of `knowledge` / `audit_log` / `session_state`;
- sha256 of the latest backup matches its `backup` audit record;
- derived LanceDB index rebuilt after restore; `/ready` and retrieval work.

## Monthly restore drill

1. In a temporary directory, start a read-only instance from the latest backup (`DB_BACKEND=sqlite` + temporary `SEAN_DATA_DIR`), or restore into an isolated directory with `sean maintenance backup restore`;
2. verify gzip/quick_check (or `PRAGMA integrity_check`) + row counts;
3. record a `backup_drill` audit entry: time, backup path, sha256, row counts, pass/fail;
4. on failure trigger the alert (`backup_stale` / drill failure).

## Rollback boundaries and compatibility

- **Legacy `.db` backups** remain restorable and are pruned together with `.db.gz` by filename timestamp.
- **Rollback anchor**: `sean.db.pre-restore-<UTC>` is the manual rollback point and is never pruned.
- **Rolling back to an old binary**: old `sean` binaries only understand `.db`, cannot read `.db.gz`, and will not prune `.db.gz`; schema migrations are forward-only. Old-binary rollback is a temporary stopgap only: keep/decompress a `.db` copy and re-check index/embedding state. Do not run old and new binaries together for long.
- **Legacy files**: `pre-v*`, `sean.exe.before-*`, `sean.db.before-*`, `lancedb.old.*` are never auto-pruned by the backup pruner.
- **Compression does not change semantics**: `.db.gz` is a gzip stream of a `VACUUM INTO` snapshot and restores to a normal SQLite database; LanceDB and uploaded files still need separate backups/rebuilds.
