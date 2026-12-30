# 接入 API 与 Coding Plan

<!-- markdownlint-configure-file { "MD013": { "tables": false } } -->

[返回使用指南](README.md)

在 AstrLink 中添加 API 提供商后，客户端就可以通过本机网关使用它的模型。接入前，请准备好账号对应的 API 地址、密钥或订阅授权，并确认账号可用的模型。

**API 提供商的模型列表不能为空。**
保存账号信息后，还需要拉取或手动添加模型，该提供商才能处理推理请求。

## 先区分账号类型

同一家厂商的开放平台 API 和编程订阅可能使用不同的地址、密钥和额度。添加时应按实际购买的产品选择类型。

| 账号类型                       | 接入方式                                                 |
| ------------------------------ | -------------------------------------------------------- |
| 厂商开放平台 API               | 通常按用量收费，使用开放平台生成的 API Key               |
| Coding Plan                    | 使用编程订阅专用的密钥和地址，不能假定开放平台密钥也可用 |
| OpenCode Zen / Go              | Zen 为按量付费，Go 为月费订阅，分别选择对应类型          |
| Codex / Claude / Grok 账号订阅 | 选择对应订阅类型，按界面提示完成授权                     |
| GitHub Copilot 订阅            | 确认风险提示后，用 GitHub Device Code 完成授权           |
| Droid 订阅                     | 确认风险提示后，用 Factory Device Code 完成授权          |

Grok 订阅（SuperGrok / Grok Build）通过 xAI Device Code 登录，请求经由 Grok
CLI 代理。它与 xAI 开放平台 API Key 相互独立。

GitHub Copilot 订阅：

- AstrLink 以 OpenCode 的身份登录，GitHub 授权页上请求授权的应用叫 OpenCode。OpenCode 是 GitHub 官方支持的第三方客户端。
- GitHub 仍可能判定经网关的使用违规，请连接你本人的账号。
- Copilot 的模型名用点号（`claude-sonnet-4.6`）。提供商的“模型重定向”里有内置规则，把 Claude
  Code 发的 `claude-sonnet-4-6` 换成
  `claude-sonnet-4.6`，每条都可以关闭或改目标。

Droid 订阅（Factory Pro / Plus / Max）：

- AstrLink 以 Droid
  CLI 的身份登录和转发请求，Factory 登录页上请求授权的应用叫 Droid。
- Factory 只接受系统提示以 Droid 自我介绍开头的请求。AstrLink 会在每个请求的系统提示前加上这一行，你的提示词保持不变、排在它后面。
- “获取模型列表”显示随 AstrLink 版本更新的 Droid 内置目录。实际可用的模型取决于账号和地区。
- 目录隐藏已弃用的模型。获取列表会保留已保存的模型，包括手动添加的 ID。客户端通过
  `/v1/models` 看到的是你配置的模型。
- AstrLink 按模型选择上游协议和托管方。你可以手动添加新模型，也可以在模型菜单里指定上游格式。手动指定的格式优先于内置默认值。
- Factory 仍可能判定经网关的使用违规，请连接你本人的账号。

## 添加提供商

1. 打开 **API 提供商 → 添加 API 提供商**，选择账号类型和厂商。
2. 厂商预设选择账号所在的站点（国内站或国际站），网关类型填写网关地址；然后填写密钥，或完成订阅账号授权。
3. 拉取或手动添加需要使用的模型，核对入口协议，然后保存。
4. 在提供商列表中打开测试窗口，确认模型可以正常回复。操作见[测试 API 提供商与模型](provider-testing.md)。

客户端连接 AstrLink 时，使用的是 **AstrLink 访问令牌**。这里填写的上游 API
Key 仅供 AstrLink 连接 API 提供商使用。

## 按量付费 API

厂商预设不需要填写 API 地址：在 **API 地址**
中选择账号所在的站点即可。只有经反向代理或其他地域接入时，才需要选择
**自定义地址** 并填写。认证方式也由预设决定，只有 **自定义** 类型需要选择。

| 厂商             | 国内站 / 官方地址                                   | 国际站                                                   | 模型列表                                       |
| ---------------- | --------------------------------------------------- | -------------------------------------------------------- | ---------------------------------------------- |
| OpenAI           | `https://api.openai.com/v1`                         | —                                                        | 拉取或手动添加                                 |
| Anthropic        | `https://api.anthropic.com`                         | —                                                        | 拉取或手动添加                                 |
| Vertex AI        | 按项目地区自动生成官方地址                          | —                                                        | 官方目录或手动添加                             |
| Gemini           | `https://generativelanguage.googleapis.com`         | —                                                        | 拉取或手动添加                                 |
| DeepSeek         | `https://api.deepseek.com/v1`                       | —                                                        | 拉取或手动添加                                 |
| 千问（百炼）     | `https://dashscope.aliyuncs.com/compatible-mode/v1` | `https://dashscope-intl.aliyuncs.com/compatible-mode/v1` | 手动添加                                       |
| Kimi（Moonshot） | `https://api.moonshot.cn/v1`                        | `https://api.moonshot.ai/v1`                             | 拉取或手动添加                                 |
| 智谱 GLM         | `https://open.bigmodel.cn/api/paas/v4`              | `https://api.z.ai/api/paas/v4`                           | 手动添加                                       |
| MiniMax          | `https://api.minimax.cn/v1`                         | `https://api.minimax.io/v1`                              | 拉取或手动添加                                 |
| 豆包（火山方舟） | `https://ark.cn-beijing.volces.com/api/v3`          | —                                                        | 手动添加模型 ID 或以 `ep-` 开头的推理接入点 ID |
| xAI（Grok）      | `https://api.x.ai/v1`                               | —                                                        | 拉取或手动添加                                 |
| OpenCode Zen     | `https://opencode.ai/inference/v1`                  | —                                                        | 拉取或手动添加                                 |

“拉取”是否成功取决于提供商是否支持模型发现接口，以及账号是否有权限。无法拉取时，请按控制台中的实际模型 ID 手动添加。

OpenCode Zen 和 Go 的每个模型只接受一种格式：Responses、Anthropic
Messages、Chat 或 Gemini。AstrLink 按模型选择格式。已保存的 `…/zen/v1` 和
`…/zen/go/v1` 地址照常可用，请求会发往 `/inference` 下对应的路径。

百炼的国内站为北京地域，国际站为新加坡地域，密钥需与地域或业务空间匹配。

## Vertex AI

选择 **Vertex AI**，使用 Google
Cloud 服务账号 JSON 接入 Gemini、Claude 和 OpenAI 兼容对话模型，支持普通回复、流式回复和工具调用。

1. 在 Google Cloud 项目中启用结算和 Vertex AI
   API，为服务账号授予所需权限，并开通要使用的模型。详见[服务账号认证](https://cloud.google.com/vertex-ai/docs/authentication)。
2. 粘贴服务账号 JSON 或选择 JSON 文件，核对项目 ID 和地区。识别后显示账号和密钥项目，私钥内容会隐藏。地区默认
   `global`，请按模型支持范围填写；API 地址自动生成，不支持自定义域名。编辑时可以继续使用已保存的密钥，点击“更换”后输入新密钥。
3. 拉取或手动添加模型，核对入口协议后保存并测试。拉取的是官方目录，不代表项目已开通模型或该地区有可用配额；找不到模型时可手动添加。

| 模型类型            | 填写的模型 ID                                 | 原生协议 |
| ------------------- | --------------------------------------------- | -------- |
| Gemini              | 官方 `gemini-…` ID                            | Gemini   |
| Claude              | Vertex 官方 `claude-…` ID，按要求保留 `@日期` | Messages |
| OpenAI 兼容对话模型 | 官方 `publisher/model` ID                     | Chat     |

客户端模型名不同时，用 **模型重定向**
映射到官方调用 ID，不要直接照搬其他平台的 Claude 名称。

在 **入口协议**
中选择原样转发，或转换为 Gemini、Messages、Chat。Responses 必须转换，新建时默认转换为 Gemini；转换不可用时不默认开启。

原样转发仍由网关完成 Vertex 认证和路径适配。

模型默认 **按入口协议设置**。在 **支持模型**
中指定格式后，模型格式优先；改回“按入口协议设置”即可恢复入口配置。模型 ID 必须符合所选协议，不会自动改名或切换协议。

连接测试逐模型使用指定格式，未指定时按官方模型 ID 选择原生协议，无法识别时需先指定格式。测试只验证原生连通性，不执行入口转换。

Gemini 3 工具调用建议使用 Gemini 原生入口。当前 Chat / Responses ↔
Gemini 转换不保留 `thoughtSignature`，后续调用可能失败；使用 Vertex
Chat 接口时，客户端需原样保留
`extra_content.google.thought_signature`。其他转换限制见下文。

选择 Express API
Key 认证，输入密钥并手动添加 Gemini 模型 ID。该模式使用全球端点，无需填写项目和地区。

Chat、Responses 和 Messages 入口需转换为 Gemini，可选协议取决于本地转换引擎。切换认证方式需要输入对应的新凭据。

已保存的服务账号配置如果没有单独的项目和地区字段，请求会从密钥读取项目、从 API 域名判断地区。打开官方端点的配置时，编辑器会填入这两个字段。

暂不支持 ADC、自部署模型端点、Embedding 或独立图像/音视频接口。

## Coding Plan

| API 提供商          | 国内站 / 官方地址                             | 国际站                                | 原生入口协议                                             |
| ------------------- | --------------------------------------------- | ------------------------------------- | -------------------------------------------------------- |
| OpenCode Go         | `https://opencode.ai/inference/go/v1`         | —                                     | 按模型选择 Responses、Anthropic Messages、Chat 或 Gemini |
| Kimi Coding         | `https://api.kimi.ai/coding`                  | —                                     | Responses、Anthropic Messages、Chat、Models              |
| GLM Coding Plan     | `https://open.bigmodel.cn/api/coding/paas/v4` | `https://api.z.ai/api/coding/paas/v4` | Responses、Anthropic Messages、Chat                      |
| MiniMax Coding Plan | `https://api.minimax.cn/v1`                   | `https://api.minimax.io/v1`           | Responses、Anthropic Messages、Chat、Models              |

选择站点后即可使用该订阅的全部原生协议，AstrLink 会按请求协议切换到厂商对应的路径。已保存的厂商 Claude
Code 地址（如 `…/anthropic`）同样有效。GLM Coding Plan 的 Chat 请求固定发往
`/api/coding/paas/v4`，以免消耗开放平台余额；Responses 请求发往智谱统一的
`/api/v1`。

使用订阅控制台提供的凭据，并核对当前套餐支持的模型。API 提供商预设不会改变你的订阅权益或额度。

## New API 和自定义网关

选择 **New API** 或对应兼容类型，填写网关地址和该网关颁发的 API
Key。支持模型和协议取决于网关实际配置，不能仅凭预设判断所有接口都可用。

选择 **New API**
类型时，列表的「订阅额度」列会显示该密钥的已用和剩余额度，按网关公布的额度单位折算为美元。New
API 限制了额度查询频率，因此：

- 数据最多缓存 5 分钟。点击列表上方的刷新按钮会立即重新查询，10 秒内重复点击沿用上次的结果；修改密钥后也会重新查询。
- 刷新失败时，该行保留上次读取的额度并标注「额度刷新失败」。
- 网关提示查询过于频繁时，AstrLink 会暂停查询该网关，并提示多久后可以再刷新。

## 选择客户端协议

在入口协议配置中核对客户端所需的接口。原样转发要求上游支持同一种接口；上游格式不同的情况下，可选择界面中可用的协议转换。

例如，Gemini API 预设允许通过 OpenAI Chat
Completions 接口调用，由 AstrLink 转换为 Gemini 请求。协议转换可能无法保留所有厂商专有参数；遇到工具调用或推理参数不兼容时，先尝试该提供商的原生接口。

同一个提供商的模型格式不一致时，可以在 **支持模型**
里给单个模型设置上游格式。鼠标移到模型上点「指定格式」；要一次设置多个模型，点「多选」，勾选后再点「指定格式」：

- 默认是「按入口协议设置」，按入口协议的设置转发。
- 设为 Responses、Messages、Chat 或 Gemini 后，模型名旁边会显示「Gemini 格式」这样的标签。这个模型的请求从任一入口进来，都会转换成该格式发出。格式相同时原样转发。
- 这时入口协议只决定哪些客户端能接入。Gemini 模型设为 Gemini 后，不开 Gemini 入口，Codex 也能通过 Responses 使用它。
- OpenCode、GitHub
  Copilot 和 Droid 已内置每个模型的格式，菜单里显示为「默认（Gemini）」这样的形式。手动设置会替代内置值。
- New
  API 拉取模型时，网关标明某个模型只用 Responses、Messages 或 Gemini 中的一种，新加入的这个模型会自动填上该格式。
- New API 只标 Chat 的模型保持「按入口协议设置」。已有的设置保持不变。

切换提供商类型后，请重新检查模型和协议设置。已有提供商不会因为预设更新而自动覆盖保存的配置。

## 排查接入失败

| 问题       | 检查内容                                                                 |
| ---------- | ------------------------------------------------------------------------ |
| 401 / 403  | 账号、密钥、站点或地域，以及 API / Coding Plan 类型是否对应              |
| 模型不可用 | 模型 ID、账号权限和 AstrLink 中的模型列表；火山方舟可能需要推理接入点 ID |
| 协议不支持 | 客户端接口与提供商入口配置是否匹配，是否需要启用可用的协议转换           |
| 连接失败   | 提供商地址、系统代理，以及请求记录中的具体失败原因                       |

客户端连接步骤见[首页](../../README.zh-CN.md#开始使用)，网关端口与代理设置见[桌面设置](../../apps/desktop/README.md)。
