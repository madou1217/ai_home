import { Input } from "antd";
import { LinkOutlined } from "@ant-design/icons";
import type { ReactNode } from "react";
import Button from "@/components/ui/AppButton";
import type { NetworkConnectorView } from "@/types";
import {
  connectorFamily,
  connectorInputKey,
  connectorOperationInputKind,
} from "./connector-model";

interface Props {
  view: NetworkConnectorView;
  dirty: boolean;
  inputs: Record<string, string>;
  onInputChange: (key: string, value: string) => void;
  onOpenLink: (url: string) => void;
  action: (
    id: string,
    label?: string,
    primary?: boolean,
    disabled?: boolean,
  ) => ReactNode;
}

export default function ConnectorMaintenance({
  view,
  dirty,
  inputs,
  onInputChange,
  onOpenLink,
  action,
}: Props) {
  const { connector, status } = view;
  const family = connectorFamily(view);
  const installed = Boolean(status?.installed);
  const op = (id: string) =>
    connector.operations.find((item) => item.id === id);
  const additional = connector.operations.filter(
    (item) =>
      ![
        "install",
        "uninstall",
        "enable",
        "disable",
        "configure",
        "restart",
        "probe",
        "verify-handshake",
        "authorization-status",
        "autostart-enable",
        "autostart-disable",
      ].includes(item.id),
  );
  return (
    <div className="nc-maintenance">
      <section>
        <div className="nc-section-intro">
          <h4>连接诊断</h4>
          <p>
            {family === "wireguard"
              ? "握手记录有有效期；记录过期表示需要复核，不等于连接已断开。"
              : "先刷新状态，再按提示检查连接配置与授权。"}
          </p>
        </div>
        <div className="nc-actions">
          {action("probe", "刷新连接状态")}
          {action("verify-handshake", "授权读取握手", false, !status?.running)}
          {action("authorization-status", "查看上次授权回执")}
        </div>
      </section>
      <section>
        <div className="nc-section-intro">
          <h4>连接控制</h4>
          <p>重新连接会应用已保存的设置，并短暂中断当前路径。</p>
        </div>
        <div className="nc-actions">
          {action(
            "enable",
            "启动连接",
            false,
            !installed || Boolean(status?.running) || dirty,
          )}
          {action(
            "restart",
            "应用配置并重连",
            false,
            !status?.running || dirty,
          )}
          {action("disable", "断开连接", false, !status?.running)}
          {op("autostart-enable")
            ? action(
                status?.autostart ? "autostart-disable" : "autostart-enable",
                status?.autostart ? "关闭开机自启" : "开启开机自启",
                false,
                !installed,
              )
            : null}
        </div>
      </section>
      {additional.length ? (
        <details className="nc-disclosure">
          <summary>
            高级维护 <span>仅在明确需要时使用</span>
          </summary>
          {additional.map((operation) => {
            const key = connectorInputKey(view, operation);
            const input = connectorOperationInputKind(operation, view);
            return (
              <div key={operation.id} className="nc-maintenance-operation">
                <strong>{operation.label || operation.id}</strong>
                {input !== "none" ? (
                  operation.id === "enable-private-routing" ? (
                    <Input
                      aria-label="需要经隧道访问的本机私网地址"
                      placeholder="例如 192.168.1.20"
                      value={(() => {
                        try {
                          return (
                            JSON.parse(inputs[key] || "{}").localAddress || ""
                          );
                        } catch {
                          return "";
                        }
                      })()}
                      onChange={(event) =>
                        onInputChange(
                          key,
                          JSON.stringify({
                            localAddress: event.target.value,
                          }),
                        )
                      }
                    />
                  ) : (
                    <Input.TextArea
                      aria-label={`${operation.label || operation.id} 参数`}
                      rows={3}
                      placeholder="此操作需要的 JSON 参数"
                      value={inputs[key] || ""}
                      onChange={(event) =>
                        onInputChange(key, event.target.value)
                      }
                    />
                  )
                ) : null}
                {action(operation.id)}
              </div>
            );
          })}
        </details>
      ) : null}
      <details className="nc-disclosure">
        <summary>组件信息与卸载</summary>
        <p className="nc-field-help">
          {status?.version || "尚无版本信息"}
          {status?.autostart ? " · 开机自启已开启" : ""}
        </p>
        <div className="nc-actions">
          {action("install", "安装组件", false, installed)}
          {action("uninstall", "卸载组件", false, !installed)}
        </div>
      </details>
      {connector.setup?.links?.length ? (
        <details className="nc-disclosure">
          <summary>官方帮助与管理入口</summary>
          <div className="nc-actions">
            {connector.setup.links.map((link) => (
              <Button
                key={link.url}
                icon={<LinkOutlined />}
                onClick={() => onOpenLink(link.url)}
              >
                {link.label}
              </Button>
            ))}
          </div>
        </details>
      ) : null}
    </div>
  );
}
