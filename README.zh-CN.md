<!-- markdownlint-configure-file {
  "MD013": { "tables": false, "code_blocks": false },
  "MD033": {
    "allowed_elements": [
      "a",
      "br",
      "details",
      "em",
      "h1",
      "img",
      "p",
      "picture",
      "source",
      "strong",
      "summary"
    ]
  },
  "MD041": false
} -->

<p align="center">
  <img src="assets/branding/astrlink-logo.png" alt="AstrLink" width="84" />
</p>

<h1 align="center">AstrLink</h1>

<p align="center">
  <a href="README.md">English</a> ·
  <strong>简体中文</strong> ·
  <a href="README.ja.md">日本語</a>
</p>

<p align="center">
  <a href="https://github.com/Calcium-Ion/AstrLink/releases"><img
    src="https://img.shields.io/github/v/release/Calcium-Ion/AstrLink?label=Release&color=0969da"
    alt="GitHub Release"
  /></a>
  <a href="https://hub.docker.com/r/calciumion/astrlink"><img
    src="https://img.shields.io/docker/v/calciumion/astrlink?sort=semver&label=Docker&color=2496ed"
    alt="Docker Image"
  /></a>
  <a href="LICENSING.md"><img
    src="https://img.shields.io/badge/License-Apache--2.0%20%2F%20AGPL--3.0-2da44e"
    alt="License: Apache-2.0 / AGPL-3.0"
  /></a>
  <a href="https://awesomensgo.dev/apps/astrlink"><img
    src="https://awesomensgo.dev/badge.svg"
    alt="Listed on Awesome NSGo"
    height="20"
  /></a>
</p>

<p align="center">
  <strong>面向 AI Agent 的本地隐私网关。</strong><br />
  请求离开设备前先在本地检测、脱敏敏感内容并按需还原响应，同时统一管理订阅、API、模型路由、客户端配置与跨
  Agent 协作。
</p>

<p align="center">
  <a href="#安装">安装</a> ·
  <a href="#开始使用">开始使用</a> ·
  <a href="#功能">功能</a> ·
  <a href="#docker-服务端">Docker 服务端</a> ·
  <a href="#文档">文档</a>
</p>

<picture>
  <source
    media="(prefers-color-scheme: dark)"
    srcset="assets/screenshots/requests-dark.zh-CN.jpg"
  />
  <source
    media="(prefers-color-scheme: light)"
    srcset="assets/screenshots/requests-light.zh-CN.jpg"
  />
  <img
    alt="AstrLink 实时请求界面（模拟数据）"
    src="assets/screenshots/requests-light.zh-CN.jpg"
  />
</picture>

<p align="center">
  <em>
    实时请求监控，随 GitHub 浅色/深色主题自动切换（界面中的账号、用量与内容均为模拟数据）。
  </em>
</p>

## 功能

### 本地隐私保护与隐私输入

- 请求发往上游前，通过内置规则、自定义正则或本地隐私模型（AstrLink
  Guard，支持 Apple Silicon Core ML 与 Windows
  DirectML）检测密钥、邮箱、手机号等敏感信息，按策略提醒、拦截或替换为占位符。
- 启用响应还原后，模型返回的占位符在本地恢复为原值，Agent 可以继续执行工具与后续步骤。
- Agent 执行命令（SSH、sudo）、填表或调用 API 需要密码与密钥时，通过“隐私输入”与本地凭据审批在独立窗口核对接收方后填入并注入，明文不进入模型上下文。
- 请求正文捕获默认关闭；查看已记录的原文支持锁屏与 macOS Touch ID 保护。

### 订阅与 API 统一接入

- 接入 Codex、Claude、Grok 订阅（支持多账号与套餐管理），以及 OpenAI、Anthropic、Gemini、Google
  Vertex AI、DeepSeek、千问、Kimi、GLM、MiniMax、豆包、xAI、Coding Plan 与 New
  API 等兼容网关。
- HTTP API 支持多密钥池；首次打开可导入本机已有 Agent 的提供商配置。

### 多协议与路由

- 暴露 OpenAI Responses（含 WebSocket）、Chat Completions、Anthropic
  Messages 与 Gemini 接口，并按上游能力转换协议。
- 支持 `astrlink/auto`
  本地分类自动路由、模型重定向、优先级与故障切换、会话粘性，以及独立配置的搜索与图片服务（如 Exa、Keenable）。

### Agent 协作与插件

- 一键写入 Claude Code、Claude Desktop、Codex、Gemini
  CLI、OpenCode、Pi、DimAgent、Paseo 等二十余种客户端配置，并可安装诊断 MCP 与技能。
- 通过 ACP
  Link（`acpl`）与 MCP 按角色将任务委托给本机或远程 Agent，支持并行分工。
- 插件平台兼容 New
  API 插件格式，同时支持 AstrLink 扩展插件、插件市场与本地目录安装。

### 观测记录与多端形态

- 查看实时并发会话、子 Agent 分支、工具调用轨迹、重试原因、Token 用量与估算费用。
- 在「我的设备」中通过 AstrLink
  Connect 同步多台设备的配置并远程更新应用，也可自建中继
  [astrlink-relay](https://github.com/Calcium-Ion/astrlink-relay/blob/main/README.zh-CN.md)。
- 提供 macOS、Windows、Linux 桌面端（托盘面板、macOS 额度小组件、桌宠），以及内置 Web 控制台的 Docker 服务端镜像。

## 安装

从 [GitHub Releases](https://github.com/Calcium-Ion/AstrLink/releases)
下载桌面安装包：

| 平台    | 安装包与系统要求                                              |
| ------- | ------------------------------------------------------------- |
| macOS   | Apple Silicon / Intel `.dmg`（macOS 13.4 及以上，已签名公证） |
| Windows | x64 `.exe` 安装程序                                           |
| Linux   | x64 `.deb`（Debian 12 及兼容发行版）、`AppImage`、`.tar.gz`   |

也可以用脚本安装最新正式版（下载后自动校验 SHA-256）：

```sh
# macOS / Linux (x64)
curl -fsSL https://github.com/Calcium-Ion/AstrLink/releases/latest/download/install.sh | sh
```

```powershell
# Windows (x64 PowerShell)
irm https://github.com/Calcium-Ion/AstrLink/releases/latest/download/install.ps1 | iex
```

### Docker 服务端

需要在服务器部署或局域网共享时，可运行多架构镜像
`calciumion/astrlink:latest`（`linux/amd64`、`linux/arm64`），同一端口同时提供推理 API 与 Web 控制台：

```sh
docker compose up -d
```

启动后打开 `http://127.0.0.1:8317` 进入 Web 控制台并设置管理密码。配合远程 ACP
worker 运行见 [docker-compose.acp.yml](docker-compose.acp.yml)。

> 本地隐私模型与分类模型权重不含在安装包和镜像中，按需在应用内下载或导入。从源码运行与构建见
> [CONTRIBUTING.md](CONTRIBUTING.md)。

## 开始使用

1. **接入提供商**：打开 AstrLink 后，可在引导页导入本机已有 Agent 配置，或进入“提供商”添加订阅/API 并拉取模型。模型列表为空的提供商不会处理推理请求。
2. **连接 Agent**：在“令牌”或“Agent 工具”中选择已安装的客户端一键写入配置。其他客户端按下方参数手动接入（实际端口以界面显示为准）。
3. **按需开启安全与路由**：在“安全”中选择规则或本地隐私模型，先用“试运行”确认脱敏效果；在“路由”配置自动路由、重定向与故障切换。发一次请求，在“请求”页确认命中的提供商与模型。

<details>
<summary>手动接入参数与协议路径</summary>

默认地址为
`http://127.0.0.1:8317`，端口占用时会自动改用空闲端口。以 OpenAI 兼容客户端为例：

- **Base URL**：`http://127.0.0.1:8317/v1`
- **API Key**：在“令牌”中创建的 AstrLink 访问令牌
- **Model**：提供商模型列表中的模型 ID，或已启用的重定向规则名

| 接口格式                | 请求路径                                 |
| ----------------------- | ---------------------------------------- |
| OpenAI Responses        | `/v1/responses`                          |
| OpenAI Chat Completions | `/v1/chat/completions`                   |
| Anthropic Messages      | `/v1/messages`                           |
| Gemini                  | `/v1beta/models/{model}:generateContent` |

</details>

## 更多截图

点击图片可查看原图，账号、用量、费用和请求内容均为模拟数据。也可查看[窄窗口效果](assets/screenshots/requests-compact.zh-CN.jpg)。

| 概览                                                                                                              | 提供商                                                                                                                                        |
| ----------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| [![概览：模拟用量数据](assets/screenshots/overview.zh-CN.jpg)](assets/screenshots/overview.zh-CN.jpg)             | [![提供商：模拟账号、额度、费用与性能](assets/screenshots/providers.zh-CN.jpg)](assets/screenshots/providers.zh-CN.jpg)                       |
| **隐私保护**                                                                                                      | **请求详情**                                                                                                                                  |
| [![隐私保护：本地检测与响应还原设置](assets/screenshots/privacy.zh-CN.jpg)](assets/screenshots/privacy.zh-CN.jpg) | [![请求详情：展开的工具调用、Agent 回复与性能统计](assets/screenshots/request-detail.zh-CN.jpg)](assets/screenshots/request-detail.zh-CN.jpg) |

## 文档

| 文档                                                                                                  | 说明                                                                                     |
| ----------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------- |
| [使用指南](docs/guides/README.md)                                                                     | 按量付费与 Coding Plan 接入、模型测试、Responses WebSocket、会话复用、费用估算与续传兼容 |
| [桌面设置](apps/desktop/README.md)                                                                    | 网关端口、系统代理、托盘面板、隐私模型安装与诊断工具                                     |
| [自建中继（astrlink-relay）](https://github.com/Calcium-Ion/astrlink-relay/blob/main/README.zh-CN.md) | 开源加密中继服务，支持 Docker Compose 与 systemd 自托管 AstrLink Connect                 |
| [插件 API](docs/plugins/plugin-api.md)                                                                | 编写与发布 New API 兼容插件及 AstrLink 扩展插件                                          |
| [Core 说明](core/README.md)                                                                           | 独立运行 `astrlink-core`、`astrlink-mcp` 与命令行参数                                    |
| [convo 模块](convo/README.md)                                                                         | 无状态 LLM 流量的会话与用户轮次识别库                                                    |
| [参与开发](CONTRIBUTING.md)                                                                           | 开发环境、源码运行、测试与三端打包                                                       |

## 常见问题

<details>
<summary>展开查看常见问题</summary>

- **客户端报认证失败？**确认填写的是有效的 AstrLink 访问令牌。若“请求”页显示上游返回 401 或 403，检查对应提供商的密钥或订阅授权状态。
- **找不到模型或无可用提供商？**检查提供商是否启用、模型列表是否包含该模型、入口协议是否匹配；使用重定向时检查规则及目标模型。
- **启用隐私模型后请求被拒？**检查模型是否已安装完成，并在“请求”页查看错误原因。模型不可用时网关会直接拦截请求，待模型可用后再恢复转发。
- **关闭窗口后客户端还能用吗？**关闭窗口设为“隐藏到托盘”时网关继续运行；退出应用会停止网关。更多说明见[桌面设置](apps/desktop/README.md)。

</details>

## 反馈与许可证

反馈问题请到
[Issues](https://github.com/Calcium-Ion/AstrLink/issues)，附上操作系统、应用版本、复现步骤与脱敏后的错误信息，不要提交密钥、访问令牌或私人请求正文。

AstrLink 自有源码采用 [Apache-2.0](LICENSE)
许可证，第三方组件保留各自许可与署名。Core 链接了采用 AGPL-3.0 的
[RelayKit](https://github.com/QuantumNous/new-api/tree/main/relaykit)，分发包含它的构建或通过网络提供相应服务时须遵守组合许可条款，详见
[LICENSING.md](LICENSING.md)。
