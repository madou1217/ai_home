import { useState } from "react";
import { Input } from "antd";
import { ImportOutlined } from "@ant-design/icons";
import Button from "@/components/ui/AppButton";

const KEYS: Record<string, Record<string, string>> = {
  interface: {
    privatekey: "privateKey",
    address: "address",
    dns: "dns",
    listenport: "listenPort",
  },
  peer: {
    publickey: "peerPublicKey",
    presharedkey: "presharedKey",
    endpoint: "endpoint",
    allowedips: "allowedIPs",
    persistentkeepalive: "persistentKeepalive",
  },
};

export default function WireGuardImport({
  disabled,
  onChange,
}: {
  disabled: boolean;
  onChange: (key: string, value: string) => void;
}) {
  const [text, setText] = useState("");
  const [error, setError] = useState("");
  const [imported, setImported] = useState(false);
  const importConfig = () => {
    const values: Record<string, string> = {};
    let section = "";
    let peers = 0;
    let interfaces = 0;
    for (const raw of text.split(/\r?\n/)) {
      const line = raw.replace(/\s*[#;].*$/, "").trim();
      if (!line) continue;
      if (/^\[.+\]$/.test(line)) {
        section = line.slice(1, -1).toLowerCase();
        if (!KEYS[section]) {
          setError("仅支持 [Interface] 和 [Peer] 段落。");
          return;
        }
        if (section === "peer") peers++;
        if (section === "interface") interfaces++;
        continue;
      }
      const match = /^([a-z]+)\s*=\s*(.+)$/i.exec(line);
      const key = match && KEYS[section]?.[match[1].toLowerCase()];
      if (!match || !key) {
        setError(
          "配置包含不支持的字段。请移除脚本钩子、Table 等高级项，或手动填写。",
        );
        return;
      }
      if (values[key] && !["address", "dns", "allowedIPs"].includes(key)) {
        setError("配置中有重复的密钥或连接字段，请检查后再导入。");
        return;
      }
      values[key] = values[key]
        ? `${values[key]}, ${match[2].trim()}`
        : match[2].trim();
    }
    if (
      peers !== 1 ||
      interfaces !== 1 ||
      !values.privateKey ||
      !values.address ||
      !values.peerPublicKey ||
      !values.allowedIPs
    ) {
      setError(
        "请使用含一个对端的完整配置：本机私钥、地址、对端公钥和 AllowedIPs 均需提供。",
      );
      return;
    }
    for (const [key, value] of Object.entries(values)) onChange(key, value);
    onChange("transport", "udp");
    setText("");
    setError("");
    setImported(true);
  };
  return (
    <details className="nc-disclosure">
      <summary>
        <ImportOutlined /> 从现有 WireGuard 配置导入{" "}
        <span>粘贴 .conf 内容</span>
      </summary>
      <div className="nc-import">
        <p>
          支持一个对端的标准配置。只解析本机与对端字段，不执行脚本；导入后仍需检查并保存。
        </p>
        <Input.TextArea
          aria-label="WireGuard 配置内容"
          autoComplete="off"
          spellCheck={false}
          rows={5}
          value={text}
          disabled={disabled}
          placeholder="粘贴 [Interface] 和 [Peer] 配置内容"
          onChange={(event) => {
            setText(event.target.value);
            setImported(false);
          }}
        />
        <Button
          icon={<ImportOutlined />}
          disabled={disabled || !text.trim()}
          onClick={importConfig}
        >
          解析并填入设置
        </Button>
        {error ? (
          <span className="nc-field-error" role="alert">
            {error}
          </span>
        ) : imported ? (
          <span role="status">
            已填入设置，原始粘贴内容已清空。检查后点击保存。
          </span>
        ) : null}
      </div>
    </details>
  );
}
