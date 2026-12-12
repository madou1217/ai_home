'use strict';

(function (root) {
  const data = {
    gateway: {
      title: '模型请求：三种运行方式',
      intro:
        '账号池、固定 Relay 与 Native Direct 的账号来源和推理路径不同。示例编号需替换为实际账号。',
      guide: 'docs/guides/accounts.md',
      scenarios: {
        pool: {
          label: 'Gateway 账号池',
          steps: [
            {
              title: '客户端发出模型请求',
              body: '先配置真实可用的模型与凭据，再从 CLI 或网页发出请求。此演示不调用模型，也不生成假回复。',
              check: '检查：选择的模型实际可用，管理凭据与普通推理凭据用途正确。',
              tone: 'normal'
            },
            {
              title: 'AIH Server 路由',
              body: 'aih codex 或 aih claude 的账号池模式使用所选 Server 与已配置的普通推理凭据。',
              check: '检查：Server 可达，模型与可用账号池匹配。',
              tone: 'normal'
            },
            {
              title: '选择可用账号与上游',
              body: 'Server 按路由和适配器调用上游，流式结果返回客户端；账号池策略取决于当前实现与配置。',
              check: '检查：上游响应与用量，不能只凭模型目录判断推理成功。',
              tone: 'normal'
            },
            {
              title: '客户端收到实际结果',
              body: '真实任务中核对完整回复、错误与用量。工具调用及跨协议能力需逐项验证。',
              check: '结果：以实际模型回复为准，本流程没有调用推理接口。',
              tone: 'success'
            }
          ],
          result: '流程说明完成。账号池经过 Server；请用真实短请求确认模型可用。'
        },
        relay: {
          label: '固定账号 Relay',
          steps: [
            {
              title: '客户端发出模型请求',
              body: '先配置真实可用的模型与凭据，再从 CLI 或网页发出请求。此演示不调用模型，也不生成假回复。',
              check: '检查：选择的模型实际可用，管理凭据与普通推理凭据用途正确。',
              tone: 'normal'
            },
            {
              title: '目标 Server 解析指定账号',
              body: 'aih codex relay 1 经目标 Server 固定账号。数字编号由目标 Server 解析，不从本地账号库读取。',
              check: '检查：账号编号、Provider 和真实模型均属于目标 Server。',
              tone: 'normal'
            },
            {
              title: '固定账号访问上游',
              body: '请求经过 Server 与对应协议适配器；固定账号失败不会换成其他账号。',
              check: '检查：该账号的成功或错误返回；跨协议能力不保证完全等价。',
              tone: 'normal'
            },
            {
              title: '返回本次账号的结果',
              body: '客户端收到指定账号对应的实际响应。失败需要处理原错误，不能假设已由账号池替换。',
              check: '结果：固定 Relay 仍经过 Server。',
              tone: 'success'
            }
          ],
          result: '流程说明完成。固定 Relay 使用指定账号并经过 Server。'
        },
        direct: {
          label: 'Native Direct',
          steps: [
            {
              title: '客户端发出模型请求',
              body: '先配置真实可用的模型与凭据，再从 CLI 或网页发出请求。此演示不调用模型，也不生成假回复。',
              check: '检查：选择的模型实际可用，管理凭据与普通推理凭据用途正确。',
              tone: 'normal'
            },
            {
              title: '读取本地原生账号',
              body: 'aih codex 1 使用本地 AIH 账号 1。远程 Server 的同名编号不会自动成为本地账号。',
              check: '检查：本地账号与原生客户端的登录态可用。',
              tone: 'normal'
            },
            {
              title: '原生客户端直接访问上游',
              body: '该推理不经过 AIH Server Relay。原生工具参数和认证由客户端处理。',
              check: '检查：原生客户端的请求与输出。',
              tone: 'normal'
            },
            {
              title: '核对原生响应',
              body: '从原生客户端确认实际任务结果。不同运行方式的诊断和账号来源不能混淆。',
              check: '结果：Native Direct 与固定 Relay 是两条不同路径。',
              tone: 'success'
            }
          ],
          result: '流程说明完成。原生直连使用本地账号；请在客户端核对实际结果。'
        },
        failure: {
          label: '请求失败',
          steps: [
            {
              title: '核对 Server 与运行方式',
              body: '先确定使用账号池、固定 Relay 还是本地原生账号。',
              check: '检查：账号编号按正确设备解析。',
              tone: 'normal'
            },
            {
              title: '发起实际模型请求',
              body: '使用目标账号真实可用的模型发送短请求。',
              check: '检查：目录登记不能替代推理。',
              tone: 'normal'
            },
            {
              title: '读取原始错误',
              body: '认证、额度、模型、限流或协议错误返回客户端，按实际原因处理。',
              check: '结果：错误不生成成功响应或用量证明。',
              tone: 'error'
            }
          ],
          result: '流程说明完成：保留本次错误，修正条件后再发起真实请求。'
        }
      }
    },
    server: {
      title: 'Server：从连接到正确设备',
      intro: '先确认地址、管理凭据和目标身份，再进入该 Server 的管理页面。',
      guide: 'docs/guides/server.md',
      scenarios: {
        success: {
          label: '探测并选择',
          steps: [
            {
              title: '准备连接信息',
              body: '在 Server 页面填写名称、实际可达 URL 与管理凭据。',
              check: '检查：回环地址只属于服务所在设备。',
              tone: 'normal'
            },
            {
              title: '探测并保存',
              body: 'Server 验证连接与认证，页面展示实际结果。',
              check: '检查：设备身份与预期一致。',
              tone: 'normal'
            },
            {
              title: '选择目标 Server',
              body: '选择已保存连接，再读取账号、模型或开发工具清单。',
              check: '检查：标题与数据对应所选设备。',
              tone: 'normal'
            },
            {
              title: '核对实际业务',
              body: '发起短请求并核对响应，管理面可达与推理可用分别确认。',
              check: '结果：以实际响应确认业务。',
              tone: 'success'
            }
          ],
          result: '流程说明完成：连接已选定，实际业务仍以自己的 Server 返回为准。'
        },
        failure: {
          label: '认证或连接失败',
          steps: [
            {
              title: '填写目标连接',
              body: '使用目标设备的实际地址与管理凭据。',
              check: '检查：不将本机回环作为远端地址。',
              tone: 'normal'
            },
            {
              title: '读取探测错误',
              body: '地址不可达、TLS 或认证失败需分别处理。',
              check: '检查：保留实际错误和时间。',
              tone: 'normal'
            },
            {
              title: '修正后再探测',
              body: '检查服务监听、隧道、证书与凭据，修正条件后重新验证。',
              check: '结果：本次失败不能视为目标可用。',
              tone: 'error'
            }
          ],
          result: '流程说明完成：连接失败保留错误，不把旧设备状态当作新设备结果。'
        }
      }
    },
    work: {
      title: '任务：从工作区到结果',
      intro: '选择 Server、运行设备、目录与模型，文件与回复分别核对。',
      guide: 'docs/guides/workspaces.md',
      scenarios: {
        success: {
          label: '进入任务',
          steps: [
            {
              title: '选择工作入口',
              body: '从 Chat、Work、CLI 或 SSH 开发机进入当前任务。',
              check: '检查：使用所需的会话运行模式。',
              tone: 'normal'
            },
            {
              title: '核对设备与目录',
              body: '选择 Server、工作区或显式授权的 Connector 目录。',
              check: '检查：目录和工具链在实际运行设备上可用。',
              tone: 'normal'
            },
            {
              title: '选择账号与模型',
              body: '使用该运行方式对应的可用账号与模型。',
              check: '检查：本地与远端编号分别解析。',
              tone: 'normal'
            },
            {
              title: '执行并检查结果',
              body: '核对回复、实际工作目录与文件变化。',
              check: '结果：真实任务决定业务是否完成。',
              tone: 'success'
            }
          ],
          result: '流程说明完成：结果、文件与执行设备都需要在实际会话中核对。'
        },
        unavailable: {
          label: '目录或工具不可用',
          steps: [
            {
              title: '检查运行目标',
              body: '读取当前 Server、SSH 主机与授权目录。',
              check: '检查：名称相同不等于工作区身份相同。',
              tone: 'normal'
            },
            {
              title: '保留预检失败',
              body: '目录未登记、权限不足或工具缺失时先处理前提。',
              check: '检查：Connector 不会自动启动模型或安装工具。',
              tone: 'normal'
            },
            {
              title: '修正并重新进入',
              body: '完成目录授权或工具准备后重新验证当前任务。',
              check: '结果：预检失败不算任务完成。',
              tone: 'error'
            }
          ],
          result: '流程说明完成：先修正工作区条件，再开始实际执行。'
        }
      }
    }
  };
  if (typeof module === 'object' && module.exports) module.exports = data;
  else root.AIH_FLOWS = data;
})(typeof globalThis === 'object' ? globalThis : this);
