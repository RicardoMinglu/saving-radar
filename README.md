# 省钱雷达

省钱雷达是一个可自建的优惠信息站，支持按地区查找活动、按平台搜索商品和查看推广佣金。前端使用原生 HTML、CSS 和 JavaScript，Go 服务通过 Gin 提供网页和 API。

## 功能

- 响应式桌面端和移动端布局、PWA 离线支持
- 手机端小红书工作台，自动安排选题、编辑文案、复制标题和正文、保存配图并记录发布状态
- 按关键词、场景、地区、平台筛选，按更新/截止/金额排序
- Go + **Gin** 代理后台（同时托管静态页面和 `/api/*`）
- 自动化采集引擎：内置 **聚推客开放平台（`/union/act_list` + `/union/act`）**、**RSS / RSSHub 线报源** 与通用 **CPS 联盟开放 API**，定时拉取并直接发布到商城
- 返佣跟单转链代理 `POST /api/convert`：支持 `apikey`/`pid`/`sid` 隔离、15 分钟热点缓存、H5 链接与微信小程序码返回、以及点击归因日志（`data/clicks.jsonl`）
- 防刷限流与失效核验 `POST /api/feedback`：按 IP 滑动窗口限流；同一活动 24 小时内满 3 个独立 IP 反馈自动标记为 `待核验` 并触发飞书 Webhook 告警

## 本地运行

安装 Go 1.25 或更高版本，在项目根目录启动服务。

```bash
git clone https://github.com/RicardoMinglu/saving-radar.git
cd saving-radar
go run ./server
```

打开 [优惠活动](http://127.0.0.1:4173/#activities) 查看活动。示例配置启用了银行官网和演示数据，无需申请密钥。仅使用演示数据时，将 `bankSources` 设为空数组。首页的「优惠单品」和「佣金后台」需要接入聚推客。

在项目根目录执行 `go test ./...` 运行测试。

## 隐私与本地配置

服务优先读取 `CONFIG_PATH` 指定的配置，其次读取 `server/config.json`，最后使用 [示例配置](server/config.example.json)。接入真实数据时，复制模板到本地配置，填入自己的凭据，设置独立的 `ipHashSalt` 并将 `includeSeedFallback` 设为 `false`。

密钥、推广标识和 Webhook 地址仅保存在服务端。静态服务只提供前端资源。Git 默认忽略真实配置、备份、运行数据和导出文件。`data/` 中只跟踪演示活动。

点击记录包含活动标识、跟单标识、IP 哈希、浏览器标识和时间。反馈记录包含活动标识、反馈内容、IP 哈希和时间。启用告警后，达到阈值的反馈会将最新原因发送到配置的 Webhook。

## 接入数据源

1. **接入 RSSHub 线报源**：在 `rssSources` 中将 `enabled` 改为 `true`，填入自建或公开的 RSSHub 路由（如什么值得买 `/smzdm/ranking/pinlei/11/3`）。
2. **接入聚合 CPS API**：在 `cpsSources` 中将 `enabled` 改为 `true`，填入接口地址和 `apiKey`。喵有券模板使用 `apiKeyParam: "apkey"`，`apiKey` 填喵有券后台的“Apkey密钥”，`params.tbname` 填喵有券“淘宝授权”里的账号用户名，渠道推广时再填写 `params.relation_id`。`pid` 和这些 `params` 是接口业务参数，不是淘宝 AppKey 或 AppSecret。喵有券的 `H5 Key` 仅用于 H5 直接跳转，不用于 API 请求。活动会保留配置中的 `name` 作为来源标识。
3. **接入动态转链接口**：在 `convertAPI` 中启用并配置转链地址、`apiKey`、`pid`。
4. **配置失效告警 Webhook**：填写 `alertWebhookURL`（支持飞书机器人等 JSON Webhook）。

### 当前内置活动源

启用 `jutuike.enabled` 并设置 `jutuike.apiKey` 后，将 `jutuike.meituanCoupons` 和 `jutuike.taobaoFlash` 分别设为 `true`，即可同步美团券包和淘宝闪购品牌活动。用户点击领券时，服务端再向平台申请链接。活动列表同步成功不保证每个活动都能返回链接。

银行活动使用银行官网公开活动页，默认配置已接入兴业银行信用卡、邮储银行信用卡、邮储银行借记卡、民生银行信用卡、华夏银行信用卡和汇丰中国信用卡。银行活动只保留官方链接，直接跳转银行官网，不附加跟单参数。

当前活动平台分类会从实时数据自动生成，已覆盖淘宝闪购、美团、京东、京东外卖、拼多多、飞猪旅行、同程旅行、滴滴出行、花小猪、南方航空，以及兴业银行、邮储银行、民生银行、华夏银行、汇丰中国等银行平台。页面的“按平台筛选”会随数据源更新。

### 定时更新

服务启动时立即同步，之后按 `syncIntervalMinutes` 设置的分钟数运行。默认周期是 30 分钟，设为 0 时只在启动时自动同步。服务进程在服务器上运行，关闭浏览器不会影响更新。

| 来源 | 更新频率 | 失败时的处理 |
| --- | --- | --- |
| 聚推客活动、美团券包、淘宝闪购、三家平台的单品首页 | 每个同步周期 | 下一轮重试。美团券包和淘宝闪购最多沿用两个周期加一分钟内的缓存。 |
| `bankSources` 中的银行官网 | 成功抓取满 6 小时后，在下一轮同步时重新抓取 | 下一轮重试，旧记录最多保留 24 小时。 |

查询列表和获取活动入口时都会检查截止时间。银行和券包的分来源缓存保存在 `dataDir` 下的 `offer_feeds.json`，重启后继续使用。通过 `GET /api/health` 查看整体同步时间，在服务器本机发送 `POST /api/sync` 可触发一次同步。手动同步也会复用未满 6 小时的银行缓存，`sourcesOk` 包括成功复用缓存的来源。

## 优惠单品

首页的「优惠单品」使用聚推客商品接口。将 `server/config.json` 中的 `jutuike.enabled` 设为 `true`，填入 `apiKey`、`pubId` 和 `defaultSid` 后重启服务。点击「优惠活动」可查看原有活动和地区券。

浏览器按平台请求 `GET /api/products?source=jd&page=1`，可选 `jd`、`pdd`、`taobao`，添加 `q` 搜索商品。后台会按 `syncIntervalMinutes` 定时预取京东、拼多多和淘宝的首页单品，商品首页缓存沿用这个同步周期，搜索和后续分页按需加载。淘宝商品搜索当前可用，淘宝商品转链接口仍可能返回“维护中”，页面会明确提示。淘宝闪购活动属于独立活动源，部分活动可返回 H5 和小程序入口。后台保留有预估佣金的单品。点开商品时通过 `POST /api/convert` 获取对应商品链接。「去平台购买」和「复制商品链接」使用同一次转链的结果。

## 佣金后台

打开 `/admin` 可按平台、关键词、页码查看与首页同源的预估佣金和比例。公开列表 `/api/products` 只返回商品展示信息。

- `/api/admin/products` 和 `/api/admin/orders` 复用管理权限。未设置密码时，后台只允许本机直连本机监听地址。通过环境变量 `ADMIN_TOKEN` 或 `server/config.json` 的 `adminToken` 设置登录密码。密码经 `X-Admin-Token` 请求头发送，仅保存在当前页面内存。
- 订单查询使用 `jutuike.apiKey` 和商品转链相同的默认跟单参数，按北京时间查询指定截止时间之前一小时内创建的订单。平台回传可能延迟，已结算佣金和入账状态分别以订单状态和入账状态为准。

## 小红书工作台

启动服务后打开 [小红书工作台](http://127.0.0.1:4173/admin/xhs)，也可以从 `/admin` 进入。手机访问时使用可达的服务地址加 `/admin/xhs`，输入与佣金后台共用的密码。公开部署时通过 HTTPS 访问。

工作台按北京时间展示今天及未来六天。新排期前三天依次介绍省钱雷达、收藏外卖领券入口和纸巾比价，第四天起按顺序轮换 21 篇日常主稿。当天另有两篇备选，活动选题优先取自当前有效的优惠。提前编辑的主稿会保留。

进入笔记后，点击「复制标题」和「复制正文和话题」分别粘贴到小红书。点击「复制全文」会把标题、正文和话题一起复制。可下载或长按保存 1080 × 1440 的封面。手动发布后回到工作台点「标记已发」，在「笔记库」查阅历史记录。编辑和发布状态保存在服务端 `dataDir` 下的 `xhs.json` 中。

### 接入 ChatGPT 中转站

本地选题和复制无需密钥。要使用 GPT 润色，在服务端配置以下环境变量后重启，也可在本地 `server/config.json` 的 `xhsGPT` 中设置对应的 `baseUrl`、`apiKey`、`model`、`reasoningEffort` 和 `auto`。环境变量优先。

在笔记详情点「自定义润色」可设置语气、写作规则和引导目标。「看主页」指小红书个人主页，「用网站」指省钱雷达首页。目标文案用于参考写法，固定结尾由服务端原样加到正文末尾。勾选「本机记住规则」后，浏览器会在提交时存下这套设置，点「清空」可删除。润色结果先显示为预览，点「保存」后写入排期。

| 环境变量 | 说明 |
| --- | --- |
| `XHS_GPT_BASE_URL` | 支持 Chat Completions 的中转站地址。填站点根地址、带 `/v1` 的地址或完整的 `/chat/completions` 接口地址。远程使用 HTTPS。 |
| `XHS_GPT_API_KEY` | 中转站密钥，仅供服务端请求使用。 |
| `XHS_GPT_MODEL` | 填中转站提供的模型 ID，默认 `gpt-6.1-terra`。 |
| `XHS_GPT_REASONING_EFFORT` | Terra 默认使用 `xhigh`（极高推理），通过 `reasoning_effort` 传给中转站。选择其他模型时，按中转站支持的档位填写。 |
| `XHS_GPT_AUTO` | 默认 `false`，在笔记详情里点「GPT 润色」查看预览，保存后采用。设置为 `true` 时，服务启动和北京时间每天零点会检查当日主稿，自动润色一次。 |

中转站需支持 JSON 对象输出。自动润色遇到服务错误或格式校验失败时保留本地稿。手动修改或标记发布会优先于未完成的自动润色。

## 省市优惠券

[地区接入配置与数据来源](docs/regions.md) 包含美团联盟的北京、成都验证步骤和聚推客城市映射说明。省市目录编译进服务，启动时可直接读取。接口缺少适用范围的活动显示“地区待确认”。

## 项目文件

- `server/main.go` Go HTTP 代理、限流防刷、转链与静态文件服务
- `server/ingest.go` RSS / CPS 自动化采集、清洗与直出持久化引擎
- `server/ratelimit.go` 滑动窗口限流器、IP 脱敏哈希与转链缓存
- `server/types.go` 配置与活动数据模型
- `server/config.example.json` 数据源与风控配置模板
- `data/seed_activities.json` 本地种子数据（由 includeSeedFallback 控制）
- `index.html` / `styles.css` / `app.js` 前端界面与异步接口调用
- `manifest.json` / `sw.js` PWA 配置（`/api/*` 强制走网络不缓存）

## 许可

项目代码采用 [MIT 许可](LICENSE)。省市目录的来源和第三方许可见 [地区数据说明](docs/regions.md)。
