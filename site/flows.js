'use strict';

// Illustrations of supported workflows, never a device controller or live probe.
// Shared by the static builder and the browser so the text fallback stays equal.
(function (root) {
  const step = (title, body, check, tone = 'normal') => ({ title, body, check, tone });
  const desktopStart = [
    step(
      '选择并核对设备',
      '先选择 Server 与目标设备。本轮组合为 Windows Apollo 主机、Mac Moonlight 客户端，操作绑定当前设备。',
      '检查：页面设备名称、应用清单与目标一致。'
    ),
    step(
      '安装应用并完成配对',
      '在对应设备的插件功能页查看安装计划，再执行安装和 PIN 配对。系统授权只在实际系统窗口处理。',
      '检查：两端应用可用、主机配对完成；安装结果与业务结果分开判断。'
    ),
    step(
      '准备远程会话',
      '建立桥与可用传输路径，优选健康的实际主路。多个连接仍可能共用一条宽带。',
      '检查：建连状态、实际路径与物理接口；当前单接口不启用独立聚合。'
    )
  ];
  const launch = step(
    '由插件启动 Moonlight',
    '宿主调用 remote-desktop.apps 的启动贡献项，插件核对配对主机与客户端进程。',
    '检查：启动请求完成，Moonlight 实际运行。进程存在还需继续检查画面。'
  );
  const screen = step(
    '在客户端确认画面与输入',
    '到运行 Moonlight 的设备查看画面、声音、输入和统计。网页中的这个流程只解释步骤。',
    '结果：真实客户端画面是业务验收的一部分；网络 RTT 不能替代输入到显示延迟。',
    'success'
  );
  const lumenStart = [
    step(
      '先同步条目信息',
      '接收端先看到文件名称等信息，文件内容此时不一定完整落地。',
      '检查：两端同步目标、身份与条目信息；看见条目不等于下载完成。'
    ),
    step(
      '接收端请求内容',
      '需要文件时再发起内容请求。请求有独立生命周期，可以显式取消。',
      '检查：本次请求仍有效；普通同步不会重新激活取消或过期请求。'
    )
  ];
  const lumenSend = step(
    '沿指定或优选路径发送',
    '自动模式优选可用路径；强制模式只能使用指定路径。实际路径与文件内容分别留证。',
    '检查：发送端最新传输记录与所选路径一致。'
  );
  const gatewayRequest = step(
    '客户端发出模型请求',
    '先配置真实可用的模型与凭据，再从 CLI 或网页发出请求。此演示不调用模型，也不生成假回复。',
    '检查：选择的模型实际可用，管理凭据与普通推理凭据用途正确。'
  );
  const data = {
    desktop: {
      title: '远程桌面：从设备到画面',
      intro: '选择设备、安装配对、准备会话，再由插件启动客户端。取消网页请求与显式断开有不同结果。',
      guide: 'docs/guides/desktop.md',
      scenarios: {
        success: {
          label: '正常连接与画面验证',
          steps: [...desktopStart, launch, screen],
          result: '流程完成。到真正的客户端检查画面与输入；这里没有建立远程连接。'
        },
        'page-dismiss': {
          label: '网页请求结束，准备继续',
          steps: [
            ...desktopStart,
            step(
              '网页请求结束',
              '已开始的会话准备不使用短生命周期 HTTP 请求作为取消源。网页请求结束后，会话准备仍继续。',
              '本轮实测：connect 发出 150 ms 后关闭 HTTP 连接，会话仍到达 connected。'
            ),
            launch,
            screen
          ],
          result: '流程完成。网页请求结束后会话准备继续；主动停止请使用显式断开。'
        },
        cancel: {
          label: '建连期间显式断开',
          steps: [
            ...desktopStart,
            step(
              '用户显式断开',
              '显式断开带有独立取消原因，取消会话准备，回到 disconnected；可以重新发起连接。',
              '本轮实测：显式取消后 disconnected，lastError 为空，再连接与启动成功。',
              'cancelled'
            )
          ],
          result: '流程已取消。不会继续启动客户端；实际系统中可以重新连接。'
        }
      }
    },
    lumen: {
      title: 'Lumen：有请求才传内容',
      intro: '从条目信息到内容请求，再到文件校验与完成回执。失败或取消不能被画成成功。',
      guide: 'docs/guides/lumen.md',
      scenarios: {
        success: {
          label: '内容传输与完成回执',
          steps: [
            ...lumenStart,
            lumenSend,
            step(
              '校验、落地并确认完成',
              '接收端验证并落地内容，发送端校验完成确认；验收另核对大小、SHA-256 和最新实际路径。',
              '结果：有内容与有效回执才算完成。手动改名 .part 不能代替这一步。',
              'success'
            )
          ],
          result: '流程完成。演示没有传输文件；实际完成应以落地内容和有效回执为准。'
        },
        unavailable: {
          label: '强制路径不可用',
          steps: [
            ...lumenStart,
            step(
              '指定路径检查失败',
              '例如跨私网的 LAN 没有双向路由，或 Tailscale 被误绑成 SSH profile。强制路径失败，不改走其他通路。',
              '本轮实测：两类失败均未落地文件，没有新的发送成功回执。',
              'failure'
            )
          ],
          result: '流程失败。没有文件落地或成功回执，不用其他路径冒充指定路径。'
        },
        cancel: {
          label: '传输中取消内容请求',
          steps: [
            ...lumenStart,
            lumenSend,
            step(
              '显式取消本次请求',
              '取消令本次请求失效，发送端监控请求状态并停止；已经存在的文件另行核对。普通同步不重启这个请求。',
              '结果：若仍需要内容，重新发起显式请求；改名 .part 或删除 ZIP 不能代替取消。',
              'cancelled'
            )
          ],
          result: '流程已取消。需要继续时，先检查文件和状态，再发起新的显式请求。'
        }
      }
    },
    gateway: {
      title: '模型请求：三种运行方式',
      intro:
        '账号池、固定 Relay 与 Native Direct 的账号来源和推理路径不同。示例编号需替换为实际账号。',
      guide: 'docs/guides/accounts.md',
      scenarios: {
        pool: {
          label: 'Gateway 账号池',
          steps: [
            gatewayRequest,
            step(
              'AIH Server 路由',
              'aih codex 或 aih claude 的账号池模式使用所选 Server 与已配置的普通推理凭据。',
              '检查：Server 可达，模型与可用账号池匹配。'
            ),
            step(
              '选择可用账号与上游',
              'Server 按路由和适配器调用上游，流式结果返回客户端；账号池策略取决于当前实现与配置。',
              '检查：上游响应与用量，不能只凭模型目录判断推理成功。'
            ),
            step(
              '客户端收到实际结果',
              '真实任务中核对完整回复、错误与用量。工具调用及跨协议能力需逐项验证。',
              '结果：以实际模型回复为准，本流程没有调用推理接口。',
              'success'
            )
          ],
          result: '流程说明完成。账号池经过 Server；请用真实短请求确认模型可用。'
        },
        relay: {
          label: '固定账号 Relay',
          steps: [
            gatewayRequest,
            step(
              '目标 Server 解析指定账号',
              'aih codex relay 1 经目标 Server 固定账号。数字编号由目标 Server 解析，不从本地账号库读取。',
              '检查：账号编号、Provider 和真实模型均属于目标 Server。'
            ),
            step(
              '固定账号访问上游',
              '请求经过 Server 与对应协议适配器；固定账号失败不会换成其他账号。',
              '检查：该账号的成功或错误返回；跨协议能力不保证完全等价。'
            ),
            step(
              '返回本次账号的结果',
              '客户端收到指定账号对应的实际响应。失败需要处理原错误，不能假设已由账号池替换。',
              '结果：固定 Relay 仍经过 Server。',
              'success'
            )
          ],
          result: '流程说明完成。固定 Relay 使用指定账号并经过 Server。'
        },
        direct: {
          label: 'Native Direct',
          steps: [
            gatewayRequest,
            step(
              '读取本地原生账号',
              'aih codex 1 使用本地 AIH 账号 1。远程 Server 的同名编号不会自动成为本地账号。',
              '检查：本地账号与原生客户端的登录态可用。'
            ),
            step(
              '原生客户端直接访问上游',
              '该推理不经过 AIH Server Relay。原生工具参数和认证由客户端处理。',
              '检查：原生客户端的请求与输出。'
            ),
            step(
              '核对原生响应',
              '从原生客户端确认实际任务结果。不同运行方式的诊断和账号来源不能混淆。',
              '结果：Native Direct 与固定 Relay 是两条不同路径。',
              'success'
            )
          ],
          result: '流程说明完成。原生直连使用本地账号；请在客户端核对实际结果。'
        }
      }
    }
  };
  if (typeof module === 'object' && module.exports) module.exports = data;
  else root.AIH_FLOWS = data;
})(typeof globalThis === 'object' ? globalThis : this);
