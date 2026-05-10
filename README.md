# ChatGPT Session to CPA / sub2api

## 免费获取 GPT Plus

1. 打开 Bot：https://t.me/SSkyGPTbot?start=noddSYdent
2. 再加入群组：https://t.me/+KReI6g176Mc0YmZh

这是一个基于 Go 的本地 Web 转换工具，用来把 ChatGPT Web 登录后的 session JSON 转换成 `CPA` 或 `sub2api` 可导入的 JSON。

## 来源说明

本项目当前代码基于原始来源仓库改造而来：

- 原始来源仓库：[zhoujunshao-coder/gpt2cpa](https://github.com/zhoujunshao-coder/gpt2cpa.git)

同时，项目早期参考过公开页面版实现思路，并在当前仓库中继续做了本地化和 Go 化改造。

## 本次修改说明

相较于原始来源代码，当前仓库主要做了这些调整：

- 将原先偏前端页面的处理方式改写为 Go 本地服务。
- 新增 Go 后端接口，用于解析 session JSON 并输出 `CPA` / `sub2api` 结构。
- 保留网页操作界面，但前端改为通过 `/api/convert` 调用后端。
- 新增可直接运行的本地可执行程序，方便当作临时工具使用。
- 默认服务端口调整为 `9090`。
- 清理并重写了部分页面与说明文档，便于本地维护和二次分发。

## 使用提示

Plus 账号可以用这种方式导入中转站使用；Free 账号的 `accessToken` 通常不能用于调用对应接口。

ChatGPT Web session 一般不包含 `refresh_token`，因此 `access_token` 过期后通常不能自动刷新。

## 支持输入

支持粘贴或导入 ChatGPT Web session JSON，例如包含这些字段：

- `user.email`
- `accessToken`
- `sessionToken`
- `expires`
- `account.id`
- `account.planType`

程序也会尝试从 `accessToken` 的 JWT payload 中补充邮箱、账号 ID、用户 ID、计划类型和过期时间。

## 输出格式

- `CPA`：生成 Codex CPA auth JSON，包含 `type: "codex"`、`access_token`、`session_token`、`id_token`、`email`、`account_id`、套餐和过期时间等字段。
- `sub2api`：生成兼容 `exported_at / proxies / accounts` 结构的导入 JSON，账号平台为 `openai`，类型为 `oauth`。

如果缺少真实 `id_token`，程序会根据 session 和 access token claims 构造一个可供 CPA 解析的占位 token。

## 本地运行

直接运行：

```powershell
go run .
```

默认监听：

```text
http://127.0.0.1:9090
```

如果你想手动指定端口：

```powershell
go run . -port 9090
```

## 可执行文件

根目录可生成 Windows 可执行文件：

```powershell
go build -o .\gptsession-go.exe .
```

生成后可直接运行：

```powershell
.\gptsession-go.exe
```

浏览器打开：

```text
http://127.0.0.1:9090
```
