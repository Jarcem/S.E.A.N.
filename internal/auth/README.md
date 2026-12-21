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

// 预过滤可读 ACL 域（设计 §6.2；results 保留候选顺序并去重）：
ids, err := enf.AllowedDomains(p, "knowledge/*", []string{"search", "read"}, allACLIDs)
```

`Enforce`/`Allowed` 的 `dom` 是 `acl_policy_id` 字符串（`""` 归一化为 `"*"`）。
`EnforcePrincipal` 同时评估 `key:<id>`（或 `user:<id>`）与 `role:<Role>` 两个主体：
任一主体命中 deny 即拒绝（因此 key 级 deny 可覆盖 role allow），否则任一 allow 即通过。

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
- `g` 域为 `"*"` 的绑定为全局绑定（等价于设计文档“全局绑定展开到所有 ACL 域”），`p.dom="*"` 为全局规则；
- 并发：读操作 `RLock`，写操作 `Lock`；`Reload` 在锁外构建新 enforcer 后原子换指针。

## 关键常量

- 角色：`RoleRDAgent`、`RoleReviewer`、`RoleWebUser`、`RoleMaintenanceBot`、`RoleAdmin`；
- 动作：`ActionSearch`、`ActionRead`、`ActionPropose`、`ActionPublish`、`ActionApprove`、`ActionConfig`、`ActionMaintain`、`ActionManage`；
- 资源：`ResourceKnowledge`、`ResourceCodeRepo`、`ResourceConfig`、`ResourceIAM`、`ResourceAudit`、`ResourceSystem`、`ResourceKnowledgeDomain`。

## 测试

`go test ./internal/auth`（表驱动）：key 格式/解析、Argon2id PHC 与 key_hash、角色矩阵全组合、域隔离、
显式 deny 覆盖、动态 Add/Remove/Reload、失败 Reload 原子性、scopes 匹配表、Principal/Actor、会话生命周期与过期。
