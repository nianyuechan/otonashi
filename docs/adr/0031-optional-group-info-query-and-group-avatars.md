# ADR 0031：可选群信息查询（get_group_info）与群头像

- 状态：已采纳（2026-12-14）
- 相关代码：`Otonashi/pkg/plugin/sdk/query.go`、`sdk/stability.go`、`internal/adapter/onebotv11/query.go`、`internal/plugin/manager.go`、`internal/app/account_router.go`、`pkg/plugin/pluginkit/avatar.go`、`plugins/logier/avatar.go`、`plugins/speech/group_meta.go`、`plugins/speech/commands.go`、`cmd/Otonashi/main.go`
- 相关 ADR：0004（SDK 稳定性）、0011（可选群成员列表）、0030（水群统计）

## 背景

`#水群全局统计` / `#水群查询` / `#水群查询群列表` 只能显示脱敏群号（`群 10******59`），用户在真机上无法分辨是哪个群；卡片也没有群头像。原因是两处能力缺口：

1. `sdk.Querier` 只有 `GetLoginInfo` / `GetMessage` / `GetGroupMemberInfo` 三方法，核心从未接入 OneBot v11 的 `get_group_info`，也没有可选扩展；
2. `pluginkit` 只提供个人 QQ 头像，且其 KV 键固定为 `avatar:qq:v1:<id>`——如果直接把 Endpoint 换成群头像地址，**群号与个人号数字相同时会互相覆盖缓存串图**。

## 决定

### 1. `sdk.GroupInfoQuerier` 是可选接口，不动 `Querier` 三方法

`Querier` 是 stable 契约，给它加方法会破坏所有既有实现与测试替身（ADR 0004 §3、ADR 0011 先例）。因此新增独立可选接口与只读类型，并在 `sdk/stability.go` 登记为 `StabilityStable`：

~~~go
type GroupInfo struct {
    GroupID        int64
    GroupName      string
    MemberCount    int
    MaxMemberCount int
}

type GroupInfoQuerier interface {
    GetGroupInfo(ctx context.Context, groupID int64) (GroupInfo, error)
}
~~~

核心查询门面永远实现该接口，因此插件可以无条件类型断言；后端不支持时调用返回 `sdk.ErrQueryUnavailable`。

### 2. 适配层严格校形，错误文案不回显群名

`onebotv11.Client.GetGroupInfo`：`groupID <= 0` 本地拒绝且不发请求；只传标准参数 `group_id`；响应必须是对象（首字符 `{`），字段解析后**必须校验 `group_id` 与请求一致**（防错群响应污染缓存）；`null`、数组、坏 JSON、错群都报形状级错误，任何错误文案都不包含 `group_name`。

### 3. 账号路由与插件门面

`internal/plugin` 新增 `AccountGroupInfoQuerier`（`GetGroupInfoForAccount`）；`scopedQuerier.GetGroupInfo` 严格按 `prepare() → groupID <= 0 → AccountGroupInfoQuerier → sdk.GroupInfoQuerier → ErrQueryUnavailable` 五层执行，与 `GetGroupMemberList` 同构。`accountRouter` 同时实现两者，沿用 `route(accountID)`：显式账号未知或离线直接报错，绝不串号。

### 4. `pluginkit` 群头像独立键空间

`AvatarFetcher` 新增 **`KeyPrefix string`** 字段（零值仍为 `avatar:qq:v1:`，已有调用方行为零变化），缓存键统一走 `cacheKeyFor(id)`。新增稳定导出：

- `GroupAvatarEndpoint(groupID, size)` → `https://p.qlogo.cn/gh/<group>/<group>/<size>`；
- `NewGroupAvatarFetcher(store)` → `KeyPrefix: "avatar:group:v1:"`；
- `FetchGroupAvatarDataURI` / `FetchGroupAvatarDataURIWithStore`。

因此同一个数字 ID 的用户头像与群头像落在两个键上，互不覆盖。640→100 回退、singleflight、512 项热缓存、24 小时 KV、128 px JPEG 与体积上限全部复用既有路径。群头像同样只以 `data:image/jpeg;base64,...` 形式进入模板。

### 5. `logier` 以可选扩展暴露群头像

`plugins/logier/avatar.go` 新增 `GroupAvatarRequest` / `GroupAvatarProvider`（不改既有 `AvatarProvider` 签名）。实现读取同一份 `AvatarEnabled` 开关；关闭、`GroupID <= 0` 或取图失败都返回 `errAvatarUnavailable`。群头像**不套用户级 `avatar_source` 的 `{user_id}` 模板**，避免自定义用户源误伤群头像。`cmd/Otonashi/main.go` 通过类型断言注入 `speech.Options.GroupAvatar`，未配置时返回空 `AvatarImage{}` 优雅降级；`internal/app/app.go` 不加任何插件特判。

### 6. `speech` 群元信息缓存与并发预算

- KV 键族 `gmeta:<account>:<group>`，JSON `{"name":"...","at":...}`，**TTL 24 小时**；写入是 best-effort，失败不影响返回。
- 内存缓存有界（≤ `accountGroupLimit` 项，6 小时），**负缓存（查不到/失败）最多 60 秒**，绝不让一次超时死缓 24 小时；`Stop` 与 `clearGroup` 同时清理内存与 `gmeta:`。
- `sanitizeGroupName` 与昵称同级：折叠 `\r/\n/\t`、剔除控制符、TrimSpace、截断 ≤ 32 runes；模板自动 HTML 转义。
- **`accept()` 热路径不调用 `GetGroupInfo`**：计数路径零新增开销、零网络。
- `resolveGroupDisplays` 只解析**最终会展示**的群（先排序再按 `GlobalStatsDisplayCount` / `maxReportRows` 截取），总预算 3 秒、并发度 ≤ 4，结果写预分配槽位，函数返回前 `WaitGroup.Wait()` 完整收齐，单群失败只影响该行。

### 7. 展现与脱敏

| 场景 | 群头像 | 群名与脱敏号 |
| --- | --- | --- |
| `#水群全局统计` / `#水群查询群列表` | 每个群行 26×26 圆角群头像，缺图用群名首字渐变占位 | 群名（单行省略）+ 副标 `10******59`；无群名回落 `群 10******59` |
| `#水群查询` 分群明细 | 同上 | 同上 |
| `#水群群统计` / `#水群排行` / `#水群成就` | `.head` 左侧当前群 44×44 头像 | 页脚/摘要显示 `<群名> · 群 11******33`；标题保持原样并单行截断 |
| 指标行（今日活跃成员等） | **不渲染头像槽**（`Avatar` 与 `Initial` 都为空） | 保持原文案 |

完整数字群号与机器人账号 QQ 号仍不打印到卡片；日志只允许 `plugin` / `stage` / `account` 与错误分类，不出现群名、群号或昵称。

## 后果

- 群名与群头像只在用户主动查询时解析，热路径不受影响；`get_group_info` 失败只是回落脱敏群号，卡片照常发送。
- 新增两次 `KV` 读写（`gmeta:` 与群头像缓存），仍然全部走插件命名空间。
- `sdk` 与 `pluginkit` 各有新增 stable 导出，必须同步 `stability.go` 与本文表格；`import_boundary_test.go` 保持零改动。
- 群名属于用户生成内容，仍按展示文本处理：转义 + 截断 + 不入日志。

## 备选方案与被否原因

1. **给 `Querier` 加 `GetGroupInfo`**：破坏 stable 接口，所有 fake 与第三方实现编译失败，违反 ADR 0004 §3。
2. **复用个人头像键前缀**：群号与用户号同数字时互相覆盖，实测会串图，必须独立前缀。
3. **在 `accept()` 里顺手记群名**：把网络调用放进每条消息的热路径，延迟与失败面都放大。
4. **群名与完整群号一起显示**：违反隐私底线；脱敏小字已足够定位。

## 证据边界

单测覆盖：`get_group_info` 校形与错群、`scopedQuerier` 五层顺序、多账号路由串号防护、群头像同号隔离、`gmeta:` 双层缓存与 `clearGroup` 清理、并发批量解析（`-race`）、零参 `New(Options{})` 零网络。真实 Chromium 实图覆盖群头像、首字占位、32 字长群名截断与指标行零伪头像。**未验证**：真实 QQ 群里 `get_group_info` 的返回差异（协议端实现各异），以及群改名后 24 小时 TTL 内的旧名窗口。
