# v0.2.2 接口与兼容范围

[管理及中控私网接口](../center.openapi.yaml) · [Worker 接口](../worker.openapi.yaml) · [模型客户端接口](../inference.openapi.yaml)

## 三个入口

- 浏览器管理站：`/` 和 `/api/v1/`。管理员用中控密码登录；同源 `HttpOnly` Cookie 配合 CSRF，登录后会话更新，默认八小时。SSH 另需口令复验及一次票据。开发站与生产站使用不同的 Cookie 名称。
- 模型客户端：`/v1`，独立 `Authorization: Bearer <Mesh 密钥>`，不接受管理员会话。`GET /v1/models` 返回该密钥获准且有可用或忙碌账号支持的模型。`POST /v1/chat/completions` 和 `POST /v1/responses` 只接受 JSON，支持同步或 SSE。该实现是无状态接口子集。
- 节点控制与执行：独立私网监听的 `/internal/v1/`，通过 WireGuard 和双向固定证书认证，默认中控 TCP 18781、节点 TCP 18782。不反代至公网。安装脚本不会创建 WireGuard 对等端。只有带心跳功能的旧 Worker 不能执行模型请求，升级时先中控后节点。

## 客户端

先通过下列只读请求查看实际模型。`MESH_BASE` 应指向中控 HTTPS 地址并以 `/v1` 结尾，`MESH_TOKEN` 由调用端的凭据管理机制提供。

```sh
curl -fsS "$MESH_BASE/models" -H "Authorization: Bearer $MESH_TOKEN"
```

将示例中的 `MODEL_ID` 替换成返回的 `id`。每个推理请求可能产生真实消耗。

```json
{"model":"MODEL_ID","messages":[{"role":"user","content":"你好"}],"stream":true}
```

```json
{"model":"MODEL_ID","input":"你好","stream":false,"store":false}
```

| 项目 | 支持范围 |
|---|---|
| 通用 | 必填 `model` 和对应接口的输入。可选 `stream`、`temperature`、`top_p`、`tools` 等；按 JSON 正文解析。未识别的客户端扩展会忽略，重复键、无效输入及指定内部节点、账号、凭据或上游地址的字段仍拒绝。 |
| Chat 可选 | `max_completion_tokens` 转为 `max_tokens`，两者同时提供时优先后者；`stop` 为字符串或字符串数组；`response_format` 支持 text、json_object 和 json_schema。 |
| 工具选择 | 保留布尔 `parallel_tool_calls`。保留 `tool_choice` 的 auto、required 或函数名；扁平和嵌套 function 对象均转为函数名，缺名称回到 auto。none 同时移除工具声明和选择字段，未识别的选择对象不发往上游。 |
| 流式用量 | Worker 向上游请求流式输出；未传 `stream_options` 时补 `{"include_usage":true}`，显式 false 保留。客户端是否接收流仍取决于客户端的 `stream`。 |
| 推理档位 | 接受 `reasoning_effort`、`reasoningEffort` 及 Responses 的 `reasoning.effort`。按当前 Worker 已有目录取不超过请求的最高支持档，全部更高时使用最低档；未知档位或缺少能力数据时保留请求值。DeepSeek 未指定档位时使用目录默认值或 high；off、none、disabled 关闭推理。 |
| 缓存与客户端选项 | 非空 `prompt_cache_key` 按原值发给上游，不保证缓存命中。Responses 的 `include`、`client_metadata` 由适配器忽略，不发给上游，也不生成加密推理内容。正整数 `max_output_tokens` 转换为 `max_tokens`。 |
| Responses 工具 | `namespace` 内的函数按声明顺序展开，同名函数分配不同名称。指定工具、历史调用、流式及非流式返回共享同一映射；返回时恢复原名和 `namespace`。`web_search`、`web_search_preview`、`image_generation` 声明会被跳过，不执行搜索或绘图。 |
| Chat | 非空 `messages`。文本、文本分块、函数调用及 `tool_call_id` 结果。支持 system、developer、user、assistant、tool。Worker 在发送前将 developer 转成 system，并处理 assistant 历史中的 `reasoning_content` 与 `reasoning`。 |
| Responses | `input` 为文本、单个对象或消息数组，`instructions` 可为字符串、文本片段数组或 null。支持 `input_text`、`input_image`、`output_text`、函数调用和工具结果。`store` 作为客户端偏好忽略。由节点转为单次流式 Chat 请求。 |
| Responses 历史 | 接受带 id、status、phase 的消息及带 namespace 的函数调用。支持字符串、文本块和含图片的工具结果；图片移至后续用户消息。跳过 `reasoning` 和 `item_reference`，客户端需提供完整的消息和工具历史。 |
| 不包含 | 国际版、托管工具执行、通用文件上传、非空 `previous_response_id`、异步任务、持久化会话内容。不能假设所有 SDK 默认选项均受支持。 |
| 请求体 | Mesh 默认不限制推理请求大小。可在「上游配置 → 请求上限」填写正整数 MiB，填 0 关闭。限制包含中控追加的提示词。旧版 Worker 不支持超过 4 MiB 的请求，需同步升级。 |
| 响应与并发 | 不另设单帧、聚合响应大小或并行工具个数上限。单账号默认 3，范围 0–64，0 不限。新版 Worker 不再限制每节点最多 8 个在途。旧 Worker 仍按它上报的容量调度。 |
| 超时 | 上传 300 秒，首帧默认 120 秒（30–600 秒），之后等待上游读取最多 300 秒。新中控和新 Worker 按执行进度续期，不以总时长切断持续输出。旧版混用仍可能有总时限。 |

`X-Session-ID` 仅在相同密钥和模型下提供粘性选择，原账号失效后重新选择。`Idempotency-Key` 以密钥为作用域，会话和幂等标识只允许一个非空值，不额外限制为 128 字节。派单登记成功后 24 小时内重复幂等键返回 409 和原 `X-Request-ID`，不会缓存或重放对话正文。已开始的流若中断，客户端需要检查 Chat 的 `[DONE]` 或 Responses 的 `response.completed`，不能只依据 HTTP 200。请在控制台按请求 ID 核对。

## 国内账号与费用

扫码阶段只接受受信任国内登录域名的 HTTPS `/login` 地址，并核对唯一 `state`。验证地址由发起任务的浏览器在本地生成二维码；账号稳定 ID、访问令牌和刷新令牌不进入管理 API。正式 Worker 使用国内授权站点与国内服务接口，遇到不明确的授权响应会停止流程。此版本仅适配个人积分批次；无企业专属额度接口、国际账号、人工短码登录、旧凭据导入或补偿领取功能。

国内个人账号默认开启扫码后签到及北京时间 09:00、21:00 定时签到。升级后若已过当天计划时间，会检查并补做当日未签任务。可在「账号池 → 签到记录与计划」分别关闭。已签当日不再提交；请求结果不明仅查状态，明确临时失败约 10、40 分钟后分别补签，不跨日。中控保留 90 天记录，界面按账号筛选最近 200 条。旧 Worker 不支持签到时显示「需更新节点」。

中控通过 `X-Mesh-Model-Limits` 声明可解析模型限制详情；新 Worker 对旧中控仍只上报截止时间。建议先升级 Worker 后升级中控，回退反序。

批次优先识别 `DeductionEndTime`（毫秒），否则使用有效的过期时间、套餐结束或周期结束时间。周期包使用周期额度，缺失的数额保持未知。已过期批次不参与选择。`usage.credits` 缺失时不按套餐余额变化、模型牌价或 Token 数估算单次费用。支持最多 18 位小数；有明确用量证据再入账。总览展示当前可核实的有效积分与累计确认消耗，两者不是同一统计口径。

## 如何重现隔离联调

在 Linux amd64 的项目根目录使用普通用户。需支持 `unshare -Urn`、`iproute2`、Python 3.8+，先具备 `web/dist` 和可用的 Go 工具链。

```sh
mkdir -p data/dev
CGO_ENABLED=0 go build -o data/dev/test-center-linux ./cmd/center
CGO_ENABLED=0 go build -tags meshdev -o data/dev/test-worker-linux ./cmd/worker
unshare -Urn python3 -B scripts/mesh-integration.py data/dev/test-center-linux data/dev/test-worker-linux web/dist
python3 -B scripts/verify-release.py dist/v0.2.2 --linux-smoke
```

`meshdev` 是专用于隔离联调的编译标签。测试程序将协议请求定向到私有网络命名空间内的模拟服务，使用新建密码、证书与临时数据库。不要将测试程序放在发布目录或连接任何真实账号。正式打包会清空构建标签；校验脚本再次检查二进制不含模拟地址。联调覆盖上游协议样例，不能代替对真实登录站点、手机扫码成功率、账户额度、模型权限或真实账单的验证。
