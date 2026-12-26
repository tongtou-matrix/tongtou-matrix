# `internal/observe`

本地指标与审计查询包。`Collector.Collect` 聚合任务、租约、审批、文件锁、裁决和真实审计链校验；未实测的水位、Token 与模型保持 `nil`/`unknown`。`BuildCrashPreview` 只有显式 opt-in 才输出四字段脱敏 JSON。

本地文件锁使用 `golang.org/x/sys`，Windows 通过 `internal/brand` 校验私有目录与文件句柄。`ObserveStore` 是只读边界，调用方可接入自己的持久化实现；`MemoryObserveStore` 提供并发安全的本地实现。内存实现按事件内容和前序哈希生成 SHA-256 审计链，核验时重算每个条目。`NewCollector(st)` 装配后，调用 `Collect(ctx, taskID, seatInputs)` 获取本地快照，或 `QueryAuditChain(ctx, limit)` 核验审计链。

## 使用示例

`collector := NewCollector(st)`；`snapshot, err := collector.Collect(ctx, taskID, nil)` 返回未测得字段为 `nil` 的快照。要审计展示有限条目时调用 `collector.QueryAuditChain(ctx, 100)`，同时检查 `report.Valid` 与返回错误。

在仓根运行 `go test -race -count=1 ./internal/observe`。默认远端遥测开关恒关；测试覆盖篡改检测和并发读写。

长连接运行时通过 `SeatObserveInput.Lifecycle` 传入本地采样。`Snapshot.SeatLifecycles` 按席位保存即时状态，未采样时省略该字段。回合在途或待审批时为 `active`，进程存活且在空闲宽限期内为 `idle_warm`，只有无在途、无待审批并确认整棵进程树退出后才为 `dormant`。连接损坏且尚未确认退出时保留 `transport_broken` 标志，无活动时状态留空。采集本身不发起探活、模型调用或会话恢复。
