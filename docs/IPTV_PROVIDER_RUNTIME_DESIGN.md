# IPTV Provider 定义与运行时重构设计说明

## 1. 背景

当前工程已经验证了从抓包数据中学习 IPTV 接口、整理运营商配置、执行频道/节目单/直播/回放接口的基本可行性。但现有 Python 原型更适合作为需求验证工具，不适合作为最终集成到 `../iptv` 工程中的运行时。

`../iptv` 当前主要消费已经生成好的 `playlist.json` 和 `epg.xml`，用于转码、呈现和播放。后续需要把抓包分析、接口定义、接口验证、发布执行能力整合到 `../iptv` 中，形成完整的 Provider 定义与运行时体系。

新的技术路线采用：

- Go 作为稳定运行时、HTTP 客户端、缓存、服务 API、调度和发布层。
- JavaScript 作为运营商 Provider 定义语言。
- Go 内嵌 JavaScript 引擎执行 Provider JS。
- LuCI 管理界面提供学习、修改、验证、发布流程。

整体目标不是构建通用工作流平台，而是构建面向 IPTV 业务的 Provider 定义与执行引擎。

## 2. 总体目标

系统需要支持以下流程：

```text
学习 -> 修改 -> 验证 -> 发布
```

### 2.1 学习

从抓包文件或已有请求记录中识别：

- 有效业务 API。
- 请求 method/path/query/header/body。
- 响应样例。
- 频道、节目单、直播、回放等接口特征。
- 鉴权、初始化、设备参数、用户参数等上下文。

学习结果保存为中间 catalog 数据。

### 2.2 修改

define 阶段根据 catalog 推理生成 Provider JS 初稿，用户可以在 LuCI 中编辑。

修改阶段需要支持：

- 编辑 Provider JS。
- 编辑全局模型参数。
- 查看标准 API 定义。
- 查看抓包识别出的接口代码片断。
- 从代码片断复制或插入接口调用代码。
- 新增自定义 API。

### 2.3 验证

验证 Provider JS 是否可以正确执行：

- 频道列表。
- 单频道节目单。
- 全频道节目单。
- 直播播放地址。
- 回放播放地址。
- 生命周期初始化。
- 用户自定义 API。

### 2.4 发布

验证通过后发布 Provider 定义，使运行时服务加载并对外提供稳定 API。

发布后可生成：

- `playlist.json`
- `epg.xml`
- Provider 元数据
- 对外 HTTP API 服务

## 3. 标准 IPTV API

Provider 需要至少实现 4 类稳定标准 API。

### 3.1 channels

获取频道列表。

```javascript
async function channels(ctx, input) {
  return []
}
```

输出应归一化为频道数组：

```json
[
  {
    "id": "cctv1",
    "name": "CCTV1高清",
    "logo": "",
    "group": "央视",
    "raw": {}
  }
]
```

### 3.2 epgs

EPG 需要区分两个真实使用场景。

#### 3.2.1 单频道节目单

用于按需查询某个频道的节目单。

```javascript
async function channelSchedule(ctx, input) {
  return {
    channel: input.channel,
    programs: []
  }
}
```

输入：

- `channel`
- `channelId`
- `date`
- `days`

#### 3.2.2 全频道节目单

用于批量生成 `epg.xml`。

```javascript
async function allSchedules(ctx, input) {
  const channels = await this.channels(ctx, input)
  const schedules = []
  for (const channel of channels) {
    schedules.push(await this.channelSchedule(ctx, { channel }))
  }
  return schedules
}
```

输入：

- `days`
- `limit`，用于测试时限制频道数量。

### 3.3 live

获取直播播放地址。

```javascript
async function live(ctx, input) {
  return {
    url: "",
    headers: {},
    transcode: false,
    raw: {}
  }
}
```

输入：

- `channel`
- `channelId`

### 3.4 replay

获取回放播放地址。

```javascript
async function replay(ctx, input) {
  return {
    url: "",
    headers: {},
    transcode: false,
    raw: {}
  }
}
```

输入：

- `channel`
- `channelId`
- `time`
- `program`
- `latest`

## 4. Provider JavaScript 定义

Provider JS 是运营商接口定义的核心文件。

示例结构：

```javascript
export default {
  metadata: {
    provider: "example",
    name: "Example IPTV"
  },

  models: {
    operator: {},
    user: {},
    stb: {},
    runtime: {}
  },

  async init(ctx) {
  },

  async exit(ctx) {
  },

  async channels(ctx, input) {
  },

  async channelSchedule(ctx, input) {
  },

  async allSchedules(ctx, input) {
  },

  async live(ctx, input) {
  },

  async replay(ctx, input) {
  },

  customApis: {
  }
}
```

### 4.1 生命周期

抓包中的启动、鉴权、license、token 等接口不应该被隐式重复绑定到每个业务 API 上。

它们应进入生命周期：

```javascript
async init(ctx) {
  await ctx.http.get("/iptv-mgiauth/v1/toc/start/auth", {
    query: {
      userId: ctx.models.user.userId,
      stbId: ctx.models.stb.stbId
    }
  })
}
```

运行时规则：

- 每个 Provider 会话首次调用标准 API 前执行一次 `init`。
- `exit` 用于清理、注销、释放上下文。
- 后续如果运营商需要 token 刷新，可增加显式 refresh 机制。

### 4.2 全局模型

define 阶段需要把全局参数归类到固定模型：

```text
operator: 运营商参数
user:     用户账号参数
stb:      机顶盒参数
runtime:  运行时动态参数
session:  init/鉴权后产生的会话参数
```

示例：

```javascript
models: {
  operator: {
    areaCode: "0731",
    platform: "IPTV"
  },
  user: {
    userId: "...",
    userToken: "..."
  },
  stb: {
    stbId: "...",
    userMac: "...",
    userAgent: "..."
  },
  runtime: {}
}
```

## 5. Go 运行时设计

Go 负责稳定运行能力，JavaScript 负责运营商差异逻辑。

建议模块：

```text
/internal/iptv/provider
/internal/iptv/learn
/internal/iptv/define
/internal/iptv/runtime
/internal/iptv/jsengine
/internal/iptv/validate
/internal/iptv/publish
/internal/iptv/exporter
```

### 5.1 Runtime 接口

```go
type Runtime interface {
    Channels(ctx context.Context, provider string) ([]Channel, error)
    ChannelSchedule(ctx context.Context, provider string, input EPGInput) (*Schedule, error)
    AllSchedules(ctx context.Context, provider string, input AllEPGInput) ([]Schedule, error)
    Live(ctx context.Context, provider string, input LiveInput) (*StreamResult, error)
    Replay(ctx context.Context, provider string, input ReplayInput) (*StreamResult, error)
}
```

### 5.2 JavaScript 引擎

建议使用 `goja` 作为嵌入式 JavaScript 引擎。

Go 向 JS 暴露受控 SDK：

```javascript
ctx.http
ctx.models
ctx.runtime
ctx.session
ctx.cache
ctx.log
ctx.stream
ctx.api
```

Provider JS 不直接访问文件系统、shell、底层网络或系统资源。

### 5.3 ctx.http

所有 Provider 网络请求必须通过 `ctx.http`。

示例：

```javascript
await ctx.http.get("/IPTV_EPG/Channel/GetChannelsList", {
  query: {},
  headers: {}
})

await ctx.http.post("/aaa/apk/license", {
  query: {},
  headers: {},
  body: {}
})
```

底层 HTTP 客户端负责：

- base URL 拼接。
- cookie/session。
- gzip/deflate 解压。
- timeout。
- 重试策略。
- header 过滤。
- 日志脱敏。

## 6. learn / define 推理规则

### 6.1 静态资源过滤

学习和 define 阶段需要过滤：

- jpg/jpeg/png/gif/webp/svg/ico
- css/js
- woff/woff2/ttf/otf
- font MIME
- image MIME
- text/css
- application/javascript

### 6.2 HTTP 传输头过滤

不进入 Provider 定义：

```text
content-length
accept-encoding
connection
keep-alive
transfer-encoding
```

这些由底层 HTTP 客户端动态处理。

### 6.3 业务 header 保留

可以保留：

```text
content-type
user-agent
host
cookie
authorization
```

其中 `content-type` 描述请求 body 格式，属于业务请求定义的一部分。

### 6.4 标准 API 推理

define 阶段需要从 catalog 中自动匹配：

- 频道列表接口。
- 单频道节目单接口。
- 全频道节目单生成逻辑。
- 直播播放接口。
- 回放播放接口。
- 初始化/鉴权接口。
- 参数映射和响应转换。

生成结果应尽量接近可运行的 Provider JS，而不是复杂的通用工作流配置。

## 7. define 阶段的 API 代码片断生成

除了生成标准 Provider JS，define 阶段还需要把抓包数据中识别到的其它有效 API 接口转换为 JavaScript 代码片断。

这些代码片断是 LuCI 脚本编辑器中的开发辅助素材，不是自动发布的运行时 API。

### 7.1 目标

- 保留抓包中识别到的所有有效业务接口。
- 方便用户在修改标准接口时复用已有接口调用逻辑。
- 方便用户基于抓包接口开发新的自定义 API。
- 减少手工填写 URL、query、header、body 参数的错误。
- 让 define 的结果不仅包含标准接口推理结果，也包含完整接口素材库。
- 在 LuCI UI 中让用户可以搜索、查看、复制、插入接口调用代码。

### 7.2 生成范围

define 阶段应从 `catalog.json` 中筛选所有非静态资源、非纯传输层噪声的接口，并生成代码片断。

需要排除：

- 图片、CSS、JS、字体等静态资源。
- `content-length`、`accept-encoding`、`connection` 等底层 HTTP 传输字段。
- 明显无业务含义的探测或资源请求。

需要保留：

- 频道相关接口。
- 节目单相关接口。
- 直播、回放、鉴权、初始化、用户、设备、配置等业务接口。
- 暂时无法自动归入标准 API 的接口。
- 可能用于后续自定义 API 的接口。

### 7.3 输出文件

建议输出：

```text
providers/{provider}/provider.js
providers/{provider}/snippets.json
providers/{provider}/snippets/*.js
```

含义：

- `provider.js`：当前 Provider 的主要 JavaScript 定义文件，包含标准 API、生命周期、模型参数等。
- `snippets.json`：代码片断索引，供 LuCI UI 加载。
- `snippets/*.js`：每个接口对应的可复制 JavaScript 片断。

### 7.4 snippets.json 示例

```json
[
  {
    "id": "get_channel_list",
    "title": "获取频道列表",
    "method": "GET",
    "path": "/IPTV_EPG/Channel/GetChannelsList",
    "category": "channels",
    "tags": ["learned", "channel", "GET"],
    "description": "从抓包中识别到的频道列表接口",
    "snippetFile": "snippets/get_channel_list.js",
    "usedByStandardApi": "channels",
    "params": [
      {
        "name": "userId",
        "source": "models.user.userId"
      },
      {
        "name": "stbId",
        "source": "models.stb.stbId"
      },
      {
        "name": "ttid",
        "source": "runtime"
      }
    ]
  },
  {
    "id": "get_live_source",
    "title": "获取直播播放地址",
    "method": "GET",
    "path": "/iptv_epg/live/getLiveSource",
    "category": "streams",
    "tags": ["learned", "live", "GET"],
    "description": "从抓包中识别到的直播播放地址接口",
    "snippetFile": "snippets/get_live_source.js",
    "usedByStandardApi": "live"
  }
]
```

### 7.5 代码片断示例

频道列表接口：

```javascript
async function getChannelList(ctx, input = {}) {
  return await ctx.http.get("/IPTV_EPG/Channel/GetChannelsList", {
    query: {
      userId: ctx.models.user.userId,
      stbId: ctx.models.stb.stbId,
      ttid: ctx.runtime.ttid(),
      videoType: "1"
    },
    headers: {
      "content-type": "application/json",
      "user-agent": ctx.models.stb.userAgent
    }
  })
}
```

直播播放地址接口：

```javascript
async function getLiveSource(ctx, input = {}) {
  return await ctx.http.get("/iptv_epg/live/getLiveSource", {
    query: {
      userId: ctx.models.user.userId,
      stbId: ctx.models.stb.stbId,
      channelId: input.channelId,
      ttid: ctx.runtime.ttid()
    },
    headers: {
      "user-agent": ctx.models.stb.userAgent
    }
  })
}
```

### 7.6 参数来源标注

每个代码片断需要尽量保留 define 阶段推理出的参数来源。

参数来源类型：

- `literal`：固定值，例如 `"videoType": "1"`。
- `models.operator`：运营商参数。
- `models.user`：用户账号参数。
- `models.stb`：机顶盒参数。
- `runtime`：运行时动态参数，例如时间戳、随机数、nonce。
- `session`：初始化或鉴权流程产生的会话参数。
- `input`：由当前 API 入参传入，例如 `channelId`、`programId`。
- `unknown`：暂时无法判断来源，需要用户手工调整。

LuCI UI 中应直接展示这些来源，帮助用户判断哪些参数可以固定，哪些参数需要从标准 API 入参、全局模型或会话上下文中读取。

### 7.7 LuCI 脚本编辑器支持

LuCI 管理界面的 Provider 脚本编辑器需要支持代码片断列表。

建议 UI 结构：

```text
左侧：
  - 标准 API 列表
  - 生命周期 init/exit
  - 全局模型参数
  - 代码片断分类与搜索

右侧：
  - provider.js 脚本编辑器

下方或侧边：
  - 当前选中片断详情
  - method / path
  - query / headers / body
  - 参数来源
  - 响应样例
  - 复制按钮
  - 插入到光标位置按钮
```

代码片断列表应支持：

- 按分类过滤：channels、epg、stream、auth、user、stb、config、unknown。
- 按 method 过滤：GET、POST。
- 按路径搜索。
- 按参数名搜索。
- 查看抓包样例。
- 查看 define 推理出的参数来源。
- 一键复制代码。
- 一键插入到当前编辑器光标位置。

### 7.8 代码片断与标准 API 的关系

标准 API 是运行时稳定契约，面向系统其它模块调用。

代码片断是设计时辅助素材，面向用户编辑 Provider JS 使用。

关系：

```text
抓包接口
  ↓ define
标准 API 推理结果 ─────→ provider.js 中的标准接口实现
  ↓
其它识别到的接口 ─────→ snippets.json / snippets/*.js
                                  ↓
                          LuCI 脚本编辑器复制/插入
                                  ↓
                          用户修改 provider.js 或新增自定义 API
```

已经被标准 API 使用的接口，也可以出现在代码片断列表中，但需要标记：

```json
"usedByStandardApi": "channels"
```

没有被标准 API 使用的接口不应该丢弃，应作为可复用素材保留。

### 7.9 自定义 API 支持

用户可以在 `provider.js` 中定义标准 API 之外的自定义接口。

```javascript
export default {
  async init(ctx) {
  },

  async channels(ctx, input) {
  },

  async live(ctx, input) {
  },

  customApis: {
    async userProfile(ctx, input) {
      return await ctx.http.get("/user/profile", {
        query: {
          userId: ctx.models.user.userId
        }
      })
    },

    async productList(ctx, input) {
      return await ctx.http.get("/product/list", {
        query: {
          userId: ctx.models.user.userId,
          stbId: ctx.models.stb.stbId
        }
      })
    }
  }
}
```

LuCI UI 中的代码片断可以帮助用户快速拼装这些自定义 API。

### 7.10 运行时约束

代码片断只能使用系统提供的 JS SDK。

允许使用：

```javascript
ctx.http
ctx.models
ctx.runtime
ctx.session
ctx.cache
ctx.log
ctx.stream
ctx.api
```

不允许使用：

- 任意文件系统访问。
- 任意 shell 命令。
- 任意本地进程调用。
- 绕过 `ctx.http` 的底层网络访问。
- 访问 Provider 目录之外的资源。

## 8. LuCI 管理界面

LuCI 管理界面围绕“学习 -> 修改 -> 验证 -> 发布”组织。

### 8.1 学习页

- 上传抓包文件。
- 查看识别出的请求数量。
- 查看过滤掉的静态资源数量。
- 生成 catalog。

### 8.2 修改页

- Provider JS 编辑器。
- 标准 API 导航。
- 生命周期导航。
- 全局模型参数编辑。
- API 代码片断列表。
- 当前片断详情。
- 复制片断。
- 插入片断到光标。

### 8.3 验证页

- 测试 `channels`。
- 测试 `channelSchedule`。
- 测试 `allSchedules`。
- 测试 `live`。
- 测试 `replay`。
- 测试自定义 API。
- 展示请求日志、响应摘要、错误原因。

### 8.4 发布页

- 检查 Provider 是否通过验证。
- 发布 Provider JS。
- 生成频道列表缓存。
- 生成 EPG。
- 生成 playlist。
- 展示服务 API 地址。

## 9. validate 阶段

validate 阶段主要验证 `provider.js` 中实际导出的标准 API 和自定义 API。

代码片断本身默认不参与运行时校验，但 LuCI UI 可以提供“试运行片断”的辅助功能。

试运行片断时，需要用户提供必要 input，并在沙箱环境中执行：

```text
snippet + ctx runtime + input → response preview
```

试运行结果只用于开发调试，不代表该片断已经发布为正式 API。

## 10. publish 阶段

publish 阶段需要区分运行时产物和设计时产物。

运行时产物：

```text
provider.js
models.json
published metadata
playlist.json
epg.xml
```

设计时产物：

```text
snippets.json
snippets/*.js
learned catalog
define diagnostics
```

运行时服务只加载发布后的 Provider JS，不应该自动加载所有 snippets。

snippets 可以随 Provider 一起打包，供 LuCI 后续编辑时使用，但不会自动成为对外服务 API。

## 11. 对外服务 API

建议服务接口：

```http
GET /api/providers
GET /api/providers/{provider}

GET /api/iptv/{provider}/channels
GET /api/iptv/{provider}/epg?channel=CCTV1高清
GET /api/iptv/{provider}/live?channel=CCTV1高清
GET /api/iptv/{provider}/replay?channel=CCTV1高清&latest=1

POST /api/iptv/{provider}/fetch/channels
POST /api/iptv/{provider}/fetch/epg
```

自定义 API 可通过受控入口暴露：

```http
POST /api/iptv/{provider}/custom/{apiName}
```

是否允许外部调用自定义 API，需要 Provider 元数据或 LuCI 配置显式开启。

## 12. 推荐实施阶段

### 阶段 1：手写 Provider JS + Go 运行时

- 先不实现完整 learn/define。
- 手写一个 Provider JS。
- Go 加载 JS 并执行标准 API。
- 生成 `playlist.json` 和 `epg.xml`。
- 对外提供 channels/live/replay/epg 服务。

### 阶段 2：validate / publish

- 增加验证命令和 LuCI 验证页。
- 增加发布流程。
- 区分草稿 Provider 和已发布 Provider。

### 阶段 3：learn

- 解析抓包。
- 生成 catalog。
- 做静态资源过滤、header 过滤、响应样例保存。

### 阶段 4：define

- 从 catalog 推理 Provider JS 初稿。
- 生成标准 API 实现。
- 生成生命周期。
- 生成全局模型。
- 生成 API 代码片断。

### 阶段 5：LuCI 完整编辑器

- Provider JS 编辑器。
- 全局模型参数编辑。
- 标准 API 导航。
- snippet 搜索、查看、复制、插入。
- 验证和发布集成。

## 13. 设计原则

- 不为当前未发布的旧格式做兼容包袱。
- 优先保证未来标准、泛化能力和可适配能力。
- 标准 API 保持稳定、简洁、跨运营商一致。
- Provider JS 保持可读、可编辑、可验证。
- Go 运行时负责安全、稳定、缓存、服务化。
- JavaScript 只描述运营商差异逻辑。
- 代码片断保留抓包接口细节，作为可复用开发素材。
- define 阶段尽量多生成可编辑素材，不只保留自动推理成功的部分。
- publish 阶段只发布明确确认后的运行时定义。
