# 牵丝（qiansi）项目指令

前端位于 `web/`：Svelte 5（runes）+ Vite 8 + Tailwind CSS v4，后端为 Go（标准库 + chi + modernc SQLite），单文件二进制自托管。

## 包管理器（强制）

本项目前端统一使用 **pnpm 11.22.0**，不使用 npm / yarn：

- `web/package.json` 已声明 `"packageManager": "pnpm@11.22.0"`，锁文件为 `web/pnpm-lock.yaml`
- 安装依赖：`pnpm install`
- 添加 / 移除依赖：`pnpm add <pkg>` / `pnpm remove <pkg>`
- 运行脚本：`pnpm run <script>`
- **禁止使用 `npm install` / `npm ci` / `npm run` / `npx` 安装依赖或运行脚本**——锁文件是 pnpm 格式，
  npm 会生成 `package-lock.json` 并破坏 pnpm 的依赖树结构，还会让 CI 与本地构建结果不一致。

## 开发命令（均在 `web/` 下执行）

| 命令 | 说明 |
|------|------|
| `pnpm dev` | 启动 Vite 开发服务器 |
| `pnpm build` | 先跑 svelte-check 再构建前端产物 |
| `pnpm preview` | 预览构建产物 |
| `pnpm check` | Svelte 5 + TypeScript 类型检查 |

## 后端开发（仓库根）

- 构建：`go build ./...`
- 测试：`go test ./...`

## MCP 服务端（约束）

`/mcp` 是给 AI 客户端用的 MCP 端点，实现位于 `internal/mcp/`。
改动前先读 [`.github/MCP.md`](.github/MCP.md)，其中固定了这些约束：

- 读工具任意用；新增（`create_*` / `add_*` / 幂等打卡）直接写入；修改/删除默认 `dry_run=true` 只返回预览，显式 `dry_run=false` 才执行；
- 删除只做软删除（`*Delete`），不提供 `*Purge` 与批量操作；
- 未配置 `QIANSI_TOKEN` 时端点返回 503，不允许默认开放；`QIANSI_MCP_WRITE=0` 可退回纯只读；
- 无状态（无 SSE、无 session），工具只能调用 `internal/store`，禁止在 `internal/mcp` 写 SQL；
- 写前必须校验：日期归一化、金额 > 0、枚举白名单、联系人存在，创建/修改默认查重；
- 修改只覆盖传入字段；事件未传 `expense`/`gift` 时保留原值，显式 `null` 才清除；
- 金额单位统一为「分」，分页有上限，内部错误不外泄；
- 新增工具必须同步更新 `.github/MCP.md` 的工具表与 `internal/mcp/server_test.go`。
