// Descriptive projection only. Installed-artifact validation and private host
// admission enforce authority; these labels never create a grant.
function record(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' && !Array.isArray(value)
    ? value as Record<string, unknown> : null;
}

function strings(value: unknown, max: number): value is string[] {
  return Array.isArray(value) && value.length <= max
    && value.every(item => typeof item === 'string' && item.length > 0 && item.length <= 253);
}

function ports(value: unknown, min: number, max: number): value is number[] {
  return Array.isArray(value) && value.length > 0 && value.length <= max
    && value.every(item => Number.isInteger(item) && item >= min && item <= 65535);
}

function authority(host: string, port: number): string {
  return `${host.includes(':') ? `[${host}]` : host}:${port === 0 ? '系统分配端口' : port}`;
}

// Absent preserves old plugins. Malformed must not be summarized as a narrower
// or empty permission in the enable dialog. Raw declaration remains visible.
export function proxyBridgePermissionLines(value: unknown): string[] | null {
  if (value === undefined) return [];
  const bridge = record(value);
  const listen = record(bridge?.listen);
  const upstream = record(bridge?.upstream);
  const targets = record(bridge?.targets);
  if (!listen || !upstream || !targets || !strings(listen.hosts, 2) || !listen.hosts.length
    || !listen.hosts.every(host => host === '127.0.0.1' || host === '::1') || !ports(listen.ports, 0, 16)
    || !Array.isArray(upstream.endpoints) || upstream.endpoints.length > 16
    || !strings(upstream.managedRefs, 1) || !upstream.managedRefs.every(ref => ref === 'proxy.serve.current')
    || upstream.endpoints.length + upstream.managedRefs.length === 0
    || typeof targets.allTCP !== 'boolean' || !Array.isArray(targets.authorities)
    || targets.authorities.length > 64 || (targets.allTCP ? targets.authorities.length !== 0 : targets.authorities.length === 0)) return null;
  const listenPorts = listen.ports;
  const lines = [`代理桥接监听：${listen.hosts.flatMap(host => listenPorts.map(port => authority(host, port))).join('、')}（仅回环）`];
  for (const value of upstream.endpoints) {
    const endpoint = record(value);
    if (!endpoint || !strings([endpoint.host], 1) || !ports([endpoint.port], 1, 1)
      || (endpoint.scheme !== 'socks5h' && endpoint.scheme !== 'socks5')) return null;
    lines.push(`SOCKS 上游：${endpoint.scheme}://${authority(endpoint.host as string, endpoint.port as number)}；${endpoint.scheme === 'socks5h' ? '域名由上游解析' : '允许宿主在本机解析目标域名'}`);
  }
  if (upstream.managedRefs.length) lines.push('受管上游 proxy.serve.current：允许跟随本机 AIH proxy serve 的回环端口和凭据轮换，目标域名由上游解析；不授权任意文件或其他代理配置。');
  if (targets.allTCP) {
    lines.push('TCP 目标：任意地址和端口，包含本机与局域网；不局限于 HTTPS 网站。');
  } else {
    for (const value of targets.authorities) {
      const target = record(value);
      if (!target || !strings([target.host], 1) || !ports(target.ports, 1, 32)) return null;
      const host = target.host as string;
      lines.push(`TCP 目标：${target.ports.map(port => authority(host, port)).join('、')}`);
    }
  }
  lines.push('配置只能在以上范围内选择；不授权插件自行访问原生网络。宿主服务后端未接通时不会启动代理。');
  return lines;
}
