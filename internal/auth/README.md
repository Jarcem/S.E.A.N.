# internal/auth — 鉴权与授权核心

对齐《权限模型详细设计》与《MCP 工具与 API 契约设计》，实现：

- API Key：`sean_<kid>.<secret>` 生成/解析（kid=16B、secret=32B 的 base64url 无填充）；
- Argon2id PHC 哈希/校验与 `key_hash = <16hex SHA-256(raw_key)>:<phc>` 生成/验证/解析；
- 角色权限矩阵（5 个预置角色、8 个动作、资源模式）与基于 Casbin v2 的嵌入模型；
- `api_key.scopes` 白名单与 Casbin 决策取交集；
- `Principal`/`Actor`、`PrincipalFromAPIKey(domain.APIKey)` 与 session 令牌/内存会话存储。

包内不访问数据库；`PolicyRow`/`RoleBindingRow` 是 `casbin_policy`/`role_binding` 行的中立映射，
可把 DB 行交给 `Reload` 或直接用 `AddPolicy`/`AddRoleBinding`。

## M1 典型用法（role 直判）

M1 的 API Key 直接以 `api_key.role` 生效，默认角色矩阵按 ACL 域写入：

```go
// 启动：为已有 ACL 域写入默认角色策略（admin 全局规则总是写入）。
enf, err := auth.NewEnforcerWithDefaults(aclIDs...) // = NewEnforcer(WithDefaultRoles(aclIDs...))

// 新建 ACL 后，幂等地为该域补齐默认角色策略：
err = enf.EnsureDomain(aclID)

// 需要查看当前策略：
rules := enf.Policies()

// 授权（等价于设计文档的 Enforce("role:"+p.Role, p.ACLPolicyID, obj, act)）：
ok, err := enf.Enforce(auth.RoleSubject(p.Role), p.ACLPolicyID, obj, act)

// 推荐：scopes 白名单 ∩ Casbin，角色直判 + key 级显式 deny 覆盖：
ok, err = enf.Allowed(p, p.ACLPolicyID, obj, act, tool)

// 预过滤可读 ACL 域（设计 §6.2；非 admin 仅返回其绑定的 ACLPolicyID，admin 保持全局；results 保留候选顺序并去重）：
ids, err := enf.AllowedDomains(p, "knowledge/*", []string{"search", "read"}, allACLIDs)
```

`Enforce`/`Allowed` 的 `dom` 是 `acl_policy_id` 字符串（`""` 归一化为 `"*"`）。
`EnforcePrincipal` 同时评估 `key:<id>`（或 `user:<id>`）与 `role:<Role>` 两个主体：
任一主体命中 deny 即拒绝（因此 key 级 deny 可覆盖 role allow），否则任一 allow 即通过。

**跨 ACL 隔离**：默认角色矩阵会写入每个 ACL 域，因此不能只凭 Casbin 角色规则判断跨域可读。
非 admin principal 只能访问自身 `ACLPolicyID` 对应的域：`Allowed`/`EnforcePrincipal` 对跨域请求直接拒绝，
`AllowedDomains` 也只可能返回该域（候选列表里没有它时返回空）；没有 ACL 绑定（空或 `*`）的非 admin principal 一律拒绝（fail closed）。
admin 保持全局，不受自身 `ACLPolicyID` 限制。

## 预置角色矩阵（设计 §4.3）

| 角色 | 动作 | 默认 obj 范围 |
|---|---|---|
| `rd-agent` | search / read / propose | `knowledge/*`、`code_repo/*` |
| `reviewer` | search / read / propose / publish / approve | `knowledge/*` |
| `web-user` | search / read / propose | `knowledge/*` |
| `maintenance-bot` | search / read / maintain | `knowledge/*`、`system/*` |
| `admin` | 全部 8 个动作 | `*`（所有域，全局） |

说明：设计 §4.3 每行只给一个“默认 obj 范围”，因此该角色的每个动作作用于其全部 obj 范围。
`admin` 是一条全局通配规则 `p, role:admin, *, *, *, allow`。默认矩阵之外的请求一律默认拒绝。
`knowledge_domain` 是设计 §4.2 的资源词汇，但预置角色未默认授予（仅 admin 通配覆盖）。

## API Key 与 key_hash

```go
key, err := auth.GenerateAPIKey() // key.Raw / key.KID / key.Secret；String() 已脱敏
stored, err := auth.HashAPIKey(key.Raw) // <fp>:<phc>，长度 114 ≤ varchar(128)
ok, err := auth.VerifyAPIKey(rawHeader, stored) // 指纹不匹配或密码不符 → false, nil

fp := auth.Fingerprint(rawHeader) // 16 hex，用于 WHERE key_hash LIKE ?
pattern := auth.KeyHashLookupPattern(rawHeader) // fp + ":%"
kh, err := auth.ParseKeyHash(stored) // kh.Fingerprint / kh.PHC
```

- 默认 Argon2id：`$argon2id$v=19$m=65536,t=3,p=2$<b64salt>$<b64hash>`，salt 16B、hash 32B，标准 base64 无填充；
- 生成的 `key_hash` 为小写 16 hex 指纹 + `:` + PHC；`ParseKeyHash` 校验指纹长度/hex 与 PHC（版本 19、参数上限防 DoS）；
- `ParseAPIKey` 严格校验 canonical base64url、长度与 `sean_` 前缀；`HashAPIKey`/`VerifyAPIKey` 不要求 raw 满足 `sean_` 格式；
- `HashAPIKeyWithRand` / `HashArgon2idWithRand` 供确定性测试。

## scopes 白名单

`ScopeSet`（`api_key.scopes`，`[]string`）为空/`nil`/含 `"*"` → 不额外限制；否则只能收紧：

- 条目可以是工具名（`search_knowledge`）、`resource:action`（`knowledge:read`，动作可为 `*`）、动作词（`read`）或 `*`；
- `scope.Allows(ScopeRequest{Tool, Action, Resource})`；工具名/动作可通过内置 `LookupTool` 映射补齐
  （`search_knowledge`→search/knowledge、`get_evidence`→read/knowledge、`commit_knowledge`→publish/knowledge 等，共 14 个文档工具）；
- `Enforcer.Allowed(p, dom, obj, act, tool)` = `p.Scopes.Allows(...)` && `EnforcePrincipal(...)`；
- 文档未给动作映射的 M2 工具（如 `analyze_change_impact`）不在 `LookupTool` 表中，请显式传 `act` 或使用工具名条目；
- `ParseScopes([]byte)` 拒绝非字符串成员（如 `[null]`、`[1]`）。

## Principal / Actor / 会话

```go
p := auth.PrincipalFromAPIKey(k) // domain.APIKey: ID/Name/Owner/Role/ACLPolicyID/Scopes/Status/ExpiresAt
if !p.IsActive(time.Now()) { /* 401：status != active 或 now >= expires_at */ }
actor := p.Actor() // audit_log 的 actor_type=api_key / actor=name / subject=key:<id>

store := auth.NewSessionStore(0) // 0 → DefaultSessionTTL（24h），进程内存，不落库
sess, err := store.Create(p)
got, ok := store.Get(sess.Token) // 过期自动删除并返回 false
store.RevokeAPIKey(k.ID) // 吊销 key 时立即清掉其 Web 会话
```

- `Principal.Subject()`：API Key → `key:<ID>`；用户 → `user:<ID>`；system → `system`；
- `Principal.IsActive(now)`：API key 要求 `status == active` 且 `now < expires_at`（无过期则不限）；
- `ExpiresAt` 是 `*time.Time`，由 `PrincipalFromAPIKey` 用 `ParseTimestamp` 解析 store 的 RFC3339Nano/RFC3339/RFC3339 字符串；无法解析时 fail-closed（视为已过期）；
- `EffectiveStatus(now)` 可用于把过期的 active key 懒更新为 `expired`；
- `SessionStore.Get` 只校验会话 TTL，不查 key 状态：吊销时请调用 `RevokeAPIKey`/`RevokeSubject`；
- 会话令牌：`sean_sess_` + 32 字节 crypto/rand 的 base64url（43 字符）；`GenerateRandomToken(n)` 为通用随机令牌。

## 动态策略与 Reload

```go
// casbin_policy 行：ACLPolicyID="" 表示全局域 "*"；ptype=p 用 v0..v3，ptype=g 用 v0/v1。
rows := []auth.PolicyRow{
    {ACLPolicyID: "", PType: "p", V0: "role:admin", V1: "*", V2: "*", V3: "allow"},
    {ACLPolicyID: "acl_1", PType: "p", V0: "role:reviewer", V1: "knowledge/*", V2: "publish", V3: "allow"},
}
bindings := []auth.RoleBindingRow{{Subject: "key:key_abc", Role: "reviewer", ACLPolicyID: "acl_1"}}
err := enf.Reload(rows, bindings) // 原子替换全部策略；校验失败时保留旧策略
```

- `Reload` 是“完整替换”：旧规则（包括默认矩阵）会被清掉；需要预置规则时把
  `DefaultPolicyRowsForDomains(domains...)` 的结果并入 rows，或 `Reload` 后调用 `EnsureDomains`；
- `AddPolicy(PolicyRule)` / `AddPolicies` / `RemovePolicy` / `AddRoleBinding` / `RemoveRoleBinding` 支持增量变更；
- `Reload` 遇到非法 ptype、空字段、非法 eft 等返回包裹 `ErrInvalidPolicy` 的错误且不改动现有策略；
- `role_binding.subject` 已带命名空间（`key:`/`user:`/`role:` 等）时原样保留，裸值按 API Key id 自动加 `key:`；
- `g` 域为 `"*"` 的绑定在 Casbin 层覆盖所有域；但当前 M1 的 `EnforcePrincipal` / `Allowed` / `AllowedDomains` 对非 admin principal 仍强制限定在其 `ACLPolicyID` 域内（跨域 fail-closed），admin 保持全局。运行时也尚未从 `role_binding` 表加载动态绑定；
- 并发：读操作 `RLock`，写操作 `Lock`；`Reload` 在锁外构建新 enforcer 后原子换指针。

## 关键常量

- 角色：`RoleRDAgent`、`RoleReviewer`、`RoleWebUser`、`RoleMaintenanceBot`、`RoleAdmin`；
- 动作：`ActionSearch`、`ActionRead`、`ActionPropose`、`ActionPublish`、`ActionApprove`、`ActionConfig`、`ActionMaintain`、`ActionManage`；
- 资源：`ResourceKnowledge`、`ResourceCodeRepo`、`ResourceConfig`、`ResourceIAM`、`ResourceAudit`、`ResourceSystem`、`ResourceKnowledgeDomain`。

## 测试

`go test ./internal/auth`（表驱动）：key 格式/解析、Argon2id PHC 与 key_hash、角色矩阵全组合、域隔离、
显式 deny 覆盖、动态 Add/Remove/Reload、失败 Reload 原子性、scopes 匹配表、Principal/Actor、会话生命周期与过期。

---

## English

# internal/auth — Authentication and Authorization core

Aligned with the Permission Model Detailed Design and the MCP Tools and API Contract Design. Implements:

- API Key: `sean_<kid>.<secret>` generation/parsing (kid=16B, secret=32B, base64url without padding);
- Argon2id PHC hash/verify and `key_hash = <16hex SHA-256(raw_key)>:<phc>` generation/verification/parsing;
- role permission matrix (5 built-in roles, 8 actions, resource patterns) and a Casbin v2-based embedded model;
- `api_key.scopes` allowlist intersected with the Casbin decision;
- `Principal`/`Actor`, `PrincipalFromAPIKey(domain.APIKey)`, and session tokens / in-memory session store.

The package does not access the database; `PolicyRow`/`RoleBindingRow` are neutral mappings for `casbin_policy`/`role_binding` rows. DB rows can be passed to `Reload`, or added directly via `AddPolicy`/`AddRoleBinding`.

## M1 typical usage (direct role decision)

In M1, API keys take effect directly via `api_key.role`; the default role matrix is written per ACL domain:

```go
// At startup: write default role policies for existing ACL domains (admin global rule is always written).
enf, err := auth.NewEnforcerWithDefaults(aclIDs...) // = NewEnforcer(WithDefaultRoles(aclIDs...))

// After creating an ACL, idempotently fill in its default role policies:
err = enf.EnsureDomain(aclID)

// Inspect current policies:
rules := enf.Policies()

// Authorize (equivalent to design Enforce("role:"+p.Role, p.ACLPolicyID, obj, act)):
ok, err := enf.Enforce(auth.RoleSubject(p.Role), p.ACLPolicyID, obj, act)

// Recommended: scopes allowlist intersect Casbin; direct role decision plus key-level explicit deny override:
ok, err = enf.Allowed(p, p.ACLPolicyID, obj, act, tool)

// Pre-filter readable ACL domains (design §6.2; non-admin only gets its bound ACLPolicyID, admin stays global; results keep candidate order and dedupe):
ids, err := enf.AllowedDomains(p, "knowledge/*", []string{"search", "read"}, allACLIDs)
```

`dom` in `Enforce`/`Allowed` is the `acl_policy_id` string (`""` normalizes to `"*"`).
`EnforcePrincipal` evaluates both `key:<id>` (or `user:<id>`) and `role:<Role>` subjects: any deny rejects (a key-level deny can override a role allow); otherwise any allow passes.

**Cross-ACL isolation**: the default role matrix is seeded into every ACL domain, so Casbin role rules alone must not decide cross-domain readability.
A non-admin principal may only access the domain of its own `ACLPolicyID`: `Allowed`/`EnforcePrincipal` deny cross-domain requests outright, and `AllowedDomains` can only return that own domain (empty when the candidate list does not contain it). A non-admin without an ACL binding (empty or `"*"`) is denied (fail closed).
Admin remains global and is not limited by its own `ACLPolicyID`.

## Built-in role matrix (design §4.3)

| Role | Actions | Default obj range |
|---|---|---|
| `rd-agent` | search / read / propose | `knowledge/*`, `code_repo/*` |
| `reviewer` | search / read / propose / publish / approve | `knowledge/*` |
| `web-user` | search / read / propose | `knowledge/*` |
| `maintenance-bot` | search / read / maintain | `knowledge/*`, `system/*` |
| `admin` | all 8 actions | `*` (all domains, global) |

Notes: design §4.3 gives one default obj range per row, so each action of that role applies to all of its obj ranges.
`admin` is a global wildcard rule `p, role:admin, *, *, *, allow`. Requests outside the default matrix are denied by default.
`knowledge_domain` is a resource vocabulary in design §4.2 but is not granted to built-in roles by default (only the admin wildcard covers it).

## API Key and key_hash

```go
key, err := auth.GenerateAPIKey() // key.Raw / key.KID / key.Secret; String() is redacted
stored, err := auth.HashAPIKey(key.Raw) // <fp>:<phc>, length 114 <= varchar(128)
ok, err := auth.VerifyAPIKey(rawHeader, stored) // fingerprint mismatch or bad password -> false, nil

fp := auth.Fingerprint(rawHeader) // 16 hex, used for WHERE key_hash LIKE ?
pattern := auth.KeyHashLookupPattern(rawHeader) // fp + ":%"
kh, err := auth.ParseKeyHash(stored) // kh.Fingerprint / kh.PHC
```

- Default Argon2id: `$argon2id$v=19$m=65536,t=3,p=2$<b64salt>$<b64hash>`, salt 16B, hash 32B, standard base64 without padding;
- The generated `key_hash` is a lowercase 16 hex fingerprint + `:` + PHC; `ParseKeyHash` validates fingerprint length/hex and PHC (version 19, parameter caps to prevent DoS);
- `ParseAPIKey` strictly validates canonical base64url, length and the `sean_` prefix; `HashAPIKey`/`VerifyAPIKey` do not require raw to match the `sean_` format;
- `HashAPIKeyWithRand` / `HashArgon2idWithRand` are for deterministic tests.

## scopes allowlist

`ScopeSet` (`api_key.scopes`, `[]string`) empty/`nil` or containing `"*"` -> no extra restriction; otherwise it can only narrow:

- Entries can be a tool name (`search_knowledge`), `resource:action` (`knowledge:read`, action may be `*`), an action word (`read`) or `*`;
- `scope.Allows(ScopeRequest{Tool, Action, Resource})`; tool names/actions can be completed via the built-in `LookupTool` mapping (`search_knowledge`->search/knowledge, `get_evidence`->read/knowledge, `commit_knowledge`->publish/knowledge, etc.; 14 documented tools);
- `Enforcer.Allowed(p, dom, obj, act, tool)` = `p.Scopes.Allows(...)` && `EnforcePrincipal(...)`;
- M2 tools without an action mapping in the docs (e.g. `analyze_change_impact`) are not in the `LookupTool` table; pass `act` explicitly or use a tool-name entry;
- `ParseScopes([]byte)` rejects non-string members (e.g. `[null]`, `[1]`).

## Principal / Actor / Session

```go
p := auth.PrincipalFromAPIKey(k) // domain.APIKey: ID/Name/Owner/Role/ACLPolicyID/Scopes/Status/ExpiresAt
if !p.IsActive(time.Now()) { /* 401: status != active or now >= expires_at */ }
actor := p.Actor() // audit_log actor_type=api_key / actor=name / subject=key:<id>

store := auth.NewSessionStore(0) // 0 -> DefaultSessionTTL (24h), in-memory, not persisted
sess, err := store.Create(p)
got, ok := store.Get(sess.Token) // expired sessions are deleted and return false
store.RevokeAPIKey(k.ID) // revoking a key immediately clears its web sessions
```

- `Principal.Subject()`: API Key -> `key:<ID>`; user -> `user:<ID>`; system -> `system`;
- `Principal.IsActive(now)`: an API key requires `status == active` and `now < expires_at` (no expiry means unrestricted);
- `ExpiresAt` is `*time.Time`; `PrincipalFromAPIKey` parses the store value with `ParseTimestamp` (RFC3339Nano/RFC3339); unparsable fails closed (treated as expired);
- `EffectiveStatus(now)` can lazily mark an expired active key as `expired`;
- `SessionStore.Get` only validates the session TTL and does not check key status: call `RevokeAPIKey`/`RevokeSubject` on revocation;
- Session token: `sean_sess_` + 32 bytes of crypto/rand base64url (43 chars); `GenerateRandomToken(n)` for generic random tokens.

## Dynamic policies and Reload

```go
// casbin_policy rows: ACLPolicyID="" means the global domain "*"; ptype=p uses v0..v3, ptype=g uses v0/v1.
rows := []auth.PolicyRow{
    {ACLPolicyID: "", PType: "p", V0: "role:admin", V1: "*", V2: "*", V3: "allow"},
    {ACLPolicyID: "acl_1", PType: "p", V0: "role:reviewer", V1: "knowledge/*", V2: "publish", V3: "allow"},
}
bindings := []auth.RoleBindingRow{{Subject: "key:key_abc", Role: "reviewer", ACLPolicyID: "acl_1"}}
err := enf.Reload(rows, bindings) // atomically replaces all policies; keeps old policies on validation failure
```

- `Reload` is a full replacement: old rules (including the default matrix) are cleared: merge `DefaultPolicyRowsForDomains(domains...)` into rows if you need the defaults, or call `EnsureDomains` after `Reload`;
- `AddPolicy(PolicyRule)` / `AddPolicies` / `RemovePolicy` / `AddRoleBinding` / `RemoveRoleBinding` support incremental changes;
- `Reload` returns an error wrapping `ErrInvalidPolicy` for invalid ptype, empty fields, invalid eft, etc., without changing current policies;
- `role_binding.subject` already namespaced (`key:`/`user:`/`role:` etc.) is kept as-is; a bare value is auto-prefixed with `key:`;
- A `g` binding whose domain is `"*"` covers all domains in the Casbin model; however the current M1 `EnforcePrincipal` / `Allowed` / `AllowedDomains` confinement keeps non-admin principals inside their own `ACLPolicyID` (cross-domain fail-closed), while admin remains global. Runtime does not yet load dynamic bindings from the `role_binding` table;
- Concurrency: reads use `RLock`, writes use `Lock`; `Reload` builds the new enforcer outside the lock and swaps the pointer atomically.

## Key constants

- Roles: `RoleRDAgent`, `RoleReviewer`, `RoleWebUser`, `RoleMaintenanceBot`, `RoleAdmin`;
- Actions: `ActionSearch`, `ActionRead`, `ActionPropose`, `ActionPublish`, `ActionApprove`, `ActionConfig`, `ActionMaintain`, `ActionManage`;
- Resources: `ResourceKnowledge`, `ResourceCodeRepo`, `ResourceConfig`, `ResourceIAM`, `ResourceAudit`, `ResourceSystem`, `ResourceKnowledgeDomain`.

## Tests

`go test ./internal/auth` (table-driven): key format/parsing, Argon2id PHC and key_hash, role matrix combinations, domain isolation, explicit deny override, dynamic Add/Remove/Reload, failure Reload atomicity, scopes matching table, Principal/Actor, session lifecycle and expiry.
