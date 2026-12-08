# 构建与发布门禁脚本

此目录保存仓库级源码、构建和发布门禁。真机及跨组件测试已统一迁入
[`tests/e2e/`](../tests/e2e/)，场景和报告约定见
[`tests/README.md`](../tests/README.md)。

## 基础与发布门禁

- `test-first-commit.ps1`：提交前的源文件、敏感内容和大文件检查。
- `test-race.ps1`：Go Agent 竞态检测。
- `test-build-release.ps1`：全部 PowerShell 语法、可复现文本和 runtime bundle
  元数据测试，不执行签名构建。
- `test-release.ps1`：构建、测试、脚本语法、发布清单和跨项目合同的综合发布门禁。
- `new-lan-token.ps1`：生成仓库外的密码学随机 LAN API 令牌文件，默认拒绝覆盖。
- `validate-artifact-size.ps1`：发布载荷大小预算检查。
- `validate-runtime-bundle.ps1`：校验现有内嵌组件的集合、哈希、APK 元数据与签名。
- `sync-runtime-bundle.ps1`：同步并校验 Agent 内嵌运行组件。

## 调用约定

```powershell
.\scripts\test-first-commit.ps1
.\scripts\test-build-release.ps1
.\scripts\test-race.ps1
.\scripts\new-lan-token.ps1
.\tests\e2e\validate-runner.ps1 -Serial <设备序列号>
```

构建产物仍写入根目录 `dist/`；本地测试报告统一写入
`tests/reports/`。

根目录 `build.ps1` 默认执行需要签名的正式构建；无签名开发构建必须显式使用
`-Development`。发布清单优先读取 `SOURCE_DATE_EPOCH`，未设置时使用当前 Git
提交时间，无提交时才使用当前 UTC 时间。清单、SBOM 副本和
`THIRD_PARTY_NOTICES.txt` 均写为无 BOM UTF-8 和 LF 换行。

## 发布构建与探索回归

构建后对 ARM64、ARMv7 两个实际 ELF 执行白盒校验。构建入口和正式发布校验都运行 `agent/cmd/release-agent-check`。校验项目包括 ELF 位宽与机器类型、Go 主包、Linux 目标、静态 Go 构建设置，以及可加载段中的内嵌清单、Runner 和三个 APK 的完整字节。包体预算、签名校验和部署回滚沿用现有门禁。单测从源码链接真实 Agent，并在内存中模拟架构错标、文件截断和内嵌组件损坏。

真机性能基准使用每次完整会话单独归档的 JSON。保存系统构建指纹、应用版本、策略摘要、起始页面、运行 Agent 的 SHA-256 和设备证据索引摘要。通过 ADB 读取运行进程摘要并保存到本轮测试记录。导入时重新计算 state、graph、steps、receipts 和 health-samples 五项归档的摘要，再通过现有 Go 评估器计算语义转移、图深度、最长无操作时间和采集健康数据。

```powershell
$deviceBuild = (adb -s $serial shell getprop ro.build.fingerprint).Trim()
$agentSha = (adb -s $serial shell 'p=$(pidof xtest-nova-agent); sha256sum /proc/$p/exe').Split(' ')[0]
# $runDir 为 adb pull 取回的本轮设备归档目录
./tests/e2e/measure-release-exploration.ps1 -RunDir $runDir -DeviceBuild $deviceBuild -AgentSha256 $agentSha |
    Set-Content -Encoding utf8 candidate.json
./scripts/compare-release-exploration.ps1 -BaselinePath $baseline -CandidatePath candidate.json
./scripts/test-release.ps1 -ExplorationBaseline $baseline -ExplorationCandidate candidate.json
```

带探索样本的发布校验要求候选 SHA-256 匹配正式发布清单中的 Agent。同一份证据重复提交、应用版本或设备系统变化、时长或起始状态不一致都会中止比较。已有包体和白盒门禁可独立执行，日志会显示是否执行了真机比较。

| 指标 | 初始复核阈值 |
| --- | --- |
| 完整时长、采集证据、危险输入 | 必须按时结束，有成功采集和执行回执，已观测危险输入为零 |
| 风险审计证据 | 每百次已执行动作的未核实记录数比基准增加超过 5 条触发复核。记录包含未知风险、回执缺失及步骤关联异常。 |
| 执行动作、语义页面、唯一语义转移 | 相对参考样本各允许下降 10% |
| 覆盖 Activity 数、图深度 | 同分母、同起点下，任一减少触发复核 |
| 采集健康 | 503 或空树次数增加，或成功率下降超过 1 个百分点触发复核 |
| 最长无动作时间 | 超过参考值 × 1.10 + 5 秒触发复核，含末次动作到结束的间隔 |
| 广告后恢复、直接恢复、原页恢复比例 | 各自分母两轮均至少 5 次时，下降超过 20 个百分点触发复核 |
| 有效动作、首次探索动作（v2） | 分别至少达到基准的 90%。首次探索要求步骤标记为 `new_frontier`。普通滑动还要求它是本轮在该来源页面指纹上首次成功执行该动作 ID |
| 末次动作距结束、累计等待可探索入口（v2） | 分别以基准 × 1.10 + 5 秒与 30 秒两者的较大值为上限。30 秒覆盖一次恢复观察窗口 |

v2 另记录付款保护判定次数。不同探索路径遇到的付费控件数量会变化，安全门禁仍使用已执行危险输入和风险审计证据。被测应用产生异常时，先按归档核对目标进程和异常证据，再判断是否需要重新采集性能对照。使用 v1 基准时比较双方已有的 v1 指标，使用 v2 基准时要求候选提供完整 v2 指标。

重算和新采集的 v2 成绩带有 `newFrontierBasis=dispatched_swipe_history/v1`。评分按步骤的派发顺序和执行回执追踪普通滑动，动作 ID 已区分方向。成功的路径重放也会占用首次执行位置，失败、拒绝、恢复、回溯和特殊页面动作均不占用。回执缺失或关联不清时，`unverifiedFrontierHistory` 记录缺证数量，首次探索数置为 `null`。比较两份不同口径的 v2 成绩前，用上方采集命令分别读取原始归档并将结果另存。旧成绩仍可复现当时的同口径比较。

用 `test-release.ps1` 验收正式产物时，新口径候选的 `repeatedSwipeFrontierCorrections` 必须为零。每一次纠偏都表示该产物在原始归档里把重复滑动误标为首次探索。历史基准保留实际纠偏数，独立运行 `compare-release-exploration.ps1` 可以比较两份已纠偏的历史成绩。

每个设备与应用版本首轮数据作为观测参考。阈值用于拦截候选并安排同条件复测，需积累独立样本后才能估计正常波动。应用崩溃、ANR 和日志截断状态随样本保存，供人工核对工具发现的问题。更新基准时保留原样本，记录变更原因。
