'use strict';

(function (root) {
  const data = {
    gateway: {
      title: '模型请求：三种运行方式',
      intro: '按任务需要选择账号池调度、固定账号 Relay 或本地原生直连。',
      guide: 'docs/guides/accounts.md',
      scenarios: {
        pool: {
          label: 'Gateway 账号池',
          steps: [
            {
              title: '发起模型请求',
              body: '从 CLI 或 WebUI 使用已配置的模型与推理凭据发起请求。',
              check: '入口：aih codex / aih claude / WebUI Chat',
              tone: 'normal'
            },
            {
              title: 'AIH Server 路由',
              body: '请求进入所选 AIH Server，由网关统一解析协议、模型与可用账号池。',
              check: '路径：Client → AIH Server Gateway',
              tone: 'normal'
            },
            {
              title: '选择账号并转发上游',
              body: 'Server 按路由策略挑选可用账号，通过对应协议适配器流式转发至上游。',
              check: '协议：OpenAI / Anthropic / Gemini 适配器',
              tone: 'normal'
            },
            {
              title: '流式返回结果',
              body: '响应、工具调用与用量事件统一回到客户端并写入本地用量投影。',
              check: '完成：可在 aih usage 查看用量分布',
              tone: 'success'
            }
          ],
          result: '账号池模式通过 AIH Server 自动调度可用账号并汇总用量。'
        },
        relay: {
          label: '固定账号 Relay',
          steps: [
            {
              title: '指定目标账号编号',
              body: '执行 aih codex relay 1 等命令，将请求锁定到目标 Server 的指定账号。',
              check: '语法：aih codex relay <id>',
              tone: 'normal'
            },
            {
              title: 'Server 解析固定账号',
              body: '目标 AIH Server 按自身账号列表解析编号，加载该账号的凭据与模型配置。',
              check: '来源：目标 Server 账号库',
              tone: 'normal'
            },
            {
              title: '经协议适配器转发',
              body: '请求经 Server 固定转发至上游；失败时原样返回该账号错误，不会自动切换。',
              check: '策略：Pinned Single Account',
              tone: 'normal'
            },
            {
              title: '接收指定账号响应',
              body: '客户端获得该账号的完整响应或原始错误，便于定向排障与上下文隔离。',
              check: '完成：固定 Relay 仍经过 Server',
              tone: 'success'
            }
          ],
          result: '固定 Relay 将请求严格锁定在目标 Server 的指定账号上。'
        },
        direct: {
          label: 'Native Direct',
          steps: [
            {
              title: '读取本地原生账号',
              body: '执行 aih codex 1 等命令，直接选用本机 AIH 管理的原生账号投影。',
              check: '来源：本地原生账号库',
              tone: 'normal'
            },
            {
              title: '注入客户端运行环境',
              body: 'CLI 启动对应原生客户端并注入登录态、配置与可选代理出口。',
              check: '支持：原生工具参数与交互体验',
              tone: 'normal'
            },
            {
              title: '直连上游服务',
              body: '请求由原生客户端直接发往上游，不经过 AIH Server Relay。',
              check: '路径：Native CLI → Upstream',
              tone: 'normal'
            },
            {
              title: '在客户端查看输出',
              body: '直接获得原生客户端的流式输出、工具执行与会话记录。',
              check: '完成：本地直连低延迟运行',
              tone: 'success'
            }
          ],
          result: 'Native Direct 使用本地账号直连上游，保留原生客户端全部特性。'
        },
        failure: {
          label: '请求失败处理',
          steps: [
            {
              title: '定位运行路径',
              body: '确认当前请求走的是账号池、固定 Relay 还是本地 Native Direct。',
              check: '命令：aih ls / aih server status',
              tone: 'normal'
            },
            {
              title: '检查账号与模型',
              body: '查看目标账号状态、额度余量以及所选模型是否可用。',
              check: '命令：aih <provider> models',
              tone: 'normal'
            },
            {
              title: '返回原始错误',
              body: '认证、限流、额度或协议错误会原样透传，按具体错误码修正后再重试。',
              check: '提示：aih doctor 可辅助诊断环境与网络',
              tone: 'error'
            }
          ],
          result: '失败时保留原始错误上下文，便于快速定位并修复。'
        }
      }
    },
    server: {
      title: 'Server：从连接到多机切换',
      intro: '添加可达地址与管理凭据，即可在 CLI 与 WebUI 间无缝切换目标 Server。',
      guide: 'docs/guides/server.md',
      scenarios: {
        success: {
          label: '探测并选择',
          steps: [
            {
              title: '填写连接信息',
              body: '在 Server 页面填写名称、可达 URL 与 Management Key。',
              check: '示例：http://127.0.0.1:9527 或受控 HTTPS',
              tone: 'normal'
            },
            {
              title: '探测连接与认证',
              body: 'Server 校验连通性、鉴权状态与设备身份并保存连接配置。',
              check: '状态：通过后标记为可用连接',
              tone: 'normal'
            },
            {
              title: '切换目标 Server',
              body: '选定设备后，账号、模型、插件与工作区清单自动同步为该 Server 视图。',
              check: '入口：WebUI 顶部设备切换 / aih server',
              tone: 'normal'
            },
            {
              title: '进入业务管理',
              body: '开始管理该设备上的账号池、网关路由、SSH 开发机与插件实例。',
              check: '完成：多机控制面已就绪',
              tone: 'success'
            }
          ],
          result: '目标 Server 已连接并切换，后续操作作用于该设备。'
        },
        failure: {
          label: '认证或连接失败',
          steps: [
            {
              title: '确认目标地址可达',
              body: '检查监听地址、端口、HTTPS 证书或隧道链路是否正常。',
              check: '命令：aih server status',
              tone: 'normal'
            },
            {
              title: '读取探测错误详情',
              body: '区分网络超时、TLS 错误与 Management Key 认证失败。',
              check: '命令：aih server config show',
              tone: 'normal'
            },
            {
              title: '修正后重新探测',
              body: '更新地址或凭据后再次探测，直至连接状态恢复正常。',
              check: '提示：切换设备前保留原连接配置',
              tone: 'error'
            }
          ],
          result: '按实际连接或认证错误修正配置后重新探测即可。'
        }
      }
    },
    work: {
      title: '任务：从工作区到结果',
      intro: '串联 Server、运行设备、授权目录与模型，在同一套工作流内推进项目任务。',
      guide: 'docs/guides/workspaces.md',
      scenarios: {
        success: {
          label: '进入任务',
          steps: [
            {
              title: '选择工作入口',
              body: '从 WebUI AI 会话、SSH 开发机或终端 CLI（aih ss / aih resume）进入任务。',
              check: '支持：Chat / Work / 终端会话恢复',
              tone: 'normal'
            },
            {
              title: '绑定设备与目录',
              body: '选定目标 Server、SSH 主机或显式授权的 Workspace Connector 目录。',
              check: '命令：aih workspace --help',
              tone: 'normal'
            },
            {
              title: '选定账号与模型',
              body: '根据当前任务复杂度选择对应的 Provider 账号与推理模型。',
              check: '支持：动态模型目录与推理强度档位',
              tone: 'normal'
            },
            {
              title: '执行并交付结果',
              body: '查看流式回复、文件差异与命令执行输出，完成本次迭代。',
              check: '完成：产物直接落在目标工作区',
              tone: 'success'
            }
          ],
          result: '工作区、模型与终端已串联，可持续恢复与推进任务。'
        },
        unavailable: {
          label: '目录或工具不可用',
          steps: [
            {
              title: '检查目标设备状态',
              body: '查看所选 Server、SSH 连接与 Connector 在线状态。',
              check: '命令：aih remote target --help',
              tone: 'normal'
            },
            {
              title: '补齐目录授权或工具',
              body: '确认目标目录已显式授权且所需 CLI 工具链已安装可用。',
              check: '提示：Connector 仅暴露已授权目录',
              tone: 'normal'
            },
            {
              title: '重新进入任务',
              body: '前提就绪后重新启动会话，继续处理工作区文件。',
              check: '状态：环境准备完成',
              tone: 'error'
            }
          ],
          result: '补齐目录授权或工具链后即可重新进入工作区任务。'
        }
      }
    }
  };
  if (typeof module === 'object' && module.exports) module.exports = data;
  else root.AIH_FLOWS = data;
})(typeof globalThis === 'object' ? globalThis : this);
