# 牵丝的 MCP 服务端：约束与指导

本文件是 MCP 能力的**设计与维护约束**。新增工具、调整协议或排查客户端问题时先读它。
实现位于 `internal/mcp/`，路由挂载在 `internal/api/mcp.go`，端点固定为 `/mcp`。

## 1. 定位

把牵丝的数据面暴露给支持 MCP 的 AI 客户端（Claude Code、Codex、Cursor 等）：
读联系人、往来、账目、提醒；新增记录；修改与删除则先 dry-run 预览、确认后再执行。

它不是对外 API 的替代品：浏览器仍走 `/api/v1/*`，MCP 只服务模型。

## 2. 硬约束（改动前必须满足）

| 约束 | 原因 |
|---|---|
| **修改/删除必须先 dry-run** | 这两类工具默认 `dry_run=true`，第一次调用只读目标、算差异、返回预览，不写库；用户确认后模型再以 `dry_run=false` 调用一次才执行。 |
| **新增不需要 dry-run** | `create_*` / `add_*` 直接写入。多记一条比多走一轮确认更划算。 |
| **删除只做软删除** | 调用 `*Delete`（移入回收站），绝不调用 `*Purge`。彻底删除只留给网页端，且必须由人操作。 |
| **写能力可关闭** | `QIANSI_MCP_WRITE=0` 后所有写工具（含修改/删除）从 `tools/list` 消失，退回纯只读。默认开启（端点已强制令牌）。 |
| **必须配置 `QIANSI_TOKEN`** | 未配置时 `/mcp` 直接 503（fail closed）。MCP 客户端没有浏览器同源保护，默认开放等于把整库读写权限交给同网络的任意进程。 |
| **无状态** | 不分配 `Mcp-Session-Id`，不做 SSE 推送，`GET /mcp` 返回 405。确认流程靠工具参数而不是服务端会话。 |
| **不绕过 store** | 工具只能调用 `internal/store` 的公开方法，禁止在 `internal/mcp` 里写 SQL。软删除、投影、统计口径必须与网页端一致。 |
| **写前校验** | 日期归一化（拒绝 2026-02-30）、金额 > 0、枚举白名单、联系人必须存在；`create_person` / `update_person` 默认查重。 |
| **金额一律用分** | 返回字段名以 `_fen` 结尾，描述里明确写「分」。不要替模型换算成元，避免二次舍入。 |
| **分页有上限** | `limit` 默认 50，工具内夹到 200（时间线 500）。一次拉全库既慢又容易撑爆模型上下文。 |
| **错误不泄露内部** | 参数错误回中文提示；SQLite 等内部错误只记日志，回「查询失败，请检查参数或稍后重试」。 |

## 3. 协议与传输

- 实现：官方 `github.com/modelcontextprotocol/go-sdk`（与全家桶同版本），无状态 + JSON 响应；
  toolDef 的 write/idempotent/destructive 映射为 `ToolAnnotations`（`readOnlyHint` 等）。
  客户端请求需带 `Accept: application/json, text/event-stream`（Streamable HTTP 规范要求）。
- 协议版本：`2025-06-18`，兼容 `2025-03-26`、`2024-11-05`（`initialize` 协商，未知版本回落到服务端版本）。
- 传输：Streamable HTTP，仅 `POST /mcp`，请求与响应都是 `application/json`。
- 方法：`initialize`、`ping`、`tools/list`、`tools/call`；通知（无 `id`）统一回 `202` 空响应。
- 批量请求（JSON 数组）在 `2025-06-18` 已移除，显式返回 `-32600`。
- 工具执行失败放在 `result.isError = true` 的文本里，而不是 JSON-RPC error：模型能读到原因并自行纠正（例如把姓名换成 id）。
- 协议错误（未知方法、参数结构错误）才用 JSON-RPC error，HTTP 状态保持 200。

## 4. 工具清单

### 只读

| 工具 | 用途 |
|---|---|
| `qiansi_search` | 跨联系人/往来/对话/金钱/纪念日的全局检索 |
| `qiansi_list_people` | 联系人列表，支持关键词、等级、圈子、标签、性别、归档筛选 |
| `qiansi_get_person` | 单人档案：基本信息、自定义字段、往来小结、关系边 |
| `qiansi_person_timeline` | 单人时间线 |
| `qiansi_list_events` | 往来列表，支持联系人、关键词、类型、日期筛选 |
| `qiansi_get_event` | 单场往来详情（参与人、开销、礼金、货殖账单） |
| `qiansi_list_transactions` | 金钱往来，支持类型与结清状态 |
| `qiansi_list_memos` | 对话与承诺 |
| `qiansi_list_reminders` | 自定义提醒 |
| `qiansi_dashboard` | 总览统计 |
| `qiansi_meetings` | 见面总览 |
| `qiansi_taxonomy` | 圈子、标签、事件类型、关系类型 |
| `qiansi_global_timeline` | 全局时间线 |

### 新增（直接写入）

| 工具 | 用途 | 幂等 |
|---|---|---|
| `qiansi_add_memo` | 新增一条对话或承诺 | 否 |
| `qiansi_create_reminder` | 新增自定义提醒 | 否 |
| `qiansi_create_person` | 新增联系人，默认查重 | 否 |
| `qiansi_create_transaction` | 新增礼金/借还/开销/其它账目 | 否 |
| `qiansi_create_event` | 新增往来，可带多行开销明细（`expenses`）或单笔 `expense` 与礼金 | 否 |

### 修改（默认 dry-run）

| 工具 | 用途 |
|---|---|
| `qiansi_update_person` | 改联系人字段，未传字段保持不变 |
| `qiansi_update_event` | 改往来；未传 expense/expenses/gift 保留原值，显式 null（或 `expenses: []`）清除 |
| `qiansi_update_transaction` | 改账目字段 |
| `qiansi_update_memo` | 改对话/承诺 |
| `qiansi_update_reminder` | 改提醒 |

### 删除（默认 dry-run，软删除）

| 工具 | 用途 |
|---|---|
| `qiansi_delete_person` | 联系人移入回收站 |
| `qiansi_delete_event` | 往来移入回收站（关联账目不删） |
| `qiansi_delete_transaction` | 账目移入回收站 |
| `qiansi_delete_memo` | 对话移入回收站 |
| `qiansi_delete_reminder` | 提醒移入回收站 |

新增工具时同步更新本表、`server_test.go` 的 `TestToolsList` 以及根 `AGENTS.md` 的约定。

## 5. 写工具的额外规则

### 通用

- 写工具必须标 `write: true`，`tools/list` 里据此回报 `readOnlyHint=false`；
  删除类再标 `destructive: true`，客户端会因此加强确认。
- 工具描述第一句就写明「会写入数据」，并说明写入什么、不会改什么。
- 只调用 store 的公开方法；新增用 `*Create`，修改用 `*Update`，删除用 `*Delete`。
- 写工具失败只影响本次调用（store 的写方法内部已用事务），不要在工具层做补偿写。

### dry-run 两阶段

- 修改/删除工具的参数里必须有 `dry_run`，默认 true：
  - `dry_run=true`（或缺省）：读取目标 → 校验 → 计算 before/after → 返回
    `{dry_run, action, target, changes, note}`，**不写库**；
  - `dry_run=false`：重新读取并执行，返回 `{dry_run:false, action, result, changes}`。
- 预览必须让用户看懂后果：`target` 放 id + 可读名称；`changes` 用 `{field: {from, to}}`；
  删除用 `impact` 说明「移入回收站，可在网页端恢复」。
- 客户端漏传或传错 `dry_run` 类型时一律按 true 处理，宁可多确认一次。
- 没有实际变化时返回 `changes: {}` 与「没有字段需要修改」，不要假装成功写入。

### 修改语义

- **只覆盖传入的字段**：先 `Get` 当前记录，再用参数逐字段覆盖，未传字段保留原值。
  这是与网页端 PUT 整行覆盖最大的区别，不能直接把手里的半截结构体丢给 `Update`。
- 事件要单独处理关联账目：未传 `expense` / `expenses` / `gift` 时从当前事件还原，否则 `EventUpdate`
  会把认领的开销明细/礼金清掉；显式传 `null`（或 `expenses: []`）才表示清除。
  开销优先用 `expenses` 数组分笔（晚饭、门票各一条），单笔 `expense` 仅作兼容。
- 修改后重新跑与新增同一套校验（日期、金额、枚举、查重），不要假设旧值一定合法。
- 生日变更后调用 `SyncBirthdayAnniversary`，失败只回 warning，不回滚联系人本身。

### 删除语义

- 一律软删除（`*Delete`），不提供 `*Purge` 与批量删除。
- 删除联系人不会连带删除其往来/账目（与网页端口径一致），预览里要写清楚。
- 已删除的记录再次 dry-run 会得到「不存在」，这是预期行为。

## 6. 客户端配置

先设置令牌并重启服务：

```bash
QIANSI_TOKEN=$(openssl rand -hex 32) qiansi
```

通用 MCP 配置（Streamable HTTP / HTTP transport）：

```json
{
  "mcpServers": {
    "qiansi": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp",
      "headers": { "Authorization": "Bearer <你的 QIANSI_TOKEN>" }
    }
  }
}
```

Claude Code：

```bash
claude mcp add --transport http qiansi http://127.0.0.1:8080/mcp \
  --header "Authorization: Bearer $QIANSI_TOKEN"
```

只读部署（不暴露任何写工具）：

```bash
QIANSI_MCP_WRITE=0 QIANSI_TOKEN=... qiansi
```

注意：

- 不要用 `npx mcp-remote` 之类的 stdio 桥接再套一层；端点本身就是 HTTP。
- 客户端地址写 `/mcp`，不要带尾斜杠；`/mcp/` 虽然也由 MCP 处理，但部分客户端会把它当普通路径。
- 反向代理需把 `/mcp` 原样转发给后端（不能交给静态站点/SPA 兜底），透传
  `Authorization`、`Content-Type`、`MCP-Protocol-Version`，并允许 `POST`。
- 浏览器直接打开 `/mcp` 看到 405 或 503 是正常的：它不是页面，只服务 POST。
- 503 表示进程没读到 `QIANSI_TOKEN`（fail closed），先确认环境变量真的进了容器。
- 令牌等同整库读写权限，按密码保管；轮换后重启进程生效。

## 7. 测试要求

`go test ./internal/mcp/` 必须覆盖：

- 无令牌时 503、错误令牌 401；
- `initialize` 的版本协商（已知版本原样回、未知版本回落）；
- `tools/list` 的 schema、只读/写/删除工具的注解区分；
- `QIANSI_MCP_WRITE=0` 对应 `allowWrite=false` 时写工具不出现；
- 每个新增工具至少一条「正常写入 + 落库可见」与一条「参数错误被拒」；
- 修改/删除：默认 dry-run 不落库、`dry_run=false` 才落库、预览含 before/after；
- 修改只覆盖传入字段（账目金额、往来开销等未传字段保持不变）；
- 传输守卫：GET 405、非 JSON 415、批量 400、坏 JSON 400。

## 8. 刻意不做

- **不提供彻底删除**：`*Purge` 只留给网页端回收站，MCP 永远只做软删除。
- **不做批量操作**：一次改/删多条容易在确认环节漏看，宁可让模型逐条调用。
- **不提供 resources / prompts**：牵丝的数据是结构化查询，工具比资源模板更直接。
- **不做 SSE 与采样**：无长连接、无服务端主动请求，部署面越小越好。
- **不引入 MCP SDK**：协议面只有四个方法，手写 JSON-RPC 约 300 行，换来零依赖与完全可控的错误文案。
