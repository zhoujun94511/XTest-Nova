# Gallery 黄金基线

当前可执行场景使用系统 Gallery，不再使用 Foloy。Gallery 会随设备厂商和系统版本变化，因此黄金报告必须在同一设备、同一 Gallery 版本和同一安全场景上实际采集，不能把历史 Foloy 数字改名复用。

建议文件名：

- `nexus-android16-miui-gallery-60s.json`
- `nexus-android13-samsung-gallery-60s.json`

取得真实参考报告后，再将其传给
`tests/e2e/validate-exploration-golden.ps1`。旧 Foloy 运行事实仅保留在历史
验证文档中，不再属于 `tests/scenarios/` 下的可执行测试对象或黄金基线。

## Nova Go 真机发布样本

- `xiaomi-calorie-20-3600s.json` 为小米 Calorie versionCode 20 的一小时探索参考。
- `honor-shortmax-2991-1800s.json` 为荣耀 ShortMax versionCode 2991 的半小时探索参考。
- `honor-shortmax-2991-1800s-20261205.json` 冻结同设备同版本归档 `20261205_141131`，用作起始语义为 `25aafd0e8f4ecdf41db28837` 的 v2 参考。该轮 449 个有效动作、417 个首次探索动作，末段无动作 1.492 秒，最长无动作 75.793 秒。两个后续同版本归档 `144808`、`152623` 是已知长时间停滞样本，分别以 1,079 秒和 1,099 秒的末段无动作触发比较器复核。它们可用于验证门禁仍能拦截长时间停滞。每次比较均使用实际归档独立生成候选成绩。

从上述两份停滞归档生成的成绩位于 [negative-controls](../negative-controls)。`scripts/test-exploration-release.ps1` 会分别加载这两份成绩，核对有效动作、首次探索动作、末段无动作和累计等待四项都能触发回归复核。

按设备系统、应用版本和起点选择对应记录。指标、采集方法和发布命令见 [发布构建与探索回归](../../../scripts/README.md#发布构建与探索回归)。
