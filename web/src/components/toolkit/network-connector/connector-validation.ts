// Keep network syntax checks beside the form so errors appear before submission.
function isIPAddress(value: string): boolean {
  if (!value.includes(":")) {
    return (
      /^(?:0|[1-9]\d{0,2})(?:\.(?:0|[1-9]\d{0,2})){3}$/.test(value) &&
      value.split(".").every((part) => Number(part) <= 255)
    );
  }
  if (!/^[\da-f:.]+$/i.test(value)) return false;
  try {
    return new URL(`http://[${value}]/`).hostname.startsWith("[");
  } catch {
    return false;
  }
}

function isNetworkList(value: string): boolean {
  return value.split(",").every((part) => {
    const pieces = part.trim().split("/");
    if (pieces.length !== 2 || !/^\d+$/.test(pieces[1])) return false;
    return (
      isIPAddress(pieces[0]) &&
      Number(pieces[1]) <= (pieces[0].includes(":") ? 128 : 32)
    );
  });
}

function isHost(value: string): boolean {
  if (isIPAddress(value)) return true;
  if (/^[\d.]+$/.test(value)) return false;
  return (
    value.length <= 253 &&
    value
      .replace(/\.$/, "")
      .split(".")
      .every((label) => /^[a-z\d](?:[a-z\d-]{0,61}[a-z\d])?$/i.test(label))
  );
}

function isEndpoint(value: string): boolean {
  const match = /^(?:\[([^\]]+)\]|([^\s:/]+)):(\d+)$/.exec(value);
  if (!match || Number(match[3]) < 1 || Number(match[3]) > 65535) return false;
  return match[1]
    ? match[1].includes(":") && isIPAddress(match[1])
    : isHost(match[2]);
}

export function wireGuardFieldError(
  key: string,
  value: string,
): string | undefined {
  if (["address", "allowedIPs"].includes(key) && !isNetworkList(value)) {
    return key === "address"
      ? "请输入带掩码的有效 IP 地址，例如 10.20.0.2/32；多项用逗号分隔"
      : "请输入有效网段，例如 10.20.0.1/32 或 fd00::/64；多项用逗号分隔";
  }
  if (key === "endpoint" && !isEndpoint(value))
    return "请填写有效的主机:端口，端口为 1–65535；IPv6 使用 [地址]:端口";
  if (key === "sshHost" && !isHost(value))
    return "请输入 SSH 主机名或 IP 地址，不包含用户名、端口或路径";
  if (key === "interfaceName" && !/^[a-z\d_=+.-]{1,15}$/i.test(value))
    return "接口名称限 1–15 个英文字母、数字或 _ = + . -";
  return undefined;
}
