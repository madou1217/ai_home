import { useEffect, useRef, useState } from "react";
import { Tabs } from "antd";
import {
  ApiOutlined,
  ArrowRightOutlined,
  CheckCircleFilled,
  CloudOutlined,
  LaptopOutlined,
  LinkOutlined,
  SafetyCertificateOutlined,
} from "@ant-design/icons";
import Button from "@/components/ui/AppButton";
import InlineNote from "@/components/ui/InlineNote";
import type {
  NetworkConnectorOperation,
  NetworkConnectorOperationResult,
  NetworkConnectorView,
} from "@/types";
import type { ClipboardTransportStatus } from "@/features/clipboard/clipboard-api";
import ConnectorSettings from "./network-connector/ConnectorSettings";
import ConnectorMaintenance from "./network-connector/ConnectorMaintenance";
import {
  ConnectorOperation,
  ConnectorResult,
} from "./network-connector/ConnectorOperation";
import {
  CONNECTIVITY_LABELS,
  connectorConfigFields,
  connectorFamily,
  connectorInputKey,
  connectorPurpose,
} from "./network-connector/connector-model";
import "./network-connector/NetworkConnector.css";

export {
  connectorConfigFields,
  connectorInputKey,
  connectorOperationInputKind,
} from "./network-connector/connector-model";

interface Props {
  view: NetworkConnectorView;
  busy: string;
  busyElapsedSeconds: number;
  proxyBusy: string;
  inputs: Record<string, string>;
  configValues: Record<string, string>;
  result?: NetworkConnectorOperationResult;
  businessPath?: ClipboardTransportStatus;
  businessProbeBusy: boolean;
  businessCheckedAt: string;
  businessChecked: boolean;
  businessProbeError: string;
  onProbeBusiness: () => void;
  onInputChange: (key: string, value: string) => void;
  onResetConfig: () => void;
  onConfigValueChange: (
    connectorId: string,
    fieldKey: string,
    value: string,
  ) => void;
  onApplyAihProxy: (connectorId: string, fieldKey: string) => void;
  onOperate: (
    view: NetworkConnectorView,
    operation: NetworkConnectorOperation,
    confirmed?: boolean,
  ) => void;
  onOpenLink: (url: string) => void;
}

export default function NetworkConnectorCard(props: Props) {
  const { view, busy, configValues, result, onOperate } = props;
  const { connector, status } = view;
  const family = connectorFamily(view);
  const [page, setPage] = useState("overview");
  const tabsRef = useRef<HTMLDivElement>(null);
  const changePage = (next: string) => {
    setPage(next);
    tabsRef.current?.scrollIntoView({ behavior: "smooth", block: "start" });
  };
  useEffect(() => {
    if (result)
      tabsRef.current?.scrollIntoView({ behavior: "smooth", block: "start" });
  }, [result]);
  const op = (id: string) =>
    connector.operations.find((item) => item.id === id);
  const activeOperation = connector.operations.find(
    (item) => busy === connectorInputKey(view, item),
  );
  const verified =
    status?.running &&
    status.connectivity?.confidence === "verified" &&
    !["unknown", "unavailable"].includes(status.connectivity.mode);
  const businessAvailable = Boolean(
    status?.running && props.businessPath?.available,
  );
  const installed = Boolean(status?.installed);
  const readyConfig = status?.configuration?.complete;
  const dirty = Object.keys(configValues).length > 0;
  const pending = Boolean(status?.configuration?.pendingApply);
  const loginLink =
    family === "tailscale" && !status?.running
      ? [...(status?.links || []), ...(result?.links || [])].find((link) =>
          link.url.startsWith("https://login.tailscale.com/"),
        )
      : undefined;
  const headline = !status
    ? "暂时无法读取状态"
    : !installed
      ? "先准备连接组件"
      : pending
        ? "配置已保存，等待应用"
        : loginLink
          ? "还差一步，授权这台设备"
          : status.running
            ? businessAvailable
              ? "对端业务可达"
              : verified
                ? "连接路径已验证"
                : "组件运行中，业务待检查"
            : readyConfig === false
              ? "还需要完成连接设置"
              : "准备好后，连接你的网络";
  const supportsBusiness = ["wireguard", "tailscale"].includes(family);
  const action = (
    id: string,
    label?: string,
    primary = false,
    disabled = false,
  ) => (
    <ConnectorOperation
      view={view}
      operation={op(id)}
      busy={busy}
      label={label}
      primary={primary}
      onOperate={onOperate}
      disabled={disabled || props.businessProbeBusy}
    />
  );
  const needsConfiguration =
    installed && !status?.running && readyConfig === false;
  const nextLabel = !status
    ? "重新读取连接状态"
    : !installed
      ? "安装连接组件"
      : needsConfiguration
        ? "完成连接设置"
        : loginLink
          ? "登录你的 Tailscale 账号"
          : status?.running
            ? pending
              ? "应用已保存的配置"
              : "检查连接路径"
            : "连接网络";
  const journeyStep = !installed
    ? 0
    : needsConfiguration || pending
      ? 1
      : status?.running
        ? 3
        : 2;

  return (
    <article
      id={`connector-${connector.id}`}
      className="nc-workspace"
      aria-label={`${connector.name} 连接工作区`}
    >
      <div className="nc-hero">
        <div className="nc-hero-title">
          <span
            className={`nc-health-icon ${verified || businessAvailable ? "is-verified" : ""}`}
            aria-hidden="true"
          >
            {verified || businessAvailable ? (
              <CheckCircleFilled />
            ) : family === "cloudflared" ? (
              <CloudOutlined />
            ) : (
              <SafetyCertificateOutlined />
            )}
          </span>
          <div>
            <h3>{headline}</h3>
            <p>{connectorPurpose(view)}</p>
          </div>
        </div>
        <div className="nc-connection-meta">
          <span className={`nc-status ${status?.running ? "is-running" : ""}`}>
            <i />
            {status?.running
              ? "连接组件运行中"
              : installed
                ? "已安装 · 未连接"
                : status
                  ? "未安装"
                  : "状态未知"}
          </span>
          {pending ? <span className="nc-pending">配置待应用</span> : null}
        </div>
      </div>
      <ol className="nc-journey" aria-label="连接流程">
        {["准备组件", "连接设置", "启动连接", "检查结果"].map(
          (title, index) => (
            <li
              key={title}
              aria-current={index === journeyStep ? "step" : undefined}
              className={
                index < journeyStep
                  ? "is-done"
                  : index === journeyStep
                    ? "is-current"
                    : ""
              }
            >
              <span>
                {index < journeyStep ? <CheckCircleFilled /> : index + 1}
              </span>
              {title}
            </li>
          ),
        )}
      </ol>
      {view.error ? (
        <InlineNote tone="error">状态读取失败：{view.error}</InlineNote>
      ) : null}
      {activeOperation ? (
        <div className="nc-operation-progress" role="status" aria-live="polite">
          <span className="nc-progress-dot" />
          <div>
            <strong>
              正在{activeOperation.label || activeOperation.id} ·{" "}
              {props.busyElapsedSeconds} 秒
            </strong>
            <small>
              {["configure", "probe", "authorization-status"].includes(
                activeOperation.id,
              )
                ? "正在等待设备返回结果。"
                : "如需系统授权，请在当前操作的设备上确认。未出现窗口时先等待本次结果，不要重复发起。"}
            </small>
          </div>
        </div>
      ) : null}
      <div className="nc-tab-anchor" ref={tabsRef}>
        <ConnectorResult result={result} onOpenLink={props.onOpenLink} />
      </div>
      <Tabs
        className="nc-tabs"
        activeKey={page}
        animated={{ inkBar: true, tabPane: true }}
        onChange={changePage}
        items={[
          {
            key: "overview",
            label: "连接概览",
            children: (
              <div className="nc-overview">
                <div className="nc-next-action">
                  <div>
                    <h4>{nextLabel}</h4>
                    <p>
                      {!status
                        ? "读取失败不会更改连接。先重新读取，再决定下一步。"
                        : !installed
                          ? "安装组件后，再设置连接信息。系统可能需要一次管理员授权。"
                          : needsConfiguration
                            ? "先补齐必要信息，配置好后再连接。"
                            : loginLink
                              ? "在浏览器中将这台设备加入你的 Tailnet。授权后返回，点击刷新连接状态。"
                              : status?.running
                                ? pending
                                  ? "保存成功。应用后，运行中的连接才会使用新配置。"
                                  : supportsBusiness
                                    ? "优先检查已配对设备上的业务是否可达，无需管理员授权。"
                                    : "检查当前隧道是否与 Cloudflare 边缘节点建立连接。"
                                : "使用已保存的配置发起连接，结果会显示在此处。"}
                    </p>
                  </div>
                  {!status ? (
                    action("probe", "重新读取状态", true)
                  ) : !installed ? (
                    action("install", "安装组件", true)
                  ) : needsConfiguration ? (
                    <Button
                      type="primary"
                      icon={<ArrowRightOutlined />}
                      disableDebounce
                      onClick={() => changePage("settings")}
                    >
                      前往连接设置
                    </Button>
                  ) : loginLink ? (
                    <Button
                      type="primary"
                      icon={<LinkOutlined />}
                      onClick={() => props.onOpenLink(loginLink.url)}
                    >
                      打开浏览器登录
                    </Button>
                  ) : status.running ? (
                    pending && op("restart") ? (
                      action("restart", "应用配置并重连", true, dirty)
                    ) : supportsBusiness ? (
                      <Button
                        type="primary"
                        icon={<ApiOutlined />}
                        disabled={Boolean(busy)}
                        loading={props.businessProbeBusy}
                        onClick={props.onProbeBusiness}
                      >
                        检查业务连通性
                      </Button>
                    ) : (
                      action("probe", "检查隧道状态", true)
                    )
                  ) : (
                    action(
                      "enable",
                      family === "tailscale" ? "连接 Tailnet" : "启动连接",
                      true,
                      dirty,
                    )
                  )}
                  {dirty ? (
                    <span className="nc-field-help">
                      有未保存的设置，请先保存后再启动或应用。
                    </span>
                  ) : null}
                </div>
                <div className="nc-link-diagram" aria-label="连接方向示意">
                  <div>
                    <LaptopOutlined />
                    <strong>当前设备</strong>
                    <small>
                      {status?.running ? "组件正在运行" : "等待连接"}
                    </small>
                  </div>
                  <span className="nc-diagram-link">
                    <span>
                      {businessAvailable
                        ? family === "wireguard"
                          ? "WireGuard 隧道"
                          : "Tailscale 网络"
                        : status?.connectivity
                          ? CONNECTIVITY_LABELS[status.connectivity.mode] ||
                            status.connectivity.mode
                          : "等待状态"}
                    </span>
                    <ArrowRightOutlined />
                  </span>
                  <div>
                    {family === "cloudflared" ? (
                      <CloudOutlined />
                    ) : (
                      <LaptopOutlined />
                    )}
                    <strong>
                      {family === "cloudflared"
                        ? "Cloudflare 网络"
                        : family === "tailscale"
                          ? "你的 Tailnet"
                          : "对端设备"}
                    </strong>
                    <small>
                      {businessAvailable
                        ? "对端业务检查已通过"
                        : verified
                          ? "已有路径验证证据"
                          : "等待路径验证"}
                    </small>
                  </div>
                </div>
                <dl className="nc-facts">
                  <div>
                    <dt>组件状态</dt>
                    <dd>
                      {status?.running
                        ? "运行中"
                        : installed
                          ? "已安装，未运行"
                          : status
                            ? "未安装"
                            : "未知"}
                    </dd>
                  </div>
                  <div>
                    <dt>系统路径诊断</dt>
                    <dd>
                      {status?.connectivity
                        ? CONNECTIVITY_LABELS[status.connectivity.mode] ||
                          status.connectivity.mode
                        : "未读取"}
                    </dd>
                  </div>
                  <div>
                    <dt>系统验证依据</dt>
                    <dd>
                      {verified
                        ? status?.connectivity?.evidence?.transport ||
                          "插件已验证"
                        : "尚无近期系统诊断；可单独检查业务"}
                    </dd>
                  </div>
                </dl>
                {status?.message ? (
                  <p className="nc-status-detail">系统诊断：{status.message}</p>
                ) : null}
                {status?.links?.length && !loginLink ? (
                  <div className="nc-actions">
                    {status.links.map((link) => (
                      <Button
                        key={link.url}
                        icon={<LinkOutlined />}
                        onClick={() => props.onOpenLink(link.url)}
                      >
                        {link.label}
                      </Button>
                    ))}
                  </div>
                ) : null}
                {supportsBusiness ? (
                  <div className="nc-business-result" aria-live="polite">
                    <div className="nc-section-intro">
                      <h4>对端业务检查</h4>
                      <p>
                        检查已配对设备的身份、文本与文件服务；与系统握手诊断分开显示。
                      </p>
                    </div>
                    {props.businessProbeError ? (
                      <InlineNote tone="error">
                        {props.businessProbeError}
                      </InlineNote>
                    ) : props.businessPath ? (
                      <InlineNote
                        tone={
                          props.businessPath.available ? "success" : "warning"
                        }
                        description={props.businessPath.detail}
                      >
                        {props.businessPath.available
                          ? "对端业务可达"
                          : "业务检查尚未通过"}
                        {props.businessPath.rttMs
                          ? ` · ${props.businessPath.rttMs} ms`
                          : ""}
                        {props.businessCheckedAt
                          ? ` · 检查于 ${props.businessCheckedAt}`
                          : ""}
                      </InlineNote>
                    ) : props.businessChecked ? (
                      <InlineNote tone="warning">
                        本次检查未找到此插件的业务路径。请检查配对设备是否在线，以及这条路径是否已配置。
                      </InlineNote>
                    ) : (
                      <p className="nc-field-help">
                        尚未检查。先配对目标设备，再点击“检查业务连通性”。
                      </p>
                    )}
                  </div>
                ) : null}
                <div className="nc-actions">
                  {action("probe", "刷新连接状态")}
                  <Button
                    icon={<ArrowRightOutlined />}
                    disableDebounce
                    onClick={() => changePage("settings")}
                  >
                    修改连接设置
                  </Button>
                </div>
              </div>
            ),
          },
          {
            key: "settings",
            label: (
              <>
                连接设置
                {dirty ? (
                  <span
                    className="nc-unsaved-dot"
                    aria-label="有未保存的修改"
                  />
                ) : null}
              </>
            ),
            children: connectorConfigFields(view).length ? (
              <ConnectorSettings
                view={view}
                draft={configValues}
                busy={Boolean(busy) || props.businessProbeBusy}
                saving={busy === `${connector.contributionId}:configure`}
                proxyBusy={props.proxyBusy}
                onChange={(key, value) =>
                  props.onConfigValueChange(connector.id, key, value)
                }
                onProxy={(key) => props.onApplyAihProxy(connector.id, key)}
                onReset={props.onResetConfig}
                applyControl={
                  status?.running
                    ? action("restart", "应用配置并重连", true)
                    : action("enable", "启动连接", true, !installed)
                }
                onSave={() => {
                  const operation = op("configure");
                  if (operation) onOperate(view, operation, true);
                }}
              />
            ) : (
              <p>此插件不需要额外的连接参数。</p>
            ),
          },
          {
            key: "maintenance",
            label: "诊断与维护",
            children: (
              <ConnectorMaintenance
                view={view}
                dirty={dirty}
                inputs={props.inputs}
                onInputChange={props.onInputChange}
                onOpenLink={props.onOpenLink}
                action={action}
              />
            ),
          },
        ]}
      />
    </article>
  );
}
