# 省市目录

构建时嵌入 server/regions.json。省市来自 [regions-data v1.0.4](https://raw.githubusercontent.com/slightlee/regions-data/aafdcc98a070a3c0586adc626ab2d7de2bd45768/data/processed/regions_20261109_105900.json)，按 parent_code 选省级直属下级，直辖市自身作为一个采集目标。经纬度来自 [和风天气中国城市表 v202506200](https://raw.githubusercontent.com/qwd/LocationList/master/China-City-List-latest.csv)，按行政区代码关联并转为百万分之一度。美团城市 ID 来自 [美团联盟 2025 城市字典](https://s3plus.meituan.net/media-public/%E5%9F%8E%E5%B8%82%E5%AD%97%E5%85%B82025.xlsx)，按省名与市名同时精确匹配。缺少任一项时保留目录，跳过美团采集。聚推客独立映射见配置示例。

## 采集配置

线上保持 `includeSeedFallback=false`。聚推客活动列表照常同步，缺少明确范围的活动只出现在全部地区。目录和各省采集统计见 `GET /api/regions`，其中 `success` 为有券与成功空结果的地区数之和。失败时 `count` 可能包含保留的有效券。上次成功后的前两个失败周期可保留该城市、业务线或类目的有效券，成功返回空数组就清除对应记录。

美团联盟取得商品查询、推广取链权限后，在服务端配置 `MEITUAN_APP_KEY`、`MEITUAN_APP_SECRET` 和 `MEITUAN_ENABLED=true`。首轮设置 `MEITUAN_CITY_CODES=110000,510100`，重启服务，检查北京和成都的可用门店、领券链接及推广归因。两市通过后将该变量设置为空字符串，或把配置的 `meituan.cityCodes` 改为 `[]` 且移除环境覆盖，重启后采集全部已映射城市。每个城市查询到店餐饮与休闲娱乐两类同城热销榜。默认相邻请求至少间隔 250 毫秒，在 `regionRequestIntervalMs` 设置。签名与字段参考美团联盟的 API 接入指南、商品查询和获取推广链接说明。

聚推客团单采集独立使用 `jutuike.dealsEnabled` 开关。按行政区代码填入 `jutuike.jutuikeCityId` 内已核实的平台数字 ID，并设置 `pubId`、`defaultSid` 与 `cat0Ids`。只有门店城市和目标地区相符的团单才会进入列表。请求已失败或未授权的地区与查询成功且空的地区分别统计。

`GET /api/activities?regionCode=510100&page=1&pageSize=24` 支持六位省市代码、`national` 和 `all`。每页上限 200，省级结果包含下属各市，城市结果包含全省与全国通用活动。省直辖县级地区直接按自身代码筛选。分页响应包含匹配总数、分类统计和热门推荐。运营可用 `GET /api/regions` 的 `provinces[].stats` 核对各省同步结果。

## regions-data 许可

MIT License

Copyright (c) 2024 slightlee

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
