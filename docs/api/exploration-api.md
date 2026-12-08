# M3 智能遍历 API

所有接口仅绑定在 Nova Agent 的回环监听地址。M3.1 将页面分析与动作执行明确分开，客户端应先预览，再决定是否启动执行会话。

## 页面预览

`POST /v1/exploration/preview`

```json
{
  "package": "com.example.app",
  "rules": {
    "denyText": ["退出登录"],
    "allowText": ["下一步", "继续"],
    "allowResourcePrefixes": ["com.example.app:id/"]
  }
}
```

返回页面状态指纹、节点数、被过滤数量及候选点击动作。`semantic` 使用与探索图相同的页面语义算法，可在启动计时前核对基准起点。正式结果仍按首个已执行动作的来源页核验。预览只读取当前前台包和 UiAutomator XML，不执行输入。

## 启动会话

设备端探索时，`artifactDir` 下会实时出现目标进程的异常目录。相同 Java 崩溃签名共用首个目录，每次 ANR 独立保存日志、截图、内存信息和系统报告。会话结束时补齐触点信息、图和 `evidence.json`。设置 `skipScreenshots: true` 会关闭 Nova 的异常抓图和慢观测帧缓存。文件名、缓存时效及 Android 版本差异见[异常证据包](monkey-api.md#运行状态与证据包)。

`POST /v1/exploration/sessions`

```json
{
  "requestId": "regression-001",
  "package": "com.example.app",
  "durationSeconds": 60,
  "intervalMillis": 500,
  "seed": 20260903,
  "execute": true,
  "enableScroll": true,
  "enableBacktrack": true,
  "recoverPopups": true,
  "maxBacktracks": 20,
  "activityMode": "none",
  "activities": [],
  "controlBlacklist": [],
  "renderFallbackMode": "bounded",
  "lowBatteryExit": true,
  "minBatteryPercent": 15,
  "targetCases": [],
  "specialHandling": {
    "mode": "safe",
    "consentPolicy": "accept",
    "permissionPolicy": "allow",
    "paywallPolicy": "explore",
    "adPolicy": "dismiss",
    "reviewPolicy": "dismiss",
    "onboardingPolicy": "advance",
    "maxAttempts": 3
  },
  "expectedActivities": [
    "com.example.app/com.example.app.MainActivity",
    "com.example.app/com.example.app.DetailActivity"
  ],
  "rules": {
    "denyText": ["退出登录"]
  }
}
```

`execute=true` 是强制条件，避免把预览请求误当成执行请求。相同 `requestId` 且规范化配置完全一致时幂等返回原会话；同一 `requestId` 携带不同包、时长或策略时返回冲突。请求里的 `maxSteps` 在规范化时被清掉，不参与这次比较，也不会让会话停下来。已有遍历、随机运行、录制或回放处于运行、停止或收尾时同样返回冲突，后到的请求不替换当前会话。

`durationSeconds` 是启动必填的墙钟上限。省略、0 或小于 60 秒时按 60 秒兜底，上限 604800 秒。时间到达后以 `duration_elapsed` 结束。每一轮循环在采集前都检查这个墙钟。省略 `intervalMillis` 时接口默认 250 毫秒，合法范围是 100 到 60000，超出范围启动失败。命令行和悬浮窗会显式发送 500 毫秒，并带上活动范围、控件跳过、低电量、纯渲染策略和目标页用例。Web 智能探索发送页面上的动作间隔；未改时为 500 毫秒，表单最少 100 毫秒。低电量 15% 停止可勾选，勾选时带上 `lowBatteryExit=true` 和 `minBatteryPercent=15`。`targetCases` 非空时，启动前按 Monkey 的规则准备已签名用例；准备失败则会话不会开始。字段含义、片段匹配和同时启动的冲突规则见 [Monkey 高级策略 API](monkey-api.md)。

## 当前遍历链路

直接启动探索及 Monkey 的 exploration 入口都默认开启 `enableScroll`、`enableBacktrack`、`recoverPopups`。每项都接受显式 `false`。启动响应和归档的 `state.json` 中，`config` 保存生效配置，`configDigest` 对去除请求 ID 后的规范化配置计算 SHA-256。比较入口时也要对齐 seed、间隔、渲染模式和包版本。

运行场景可传入 `businessActivities`，每个元素为目标包的完整组件名，例如 `com.example.app/.Detail`。可选的 `businessPrerequisites` 以对应组件名为键，值为测试设计者提供的一行前置条件。归档的 `business_coverage.json` 和 `business_coverage.txt` 使用这组活动作为分母，列出未覆盖目标及已提供的条件。原有 `activity_coverage.json` 保留自己的分母。省略 `expectedActivities` 时优先使用 Android PackageManager 的声明集合，指定时使用调用方的集合。两份报告均写明 `coverageBasis`。

业务覆盖的 `firstObservedAt` 按目标组件记录首次观察到的 UTC 时间。Go 使用稳定采集的前台组件，包含由特殊策略直接处理的页面。Java 使用带时间戳的 Runner 事件。存在未到达目标时，`uncoveredAtStopReason` 给出采样截止时的会话结束原因。前置条件来自场景配置，是否满足需结合实际步骤判断。

识别到加载失败页时，探索器按 `specialHandling.maxAttempts` 控制 Retry 次数。同一错误页的等待时间从至少 500 毫秒开始，逐次加倍，上限 4 秒。用尽次数后，优先尝试已验证能通往未探索控件的路径，找不到时执行一次返回。持续受阻的会话以 `dependency_blocked` 收尾。`lastDependency` 记录重试计数、退出或恢复的步号、剩余时间和前台变化。近期目标进程日志出现匹配的网络异常时，记录异常类型、PID 和时间。

强制重启记录在 `relaunches`。目标回到前台后，从确认时刻起观察 30 秒，统计新增语义页、首次出现的跨语义有向边、已记录动作数和最长无动作间隔。提前收尾或再次重启时按实际窗口长度结算。剩余预算低于 40 秒时记录 `skipped_budget`，预留量包含两条启动相关命令各 5 秒的超时。回退、恢复前台等操作单独记录在 `recoveryActions`。

命令行、悬浮窗和不带 `engine` 的 Monkey POST 进入同一次 `exploration.Manager` 会话。Web 智能探索直接调用 `POST /v1/exploration/sessions`，同样进入这套会话。`engine=runner` 的随机遍历进入 Java Runner，不经过这里。`explorer` 不存在时，不带 `engine` 的 Monkey POST 才落到 Java Runner。一轮循环按下面的顺序处理，轮与轮之间再等待 `intervalMillis`。这个间隔只做节流，不代替动作后的稳定等待。

1. 采集前台包名、Activity、焦点窗口 token 和控件树。token 是 `dumpsys window windows` 里目标窗口的 `Window{token}`，不再读取 `mSeq`，也不调用不带参数的 `dumpsys window`。窗口列表里没有对应 token 时版本为空。采集期间 Activity 变化记为不稳定；连续 20 次不稳定以 `unstable_capture_limit` 停止。采集命令或控件树解析连续失败 5 次才以 `safety_stop` 停止，中间成功一次就重新计数。类名（不含包名）含 `share`、`chooser`、`resolver`、`sendintent` 的交接页先返回，并在 60 秒内等待，不把应用重新拉起。
2. 处理特殊场景。识别顺序是权限控制器、系统选择器、系统设置、系统解析器、评价、账单错误、购买确认、应用内购买确认、同意页、已知广告 Activity、加载失败、充值或支付失败弹窗、带关闭控件的广告、具有明确交易证据的付费墙、引导页，最后检查会员权益等较弱的付费墙文案。价格配合计费周期或恢复购买控件可识别付费墙。单独的 Premium 权益介绍允许真实引导继续。充值或支付失败弹窗只点关闭或跳过，不点反馈或客服，并禁止再次选择打开它的那个点击。出现一次之后，本会话不再选择购买控件：资源名含 `sku`、`billing`、`purchase`、`subscribe`、`recharge`、`cashier`，或文案是订阅、确认购买、付款方式、充值、`subscribe`、`recharge`、`top up`。弹窗文案变化不重置尝试次数，预算按 Activity 计算。达到上限后走卡住页逃逸，且不因此打开四次手势阶梯；页面上只剩购买控件时同样离开，不再点下一个商品。
3. 前台已经离开目标包时做包外恢复。
4. 刚执行动作或刚重启后，最多等待 1.5 秒。Activity 变化后立即继续；同一个新的窗口 token 连续出现两次也继续。token 为空时不提前结束等待。同一窗口内的重排不再单独提前结束等待。
5. 解析普通可操作控件。
6. 启动页和空白页先等待，再决定是否写入状态图。
7. 执行会话守卫：时长、低电量、Activity 范围、目标页回放、控件黑名单、无控件时的坐标回退。
8. 写入状态图，选择一个普通动作并执行。

特殊场景默认安全策略：权限点允许，广告和评价点关闭，引导页向前，付费墙交给普通探索。类名含 `language` 或 `locale` 的页面不按引导页向前。首次启动的语言页不看类名：同一页上至少有两个整段文案就是语言名的控件时，不按引导页向前。没有文案的控件，以及整段文案是「选择语言」这类设置标题的控件，不把这一页拆成普通页。有 English 就点 English，否则点中文或简体中文；这一下成功之后才点继续或确定。点击失败时不确认。跳过不点。类名含 setting、language 或 locale 的页面不替用户改语言。旁边还有播放这类普通内容控件时，只避开语言名和继续、确定。资源名含 language 的语言名只允许点启动页上被选中的那一个。单独一个「中文」或 English 不会把整页判成语言页。策略为 `pause` 时以 `policy_required` 停止，计时会话也不绕过。

- 购买确认、系统选择器和系统设置直接发送系统 `BACK`。
- 已知全屏广告优先点击描述中含 `interstitial close` 的控件，其次是关闭文案或资源名，再次是角落里已经暴露的关闭控件。这些都没有时，立刻点右上角关闭位置，随后是系统 `BACK`。不等待广告片长，开屏、插屏、试玩和激励视频使用同一套关闭顺序。同一次广告遭遇共用尝试次数。
- 评价找不到关闭控件时直接 `BACK`。权限找不到按钮时最多等 5 秒。
- 同一特殊场景默认最多 3 次。广告、未处理的特殊页和其他非支付失败场景达到次数后，允许冷启动并走下面的四次手势阶梯，壳页面也不例外；时长已经用完则停在 `duration_elapsed`。没有可执行动作的 `special_unhandled` 同样允许冷启动。`policy_required` 仍会停止。加载失败单独按同一 Activity 重试 2 次，之后去掉滑动、继续普通探索，不走逃逸。支付失败达到上限后走逃逸，但不把壳页面送进四次手势阶梯。

离开目标包时，刚执行过回溯只重新拉起目标。桌面是包名最后一段以 `launcher` 结尾或只在它后面跟数字，包名以 `.home` 结尾，类名正好是 `Launcher`、`LauncherActivity`、`Home`、`HomeActivity`，或类名以 `Launcher` 结尾。类名同时含 `share`、`chooser`、`resolver`、`sendintent` 时按交接页返回，不按桌面拉起。另外按整段包名识别各厂商系统桌面进程，包括 AOSP、Pixel、三星、小米、POCO、华为、荣耀、OPPO、一加、vivo、传音、摩托罗拉、Nothing、LG、华硕、索尼、HTC、魅族、努比亚、中兴、联想、锤子和黑鲨。包名中间出现 `launcher` 不算。落在桌面时只把目标应用带回前台，不计入外部失败，也不 `force-stop`。其他外部包先发送系统 `BACK`，再以 Launcher 类别拉起目标包。同一个外部包最多 3 次，回到目标包后清零。第 3 次之后 `force-stop` 并冷启动，然后重新开始最多 8 秒的启动等待。时长已经用完则停在 `duration_elapsed`。`BACK` 或拉起命令本身失败，直接 `safety_stop`。前台包名读空时本轮等待，不发送返回键，也不计入外部恢复。

类名（不含包名和类路径）包含 splash、startup、launch、loading 或 routing 时，最多按住 8 秒，不把空白启动页写入状态图。包名或中间包路径里的这些片段不算启动页。冷启动会重新开始这 8 秒。按住期间仍检查时长和低电量。没有可点控件时先累计 3 次空采集。页面已经没有可选动作后，再确认 2 次才视为耗尽。同一语义状态连续两次没有新边，或引导页用完次数仍停在原页，走同一次卡住离开：还有未执行的安全动作就继续点，没有则返回一次，返回后仍是这个状态就冷启动。这段离开共用 30 秒冷却，会话继续直到时长结束。语言选择和桌面拉回不负责这次离开。

页面耗尽时，探索器优先点击文本或无障碍描述明确表达返回的控件，例如“返回”或“Navigate up”。两者都为空时才使用精确的资源名 `back`。普通耗尽和支付失败恢复时，已识别的入口页先执行一次系统 `BACK`。仍停在同一耗尽页面时再冷启动，后续冷启动间隔至少 30 秒。特殊场景策略也可以显式选择下面的手势恢复流程。

其他 Activity 在点过页面内返回后，按同一 Activity 依次做 4 次。手势发出后的 1.5 秒稳定等待与普通动作相同，放在特殊页和离包恢复之后；这段时间仍处理权限、广告和离开目标包，只推迟写入状态图：

1. 系统 `BACK`。
2. 左缘向内滑动。
3. 右缘向内滑动。
4. 自上而下的内容滑动，起点在屏幕高度 15%，终点在 55%，避开状态栏和底部 Home 区域。

这 4 次之后 `force-stop` 并冷启动。时长用完则停在 `duration_elapsed`。落在桌面时把目标应用带回前台，两次拉起至少间隔 8 秒。

会话守卫发生在普通选动作之前。低电量每 30 秒读取一次 `dumpsys battery`，低于阈值停在 `low_battery`；正在充电不豁免，读数失败则本轮继续。Activity 不在允许范围或落在排除范围时先发送 `BACK`。前台 Activity 命中目标页用例时，回放作为本会话的子任务；失败 10 秒后可再试，成功后不再重复。黑名单只去掉同名控件。页面是 `SurfaceView` 或 `UnityPlayer` 且没有可操作控件时，`bounded` 每个 Activity 最多 5 次安全区坐标动作，`continuous` 持续执行。

可点父节点没有自身文案时，使用第一个子节点文案作为语义键，最多取 32 个字符，避免一页上的空容器被当成同一个动作。同一 Activity 里已经执行过的点击不会因为画面换成新指纹而再次入选。登录、分享这类外部账号动作只在没有其他未执行点击时才进入候选。出现过支付失败后，购买控件直接退出候选，不参与这次降权。普通候选会去掉内置拒绝词，包括卸载、安装、下载、清除数据，以及客服、联系我们、反馈和帮助中心。语言切换不进入候选。控件自身整段文案是 Language、语言这类设置项时排除。资源 id 的控件名（不含包名）含 language、locale 时，设置入口仍然排除；整段文案本身就是语言名的控件留给页面规则决定。类名（不含包名）含 language 或 locale 的页面不点击。设置页上整段文案就是一种语言名的控件也不点。首次启动页同样：至少两个控件的整段文案是语言名时，有 English 就点 English，否则点中文或简体中文，这一下成功之后再点继续或确定。没有文案的控件和语言设置标题不拆散这个页面。旁边还有普通内容控件时，避开语言名以及继续、确定。资源名含 language 的语言名只在这个启动页上允许点被选中的那一个。普通标题和分类名即使正好是「中文」或 English，仍可点。密码、验证码和支付类输入框不进入候选。取消、稍后、跳过等恢复控件在 `recoverPopups=true` 时优先选择。其余动作按权重抽样：点击 100，滑动 80，输入 45，返回 25；连续两次非滑动后滑动升到 220；登录、分享、云同步等外部风险词降到四分之一。

Activity 记忆按包名和 `versionCode` 落盘，只记录语义动作到达过哪些 Activity，不保存 Q 值。没见过的动作加权，还能到达新 Activity 的动作加权，只去过已知页面的动作降权。选不出动作时，沿进入当前页的反向边回溯，默认最多 20 次。连续 3 次重复的语义周期，或同一语义转移累计 4 次，会封掉对应边并允许一次回溯升级。同一页面的这次升级冷却 30 秒，按墙钟计算。同一页面的滑动不算导航循环；同一语义页上同一条滑动连续没有改变页面 3 次后，封掉这条滑动，避免列表停住时一直滑。输入重复由字段尝试记录单独限制。

动作发出前再次核对页面指纹。点按和滑动超时 5 秒，输入超时 12 秒。命令失败的点击仍算本页已执行，不会再发同一下。连续 5 次命令失败才停在 `input_failed`，中间成功一次就重新计数。下一步落到同一语义页时记为无效动作，落到不同语义页时记为有效动作。语义页只含 Activity 和排序后的控件身份，不含坐标和被动文案。特殊场景动作没有目的页，不进入这一对计数。

普通动作进入系统界面或其他应用时，步骤的 `destination` 记录 `external:<包名>`。`interruption` 保存首次中断的包、Activity 与时间，以及恢复后观察到的目标页。评估中的 `interruptedActions` 单独统计这类动作。

Go 在普通选路步骤上显式记录 `knownPathReplay`。值为真表示实际执行了已知路径首跳，值为假表示本地选控件，旧归档缺少该字段时归因未知。经过冷却中的列表入口重访时，`cooldownReplay` 给出目的语义页和未试动作 ID。出现后续动作时，可用 `resultStepId` 查到实际执行的步骤；`outcome` 区分执行到新动作、落到其他页、中断、无新动作及尚未观察到结果。

Go 记录实际执行首跳时，把选路依据写入 `replayLanding.parentRoute`。`entry`、`entryStepId` 和 `parentSemantic` 说明是否有连续的进入记录及其来源。`evidence` 描述已知返回边，`work` 区分未搜索、首跳被过滤、已搜索路径没有可用新动作和已找到新动作。`selection` 的 `parent`、`parent_retry`、`graph`、`return_to_other_landing` 分别表示选用了已证实的父边、同一返回控件通往有未试动作的父页的剩余重试机会、普通图路径或指向其他落点的已知返回控件。`firstHopRetry` 说明实际首跳是否使用一次重试机会。实际落点由下一次观测填写在 `replayLanding.actualSemantic` 和 `outcome`。旧步骤缺少 `parentRoute` 时，无法复原当时的搜索理由。

普通动作跨 Activity 进入子页后，若重放原本将返回父 Activity 寻找新动作，`parentRoute.childActivitySearch` 记录子页内的搜索结果。`child_preferred` 表示实际改选了通往未试动作的子页内路径，此时 `selection` 为 `child`，`childRouteHops` 为计划跳数，`replacedTargetSemantic` 为原计划目标。`parent_retained` 表示在最多两跳的范围内检查后仍采用原路线。实际到达状态可查同一步的 `replayLanding`。

当已验证的同类入口反复进入相同子页并立即返回时，`steps[].familyReturnChoice` 记录本次实际执行决策中被降权的候选数。`selection` 取 `alternative` 或 `fallback`，分别表示选了其他动作或继续使用原入口。候选按当步 ID 去重。

已执行的普通入口如果紧接着通过系统返回键离开已耗尽的子页，`exhaustedChildReturn.recoveryNumber` 指向本次会话 `recoveryActions` 的一基序号。`parentSemantic` 和 `actualSemantic` 分别是进入前的父页和返回后的实际页面。调度需要连续的进入、成功的恢复操作和重新观察到的父 Activity。`familyReturnChoice.recoveryCandidates` 记录本次降权候选中，有系统返回证据的候选数量。

对于已有系统返回证据的父 Activity，Go 在普通本地候选筛选时记录 `state.returnCandidateAudit`。`observations` 包含没有派发动作的筛选轮次，`candidates` 以本轮去重的动作 ID 为单位，`reasons` 统计每个候选在返回降权检查中遇到的第一个判定结果。一个候选可以在多轮筛选中出现。专门处理的引导页、启动快捷动作和其他绕开普通筛选的步骤不计入该统计。

成功派发后的 `steps[].returnCandidateReview` 保存该轮原因计数、最多四个不同原因的动作 ID 样例，以及本地选中动作的 `selectedReason`。`already_tried` 表示本节点已试，`unsampled_entry` 表示未观察到该入口的落点，`mixed_landing` 表示入口去向不唯一，`child_work` 和 `parent_variant_work` 分别对应子页内取得进展，以及该入口通向能提供新动作的父页变体。`cooled_recovery` 表示结合系统返回证据降权。

`goQuality.returnCandidateAudit` 联结同一批观测和执行回执。`reviewedSteps` 统计有本轮筛选记录的步骤，`unverifiedReviewSteps` 单列回执无法核对的步骤。`alternative`、`fallback` 仅纳入现场存在系统返回降权候选且回执确认已执行的选择，并分别给出派发数、新动作、已试动作、路径回放、其他以及无法确认的当步结果。一次新动作代表调度器执行了此前未试的合格控件，业务成功与否还需看应用结果。旧版本没有记录这些候选时，评估省略整项。`localEntryYield.visibleExactParentWithNewWork` 和 `visibleSourceVariantWithNewWork` 分别计量已证实返回原父页或父页变体后的新工作。

在 `unresolved_recovery_entry` 情形下，原入口有耗尽证据，执行归属仍是 `unknown/unresolved`。只有常规调度准备执行该入口且同屏确有可重新核对的安全未试动作时，调度器才记录 `familyReturnChoice.displacedActionId`。同一步的 `action.id` 给出实际派发的动作。报告在 `displacedUnresolved` 中计量这种替换，要求执行回执标为 `clean`。这个字段是 `alternative` 的子集。

`goQuality.recoveryWork` 为每个非冷启动恢复命令生成一条观测。用 `windows[].recoveryNumber` 对应 `state.recoveryActions` 的一基序号。命令成功记在 `executed`，随后有已核实的普通输入来自目标应用才计入 `observedTarget`。该输入的起始 Activity、语义状态及步骤标识分别保存在 `firstActivity`、`firstSemantic` 和 `firstStepId`。窗口自命令结束起最多 30 秒，遇下次恢复、已确认异常、无法关联的输入或会话结束会提前关闭。`observedMillis` 与 `end` 给出时长和结束依据。已观察到的新动作、新语义边按实际所属窗口计数，不能将短窗口中的零解释成完整 30 秒没有进展。当步首次观察到耗尽的时间有记录时，`blockedMillis` 给出从该观察到请求恢复的间隔。

普通页面只有目标应用自己的可见进度条和返回或探针动作时，Nova 最长等待 8 秒。`state.loadingWaits` 及 `goQuality.recoveryWork.loadingWaits` 记录每次等待的 Activity、起止时间和结束原因。同一 Activity 上的进度动画共用一个期限。出现普通可操作控件会提前结束等待。应用 ANR 的判定继续使用系统异常证据。

普通页用尽本地恢复机会时，若启动入口或从入口已观察到的路径仍有安全未试动作，且剩余时间足以重新启动和观察，Go 可通过应用的正常启动入口再次进入。`state.recoveryActions[].branch` 记为 `frontier_launcher`，目标语义和动作 ID 表示发起恢复的依据。下一步从实际前台重新采集并选择控件。完整时长模式下，若当前布局已耗尽，Go 优先搜索会话原入口及其已观察到的路径。原入口找不到合格目标时，或当前页与原入口语义相同但布局指纹不同时，Go 可搜索此前已确认启动的实际落点。该落点的首个业务动作须有直接、未中断的首次探索记录。两个入口共用相同的安全检查、动作历史和恢复次数预算。

每轮入口恢复最多热启动三次，间隔至少 30 秒。上次热启动后没有新动作时，下一次热启动只能选择其他目标。完整时长模式下，若连续两次热启动为不同目标重开入口，均回到同一耗尽页面，期间没有执行探索动作或其他恢复，Go 会重新核验启动入口及其已观察到的路径。只要仍有安全未试的动作，即使它已被选为热启动目标，也可据此执行一次冷启动。此操作预留至少 40 秒用于执行命令和观察结果。`state.relaunches` 以 `frontier_launcher_cold` 归档目标、实际落点和后续工作。

会话从已打开的任务开始时，首个观察到的页面和应用的公开启动入口可以不同。在完整时长模式下，目标应用仍在前台、普通页本地动作和恢复次数均已用尽、从首屏搜索已观察到的路径也找不到可用目标时，如果本场尚未发起入口热启动或重启，且至少还剩 40 秒，Go 可确认一次公开入口。Go 解析目标包的 `MAIN/LAUNCHER` 组件并核验 Activity 配置，用 `NEW_TASK | CLEAR_TASK` 重建其任务栈，保留应用数据。后续控件从实际返回的页面重新选择。每场最多尝试一次，解析或启动失败也会归档。`state.relaunches[].branch` 为 `frontier_launcher_probe`，其中 `confirmedActivity`、`actions`、`newSemanticStates` 和 `newSemanticEdges` 分别记录实际前台和随后最多 30 秒的探索产出。冷启动指标继续仅统计执行过 force-stop 的恢复。

首次入口冷启动的 30 秒观察窗口完成后，若窗口内有直接、未中断的首次探索动作，且同时新增语义页和语义边，另一个耗尽页可申请第二轮入口恢复。第二轮同样需要安全未试目标、至少 40 秒剩余时间，并先经过热启动。每场最多两次 `frontier_launcher_cold`。

若安全路线仍成立、冷却结束后也留有启动与观察时间，探索器等待至冷却到期再采集页面。停止请求可中断等待。从首次引导启动的会话可以使用有实际依据的普通入口，包括引导前进直接抵达的业务页，或一次已确认冷启动、尚无后续输入时观测到的业务页。

父路重放的 `predictionBasis` 位于 `replayLanding.parentRoute`。在刚才进入的父页有直接返回边，或同一进入上下文已有具体落点证据时，步骤记录语义预测；证据只支持父 Activity 时，使用 `expectedActivity` 和 `activity_matched`、`activity_mismatched`。两种粒度分别消耗对应的重试机会。计划工作目标仍由 `targetSemantic` 和 `targetActionId` 描述。`childSearchReason` 区分首跳没有合格的内部路径，以及走通内部路径后在两跳内找不到合格的未试动作。

普通点击进入子 Activity 后，连续取得页内动作的执行回执和落点时，调度器保留父入口。`visitEntryStepId` 和 `visitParentSemantic` 标识本次访问的进入步骤和父页面状态。`predictionBasis=visit_parent_edge` 表示使用访问上下文和已观测返回边预判了具体页面。存在相互冲突的落点时可按 `parent_activity_only` 核对 Activity。缺失回执、恢复或切包会结束关联。

同一普通操作历史上到过多个父页布局时，单次命中只支持 Activity 级预测。只有当前父入口上下文重复印证了同一具体落点且没有相互冲突的观察时，才能采用该落点。对于标准返回控件，直接连回本次父页的边也可作为证据。

相同语义页面内，`goQuality.samePageFingerprintChanges` 统计前后页面指纹发生变化的动作。`samePageActionsNearHttp2xx` 统计有执行回执的普通点击或输入后、下一次输入之前且两秒内观察到目标进程 HTTP 2xx 的同页动作。同一动作最多计一次。该指标描述时间上的关联，具体业务是否成功仍需结合操作对象、响应或成功页面判断。缺少采集或回执依据时接口返回 `null`。

`appLogSignals.groups` 按目标进程 PID、日志信号类别和状态码汇总匹配行数与出现过的秒数。日志可反复上报同一次操作，行数和秒数各有独立口径。达到保留上限时报告会标记截断。

## 查询与停止

Nova 的 UiAutomator 测试 APK 从版本码 8 起，在 XML 中输出 Android 的 `window-layer`。同一包有重叠的应用窗口时，Go 和 Java Runner 依据层级选择上层窗口。底层 Activity 保留输入焦点时，上方弹出的面板仍可被探索。未提供层级的采集结果继续使用焦点信息。

- `GET /v1/exploration/sessions/current`：当前会话、停止原因和统计；
- `DELETE /v1/exploration/sessions/current`：携带当前状态中的 `identity.sessionId` 和 `identity.ownerToken`，分别作为 `X-XTest-Session-Id`、`X-XTest-Owner-Token` 请求头后协作式停止；
- `GET /v1/exploration/graph`：已发现状态及有向边；
- `GET /v1/exploration/steps`：按时间排列的动作记录。
- `GET /v1/exploration/receipts`：查看 stepId 幂等动作回执和旧 observation 拒绝记录；
- `GET /v1/exploration/report?scenario=<名称>`：导出 `xtest-evaluation/v1` 统一评估报告。

报告中的 `verdict` 使用统一的验收检查点判定。正常完成且归档包含 `evidence.json` 或其他证据引用时生成 `run_completed` 检查点并判定通过。调用方显式配置 `expectedActivities` 或 `businessActivities` 时，报告会另外生成对应覆盖检查点，存在未覆盖目标则判定失败。Android PackageManager 自动发现的 Activity 只作为测量数据，不会被当作验收要求。

要求在同一会话里跑满时间时，在启动请求中同时设置 `"durationSeconds": 1800` 和 `"requireFullDuration": true`。报告的 `full_duration` 检查点会核对配置预算、实际起止时间与结束原因。手机命令行支持 `xtest-nova-agent explore start --package <包名> --duration 1800 --require-full-duration --execute`。历史 Go 归档可用 `exploration-compare -go-run <目录> -require-full-duration` 按原预算重算；Runner 归档使用 `-nova-run <run.json>`。导出的报告可保存在新文件中供对照。

`expectedActivities` 必须来自本次被测 APK 的 manifest，采用完整的 `包名/类名` 格式。提供它时报告会给出精确 Activity 覆盖率；未提供时只记录实际观察数，不推测分母，也不输出覆盖率百分比。

## M3.1 安全规则

- 只接受合法 Android 包名，且目标包必须处于前台；
- 只选择可见、启用、非密码输入且有有效边界的可点击节点；
- 系统界面和其他包节点不会进入候选集；
- 内置过滤卸载、删除、安装、下载、清除数据、恢复出厂、格式化、客服和反馈等中英文危险词；
- 客户端可以增加拒绝词或配置允许文本/资源前缀，但不能关闭内置危险词；
- 每次启动都有墙钟上限。省略或不足 60 秒时按 60 秒执行，到点停在 `duration_elapsed`。动作间隔有下限。离开目标包时按恢复预算处理，输入命令连续失败 5 次才停止；
- 智能遍历与随机 Runner 互斥，UiAutomator 页面抓取在 Agent 内串行化；
- 滚动和回溯均需显式启用；向前滚动使用同坐标反向滑动恢复；
- 状态图回溯沿已记录的进入边返回，次数受 `maxBacktracks` 限制。页面耗尽后的恢复规则见上文。
- `recoverPopups=true` 仍优先处理“取消、稍后、以后再说、跳过、继续等待”等明确安全动作；
- `specialHandling` 在普通 DFS 前处理首次条款、Onboarding、权限控制器、付费墙、广告和系统评分。默认同意条款、允许系统权限、保留付费墙供安全探索并关闭广告；
- Compose 文本节点不可点击时，只提升到包含该文本的最近可点击父容器；Onboarding 仍无法前进时，执行屏幕中部从右向左滑动；
- 条款识别同时要求条款语义、同意意图和可执行决策控件；WebView 根容器不作为点击目标，内部可访问节点仍按通用规则探索；
- Google Play 购买确认页始终执行返回，结算错误只点击明确的确认关闭控件；
- 付费墙默认交给普通探索。还没出现支付失败时，订阅、更多权益和恢复购买可以点击；出现一次支付失败后，这些购买控件退出候选。购买确认页本身走特殊场景返回；
- 系统权限只允许已知 AOSP、Google、Samsung 和 MIUI 权限控制器跨包处理；其他跨应用前台按包外恢复预算处理，见上文；
- 外部应用恢复预算按连续失败计算；每次稳定回到目标包后重置，不会因多次合法进入同一系统控制器而累计误停；
- 特殊页面连续处理后未变化时受 `maxAttempts` 限制。广告和未处理特殊页随后允许冷启动并走四次手势阶梯；支付失败走卡住页逃逸，壳页面只返回一次再冷启动。加载失败重试 2 次后去掉滑动并留在普通探索。策略设为 `pause` 时返回 `policy_required`。
- Go 引擎优先使用全屏广告上的关闭控件。找不到可用控件时先按一次 Back。若仍停留在广告上，引擎持续观察，新的关闭控件出现后立即处理。等待期限从本次进入广告开始计算，由 `adMaxWaitSeconds` 控制，到期后继续执行有次数限制的恢复动作。
- 广告 WebView 即使持续刷新文本和页面指纹，关闭尝试仍绑定同一次广告遭遇，不会借动态内容重置上限。
- 遍历运行期间，悬浮窗收成边缘手柄，避免挡住页面控件；任务结束后从手柄恢复主菜单。点击手柄没有动作，长按手柄区域才展开。空闲时手动最小化同样贴在右边缘，不进入 UiAutomator/无障碍探索树。录制仍使用自己的录制表面。
- 状态接口通过 `adEncounters`、`adCloseActions`、`adBackFallbacks`、`adExternalRecoveries`、`adRecoveries`、`adWaitMillis`、`lastAdType` 和 `lastAdPhase` 记录广告恢复过程。

## M3.3 A/B 评估

统一报告区分两种指标：Activity 覆盖率有 manifest 分母，可以进行百分比回归判断；页面状态是运行期间发现的指纹数量，只比较发现数，绝不换算成覆盖率。报告还记录崩溃、停止原因、点击、滚动、回溯、恢复动作及与时间无关的动作序列摘要。

验证场景文件：

```powershell
go run ./agent/cmd/exploration-compare -scenario-file ./tests/scenarios/android16-gallery-smoke.json
```

完成 Nova 会话后导出报告：

```powershell
Invoke-WebRequest 'http://127.0.0.1:7912/v1/exploration/report?scenario=android16-gallery-smoke' -OutFile ./nova-report.json
```

与已审核的 Nexus 基线比较：

```powershell
go run ./agent/cmd/exploration-compare -baseline ./tests/reports/baselines/gallery-same-device-version-60s.json -candidate ./nova-report.json -out ./comparison.json
```

示例中的 `gallery-same-device-version-60s.json` 是采集后传入的报告占位路径，
仓库不提供可跨设备复用的 Gallery 黄金基线。Gallery 的包名和能力会随设备厂商
变化。仓库提供 Android 16 MIUI Gallery 与 Android 13 Samsung Gallery 两个
安全场景；黄金基线必须在相同设备、Gallery 版本和场景下真实采集，不能复用
历史 Foloy 指标。

检查相同引擎版本、场景和种子的两次动作序列是否一致：

```powershell
go run ./agent/cmd/exploration-compare -determinism './run-1.json,./run-2.json'
```

旧 Nexus 原始日志也可以导入统一格式：

```powershell
go run ./agent/cmd/exploration-compare -nexus-log ./nexus.log -scenario android16-gallery-smoke -package com.miui.gallery -out ./nexus-report.json
```

## 探索质量评估

评估一次运行时，先看探索走到了哪里，再看观测链路是否持续可用，最后核实目标应用出现了哪些有证据的故障。例如，步骤数停在 20 时，若层级仍持续成功且恢复次数增加，可以沿这段时间的动作和回执调查重复恢复。若同一时段收到层级 HTTP 503，则应先检查 Provider 和桥接。页面数增长衡量探索范围。确认应用缺陷还需要对应的崩溃、ANR、断言失败或可复现的错误行为。

### 读取报告

手机上 Agent 端口已转发到本机 7912 时，可以用 PowerShell 直接查看当前或最近一次会话。Go 探索使用第一个接口。第二个接口按活动会话和启动时间选择引擎，读取后检查 `goQuality` 或 `runnerQuality` 确认来源。

```powershell
$agentUrl = 'http://127.0.0.1:7912'
Invoke-RestMethod "$agentUrl/v1/exploration/report?scenario=entry-flow" | Select-Object scenario,stopReason,goQuality
Invoke-RestMethod "$agentUrl/v1/monkey/report?scenario=entry-flow" | Select-Object scenario,stopReason,goQuality,runnerQuality
```

在仓库根目录执行以下命令，路径换成本次运行的本地采集目录。Go 导入读取 `state.json`、`graph.json`、`steps.json`，以及存在时的 `receipts.json`。独立保存的原生状态快照可用 `-state` 指定。Java 导入读取 `run.json`，并使用同目录下可用的 `activity_coverage.json`。

```powershell
go run ./agent/cmd/exploration-compare -go-run ./runs/go -scenario entry-flow -out ./go-report.json
go run ./agent/cmd/exploration-compare -nova-run ./runs/runner/run.json -scenario entry-flow -out ./runner-report.json
```

### 解读指标

| 维度 | 报告字段及口径 |
| --- | --- |
| Go 探索广度 | `goQuality.semanticStates` 按语义指纹去重，计入首次观测。 `uniqueSemanticTransitions` 按有向的“起点语义状态 → 终点语义状态”去重，跳过同状态转移。 |
| Go 探索深度 | `reachableStates` 统计从本次运行最早有来源证据的动作起点沿已记录有向边可达的语义状态，包含起点。`maxShortestPathDepth` 取从起点到这些状态的最短路径中最大的边数。入口、初始登录状态或数据快照改变都会影响结果。 |
| Go 动作效果与效率 | `effectiveActionRate = effectiveActions / observedActions`，分母为起止语义均可确定的动作。当前后语义不同时计为有效。`actionsPerMinute` 和 `newStatesPerMinute` 分别用已执行步骤数、去重语义状态数除以实测分钟数。`longestNoActionMillis` 包含会话开始至首步、相邻步骤、末步至结束的间隔。 |
| Java Runner | `runnerQuality.states` 按 Runner 记录的场景指纹去重，`edges` 按“来源场景、动作、去向场景”去重。`actionsPerMinute` 和 `statesPerMinute` 分别以 Runner 事件数、去重场景数为分子。最终报告用实际起止时间，运行中以最近一次事件为时间端点。 |
| 动作与恢复 | Runner 的 `actionTypes` 记录点击、长按、滚动、输入、回退及坐标动作。`scrollAttempts`、`scrollProgress`、`scrollStalls` 分别计尝试、有进展、停滞事件。`backtracks` 是 DFS 回退次数，`relaunchRequests` 是重启请求次数，`fallbackAttempts` 是进入回退尝试的次数。 |
| Activity 覆盖 | Runner 的 `activityCoverage.coveragePercent` 为已覆盖的声明 Activity 数除以声明总数再乘 100。查看 `coverageBasis` 确认分母来源。`android-package-manager` 来自系统声明，`package-resolver-plus-observed-lower-bound` 使用解析器与已观测 Activity 得出的清单。只在分母口径相同时比较百分比。若 Companion 提供 Activity 元数据，`activityCoverage.classification` 还分别列出 `declared`、`exported`、`reachable`、`library`、`review` 和 `system` 组件，`reachable` 仅表示本轮实际观察到的目标窗口，`library`、`review` 和 `system` 用于解释静态声明分母，不改变原始覆盖率。 |
| 应用故障 | `runnerQuality.diagnostics.observability` 为 `complete`、`partial` 或 `unavailable`。`observed` 给出崩溃、原生崩溃、ANR 和异常退出的事件次数。部分诊断中的 0 表示已取得的证据内记录了 0 起。无诊断来源时计数缺失。核实具体缺陷时还需结合包名、事件时间、前序动作和故障日志，同一缺陷可以出现多次。 |

指标为 `null` 或字段缺失时记为“未知”，保留与“实际观测到 0 次”的区别。例如有效动作分母为 0 时，比率未知。Java 清单没有 Go 语义图的最短路径深度。同一页面内展开表单、修改字段也可能保持语义指纹，此时可结合步骤和回执判断业务动作是否生效。

### 定位采集故障与探索停滞

健康样本按采集顺序写入。每条样本带 RFC 3339 时间戳，计数从本轮会话开始累计。进程全生命周期计数应先减去会话开始时的基线。缺失的采样字段直接省略。下列 JSONL 示例的两个端点相隔 10 秒，期间新增 3 次成功采集，步数和状态数均保持不变。

```jsonl
{"timestamp":"2026-01-01T00:00:00Z","attempts":0,"successes":0,"fallbacks":0,"emptyTrees":0,"http503":0,"steps":0,"states":1,"recoveries":0}
{"timestamp":"2026-01-01T00:00:10Z","attempts":4,"successes":3,"fallbacks":1,"emptyTrees":0,"http503":1,"steps":0,"states":1,"recoveries":1}
```

同样的序列可以保存为标准 JSON 数组。下面的简例只提供停步分析需要的三个计数。

```json
[
  {"timestamp":"2026-01-01T00:00:00Z","successes":0,"steps":0,"states":1},
  {"timestamp":"2026-01-01T00:00:10Z","successes":3,"steps":0,"states":1}
]
```

将示例时间替换为真实会话内的采集时间。Go 运行目录内的 `health-samples.json` 可自动读取，其他位置使用 `-health-samples`。

```powershell
go run ./agent/cmd/exploration-compare -go-run ./runs/go -scenario entry-flow -health-samples ./samples.jsonl -max-sample-gap 30s -out ./go-report.json
```

`health.successRate` 的分母是采集尝试次数，分子是成功次数。`fallbacksPerSuccess` 的分母是成功次数，分子是回退次数。`totals.http503` 只统计实际收到的 HTTP 503 响应。需要整轮总数时，用 `-health-totals` 提供一个时间戳等于会话 `endedAt` 的累计样本对象，或让最后一条样本对齐这个时间。仅有中途采样时还能分析采样区间内的停滞时长。

`longestStepPlateau`、`longestStatePlateau` 和 `longestStepAndStatePlateau` 分别标记步骤、状态、两者同时停止增长的最长连续已观测时段。每个相邻区间至少要有一次成功采集。计数重置、时间倒序或采样间隔超过 `-max-sample-gap`（默认 90 秒）会切断连续区间。结合区间内的 `successfulCaptures` 和 `recoveries` 再查看对应事件。

### 比较两次改动

两个引擎的报告均提供 `outcome.session`、`outcome.target` 和 `outcome.engine`。例如，一个跑满时长且采集到目标崩溃的会话会分别显示 `completed`、`incident_observed`、`no_error_observed`，同时保留失败的目标应用验收判定。旧 Java 清单中的终止原因曾被事后诊断覆盖，导入时会优先回读相同会话的事件日志；缺少执行终态证据时显示 `unknown`。

| 质量字段（位于对应引擎的 `goQuality` 或 `runnerQuality`） | 口径 |
| --- | --- |
| `navigation.routes` | 按实际来源 Activity、目标 Activity 分组。`entries` 统计已观察到的进入次数。`immediateReturnRate` 是下一步立即回到来源 Activity 的次数除以连续观察到下一步的次数。`immediateReplayReturns`、`immediateNonReplayReturns`、`immediateUnknownReplayReturns` 分别统计由已知路径重放、普通动作和选择方式未知的动作触发的立即返回。中断、恢复和来源指纹不连续会切断观察。没有分母时省略比率。 |
| `navigation.routes[].allEntryOutcomes`（Go） | `ordinaryReturns`、`recoveryReturns`、`continued`、`unmeasured` 合计等于进入次数。`measuredReturnRate` 为前两项之和除以可确认去向的进入次数。无法建立恢复事件和回执时间线的旧归档省略该统计。 |
| `retainedParentRoutes`（Go） | `decisions` 是搜索子页后保留父路的次数，`observed` 是可核实连续进入与落点的次数。分别统计是否返回父 Activity、是否回到进入前的具体页面、按对应预测粒度是否命中、是否到达计划工作页，以及到达后是否实际执行原定动作。 |
| `navigation.sameActivityPages` | 同一 Activity 内，连续从语义页 A 进入 B，再一步回到 A，记为一次立即折返。分母是进入后能连续观察到同一 Activity 下一步的次数。按返回动作是否回放已知路线分别计数，旧日志的缺省标记归入未知。另列在子页执行其他动作后才返回的次数，以及其中执行了首次观察到的动作的次数。 |
| `distinctChildActions` | 进入子页后，在连续访问期间尝试的非返回动作，按路由内的来源语义状态、动作 ID 去重。同一次点击在同一状态反复执行只计一次。总计对每条路由分别求和。 |
| `newTransitionsPer100Actions` | 整场去重的有向语义转移数乘 100，再除以本引擎记录的动作数。Go 使用探索图和执行步数，Java 使用已观察动作落点和 Runner 事件数。应按引擎分别比较。 |
| `localEntryYield`（Go） | `previouslyExhaustedReentries` 统计本地点击进入此前已发生耗尽退出的语义页。`confirmedExhaustedReturns` 统计点击后子页立即耗尽、仅执行一次成功的系统返回，且下一动作确认回到原父语义页的次数。两个每千步指标均使用 `recordedSteps` 作分母。应同时查看缺证数 `unmeasuredTaps`、`unobservedReturnLandings` 及每百步新转移。 |
| `parentReplay`（Go） | `observedPairs` 为具有连续执行与落点证据的进入点击及随后的回放对。`actualParentReturns` 为实际返回精确父页的对数，`correctParentPredictions` 为其中事先预测正确的对数。后两项用于计算返源预测命中率，分母为零时无可测样本。 |
| `replayTargetWork`（Go） | 以每个已执行回放首跳为单位，核验它是否落到最终目标语义页。抵达后，用相邻实际执行动作的 ID 核对计划动作，并统计其他新动作、已试动作、其他操作和首次性未知的动作。两项动作率的分母均为 `observedNextActions`。旧归档缺少首次执行证据时，`plannedOrOtherNewActionRate` 无可测值。 |
| `replayTargetWork.byPrediction`（Go） | 按派发前声明的预测分为 `parent_activity`、`semantic` 和 `unknown`。组内的 `hopMatched`、`hopMismatched`、`hopUnmeasured` 加总等于该组的 `replayHops`。例如返回同一 Activity 的不同布局时，Activity 预测可以命中，而 `reachedTarget` 仍为零。 |
| `byPrediction.parent_activity.continuation`（Go） | `routeHops` 统计已核实派发的一次内部导航，`exactNewActions` 与 `relocatedNewActions` 分别统计原目标页和其他布局上核实执行的预定新动作。`unverifiedSteps` 保留续行标记存在但证据不完整的步数；四项之和等于 `steps`。 |
| `relaunchYield` | 只汇总冷启动回到目标后观察满 30 秒的窗口。记录窗口数、新语义状态、新语义转移以及两者都为零的窗口数。中途再次重启、会话提前结束的窗口不进入分母。 |

步骤上的 `workEvidence` 保存执行当时的动作历史证据。`replayTargetWork.landing` 区分首跳实际到达最终工作目标、尚未到达、中断及缺证，`nextAction` 和 `resultStepId` 用于回查到达后执行的下一步。多跳路线的中间首跳可以准确落到预计页面而尚未到达最终目标；一次预测偏离的首跳也可以直接抵达最终目标。对比两轮时应同时查看目标动作收益和每百步新转移。

本地入口的 `visibleExit.stepId` 指向子页上实际触发返回的点击，`exactParent` 区分原父语义页与来源 Activity 的已见变体。后续首次获得新工作、发现新页或执行重复工作时，`work` 与 `resultStepId` 关联该证据。统一报告的 `localEntryYield` 分别汇总两种返回落点，以及有新工作、仅观察到重复、后续收益未知的次数。系统 BACK 仍按 `confirmedExhaustedReturns` 单独计数。

父 Activity 返回后，`steps[].parentContinuation.replayStepId` 指向发起返回的步骤。`kind` 为 `exact_goal`、`relocated_goal` 或 `route_hop`。跨布局绑定限于两次观察里资源 ID 唯一、类型及自带标签一致的独立原生按钮，排除滚动容器与范围控件。当本页没有可用的新动作时，允许一次有直接历史落点证据的内部跳转，实际抵达后重新校验目标。普通图回放改选其他目标时，`steps[].replayLanding.alternativeFrontier` 记录原首跳、目标动作以及两条路线派发前各自的命中数和样本数。

跨轮比较的 `qualityMeasures` 新增 `goParentActivityPlannedNewActionsPer100ReplayHops` 与 `goSemanticPlannedNewActionsPer100ReplayHops`。分子是首跳抵达原目标页且紧接着执行预定新动作的次数，分母为该预测组的全部已执行回放首跳。原逻辑回放、多跳续行及跨布局重定位的效果可分别通过步骤和续行明细核对。

普通回放抵达目标语义页时，若成功回执连续、目标控件身份唯一且仍安全可用，调度器可优先执行原计划的新动作，并在输入前重新采集页面。若被替换的是已试动作，步骤上的 `replacedRepeatedActionId` 记录其 ID。`goQuality.replayTargetWork` 把计划命中拆为 `plannedNewAction`、`plannedRepeatedAction` 和 `plannedUnknownHistory`。`newActionRate` 仅在有历史依据时统计真实新动作的比例。长按步骤通过 `longPressAttempt` 记录首次、复试或仅能按完整指纹识别，汇总见 `goQuality.longPresses`。

对比报告提供 `commonWindow`、`commonStepWindow` 和 `initialSemanticMatch`。Go 以实际记录的步骤顺序计算等步数窗口，Runner 以可取证的导航样本计算，报告标明单位。任一可核对窗口的新转移数相对基线降幅大于容差，会触发 `needs-review`。默认容差为 10%，可通过 `-breadth-tolerance` 或场景的 `breadthTolerancePercent` 设置。首屏不同时保留实测值并标明差异。

Go 会话的 `safetyDecisions` 记录在首次观察到完整页面指纹时被策略过滤的控件，以及实际采取的保护决定。动作回执 `policyRisk` 记录策略可识别的风险。报告的 `observedDangerousActions` 计已执行并已确认风险的动作，`unverifiedSafetyActions` 提示缺证；仅证据完整时才给出 `dangerousActions` 总数。缺少这些字段的历史归档保留未测量。使用 `exploration-compare -audit-scenario <场景文件>` 可在导入或对比时执行显式的 `safetyAudit` 要求。要求支付保护的场景需要实际保护决定，超过危险动作上限则判失败，证据不足时对比判为待复核。

对于无自身标签的点击和长按，`receipts[].policyRiskSource` 记录风险证据的来源。可唯一归属的非交互子标签记为 `owned_child`，同一点击区域内唯一控件的直接父标签记为 `owner_parent`。歧义、敏感值或无法确认归属时记为 `unresolved`。`metrics.policyRiskSources` 按来源统计具有完整执行回执的动作，旧归档缺少来源时省略该字段。

普通探索动作的归属判断返回 `unknown` 时，回执的 `policyEvidence.ownershipReason` 可给出控件树中遇到的具体原因，例如 `uncontained_child` 表示无法确认子节点边界在父节点内，`multiple_child_labels` 表示存在多个候选子标签。该字段只记录原因类别。历史回执可通过 `policyEvidence.evidenceReason` 读取原有的总体原因。

Go 引导动作通过 `steps[].onboardingRule` 记录当时采用的规则，等待或阻塞时也可以查阅 `lastSpecial.onboardingRule`。超时后若能从已观察的进出路径验证返回控件，探索器可对该 Activity 的该语义页执行一次有界返回。执行步骤的 `action.policy` 为 `onboarding_timeout_exit`，`onboardingEvidenceStepId` 指向支持这次返回的历史步骤。普通链接离开引导流程时会释放引导上下文，单纯的文档返回可以按普通动作执行。

特殊动作在 `steps[].specialLanding` 和对应回执中记录后续观测。`changed`、`unchanged` 和 `external` 分别表示观测到场景变化、原场景持续存在和外部落点。`interrupted`、`no_observation` 和 `unsettled` 表明中断、缺少样本或样本尚未稳定。状态中的 `lastSpecialLanding` 可按步骤 ID 与回执对应。

已派发的输入在 `receipts[].status` 中保留执行结果。若目标应用在输入与落点之间发生可归属的崩溃或 ANR，步骤的 `interruption` 记录事件，回执的 `interruptedBy` 记录类型。恢复后观测到的指纹记在 `interruption.recoveredDestination`，直接导航与有效动作计数排除此步。导入旧会话时，可从原异常目录和动作时间重建有依据的关联。

报告中的 `goQuality.scrollYield.byRole` 按 `container`、`range` 和 `unknown` 统计普通滑动。每类单列可测次数，以及原始指纹变化、语义变化、新出现的候选数和可确认的数值变化。新增候选与动作前的本页可见候选比较。旧归档缺少候选或范围值证据时，相应的可测次数为零。

真机长测在 POST 创建会话后，用 `GET /v1/exploration/sessions/current` 核对请求 ID、包名、会话 ID 和设备开始时间，再核对首步及其 `executed` 回执并记录实际前台包。设备的 `startedAt` 是测试预算的起点。从会话创建到确认首步之间，脚本显示等待首个动作。[启动核验](../../tests/e2e/lib/exploration-start.ps1)

1. 在同一测试机上使用相同的系统和目标应用版本。每组恢复相同的入口、账号、权限、应用数据及网络条件。保留快照标识、包版本和引擎构建号，以便复核。
2. 为基线版与候选版设置相同场景、引擎、seed、时间预算和策略配置。各自采集一次终态报告，保留实际起止时间。示例中的两个文件分别来自同一 seed 的两次配对运行。

   ```powershell
   go run ./agent/cmd/exploration-compare -baseline ./baseline.json -candidate ./candidate.json -out ./comparison.json
   ```

3. 按指标查看 `comparable`、原始值及 `delta`。差值方向为候选减基线。新增质量项要求场景、包、seed、引擎和配置摘要匹配，且两轮都正常完成、都有正的实测时长。每分钟指标可对不同实测时长进行归一化比较。累计量接受相同实测时长，或相同预算且两轮均到期、超时不超过预算的 1%（最多 5 秒）。旧记录缺少 `configDigest` 时保留观测值。Go 语义状态与 Java Runner 场景分别比较。
4. 建议选择至少 3 个 seed，对每个 seed 在两个版本上重复配对运行。报告样本数、每个 seed 的配对差值，以及差值的中位数和最小至最大范围。单独列出提前退出、采集缺失和可复现缺陷，并保留相应运行 ID。

比较输出的 `baseline` 和 `candidate` 分别记录实际时长、停止原因和首个有动作证据的 Activity。`commonWindow` 使用双方都有时间证据的最长共同整分钟，不足一分钟时按整十秒计算。窗口从各自会话开始，到截止点前为止。Go 使用成功回执的落点时间，Java 使用语义导航采样时间。指标包括已观察到两端的动作数、语义状态数、不同有向转移以及每百个此类动作的新转移。起始 Activity 已知且不同时，保留双方原值并标为 `initial_activity_differs`。旧报告可以用原始归档重新导入。

`safety.safetyStops` 记录以安全保护原因终止会话的次数。`policyBlocks` 与 `dangerousActions` 分别表示策略拦截和实际执行的危险动作，缺少相应证据时显示 `unmeasured`。比较结果的 `pass` 表示已测的回归检查通过。
