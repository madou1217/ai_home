import {
  useCallback,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { message } from "antd";
import { ApiOutlined, LaptopOutlined, ReloadOutlined } from "@ant-design/icons";
import HudStateView from "@/components/hud/HudStateView";
import Button from "@/components/ui/AppButton";
import InlineNote from "@/components/ui/InlineNote";
import { toolkitAPI } from "@/services/api";
import {
  isPluginTargetCurrent,
  requestPluginControlJson,
} from "@/services/plugin-control-client";
import type { ClipboardTransportStatus } from "@/features/clipboard/clipboard-api";
import {
  resolveActiveTransportTarget,
  subscribeTransportTargetChange,
  type WebUiTransportTarget,
} from "@/services/webui-auth-transport";
import { proxyServeAPI } from "@/features/proxy-serve/proxy-serve-api";
import { openExternalUrl } from "@/services/open-external-url";
import type {
  NetworkConnectorOperation,
  NetworkConnectorOperationResult,
  NetworkConnectorView,
} from "@/types";
import NetworkConnectorCard, {
  connectorInputKey,
  connectorOperationInputKind,
} from "./NetworkConnectorCard";
import {
  connectorConfigFields,
  connectorFamily,
  serializeConfiguration,
} from "./network-connector/connector-model";
import { useConnectorDraftGuard } from "./network-connector/use-connector-draft-guard";
import ToolkitEmptyState from "./ToolkitEmptyState";
import ToolkitPanelHeader from "./ToolkitPanelHeader";
import FabricTopologyPanel from "./FabricTopologyPanel";
import { toolkitRequestError } from "./request-error";

function resultText(result: NetworkConnectorOperationResult) {
  return result.ok
    ? result.message || "操作已完成"
    : result.message || "操作失败";
}

type ConnectorPanelProps = { embedded?: boolean; contributionIds?: string[] };
function activeServerScope() {
  return resolveActiveTransportTarget().scopeKey;
}

export default function NetworkConnectorPanel(props: ConnectorPanelProps) {
  const scope = useSyncExternalStore(
    subscribeTransportTargetChange,
    activeServerScope,
    activeServerScope,
  );
  return (
    <NetworkConnectorWorkspace
      key={scope}
      {...props}
      target={resolveActiveTransportTarget()}
    />
  );
}

function NetworkConnectorWorkspace({
  embedded = false,
  contributionIds,
  target,
}: ConnectorPanelProps & { target: WebUiTransportTarget }) {
  const scope = contributionIds
    ? [...new Set(contributionIds)].sort().join("|")
    : null;
  const requestRevision = useRef(0);
  const operationLock = useRef(false);
  const businessProbeLock = useRef(false);
  const [connectors, setConnectors] = useState<NetworkConnectorView[]>([]);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [busy, setBusy] = useState("");
  const [busySince, setBusySince] = useState(0);
  const [now, setNow] = useState(Date.now());
  const [inputs, setInputs] = useState<Record<string, string>>({});
  const [configValues, setConfigValues] = useState<
    Record<string, Record<string, string>>
  >({});
  const [results, setResults] = useState<
    Record<string, NetworkConnectorOperationResult>
  >({});
  const [businessPaths, setBusinessPaths] = useState<
    ClipboardTransportStatus[] | null
  >(null);
  const [businessProbeBusy, setBusinessProbeBusy] = useState(false);
  const [businessProbeError, setBusinessProbeError] = useState("");
  const [proxyBusy, setProxyBusy] = useState("");
  const [businessCheckedAt, setBusinessCheckedAt] = useState("");
  useConnectorDraftGuard(
    Object.values(configValues).some(
      (values) => Object.keys(values).length > 0,
    ),
  );

  const load = useCallback(async () => {
    const revision = ++requestRevision.current;
    setLoading(true);
    setLoadError("");
    try {
      const views = await toolkitAPI.getNetworkConnectors(
        scope === null ? undefined : scope.split("|").filter(Boolean),
        target,
      );
      if (revision !== requestRevision.current) return;
      const allowed = scope === null ? null : new Set(scope.split("|"));
      setConnectors(
        allowed
          ? views.filter((view) => allowed.has(view.connector.contributionId))
          : views,
      );
    } catch (error) {
      if (revision !== requestRevision.current) return;
      const detail = toolkitRequestError(error, "网络连接器状态读取失败");
      setLoadError(detail);
      message.error(detail);
    } finally {
      if (revision === requestRevision.current) setLoading(false);
    }
  }, [scope, target.scopeKey]);

  useEffect(() => {
    void load();
    return () => {
      requestRevision.current++;
    };
  }, [load]);

  const focusConnector = (connectorId: string) => {
    const target = document.getElementById(`connector-${connectorId}`);
    if (target) target.scrollIntoView({ behavior: "smooth", block: "start" });
  };

  // 深链：/ui/toolkit?panel=network-access#tailscale 或 ?connector=tailscale
  useEffect(() => {
    if (!connectors.length) return;
    const hash = window.location.hash.replace(/^#/, "").trim();
    const query =
      new URLSearchParams(window.location.search).get("connector") || "";
    const key = hash || query;
    if (!key) return;
    const match = connectors.find(
      (view) => view.connector.id === key || view.connector.name === key,
    );
    if (match) {
      window.setTimeout(() => focusConnector(match.connector.id), 50);
    }
  }, [connectors]);

  useEffect(() => {
    if (!busy) return undefined;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [busy]);

  const operate = async (
    view: NetworkConnectorView,
    operation: NetworkConnectorOperation,
    confirmed = false,
  ) => {
    if (operationLock.current || businessProbeLock.current) return;
    operationLock.current = true;
    const key = `${view.connector.contributionId}:${operation.id}`;
    const connectorId = view.connector.id;
    setBusy(key);
    setBusySince(Date.now());
    try {
      const fields = connectorConfigFields(view);
      let input: unknown = {};
      if (operation.id === "configure" && fields.length) {
        const values = configValues[connectorId] || {};
        input = serializeConfiguration(view, values);
      } else {
        const kind = connectorOperationInputKind(operation, view);
        const raw = (inputs[connectorInputKey(view, operation)] || "").trim();
        if (kind === "secret" && raw) {
          input = { value: raw };
        } else if (kind === "custom" && raw) {
          try {
            input = JSON.parse(raw) as unknown;
          } catch (_error) {
            input = { value: raw };
          }
        }
      }
      const result = await toolkitAPI.operateNetworkConnector(
        view.connector.contributionId,
        operation.id,
        input,
        confirmed,
        target,
      );
      if (!isPluginTargetCurrent(target)) return;
      setResults((current) => ({ ...current, [connectorId]: result }));
      message[result.ok ? "success" : "error"](resultText(result));
      if (
        result.ok &&
        ["configure", "connect", "login", "authenticate", "auth"].includes(
          operation.id,
        )
      ) {
        setConfigValues((current) => ({ ...current, [connectorId]: {} }));
        setInputs((current) => {
          const next = { ...current };
          delete next[connectorInputKey(view, operation)];
          return next;
        });
      }
      if (
        result.ok &&
        !["probe", "authorization-status", "verify-handshake"].includes(
          operation.id,
        )
      ) {
        setBusinessPaths(null);
        setBusinessCheckedAt("");
      }
      await load();
    } catch (error) {
      if (!isPluginTargetCurrent(target)) return;
      const detail = toolkitRequestError(error, "网络连接器操作失败");
      setResults((current) => ({
        ...current,
        [connectorId]: {
          connectorId,
          action: operation.id,
          ok: false,
          message: detail,
        },
      }));
      message.error(detail);
    } finally {
      operationLock.current = false;
      setBusy("");
      setBusySince(0);
    }
  };

  // A current authenticated service check is separate from privileged kernel
  // telemetry. Reading it never reopens an expired administrator request.
  const probeBusinessPaths = async () => {
    if (businessProbeLock.current || operationLock.current) return;
    businessProbeLock.current = true;
    setBusinessProbeBusy(true);
    setBusinessProbeError("");
    setBusinessPaths(null);
    try {
      const result = await requestPluginControlJson<{
        transports: ClipboardTransportStatus[];
      }>(
        "/v1/management/webui/clipboard/transports/probe",
        { method: "POST", signal: AbortSignal.timeout(45000) },
        target,
      );
      if (!isPluginTargetCurrent(target)) return;
      setBusinessPaths(result.transports || []);
      setBusinessCheckedAt(
        new Date().toLocaleTimeString("zh-CN", { hour12: false }),
      );
    } catch (error) {
      if (isPluginTargetCurrent(target))
        setBusinessProbeError(toolkitRequestError(error, "业务路径验证失败"));
    } finally {
      businessProbeLock.current = false;
      setBusinessProbeBusy(false);
    }
  };

  const openLink = async (url: string) => {
    try {
      await openExternalUrl(url);
    } catch (_error) {
      message.error("浏览器拦截了外部链接，请允许弹窗后重试");
    }
  };

  const applyAihProxy = async (connectorId: string, fieldKey: string) => {
    const key = `${connectorId}:${fieldKey}`;
    setProxyBusy(key);
    try {
      let session = (await proxyServeAPI.view(target)).session;
      if (!session.running || !session.httpUrl) {
        const started = await proxyServeAPI.start({ selector: "auto" }, target);
        session = started.session;
      }
      if (!session.httpUrl) throw new Error("本机代理入口未返回 URL");
      if (!isPluginTargetCurrent(target)) return;
      setConfigValues((current) => ({
        ...current,
        [connectorId]: {
          ...(current[connectorId] || {}),
          [fieldKey]: session.httpUrl || "",
        },
      }));
      message.success(
        `已填入 AIH 本机代理入口（出口：${session.name || "自动选择"}）`,
      );
    } catch (error) {
      if (!isPluginTargetCurrent(target)) return;
      message.error(
        error instanceof Error ? error.message : "启动本机代理入口失败",
      );
    } finally {
      setProxyBusy("");
    }
  };

  const elapsedSeconds = Math.max(0, Math.floor((now - busySince) / 1000));

  return (
    <section
      className="toolkit-page toolkit-domain-panel"
      aria-label="设备网络连接"
    >
      {!embedded ? (
        <ToolkitPanelHeader
          titleId="toolkit-network-connectors"
          title={embedded ? "网络连接" : "设备网络"}
          subtitle={
            embedded
              ? "按步骤连接设备，随时查看实际连接结果。"
              : "选择网络插件，按引导完成连接与验证。"
          }
          extra={
            <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
              <Button
                icon={<ReloadOutlined />}
                loading={loading}
                onClick={() => void load()}
              >
                刷新接口状态
              </Button>
            </div>
          }
        />
      ) : null}
      {!embedded ? (
        <div className="nc-device-scope">
          <LaptopOutlined />
          <span>
            操作设备：
            <strong>{target.isRemote ? "所选远程设备" : "本机"}</strong> ·{" "}
            {target.targetOrigin}
          </span>
        </div>
      ) : null}

      {!embedded ? <FabricTopologyPanel /> : null}

      {loadError ? (
        <InlineNote
          tone="error"
          description={loadError}
          action={
            <Button size="small" onClick={() => void load()}>
              重试
            </Button>
          }
        >
          网络连接器读取失败
        </InlineNote>
      ) : null}

      {loading && !connectors.length ? (
        <HudStateView
          variant="loading"
          code="CONNECTOR // PROBE"
          title="正在探测网络连接器..."
          compact
        />
      ) : connectors.length ? (
        <div className="toolkit-panel-stack">
          {connectors.length > 1 ? (
            <div className="toolkit-connector-jump-bar">
              <span className="toolkit-connector-jump-label">快速定位：</span>
              {connectors.map((view) => (
                <Button
                  key={`focus:${view.connector.instanceId}:${view.connector.contributionId}`}
                  size="small"
                  icon={<ApiOutlined />}
                  onClick={() => focusConnector(view.connector.id)}
                >
                  {view.connector.name || view.connector.id}
                </Button>
              ))}
            </div>
          ) : null}

          <div className="toolkit-connector-list">
            {connectors.map((view) => (
              <NetworkConnectorCard
                key={`${view.connector.instanceId}:${view.connector.contributionId}`}
                view={view}
                busy={busy}
                busyElapsedSeconds={elapsedSeconds}
                proxyBusy={proxyBusy}
                inputs={inputs}
                configValues={configValues[view.connector.id] || {}}
                result={results[view.connector.id]}
                businessPath={businessPaths?.find(
                  (item) =>
                    item.kind === connectorFamily(view) ||
                    item.name === connectorFamily(view),
                )}
                businessCheckedAt={businessCheckedAt}
                businessChecked={businessPaths !== null}
                businessProbeBusy={businessProbeBusy}
                businessProbeError={businessProbeError}
                onProbeBusiness={() => void probeBusinessPaths()}
                onInputChange={(key, value) =>
                  setInputs((current) => ({ ...current, [key]: value }))
                }
                onResetConfig={() =>
                  setConfigValues((current) => ({
                    ...current,
                    [view.connector.id]: {},
                  }))
                }
                onConfigValueChange={(connectorId, fieldKey, value) =>
                  setConfigValues((current) => ({
                    ...current,
                    [connectorId]: {
                      ...(current[connectorId] || {}),
                      [fieldKey]: value,
                    },
                  }))
                }
                onApplyAihProxy={(connectorId, fieldKey) =>
                  void applyAihProxy(connectorId, fieldKey)
                }
                onOperate={(target, operation, confirmed) =>
                  void operate(target, operation, confirmed)
                }
                onOpenLink={(url) => void openLink(url)}
              />
            ))}
          </div>
        </div>
      ) : (
        <ToolkitEmptyState
          title={
            embedded ? "该插件的连接器尚未加载" : "当前没有启用的网络连接器插件"
          }
          description={
            embedded
              ? "请重新探测；若仍未出现，检查此插件的运行诊断。"
              : "安装并启用网络连接器插件后，重新探测即可在此管理连接状态。"
          }
          action={
            <Button
              type="primary"
              size="small"
              icon={<ReloadOutlined />}
              onClick={() => void load()}
            >
              重新探测
            </Button>
          }
        />
      )}
    </section>
  );
}
