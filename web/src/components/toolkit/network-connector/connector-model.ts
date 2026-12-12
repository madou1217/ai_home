import type { NetworkConnectorOperation, NetworkConnectorView } from "@/types";
import { wireGuardFieldError } from "./connector-validation";

export interface ConnectorConfigField {
  key: string;
  label: string;
  type: string;
  options?: string[];
  minimum?: number;
  maximum?: number;
  description?: string;
  secret: boolean;
  proxy: boolean;
}

const LABELS: Record<string, string> = {
  interfaceName: "接口名称",
  address: "本机隧道地址",
  privateKey: "本机私钥",
  peerPublicKey: "对端公钥",
  presharedKey: "预共享密钥",
  endpoint: "对端地址与端口",
  allowedIPs: "通过隧道访问的网段",
  listenPort: "本机监听端口",
  persistentKeepalive: "保活间隔（秒）",
  dns: "DNS 服务器",
  transport: "连接方式",
  proxyUrl: "下载与连接代理",
  authKey: "设备认证密钥",
  token: "隧道令牌",
  tunnelToken: "隧道令牌",
  hostname: "设备名称",
  sshHost: "SSH 主机",
  sshPort: "SSH 端口",
  sshUser: "SSH 用户",
  sshIdentityFile: "SSH 私钥文件",
  sshPeerUdp: "对端 WireGuard 监听地址",
  sshRemoteCommand: "远端执行入口",
  localUdpPort: "本机中继端口",
  remoteUdpPort: "远端中继端口",
  credentialsFile: "凭据文件路径",
  dnsResolverAddrs: "DNS 解析地址",
  edgeAddresses: "指定边缘节点",
  edgeIPVersion: "边缘 IP 版本",
  protocol: "边缘连接协议",
  quickTunnel: "临时分享",
  serviceUrl: "本地服务地址",
  socketPath: "守护进程套接字",
};

export const CONNECTIVITY_LABELS: Record<string, string> = {
  "direct-p2p": "P2P 直连",
  "peer-relay": "对等中继",
  "derp-relay": "DERP 中继",
  "outbound-tunnel": "Cloudflare 出站隧道",
  "wireguard-tunnel": "WireGuard 隧道",
  unavailable: "尚未连接",
  unknown: "路径待验证",
};

export function connectorConfigFields(
  view: NetworkConnectorView,
): ConnectorConfigField[] {
  const schema = view.connector.config?.schema as
    { properties?: Record<string, Record<string, unknown>> } | undefined;
  const secret = new Set(view.connector.config?.secretFields || []);
  return Object.entries(schema?.properties || {})
    .filter(([, value]) => value && typeof value === "object")
    .map(([key, value]) => ({
      key,
      label:
        key === "hostname" && view.connector.id === "cloudflared"
          ? "访问域名"
          : typeof value.title === "string"
            ? value.title
            : LABELS[key] || key,
      type: String(value.type || "string"),
      options: Array.isArray(value.enum) ? value.enum.map(String) : undefined,
      minimum: typeof value.minimum === "number" ? value.minimum : undefined,
      maximum: typeof value.maximum === "number" ? value.maximum : undefined,
      description:
        typeof value.description === "string" ? value.description : undefined,
      secret: secret.has(key),
      proxy: value["x-aih-proxy"] === true || key === "proxyUrl",
    }));
}

export function connectorInputKey(
  view: NetworkConnectorView,
  operation: NetworkConnectorOperation,
) {
  return `${view.connector.contributionId}:${operation.id}`;
}

export function connectorOperationInputKind(
  operation: NetworkConnectorOperation,
  view: NetworkConnectorView,
) {
  if (operation.inputKind) return operation.inputKind;
  if (operation.id === "configure" && view.connector.config?.schema)
    return "custom";
  return "none";
}

export function connectorRequiresConfirmation(
  operation: NetworkConnectorOperation,
) {
  return (
    ["install", "uninstall", "configure", "enable", "disable"].includes(
      operation.id,
    ) || operation.confirmation === "required"
  );
}

export function connectorFamily(view: NetworkConnectorView) {
  return ["wireguard", "tailscale", "cloudflared"].includes(view.connector.id)
    ? view.connector.id
    : "generic";
}

export function effectiveConfig(
  view: NetworkConnectorView,
  draft: Record<string, string>,
) {
  return { ...(view.status?.configuration?.values || {}), ...draft };
}

export function hasSavedField(view: NetworkConnectorView, key: string) {
  return view.status?.configuration?.configuredFields?.includes(key) || false;
}

export function configMode(
  view: NetworkConnectorView,
  draft: Record<string, string>,
) {
  const values = effectiveConfig(view, draft);
  if (view.connector.id === "wireguard")
    return (
      values.transport ||
      (view.status?.connectivity?.evidence?.transport === "wireguard-over-ssh"
        ? "ssh"
        : "udp")
    );
  if (view.connector.id === "cloudflared") {
    if (draft._mode) return draft._mode;
    if (["true", "1", "yes", "on"].includes(values.quickTunnel || ""))
      return "quick";
    if (values.tunnelMode) return values.tunnelMode;
    if (hasSavedField(view, "tunnelToken") || values.tunnelToken)
      return "token";
    if (values.credentialsFile || hasSavedField(view, "credentialsFile"))
      return "credentials";
    return "token";
  }
  return "default";
}

export function visibleConfigFields(
  view: NetworkConnectorView,
  draft: Record<string, string>,
) {
  const mode = configMode(view, draft);
  return connectorConfigFields(view).filter((field) => {
    if (view.connector.id === "wireguard")
      return (
        !["transport"].includes(field.key) &&
        (mode === "ssh"
          ? field.key !== "endpoint"
          : !field.key.startsWith("ssh") &&
            !["localUdpPort", "remoteUdpPort"].includes(field.key))
      );
    if (view.connector.id === "cloudflared") {
      if (["quickTunnel", "tunnelMode"].includes(field.key)) return false;
      if (field.key === "tunnelToken") return mode === "token";
      if (field.key === "credentialsFile" || field.key === "hostname")
        return mode === "credentials";
      if (field.key === "serviceUrl") return mode !== "token";
    }
    return true;
  });
}

export function configGroups(
  view: NetworkConnectorView,
  draft: Record<string, string>,
) {
  const fields = visibleConfigFields(view, draft);
  const family = connectorFamily(view);
  const definitions =
    family === "wireguard"
      ? [
          {
            title: "本机身份",
            description: "这些信息属于当前操作的设备。",
            keys: ["address", "privateKey"],
          },
          {
            title: "连接到哪台设备",
            description: "公钥和访问网段由对端提供。",
            keys: ["peerPublicKey", "endpoint", "allowedIPs"],
          },
          ...(configMode(view, draft) === "ssh"
            ? [
                {
                  title: "已有的 SSH 连接",
                  description: "复用 SSH 承载隧道；无需对端开放 UDP 入站。",
                  keys: [
                    "sshHost",
                    "sshUser",
                    "sshPort",
                    "sshIdentityFile",
                    "sshPeerUdp",
                  ],
                },
              ]
            : []),
        ]
      : family === "tailscale"
        ? [
            {
              title: "加入你的设备网络",
              description:
                "已登录的设备可直接连接。新设备可用连接结果中的授权链接登录，或填写 Auth Key。",
              keys: ["hostname"],
            },
          ]
        : family === "cloudflared"
          ? [
              {
                title:
                  configMode(view, draft) === "quick"
                    ? "分享哪个本地服务"
                    : configMode(view, draft) === "credentials"
                      ? "使用已有凭据文件"
                      : "连接已有的 Cloudflare 隧道",
                description:
                  configMode(view, draft) === "quick"
                    ? "无需账号。启动后生成临时公网地址，停止后失效。请确认服务已有访问认证。"
                    : configMode(view, draft) === "credentials"
                      ? "凭据文件必须位于当前操作的设备；域名与回源地址需与该隧道一致。"
                      : "从 Cloudflare 管理台复制 Tunnel Token。域名和回源服务在管理台配置。",
                keys: [
                  "tunnelToken",
                  "credentialsFile",
                  "hostname",
                  "serviceUrl",
                ],
              },
            ]
          : [
              {
                title: "连接参数",
                description: "填写此插件需要的连接信息。",
                keys: fields.filter((f) => !f.proxy).map((f) => f.key),
              },
            ];
  const used = new Set(definitions.flatMap((group) => group.keys));
  return {
    groups: definitions.map((group) => ({
      ...group,
      fields: group.keys
        .map((key) => fields.find((f) => f.key === key))
        .filter((f): f is ConnectorConfigField => Boolean(f)),
    })),
    advanced: fields.filter((f) => !used.has(f.key)),
  };
}

export function configurationErrors(
  view: NetworkConnectorView,
  draft: Record<string, string>,
) {
  const values = effectiveConfig(view, draft);
  const errors: Record<string, string> = {};
  const family = connectorFamily(view);
  const secretKeys = new Set(view.connector.config?.secretFields || []);
  const has = (key: string) =>
    Boolean(
      values[key]?.trim() ||
      ((draft[key] === undefined || secretKeys.has(key)) &&
        hasSavedField(view, key)),
    );
  const required =
    family === "wireguard"
      ? [
          "address",
          "privateKey",
          "peerPublicKey",
          "allowedIPs",
          ...(configMode(view, draft) === "ssh"
            ? ["sshHost", "sshUser", "sshPeerUdp"]
            : ["endpoint"]),
        ]
      : family === "cloudflared"
        ? configMode(view, draft) === "token"
          ? ["tunnelToken"]
          : configMode(view, draft) === "credentials"
            ? ["credentialsFile", "hostname", "serviceUrl"]
            : ["serviceUrl"]
        : [];
  for (const key of required)
    if (!has(key)) errors[key] = "请填写此项，才能完成连接配置";
  for (const field of visibleConfigFields(view, draft)) {
    const value = values[field.key]?.trim();
    if (!value) continue;
    if (/[\r\n\0]/.test(value)) errors[field.key] = "请使用单行内容";
    if (family === "wireguard") {
      const issue = wireGuardFieldError(field.key, value);
      if (issue) errors[field.key] = issue;
    }
    if (
      ["privateKey", "peerPublicKey", "presharedKey"].includes(field.key) &&
      !/^[A-Za-z0-9+/]{43}=$/.test(value)
    )
      errors[field.key] = "WireGuard 密钥应为 44 位 Base64 字符串";
    if (
      ["listenPort", "sshPort", "localUdpPort", "remoteUdpPort"].includes(
        field.key,
      ) &&
      (!/^\d+$/.test(value) || Number(value) < 1 || Number(value) > 65535)
    )
      errors[field.key] = "端口范围是 1–65535";
    if (field.key === "serviceUrl") {
      try {
        const url = new URL(value);
        if (
          !["http:", "https:"].includes(url.protocol) ||
          url.username ||
          url.password
        )
          throw new Error();
      } catch {
        errors[field.key] =
          "请输入 http:// 或 https:// 开头的服务地址，不含登录凭据";
      }
    }
    if (field.key === "sshPeerUdp" && !/^127\.0\.0\.1:(\d+)$/.test(value))
      errors[field.key] = "请填写对端环回监听地址，例如 127.0.0.1:51820";
    if (field.key === "sshPeerUdp" && Number(value.split(":").pop()) > 65535)
      errors[field.key] = "端口范围是 1–65535";
    if (field.key === "sshPeerUdp" && Number(value.split(":").pop()) === 0)
      errors[field.key] = "端口范围是 1–65535";
    if (field.key === "tunnelToken" && /\s/.test(value))
      errors[field.key] = "只粘贴 Tunnel Token，不要粘贴安装命令或空格";
    if (
      field.key === "persistentKeepalive" &&
      (!/^\d+$/.test(value) || Number(value) > 65535)
    )
      errors[field.key] = "请输入 0–65535；0 表示关闭保活";
  }
  return errors;
}

export function serializeConfiguration(
  view: NetworkConnectorView,
  draft: Record<string, string>,
) {
  const visible = new Set(
    visibleConfigFields(view, draft).map((field) => field.key),
  );
  if (view.connector.id === "wireguard") visible.add("transport");
  if (view.connector.id === "cloudflared") {
    visible.add("quickTunnel");
    visible.add("tunnelMode");
  }
  return Object.fromEntries(
    connectorConfigFields(view)
      .filter(
        (field) =>
          visible.has(field.key) &&
          draft[field.key] !== undefined &&
          (!field.secret || draft[field.key].trim()),
      )
      .map((field) => {
        const value = draft[field.key].trim();
        return [
          field.key,
          value === ""
            ? ""
            : field.type === "boolean"
              ? value === "true"
              : ["integer", "number"].includes(field.type)
                ? Number(value)
                : value,
        ];
      }),
  );
}

export function connectorPurpose(view: NetworkConnectorView) {
  switch (connectorFamily(view)) {
    case "wireguard":
      return "把两台设备连接到专用加密网络。适合已有对端配置的用户。";
    case "tailscale":
      return "让你的设备加入同一个私有网络；连接后可跨网络访问。";
    case "cloudflared":
      return "为本地服务提供公网访问入口；适合网页与 API 服务。";
    default:
      return view.connector.description || "管理此插件提供的网络连接。";
  }
}
