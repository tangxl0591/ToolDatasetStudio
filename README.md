# ToolDatasetStudio

本地训练数据管理工具，为 Google FunctionGemma-270M-IT 准备自定义 Tools 微调数据：
管理 Tool 定义 → 生成训练样本 → 校验审核 → 导出 JSONL 数据集。平台本身不训练模型。

最终形态是一个 Go 单二进制：本地运行起服务，浏览器网页访问（默认 http://127.0.0.1:8080）。
Vue 前端已嵌入二进制，运行机器不需要安装 Node。

> 当前进度：**第二期**（模板生成 + 样本审核）。四期计划见 `doc/需求文档.md`，
> 完整规格见 `doc/原始设计文档.md`，决策与进展见 `doc/记忆文档.md`。

## 环境要求

- 运行：Ubuntu 22.04 / 24.04（linux/amd64，含 VMware 虚拟机），无需 GPU/CUDA
- 构建：Go 1.25+（与 `go.mod` 一致）、Node 20+（含 npm）；仅构建时需要。
  Ubuntu 22.04 可直接用 apt 装官方源里的版本包（默认的 `golang-go` 是 1.18，太旧，
  不要装那个；也不用加 PPA）：

  ```bash
  sudo add-apt-repository universe   # 若尚未启用 universe
  sudo apt update
  sudo apt install golang-1.26-go
  export PATH=/usr/lib/go-1.26/bin:$PATH   # 版本包不改 /usr/bin/go，需把它的 bin 放前面
  go version   # 应显示 go1.26.x
  ```

  Node 没有类似的官方版本包：Ubuntu 22.04 官方源的 `nodejs` 是 12.x，
  太旧（前端 Vite 6 需要 Node 20+），不要直接 `apt install nodejs`。
  想走 apt 路线，用 NodeSource 的 apt 源装 Node 20（服务器在国外，
  国内网络可能慢；装不上时可改从 npmmirror 镜像
  `https://npmmirror.com/mirrors/node/` 手动下 Node 20 的 linux-x64 包）：

  ```bash
  sudo apt install -y ca-certificates curl gnupg
  sudo mkdir -p /etc/apt/keyrings
  curl -fsSL https://deb.nodesource.com/gpgkey/nodesource-repo.gpg.key | sudo gpg --dearmor -o /etc/apt/keyrings/nodesource.gpg
  echo "deb [signed-by=/etc/apt/keyrings/nodesource.gpg] https://deb.nodesource.com/node_20.x nodistro main" | sudo tee /etc/apt/sources.list.d/nodesource.list
  sudo apt update
  sudo apt install -y nodejs
  node -v   # 应显示 v20.x
  npm -v
  ```

  只验收、不改前端时可以先不装 Node：若 `ls web/dist/assets` 有文件，
  说明带了预构建前端，只跑 `make build-server` 即可；若 `web/dist/`
  里只有占位 `index.html`（从 GitHub 克隆的情况），才需要装 Node 后
  跑 `make build`。

## 构建

```bash
make build        # 先构建前端（web/dist），再编译后端
```

产物为项目根目录下的 `./tool-dataset-studio` 单个可执行文件。
也可以分步执行：`make web`（前端）、`make build-server`（后端）。

全新克隆后直接 `make build` 即可：仓库内含 `web/dist/index.html` 占位页，
保证未构建前端时 `go build` 也能通过；`make build` 会用真实前端覆盖它。

注意两种来源的区别：**从 GitHub 克隆的代码不含预构建前端**
（`web/dist/` 构建产物不进仓库），必须 `make build`（需要 Node）；
只有 Luna 交付的源码包里带了预构建的 `web/dist/`，那种情况下
不改前端可以只跑 `make build-server`（不需要 Node）。克隆后若只跑
`make build-server`，打开页面只会看到“前端尚未构建”的占位页。

### 国内网络：配置镜像源

若下载 Go 工具链/依赖超时（`proxy.golang.org` 连不上），先配置国内 GOPROXY
（阿里、腾讯、七牛任选其一），工具链和依赖下载都会走镜像：

```bash
go env -w GOPROXY=https://mirrors.aliyun.com/goproxy/,direct
# 备选：go env -w GOPROXY=https://mirrors.cloud.tencent.com/go/,direct
# 备选：go env -w GOPROXY=https://goproxy.cn,direct
go env -w GOSUMDB=sum.golang.google.cn
```

Go 安装包本身也可从阿里云镜像下载：
`https://mirrors.aliyun.com/golang/` 下的 `go<版本>.linux-amd64.tar.gz`（选 1.25 或更新）。
前端 `npm install` 慢时可换源：`npm config set registry https://registry.npmmirror.com`。

## 运行

```bash
./tool-dataset-studio            # 默认监听 127.0.0.1:8080
# 浏览器打开 http://127.0.0.1:8080
```

- 数据文件放在程序旁的 `data/`（SQLite 数据库）、`exports/`（导出目录），首次启动自动创建并迁移。
- 按 Ctrl+C 安全退出（优雅关闭，先停 HTTP 再关数据库）。
- 也可以指定配置文件：`./tool-dataset-studio -config /path/to/config.yaml`。

## 配置

不提供 `config.yaml` 时使用默认值。需要改监听地址/端口或数据目录时，
把 `config.example.yaml` 复制为程序同目录（或当前目录）的 `config.yaml` 后修改：

```yaml
server:
  host: "127.0.0.1"   # 需要从局域网/宿主机浏览器访问时改为 "0.0.0.0"
  port: 8080
storage:
  data_dir: "data"      # 相对路径相对于配置文件所在目录
  exports_dir: "exports"
generation:
  max_target: 20000     # 单次生成（模板/AI 共用）总目标上限，默认 20000
```

`generation.max_target` 未写或写 0/负数时用默认值 20000，修改后重启程序生效。

默认仅本机可访问；改成 `0.0.0.0` 后同网段设备可通过本机 IP 访问，
请只在可信网络中这样做（当前版本无登录鉴权）。

## Ubuntu 部署与局域网访问

在 Ubuntu 机器上把二进制与 `config.yaml` 放在同一目录，例如
`/opt/tool-dataset-studio/`，`config.yaml` 写：

```yaml
server:
  host: "0.0.0.0"   # 监听所有网卡，同网段设备可访问
  port: 8080
storage:
  data_dir: "data"
  exports_dir: "exports"
```

启动后日志会打印实际监听地址与检测到的局域网访问 URL，例如
`访问地址: http://192.168.1.50:8080`，同网段电脑/手机浏览器打开该地址即可。
也可以手动查本机 IP：

```bash
hostname -I
```

若启用了 UFW 防火墙，需要放行端口（只放行可信网段更安全，
把 `192.168.1.0/24` 换成你的网段）：

```bash
sudo ufw allow from 192.168.1.0/24 to any port 8080 proto tcp
sudo ufw status
```

需要开机自启时可用 systemd，创建
`/etc/systemd/system/tool-dataset-studio.service`：

```ini
[Unit]
Description=ToolDatasetStudio
After=network.target

[Service]
Type=simple
WorkingDirectory=/opt/tool-dataset-studio
ExecStart=/opt/tool-dataset-studio/tool-dataset-studio -config /opt/tool-dataset-studio/config.yaml
Restart=on-failure
RestartSec=3
# 建议改成专用低权限用户，并确保该用户对 data/、exports/ 可写
User=tool-dataset-studio
Group=tool-dataset-studio

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now tool-dataset-studio
sudo systemctl status tool-dataset-studio
journalctl -u tool-dataset-studio -f
```

**安全提醒**：当前版本无登录鉴权。`host: "0.0.0.0"` 后，凡是能连到
该端口的设备都能查看、修改、删除项目与样本。只在可信局域网内开启，
不要做公网端口映射；不需要局域网访问时保持默认 `127.0.0.1`。

## 功能（第一、二、三期 + 数据集导出提前版）

- 项目管理：新建 / 编辑 / 删除（二次确认，级联删除其下 Tools）、搜索、分页
- Tools 管理（项目上下文内）：按类别分组、搜索/类别筛选、新建 / 编辑 / 删除
- Tool 编辑双模式：表单编辑（参数行：名称/类型/必填/描述/枚举）与 JSON Schema 编辑，
  数据互通；表单无法表示的复杂 Schema 会明确提示改用 JSON 模式
- 导入 / 导出 Tools JSON；导入逐条校验并报告成功/失败明细，重名不覆盖；
  导出可选 OpenAI 格式（参数类型小写）或 FunctionGemma 格式（大写）
- 服务端校验：Tool 名须为合法函数标识符且项目内唯一；parameters 须为合法 JSON Schema
  （type 必须为 object、required 须在 properties 中定义等），无效时返回具体错误路径与原因
- 概览页：项目数、Tool 总数、样本总数与待审核/已通过/已拒绝/校验失败/冲突统计
- 模板生成（无需 API Key）：多 Tool、多语言（中文/英文/中英混合，
  比例可配、默认 4:4:2，模板与 AI 生成共用）、目标数量可按总数或
  按每个 Tool（默认每 Tool 10 条，自动换算总目标，单次上限 5000 条；
  AI 生成同样支持）、
  标准命令/口语表达/简短命令/边界值/负样本，参数取值系统化组合，
  支持 `{参数名}` 自定义模板；容量不足或重复时如实报告成功/跳过/失败数
- 样本管理（含数据审核，旧 `/review` 地址重定向到此页并默认待审核）：
  顶部统计（总数/待审核/已通过/已拒绝/草稿/冲突），按
  Tool/状态/语言/来源/类型/关键词/冲突筛选（默认待审核），分页、
  手动新建、编辑后重校验、逐条/批量/全部通过与拒绝、批量删除
- 自动校验与去重：参数按 Tool JSON Schema 校验（错误带路径与中文原因）；
  完全重复跳过；同文本不同调用标记冲突且不能通过；近似重复给出提示
- 冲突与校验失败样本明确标示且不能通过，全部通过时自动跳过并计数
- 负样本：内部保存为 user 文本 + assistant 文本回复（无 tool_calls），
  界面明确标注；数据集导出时转换为 `reject_request` 调用
  （`reason=unsupported_request`，`message` 为原回复文本）
- AI 生成（OpenAI 兼容接口）：系统先定目标 Tool 与参数值，AI 只写用户说法，
  标签不被 AI 改动；支持标准/口语/简短/边界/易混淆意图/缺参数（澄清）/
  不支持请求（拒绝）七种类型，按语言分批请求（每批一种语言）、有界并发、
  生成后语言校验（明显不符丢弃并在任务摘要报告）、进度轮询、失败保留
  已成功样本并可按原配置重试；生成中可点「停止生成」随时停掉
  （不再发新批、在飞请求中断、已生成样本保留，任务标记「已停止」），详见下节
- 数据集导出（提前版）：审核通过样本按比例+固定种子划分，
  导出 zip 包（tools.json + train/validation/test.jsonl + metadata.json），
  格式可选 OpenAI / FunctionGemma，详见下节

## AI 生成配置

在「设置」页配置 AI 服务（OpenAI 兼容协议），保存后点
「测试连接」确认可用，再到「数据生成」页的 AI 生成区发起任务。
模型较弱或不确定够不够用时，点「模型能力测试」：用内置示例串行跑
30 条探针（中文/英文/中英混合各一批，约 1–3 分钟，样本不入库），
报告单批耗时、JSON 解析与语言遵从率，给出够用/勉强/不建议结论
及建议并发与超时（可一键填入，再保存生效）。
API Key 只保存在本机 SQLite 数据库中，读取时只显示掩码，不写入
样本、导出包或日志；请勿把 Key 发到聊天或提交到 Git。

两种常见填法：

| 场景 | Base URL | 模型名 | API Key |
|---|---|---|---|
| DeepSeek 官方 | `https://api.deepseek.com` | 账户实际提供的模型名（如 `deepseek-flash`） | 填你的 DeepSeek Key |
| cc-switch 本地代理 | `http://127.0.0.1:15721/v1`（端口以 cc-switch 显示为准） | cc-switch 中配置的模型名 | 代理未开鉴权时留空 |

注意：

- Base URL 末尾斜杠可有可无，不要填到 `/chat/completions` 或 `/responses`
  （误填会自动剥掉）；若测试连接报 404，多半是少了 `/v1` 或模型名与代理配置不一致。
- 平台优先用 Chat Completions 接口（`POST {Base URL}/chat/completions`）；
  若端点不存在，会自动改走 Responses API（`POST {Base URL}/responses`），
  所以 cc-switch 只开 Codex 的 Responses 路由也能直接用，无需改配置。
- 旧模型名 `deepseek-chat`/`deepseek-reasoner` 已于 2026-07-24 停用，模型名以账户或代理实际显示为准。
- 生成策略：系统先定目标 Tool 与参数值（参数均为虚构值），AI 只生成
  用户说法并按编号返回 JSON；结果经校验、去重、冲突预检后入待审核，
  来源标记为「AI 生成」。拒绝/澄清样本的目标分别是项目中的
  `reject_request` / `request_clarification` Tool（缺失时界面禁用对应类型）。

## 数据集导出

在「数据集导出」页操作：选项目、选格式、设划分比例与随机种子、
选每条样本携带的 Tools 范围，预览可导出数与排除原因后导出 zip 包
（也落在程序旁 `exports/` 目录，可在导出历史里重新下载）。

**两种格式区别**：结构完全一致，区别只在 Tool 定义的参数类型大小写。

- **FunctionGemma 格式**：类型大写（`STRING` / `BOOLEAN` / `OBJECT` / `ARRAY` /
  `INTEGER`），可直接喂 FunctionGemma 训练管线（mobile-actions 风格 JSONL）。
- **OpenAI 格式**：标准 JSON Schema 小写（`string` / `boolean` / `object`）。

导出包内容：

- `tools.json`：项目全部 Tool 定义（按所选格式大小写）
- `train.jsonl` / `validation.jsonl` / `test.jsonl`：每行一条样本，
  `{"metadata": "<split>", "tools": [...], "messages": [developer, user, assistant(tool_calls)]}`，
  其中 `arguments` 为 JSON 字符串。负样本转换为 `reject_request` 调用
  （项目需有该 Tool，否则排除并在 metadata 计数）。
- `metadata.json`：格式、比例、种子、Tools 范围、各 split 数量、
  Tool/语言分布、排除计数、生成时间与数据版本。

规则：仅导出审核通过、无冲突、校验通过的样本（导出时按当前 Tool Schema
复检）；按规范化文本分组划分，同一说法不跨集合；固定种子保证同数据
重复导出划分一致。每条样本的 `tools` 可选「目标 Tool + control 工具」
（reject_request / request_clarification，如有）、「目标 + 同类别易混淆 +
control（约 10 个，顺序按种子打乱，`tool_scope=hard`，推荐）」或
「项目全部 Tool」。只带目标 Tool 时模型几乎不用学分辨相似 Tool；
全部带上则每条样本体积随 Tool 数线性膨胀，hard 是中间档。

Tools 页的「导出 JSON」同样可选两种格式，下载文件名带格式标识
（`tools-openai.json` / `tools-functiongemma.json`）。

## API 概览

统一前缀 `/api/v1`，统一响应 `{"data": ..., "error": null}`；
出错时 `error` 含稳定错误码（`VALIDATION_ERROR` / `NOT_FOUND` / `CONFLICT` 等）、
中文消息与字段级 `details`。列表接口返回 `items / total / page / page_size`。

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/stats/overview` | 项目/Tool/样本总数与状态、校验失败、冲突统计 |
| GET/POST | `/projects` | 项目列表（`q` 搜索）/ 创建 |
| GET/PUT/DELETE | `/projects/{id}` | 项目读取 / 更新 / 删除（级联删 Tools） |
| GET/POST | `/projects/{id}/tools` | Tool 列表（`q`、`category` 筛选）/ 创建 |
| POST | `/projects/{id}/tools/import` | 导入 Tools JSON 数组，返回逐条结果 |
| GET | `/projects/{id}/tools/export` | 导出全部 Tools（`format=openai\|functiongemma`，加 `?download=1` 直接下载） |
| GET/PUT/DELETE | `/tools/{id}` | Tool 读取 / 更新 / 删除（有关联样本时先返回冲突，`?force=1` 级联删除） |
| POST | `/projects/{id}/generation-tasks` | 创建模板生成任务（同步执行，返回成功/跳过/失败与容量） |
| POST | `/projects/{id}/ai-generation-tasks` | 创建 AI 生成任务（异步执行，前端轮询进度） |
| GET | `/generation-tasks/{id}` | 查询生成任务状态与计数 |
| POST | `/generation-tasks/{id}/retry` | 按原配置重试 AI 生成任务 |
| POST | `/projects/{id}/generation-tasks/{taskId}/cancel` | 停止运行中的 AI 生成（已生成样本保留，终态 `cancelled`；重复取消幂等） |
| GET/PUT | `/settings/ai` | 读取（Key 掩码）/ 保存 AI 服务设置 |
| POST | `/settings/ai/test` | 测试 AI 连接（最小请求，返回成功与否与中文提示） |
| GET | `/projects/{id}/samples` | 样本列表（`tool_id/status/language/source/sample_type/keyword/conflict` 筛选、分页） |
| POST | `/projects/{id}/samples` | 手动新建样本（保存即校验，完全重复返回冲突） |
| PUT/DELETE | `/samples/{id}` | 编辑（重校验）/ 删除样本 |
| POST | `/samples/{id}/validate` | 重新校验样本 |
| POST | `/projects/{id}/samples/batch-review` | 批量 `approve`/`reject`/`revalidate`（勾选样本），逐条返回结果 |
| POST | `/projects/{id}/samples/batch-review-all` | 全部通过/全部拒绝：按筛选条件作用于全部命中样本（不限分页，单次上限 20000 条），冲突/校验失败跳过并计数 |
| POST | `/projects/{id}/samples/batch-delete` | 批量删除勾选样本，逐条返回结果 |
| GET | `/projects/{id}/exports/preview` | 导出预览：可导出数、排除分类、Tool/语言分布 |
| POST | `/projects/{id}/exports` | 创建数据集导出（`format`/`ratios`/`seed`/`tool_scope`） |
| GET | `/projects/{id}/exports` | 导出历史列表 |
| GET | `/exports/{id}` | 导出记录详情 |
| GET | `/exports/{id}/download` | 下载导出包 zip |

导入条目支持 OpenAI 风格 `{"type":"function","function":{...}}`（可附带非标准字段
`category` 以保留分类），也接受扁平风格 `{"name":...,"description":...,"parameters":...}`。
交接格式（带 `kind` / `training_observation` / `runtime_status` 等额外字段、参数类型
大写如 `OBJECT` / `STRING`、无 `category`）可直接导入：额外字段被忽略，类型自动
转小写，分类按 Tool 名称关键词推导（推不出为「未分类」，可在页面改）。单个 Tool
对象（非数组）也能导入。

## 目录说明

```text
ToolDatasetStudio/
├── cmd/server/          # 服务入口（优雅关闭）
├── internal/
│   ├── api/             # REST API、统一响应、SPA 静态服务
│   ├── config/          # config.yaml 加载
│   ├── ai/              # OpenAI 兼容接口客户端（DeepSeek / 本地代理）
│   ├── model/           # GORM 模型（projects / tools / samples / generation_tasks / exports / settings）
│   ├── generation/      # 模板生成引擎 + AI 生成规划/prompt/解析
│   ├── storage/         # SQLite 打开与迁移
│   └── validation/      # 字段、JSON Schema 与样本服务端校验
├── web/                 # Vue 3 + TypeScript + Element Plus 前端
│   ├── src/             # api / layouts / views / components / router
│   ├── dist/            # 前端构建产物（embed 进二进制）
│   └── embed.go
├── data/                # SQLite 数据库（运行时生成）
├── exports/             # 数据集导出包 zip（运行时生成）
├── doc/                 # 需求文档 / 原始设计文档 / 记忆文档
├── config.example.yaml
├── Makefile
└── README.md
```

## 本地开发

```bash
make build-server && ./tool-dataset-studio   # 后端（需 web/dist 存在，占位页即可）
make dev-web                                 # 前端开发服务器 :5173，/api 自动代理到 :8080
```

## 数据备份

备份即拷贝 `data/tool_dataset_studio.db`（建议停服务后拷贝，或连同
`-wal`、`-shm` 文件一起拷贝）。数据库迁移在启动时自动执行。

## 已知限制

- 数据集导出为提前版，第四期再补导出样例预览、Tool 范围细选与全量验收。
- AI 生成支持 Chat Completions 与 Responses 两种协议（自动探测）；
  真实接口质量仍需在本地配置后验收。AI 说法质量取决于所用模型，生成后仍需人工审核。
- 负样本（模板生成）导出统一转换为 `reject_request` 调用；AI 生成的
  拒绝/澄清样本直接以 `reject_request` / `request_clarification` 为目标。
- 无登录鉴权；局域网访问（`host: "0.0.0.0"`）只应在可信网段开启，
  不要暴露到公网。
- 模板生成对布尔/枚举/数值参数覆盖较好；自由文本参数的表达多样性有限，
  可用自定义模板或 AI 生成补充。
- 表单编辑不支持嵌套对象、组合 Schema（anyOf 等）与含逗号的枚举值，
  这类 Schema 请用 JSON 编辑模式（界面会明确提示，不会静默丢数据）。
- 不提供 Docker 部署（项目决策），只交付单二进制 + 源码。
