# 省钱雷达

省钱雷达是一个可自建的优惠信息站，支持按地区查找活动、按平台搜索商品和查看推广佣金。前端使用原生 HTML、CSS 和 JavaScript，Go 服务通过 Gin 提供网页和 API。

## 功能

- 响应式桌面端和移动端布局、PWA 离线支持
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

打开 [优惠活动](http://127.0.0.1:4173/#activities) 查看演示数据。默认配置关闭所有外部数据源，无需申请密钥。首页的「优惠单品」和「佣金后台」需要接入聚推客。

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

启动后后台会立即同步一次，并按 `syncIntervalMinutes` 定时自动刷新；也可在本机向 `/api/sync` 发送 `POST` 请求立即触发同步。

## 优惠单品

首页的「优惠单品」使用聚推客商品接口。将 `server/config.json` 中的 `jutuike.enabled` 设为 `true`，填入 `apiKey`、`pubId` 和 `defaultSid` 后重启服务。点击「优惠活动」可查看原有活动和地区券。

浏览器按平台请求 `GET /api/products?source=jd&page=1`，可选 `jd`、`pdd`、`taobao`，添加 `q` 搜索商品。后台会按 `syncIntervalMinutes` 定时预取京东、拼多多和淘宝的首页单品，商品首页缓存沿用这个同步周期，搜索和后续分页按需加载。后台保留有预估佣金的单品。点开商品时通过 `POST /api/convert` 获取对应商品链接。「去平台购买」和「复制商品链接」使用同一次转链的结果。

## 佣金后台

打开 `/admin` 可按平台、关键词、页码查看与首页同源的预估佣金和比例。公开列表 `/api/products` 只返回商品展示信息。

- `/api/admin/products` 和 `/api/admin/orders` 复用管理权限。未配置令牌时，后台只允许本机直连本机监听地址。对外提供后台时配置环境变量 `ADMIN_TOKEN` 或 `server/config.json` 的 `adminToken`，在后台输入该令牌。令牌经 `X-Admin-Token` 请求头发送，仅保存在当前页面内存。
- 订单查询使用 `jutuike.apiKey` 和商品转链相同的默认跟单参数，按北京时间查询指定截止时间之前一小时内创建的订单。平台回传可能延迟，已结算佣金和入账状态分别以订单状态和入账状态为准。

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
