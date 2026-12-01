# Scheduled Task 插件执行契约 V1

计划任务只是调度控制面：设置触发时间、启停、手动运行、避免同一任务重入、保存运行记录。插件负责具体业务。现有账号活动和自定义命令保持兼容。

## 安装与发现

在现有 AIH capability 插件清单的 contributes 中声明
`{"id":"my.backup.run","capability":"scheduled.task","version":1,"failurePolicy":"deny"}`。
一个 contribution 对应一种可执行任务；一个插件可以声明多项。使用现有
`ctx.aih.register(contributionId, handler)` 注册，无需修改 Scheduler 或新增管理路由。
可直接安装示例：

```sh
aih plugin install examples/plugins/scheduled-task
aih plugin enable example.scheduled-task --accept-permissions
```

安装未启用的插件不可发现。启用或更新时，Plugin Host 在候选代次中调用 describe，
仅在描述符全部合法后发布不可变目录；描述失败拒绝候选代次，不替换健康代次。
GET /v1/management/webui/scheduled-tasks 的 events 自动包含活跃任务。
事件 ID 为宿主生成的 plugin: + SHA-256(JSON([pluginId, instanceId, contributionId]))，
同时返回上述三个原始标识。不能由插件自定义或由客户端指定任意贡献项调用。
升级时保留三个标识即可保留原任务绑定；停用/卸载后原定义和历史保留并标记不可用，
后续触发记录 plugin_task_unavailable；恢复同一身份后重新可用。

## describe

输入：`{"schemaVersion":1,"kind":"describe"}`，3 秒内返回，不执行实际任务。

输出：schemaVersion=1、label（非空，最多 256 UTF-8 字节）、description（最多
2048 字节）、timeoutMs（默认 600000；1000–1800000）、params（最多 32 个）。

每个参数：key（字母开头，字母数字下划线点连字符，最多 64 字符）、label、
description（可选）、required（可选）、type（string/boolean/enum）。enum
必须声明 options: [{value,label,description?}]（最多 64 个，无重复）。不支持动态账号
候选项。参数表单自动生成；未知参数、错误类型、缺失必填项在保存和执行时拒绝。
字符串最多 8192 UTF-8 字节，参数 JSON 总量最多 48 KiB。不要将凭据填入任务参数；
它们与运行记录一样属于普通持久化数据。凭据应由插件自行通过既有安全配置管理。

## run

```json
{
  "schemaVersion": 1,
  "kind": "run",
  "taskId": "stask-...",
  "runId": "srec-...",
  "trigger": "manual",
  "startedAt": 1796094000000,
  "params": {"message":"hello","uppercase":true}
}
```

定时触发额外传入 scheduledAt（毫秒时间戳）。runId 与最终运行记录 ID 一致。
每次执行重新解析当前活跃代次并持有租约，重新校验参数；不会执行其他贡献项或
自动重试失败任务。相同任务及同事件同参数执行受原有并发护栏保护。
停止调度只阻止新的自动触发，不取消已开始的任务；手动执行保持原有语义。

结果：`{"schemaVersion":1,"status":"ok","summary":"完成"}`。
status 必须为 ok/error/skipped；error 状态可返回短错误码；成功或跳过不得附 error。
摘要最多保留 400 字符、错误最多 128 字符，控制字符替换为空格。
RPC 超时、取消、异常、无效响应分别由宿主转为任务失败；插件必须遵守 context.signal
与 context.deadline，取消子进程、清理资源并返回。插件更新/停用时既有宿主排空策略
可能取消在途任务；不保证任意不合作的脚本或它的子进程树会被强制终止。
插件自行实现幂等性、业务补偿与结果脱敏；不应将密码、令牌或完整 stdout 写进摘要。

## 用户脚本接入

examples/plugins/scheduled-task 包含可安装的 Node 包装器和独立 task.js。
包装器可以替换为 execFile('python3', [scriptPath, ...args], {signal: context.signal})
或 execFile('/bin/sh', [scriptPath, ...args], {signal: context.signal})；
Windows 使用本机已有解释器。固定可执行文件和 argv，不拼接用户参数为 shell 字符串。
脚本必须在插件宿主所在机器具备依赖和访问权限。安装插件即信任其代码；
现有 Node/process Plugin Host 不是针对恶意代码的 OS 沙箱，不自动获得隔离能力。
