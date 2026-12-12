import { Popconfirm } from "antd";
import {
  ApiOutlined,
  DeleteOutlined,
  DownloadOutlined,
  LinkOutlined,
  PauseCircleOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
} from "@ant-design/icons";
import Button from "@/components/ui/AppButton";
import InlineNote from "@/components/ui/InlineNote";
import type {
  NetworkConnectorOperation,
  NetworkConnectorOperationResult,
  NetworkConnectorView,
} from "@/types";
import {
  connectorInputKey,
  connectorRequiresConfirmation,
} from "./connector-model";

export function ConnectorOperation({
  view,
  operation,
  busy,
  label,
  primary = false,
  onOperate,
  disabled = false,
}: {
  view: NetworkConnectorView;
  operation?: NetworkConnectorOperation;
  busy: string;
  label?: string;
  primary?: boolean;
  disabled?: boolean;
  onOperate: (
    view: NetworkConnectorView,
    operation: NetworkConnectorOperation,
    confirmed?: boolean,
  ) => void;
}) {
  if (!operation) return null;
  const id = operation.id;
  const title = label || operation.label || id;
  const danger = ["disable", "uninstall", "autostart-disable"].includes(id);
  const icon =
    id === "install" ? (
      <DownloadOutlined />
    ) : id === "uninstall" ? (
      <DeleteOutlined />
    ) : id === "disable" ? (
      <PauseCircleOutlined />
    ) : ["enable", "login", "connect"].includes(id) ? (
      <PlayCircleOutlined />
    ) : id === "restart" ? (
      <ReloadOutlined />
    ) : id === "verify-handshake" ? (
      <SafetyCertificateOutlined />
    ) : (
      <ApiOutlined />
    );
  const description =
    id === "install"
      ? "将在当前操作的设备上安装官方组件。系统可能要求管理员授权。"
      : id === "disable"
        ? "正在使用这条路径的业务可能中断。可随时重新连接。"
        : id === "uninstall"
          ? "将停止并卸载此设备上的网络组件。确认没有业务依赖后再继续。"
          : id === "verify-handshake"
            ? "只读取公开握手信息和收发统计。需要在当前操作的设备上确认系统授权。"
            : id === "restart"
              ? "将应用已保存的配置，期间连接会短暂中断。系统可能要求授权。"
              : id === "enable"
                ? view.connector.id === "cloudflared"
                  ? "将按已保存的配置提供公网访问。请确认服务已有必要的访问认证。"
                  : "将使用已保存的配置连接网络。系统可能要求授权。"
                : "将在当前操作的设备上执行此操作。";
  const confirm = connectorRequiresConfirmation(operation);
  const button = (
    <Button
      type={primary ? "primary" : "default"}
      danger={danger}
      icon={icon}
      loading={busy === connectorInputKey(view, operation)}
      disabled={disabled || Boolean(busy)}
      onClick={confirm ? undefined : () => onOperate(view, operation)}
    >
      {title}
    </Button>
  );
  return confirm ? (
    <Popconfirm
      title={title}
      description={description}
      okText="确认继续"
      cancelText="取消"
      okButtonProps={{ danger }}
      onConfirm={() => onOperate(view, operation, true)}
    >
      {button}
    </Popconfirm>
  ) : (
    button
  );
}

export function ConnectorResult({
  result,
  onOpenLink,
}: {
  result?: NetworkConnectorOperationResult;
  onOpenLink: (url: string) => void;
}) {
  if (!result) return null;
  return (
    <div className="nc-result" aria-live="polite">
      <InlineNote
        tone={result.ok ? "success" : result.links?.length ? "info" : "error"}
      >
        {result.message || (result.ok ? "操作已完成" : "操作未完成")}
      </InlineNote>
      {result.links?.length ? (
        <div className="nc-actions">
          {result.links.map((link) => (
            <Button
              key={link.url}
              icon={<LinkOutlined />}
              onClick={() => onOpenLink(link.url)}
            >
              {link.label}
            </Button>
          ))}
        </div>
      ) : null}
      {result.output?.length ? (
        <details className="nc-disclosure nc-result-log">
          <summary>
            查看本次操作详情 <span>{result.output.length} 行</span>
          </summary>
          <pre>{result.output.join("\n")}</pre>
        </details>
      ) : null}
    </div>
  );
}
