import { useState } from "react";
import { Input, InputNumber, Select } from "antd";
import { CheckOutlined, SaveOutlined } from "@ant-design/icons";
import Button from "@/components/ui/AppButton";
import type { NetworkConnectorView } from "@/types";
import {
  configGroups,
  configMode,
  configurationErrors,
  connectorFamily,
  effectiveConfig,
  hasSavedField,
  type ConnectorConfigField,
} from "./connector-model";
import WireGuardImport from "./WireGuardImport";

interface Props {
  view: NetworkConnectorView;
  draft: Record<string, string>;
  busy: boolean;
  saving: boolean;
  proxyBusy: string;
  onChange: (key: string, value: string) => void;
  onProxy: (key: string) => void;
  onSave: () => void;
  onReset: () => void;
  applyControl?: import("react").ReactNode;
}

const HINTS: Record<string, { help: string; placeholder?: string }> = {
  address: {
    help: "分配给这台设备的私网地址，需包含掩码。",
    placeholder: "例如 10.20.0.2/32",
  },
  privateKey: {
    help: "只属于本机。使用已有 WireGuard 配置中的 PrivateKey。",
    placeholder: "粘贴本机私钥",
  },
  peerPublicKey: {
    help: "填写另一台设备的 PublicKey。",
    placeholder: "粘贴对端公钥",
  },
  allowedIPs: {
    help: "仅这些目的地址经过隧道；多项用逗号分隔。0.0.0.0/0 会接管全部 IPv4 流量。",
    placeholder: "例如 10.20.0.1/32",
  },
  endpoint: {
    help: "对端可以访问到的主机和 UDP 端口。",
    placeholder: "vpn.example.com:51820",
  },
  authKey: {
    help: "新设备可用 Auth Key 自动加入网络；已有账号登录时可不填。",
    placeholder: "tskey-auth-…",
  },
  hostname: {
    help: "帮助你在设备列表中辨认这台设备。",
    placeholder: "例如 我的工作电脑",
  },
  serviceUrl: {
    help: "地址相对于当前操作的设备；请先确认该服务可正常访问。",
    placeholder: "http://127.0.0.1:9527",
  },
  tunnelToken: {
    help: "在 Cloudflare Zero Trust → Networks → Tunnels 中获取。只填写令牌，不粘贴安装命令。",
    placeholder: "粘贴 Tunnel Token",
  },
  proxyUrl: {
    help: "仅在下载或连接受限时填写；可直接使用 AIH 管理的代理。",
    placeholder: "http://127.0.0.1:端口",
  },
  sshIdentityFile: {
    help: "路径位于当前操作的设备上；留空使用现有 SSH Agent。",
  },
  sshPeerUdp: {
    help: "SSH 登录到对端后，要转发到的本机 WireGuard 监听地址。",
    placeholder: "127.0.0.1:51820",
  },
};

export default function ConnectorSettings({
  view,
  draft,
  busy,
  saving,
  proxyBusy,
  onChange,
  onProxy,
  onSave,
  onReset,
  applyControl,
}: Props) {
  const [validate, setValidate] = useState(false);
  const [advanced, setAdvanced] = useState(false);
  const family = connectorFamily(view);
  const mode = configMode(view, draft);
  const values = effectiveConfig(view, draft);
  const { groups, advanced: advancedFields } = configGroups(view, draft);
  const errors = validate ? configurationErrors(view, draft) : {};
  const dirty = Object.keys(draft).length > 0;

  const changeMode = (next: string) => {
    if (family === "wireguard") onChange("transport", next);
    else {
      onChange("_mode", next);
      onChange("tunnelMode", next);
      onChange("quickTunnel", next === "quick" ? "true" : "false");
      if (next === "quick" && !values.serviceUrl)
        onChange("serviceUrl", "http://127.0.0.1:9527");
    }
  };

  const renderField = (field: ConnectorConfigField) => {
    const id = `${view.connector.contributionId}-field-${field.key}`;
    const saved = hasSavedField(view, field.key);
    const hint = HINTS[field.key];
    const help =
      field.key === "hostname" && family === "cloudflared"
        ? "此隧道要使用的访问域名，例如 app.example.com。"
        : field.key === "credentialsFile"
          ? "当前设备上的凭据文件路径；只使用文件，不会在页面读取或展示其内容。"
          : hint?.help || field.description;
    const common = {
      id,
      "aria-label": field.label,
      "aria-describedby": `${id}-help`,
      "aria-invalid": Boolean(errors[field.key]),
      disabled: busy,
      status: errors[field.key] ? ("error" as const) : undefined,
    };
    const required =
      (family === "wireguard" &&
        [
          "address",
          "privateKey",
          "peerPublicKey",
          "allowedIPs",
          "endpoint",
          "sshHost",
          "sshUser",
          "sshPeerUdp",
        ].includes(field.key)) ||
      (family === "cloudflared" &&
        ["tunnelToken", "credentialsFile", "hostname", "serviceUrl"].includes(
          field.key,
        ));
    const placeholder =
      field.secret && saved
        ? "已保存；留空保留，输入可替换"
        : hint?.placeholder ||
          (saved
            ? "已保存；留空保留，输入可替换"
            : required
              ? "请填写"
              : "使用默认值（选填）");
    return (
      <div key={field.key} className="nc-field">
        <div className="nc-field-title">
          <label htmlFor={id}>{field.label}</label>
          {required ? <span className="nc-required">必填</span> : null}
          {field.secret && saved ? (
            <span className="nc-saved">
              <CheckOutlined /> 已保存
            </span>
          ) : null}
        </div>
        {field.options?.length || field.type === "boolean" ? (
          <Select
            {...common}
            style={{ width: "100%" }}
            placeholder="使用默认值"
            allowClear
            value={values[field.key] || undefined}
            options={(field.options || ["true", "false"]).map((value) => ({
              value,
              label:
                value === "auto"
                  ? "自动选择（推荐）"
                  : field.type === "boolean"
                    ? value === "true"
                      ? "启用"
                      : "停用"
                    : value,
            }))}
            onChange={(value) => onChange(field.key, value || "")}
          />
        ) : ["integer", "number"].includes(field.type) ? (
          <InputNumber
            {...common}
            style={{ width: "100%" }}
            placeholder={placeholder}
            value={values[field.key] ? Number(values[field.key]) : undefined}
            min={field.minimum}
            max={field.maximum}
            precision={field.type === "integer" ? 0 : undefined}
            onChange={(value) =>
              onChange(field.key, value === null ? "" : String(value))
            }
          />
        ) : field.secret ? (
          <Input.Password
            {...common}
            autoComplete="new-password"
            placeholder={placeholder}
            value={draft[field.key] || ""}
            onChange={(event) => onChange(field.key, event.target.value)}
          />
        ) : (
          <Input
            {...common}
            autoComplete="off"
            spellCheck={false}
            placeholder={placeholder}
            value={values[field.key] || ""}
            onChange={(event) => onChange(field.key, event.target.value)}
          />
        )}
        <span
          id={`${id}-help`}
          className={errors[field.key] ? "nc-field-error" : "nc-field-help"}
        >
          {errors[field.key] || help}
        </span>
        {field.proxy ? (
          <Button
            size="small"
            type="link"
            loading={proxyBusy === `${view.connector.id}:${field.key}`}
            disabled={busy || Boolean(proxyBusy)}
            onClick={() => onProxy(field.key)}
          >
            使用 AIH 代理
          </Button>
        ) : null}
      </div>
    );
  };

  return (
    <form
      className="nc-settings"
      onSubmit={(event) => {
        event.preventDefault();
        setValidate(true);
        const issues = configurationErrors(view, draft);
        if (Object.keys(issues).length) {
          const key = Object.keys(issues)[0];
          if (advancedFields.some((field) => field.key === key))
            setAdvanced(true);
          window.setTimeout(
            () =>
              document
                .getElementById(`${view.connector.contributionId}-field-${key}`)
                ?.focus(),
            0,
          );
          return;
        }
        onSave();
      }}
    >
      <div className="nc-section-intro">
        <h4>连接设置</h4>
        <p>普通参数可直接查看和修改；密钥仅显示保存状态。留空保留已存密钥。</p>
      </div>
      {family === "wireguard" ? (
        <WireGuardImport disabled={busy} onChange={onChange} />
      ) : null}
      {family === "wireguard" || family === "cloudflared" ? (
        <fieldset className="nc-mode-picker">
          <legend>
            {family === "wireguard" ? "怎样连接对端" : "你想怎样使用隧道"}
          </legend>
          <div
            className="nc-mode-options"
            role="radiogroup"
            aria-label="连接方案"
          >
            {(family === "wireguard"
              ? [
                  {
                    id: "udp",
                    title: "UDP 隧道",
                    detail: "对端有可达的 UDP 地址",
                  },
                  {
                    id: "ssh",
                    title: "复用 SSH",
                    detail: "已有 SSH 连接，UDP 入站受限",
                  },
                ]
              : [
                  {
                    id: "token",
                    title: "固定隧道",
                    detail: "已有 Cloudflare 账号和令牌",
                  },
                  {
                    id: "quick",
                    title: "临时分享",
                    detail: "免账号，生成临时公网地址",
                  },
                  {
                    id: "credentials",
                    title: "已有凭据文件",
                    detail: "使用设备上的 JSON 凭据",
                  },
                ]
            ).map((option) => (
              <label
                key={option.id}
                className={`nc-mode-option ${mode === option.id ? "is-selected" : ""}`}
              >
                <input
                  type="radio"
                  name={`${view.connector.contributionId}-mode`}
                  value={option.id}
                  checked={mode === option.id}
                  disabled={busy}
                  onChange={() => changeMode(option.id)}
                />
                <span>
                  <strong>{option.title}</strong>
                  <small>{option.detail}</small>
                </span>
              </label>
            ))}
          </div>
        </fieldset>
      ) : null}
      {groups
        .filter((group) => group.fields.length)
        .map((group, index) => (
          <fieldset key={group.title} className="nc-field-group">
            <legend>
              <span className="nc-group-number">{index + 1}</span>
              {group.title}
            </legend>
            <p>{group.description}</p>
            <div className="nc-field-grid">{group.fields.map(renderField)}</div>
          </fieldset>
        ))}
      {advancedFields.length ? (
        <details
          className="nc-disclosure"
          open={advanced}
          onToggle={(event) => setAdvanced(event.currentTarget.open)}
        >
          <summary>
            高级设置{" "}
            <span>
              {family === "tailscale"
                ? "Auth Key 自动登录、代理与运行方式"
                : "接口、代理与网络兼容选项"}
            </span>
          </summary>
          <div className="nc-field-grid">{advancedFields.map(renderField)}</div>
        </details>
      ) : null}
      <div className="nc-save-bar">
        <div>
          <strong>{dirty ? "有尚未保存的修改" : "配置未修改"}</strong>
          <small>
            {view.status?.running
              ? "保存后需要应用配置，连接才会使用新设置。"
              : "保存配置后，再连接并检查结果。"}
          </small>
        </div>
        <div className="nc-actions">
          {dirty ? (
            <Button disabled={busy} disableDebounce onClick={onReset}>
              放弃修改
            </Button>
          ) : null}
          <Button
            type="primary"
            htmlType="submit"
            icon={<SaveOutlined />}
            loading={saving}
            disabled={
              busy ||
              !dirty ||
              !view.connector.operations.some((op) => op.id === "configure")
            }
          >
            保存配置
          </Button>
        </div>
      </div>
      {view.status?.configuration?.pendingApply && !dirty ? (
        <div className="nc-pending-apply" role="status">
          <span>配置已保存，尚未应用到连接。</span>
          {applyControl}
        </div>
      ) : null}
      {validate && Object.keys(errors).length ? (
        <p className="nc-field-error" role="alert">
          还有 {Object.keys(errors).length} 项需要检查，已在字段旁标出。
        </p>
      ) : null}
    </form>
  );
}
