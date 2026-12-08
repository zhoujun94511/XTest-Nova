# XTest Nova 测试目录

本目录集中保存跨组件、真机和端到端测试资产。Go 单元测试仍以 `_test.go`
形式与被测包同目录存放，这是 Go 工具链访问包内实现和执行 `go test ./...`
所要求的标准布局。

## 目录

- [`e2e/`](e2e/)：真机、兼容性、长稳、录制回放和探索验证脚本。
- [`e2e/lib/`](e2e/lib/)：真机测试共享的设备安全与清理函数。
- [`scenarios/`](scenarios/)：当前可执行的探索、游戏和验证夹具场景。
- [`scenarios/baselines/`](scenarios/baselines/)：黄金基线命名与采集约定。
- [`archive/`](archive/)：仅用于历史结论追溯的旧场景和基线。
- `reports/`：本地测试输出，受 `.gitignore` 排除，不进入版本库。

## 执行方式

所有命令均从仓库根目录执行。例如：

```powershell
.\tests\e2e\validate-runner.ps1 -Serial <设备序列号>
.\tests\e2e\validate-device-matrix.ps1 -Serial @('<设备1>','<设备2>')
.\tests\e2e\validate-exploration-golden.ps1 -ScenarioFile <场景文件> -BaselineReport <基线报告> -CandidateReport <候选报告>
```

仓库级源码、竞态和发布门禁仍位于 [`scripts/`](../scripts/README.md)：

```powershell
go test ./agent/...
.\scripts\test-race.ps1
.\scripts\test-first-commit.ps1
```

真机脚本默认从根目录 `dist/` 读取已构建产物，并将输出写入
`tests/reports/`。测试退出时必须清理自身创建的设备文件、端口转发、进程和
临时应用，不得覆盖用户已有组件。

## 从首页发现深层故障

独立的 Discovery 夹具使用两个归档入口和一个可以继续深入的项目入口。归档入口通向同一耗尽页。项目入口可进入记录页，点击记录会产生可核对堆栈的 Java 异常。子 Activity 均不导出。用 `fixtures/validation-app/build.ps1 -Discovery` 和现有签名参数构建并安装 `xtest-nova-discovery.apk`，在目标设备部署待测 Agent 并启动服务。

```powershell
.\tests\e2e\run-blind-discovery.ps1 -Serial <序列号> -OutputDir <本轮目录> -Seeds @(41,73) -DurationSeconds 90
python tests/e2e/run-discovery-monkey.py --serial <同一序列号> --out <新的Monkey目录> --seconds 90 --seeds 41 73
```

Nova 的脚本通过主入口启动目标，保留同版本 Agent 的活动历史，以 350 毫秒间隔运行。每个种子都必须从首页执行到两跳后的记录页，并有相同测试故障对应的步骤回执、系统事件和已归档堆栈。输出的 `discovery-summary.json` 包含逐种子的首次到达步数、Activity 跳数、首次检出耗时、异常签名和实际停止原因。可用 `validate-blind-discovery.py --help` 查看离线重算参数。严格模式会检查同种测试条件、设备、夹具 APK 和 Agent 哈希。旧归档可在缺少设备元数据时单独复算。

Android Monkey 使用相同夹具、种子、启动方式、动作间隔和时限，按系统 Activity 记录与 Monkey 捕获的异常堆栈独立计量。两种引擎使用各自的随机事件算法。报告按相同种子配对，不要求它们产生相同操作。

可用同一构建脚本的 `-DiscoveryFixed` 生成修复版 `xtest-nova-discovery-fixed.apk`。从故障版归档用 `go run ./agent/cmd/incident-case -run <归档目录> -incident <异常子目录> -out <用例文件>` 导出回放请求。分别在故障版和修复版上恢复用例要求的起始页，向 `POST /v1/replays` 提交同一用例，核对动作回执及 `incidentResult`。修复版的末步在同一记录页显示 `Record opened`，可用界面层级确认到达原故障点。
