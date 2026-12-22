# SQLite 备份恢复与月度演练（R-12）

## 恢复步骤（停写窗口）

1. 停服务（或把实例摘流量，`/ready` 置 503）。
2. 备份当前库：`copy sean.db sean.db.pre-restore-<UTC>.db`（回滚锚点）。
3. 用备份覆盖：`copy data\backups\sean-<UTC>.db sean.db`。
4. 删除 WAL/SHM 残留：`del sean.db-wal`、`del sean.db-shm`（若存在）。
5. 启动服务，访问 `/ready` 应为 200；抽查 `GET /api/knowledge` 与 `/api/admin/monitor` 数据正常。

## 校验

- `PRAGMA integrity_check`（ok）；
- `knowledge` / `audit_log` / `session_state` 行数与非空性抽样；
- 最近一次 `/api/admin/backup` 生成的文件 sha256 一致。

## 月度恢复演练

1. 在临时目录用最新备份启动一个只读实例（`DB_BACKEND=sqlite` + 临时 `SEAN_DATA_DIR`）。
2. 校验 integrity_check + 行数；
3. 记录 `backup_drill` 审计：时间、备份路径、sha256、行数、通过/失败。
4. 失败则触发 §3 告警（backup_stale / 演练失败）。

## 自动化提示

- 定时备份：`POST /api/admin/backup`（或 `backup` 调度任务，默认 24h）。
- 保留份数由配置页「可观测与运维」的 `backup_keep` 控制（默认 14）。

---

## English

# SQLite Backup Restore and Monthly Drill (R-12)

## Restore steps (write-freeze window)

1. Stop the service (or drain the instance; `/ready` should return 503).
2. Back up the current database: `copy sean.db sean.db.pre-restore-<UTC>.db` (rollback anchor).
3. Overwrite with the backup: `copy data\backups\sean-<UTC>.db sean.db`.
4. Remove leftover WAL/SHM files: `del sean.db-wal`, `del sean.db-shm` (if present).
5. Start the service; `/ready` should return 200; spot-check `GET /api/knowledge` and `GET /api/admin/monitor`.

## Verification

- `PRAGMA integrity_check` (ok);
- spot-check row counts and non-emptiness of `knowledge` / `audit_log` / `session_state`;
- the sha256 of the most recent file produced by `/api/admin/backup` matches.

## Monthly restore drill

1. In a temporary directory, start a read-only instance from the latest backup (`DB_BACKEND=sqlite` + temporary `SEAN_DATA_DIR`).
2. Verify integrity_check + row counts.
3. Record a `backup_drill` audit entry: time, backup path, sha256, row counts, pass/fail.
4. On failure, trigger the alert in section 3 (backup_stale / drill failure).

## Automation notes

- Scheduled backup: `POST /api/admin/backup` (or the `backup` scheduler job, default every 24h).
- Retention is controlled by `backup_keep` on the admin Observability and Operations page (default 14).
