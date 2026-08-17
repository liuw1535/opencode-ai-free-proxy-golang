# opencode-ai-free-proxy-golang

一个基于 **Go** 的本地 OpenAI 兼容代理服务器。它把标准 OpenAI 格式的 `/v1/chat/completions` 请求转发到 **opencode.ai 的 Zen 免费端点**，并精确模仿 opencode CLI 客户端的请求头，从而让任意 OpenAI 兼容客户端（CLI / IDE 插件等）免费用上 opencode 提供的 Claude、Gemini、GPT 系列模型。

本仓库为 opencode-ai-free-proxy（Bun + TypeScript）的 Go 移植版本，源项目见 `../opencode-ai-free-proxy`。

## 特性

- 纯 Go 标准库实现（`net/http`），零第三方依赖，可编译为静态单二进制，**模块化源码**：配置加载器 / 工具函数 / API 处理 / 生命周期分离
- OpenAI 兼容 API：`/v1/chat/completions`（SSE 流式透传）、`/v1/models`（代理 + 过滤 + 缓存）
- 精确伪造 opencode CLI 请求头（`user-agent`、`x-opencode-client`、`x-opencode-request/session`）
- 可选本地 API Key 鉴权（未设置则完全开放）
- CORS 全开，支持浏览器 / 跨源客户端直接调用
- 请求体大小上限保护（默认 100 MB，超限返回 413）
- 模型列表 TTL 缓存，上游故障时自动降级返回旧缓存
- 配置支持 JSON 文件 + 环境变量双重覆盖

## 快速开始

要求：[Go](https://go.dev) >= 1.26

```bash
# 构建
go build -o opencode-proxy ./cmd/opencode-proxy

# 运行（config.json / upstream.json 放当前目录）
./opencode-proxy

# 运行全部测试
go test ./...
```

启动后默认监听 `http://0.0.0.0:3000`。

默认情况下 Go 工具链启用 CGO。如需纯静态单二进制（不依赖任何动态库，可任意拷贝到其他机器直接运行）：

```bash
CGO_ENABLED=0 go build -o opencode-proxy ./cmd/opencode-proxy
```

## 配置

### 本地服务配置 `config.json`

| 字段 | 默认值 | 说明 |
|---|---|---|
| `port` | `3000` | 监听端口 |
| `host` | `0.0.0.0` | 监听地址 |
| `apiKey` | `""` | 客户端鉴权 Key；**为空则不鉴权** |
| `maxBodySizeMb` | `100` | 请求体大小上限（MB） |
| `modelsCacheTtlMs` | `60000` | `/v1/models` 缓存时长（毫秒） |
| `idleTimeoutSeconds` | `255` | 连接空闲超时（秒），`0` 表示禁用；**上限 255**（Bun 限制），超限会自动钳制 |
| `heartbeatIntervalMs` | `5000` | SSE 心跳间隔（毫秒），`0` 表示禁用；心跳可保持长空闲连接不被代理/防火墙断开 |

### 上游配置 `upstream.json`

| 字段 | 默认值 | 说明 |
|---|---|---|
| `zenAuthToken` | `"public"` | Zen 端点鉴权 Token |
| `chatUrl` | `https://opencode.ai/zen/v1/chat/completions` | 对话端点 |
| `modelsUrl` | `https://opencode.ai/zen/v1/models` | 模型列表端点 |

### 环境变量覆盖

所有配置均可用环境变量覆盖，优先级高于 JSON 文件：

`PORT`、`HOST`、`API_KEY`、`MAX_BODY_SIZE_MB`、`MODELS_CACHE_TTL_MS`、`IDLE_TIMEOUT_SECONDS`、`HEARTBEAT_INTERVAL_MS`、`ZEN_AUTH_TOKEN`、`CHAT_URL`、`MODELS_URL`

`config.json` / `upstream.json` 均**可选**：文件缺失时使用内置默认值。

配置优先级为 **环境变量 > 配置文件 > 内置默认值**，按字段级合并：每个字段独立取最高优先级来源，互不影响。

配置在启动时从运行目录（当前工作目录）读取。将编译出的二进制拷贝到其他机器运行时，也需在运行目录放置 `config.json` / `upstream.json`，或全部改用环境变量。

数字字段解析失败（非数字）时回退默认值并输出中文警告；配置文件 JSON 非法时启动报错退出。

## 使用

在任意 OpenAI 兼容客户端中配置：

```
Base URL:  http://localhost:3000/v1
API Key:   （留空，或填 config.json 中设置的 apiKey）
```

### 可用模型

代理**只暴露带 `-free` 后缀的免费模型**，上游列表中的非免费模型会被过滤掉。客户端在 `model` 字段中填写这类模型名即可使用，例如 `deepseek-v4-flash-free`。

通过 `GET /v1/models` 获取当前完整可用列表，常见的有：

- `deepseek-v4-flash-free`
- `mimo-v2.5-free`
- `hy3-free`
- `nemotron-3-ultra-free`
- `nemotron-3.5-lightning-free`
- `laguna-s-2.1-free`

完整列表以 `GET /v1/models` 返回为准。

## 项目结构

```
├── cmd/opencode-proxy/main.go        # 入口：加载配置 + 启动日志/失败分类 + 优雅关闭
├── internal/config/                  # 配置加载器：env > 文件 > 默认值 字段级合并
├── internal/httputil/                # CORS 头 / JSON 响应 / 请求体限读
├── internal/id/                      # generateId 随机 ID
├── internal/models/                  # 免费模型过滤
├── internal/upstream/                # 上游请求头（UA / Bearer）
├── internal/auth/                    # API 鉴权
├── internal/sse/                     # SSE 心跳
├── internal/server/                  # 路由 + /v1/models 代理 + TTL 缓存 + /v1/chat/completions 透传
├── internal/lifecycle/               # 端口冲突诊断与提示 / 优雅关闭
└── scripts/smoke.sh                  # 冒烟测试（构建 + 启动 + HTTP 断言 + 优雅关闭/端口冲突）
```

## 与原 Bun 版本差异

- 端口冲突提示中的 `PORT=<n> bun start` 行仅对原 Bun 项目有效，Go 版请改用 `PORT=<n> ./opencode-proxy`
- 网络层错误文本为 Go 原生（如 `dial tcp ...`），而非 Bun 的 fetch 错误文本
- 上游响应缺少 `content-type` 头时，Go 可能自动嗅探补上该头（原 Bun 版本不会）
- 系统无 `lsof`/`fuser` 时，端口占用检测自动降级为「未能自动检测到占用进程」

## 注意事项

- 代理会伪造 opencode CLI 的请求头以通过 Zen 端点的识别，请合理使用、遵守 opencode 的服务条款
- 长请求默认启用 SSE 心跳（`heartbeatIntervalMs`，5 秒）防止空闲超时；`idleTimeoutSeconds` 默认 255 秒（Bun 上限），若仍遇到响应中断可调大心跳频率或禁用心跳/空闲超时（设为 `0`）
