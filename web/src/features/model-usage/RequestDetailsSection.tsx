import { useEffect, useMemo, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { Drawer, Input, Select, Typography, message } from "antd";
import { LeftOutlined, RightOutlined } from "@ant-design/icons";
import dayjs from "dayjs";
import Button from "@/components/ui/AppButton";
import type { Account, ModelUsageQuery } from "@/types";
import { parseGatewayWindow } from "./gateway-request-window";
import {
  accountName,
  outcomeLabel,
  sourceLabel,
  timingLabel,
  viewCaptions,
  viewLabels,
} from "./request-details-presentation";
import {
  deliveryViews,
  ledgerViews,
  readRequestPage,
  requestViews,
  type DeliveryFilter,
  type DetailFilter,
  type RequestPage,
  type RequestRow,
} from "./request-page-api";
import "./RequestDetailsSection.css";

export interface RequestDetailsProps {
  query: ModelUsageQuery;
  accounts: Map<string, Account>;
  revision: number;
  compact?: boolean;
  filterError: string;
}

const date = (ms: number) => dayjs(ms).format("MM-DD HH:mm:ss");
const tokens = (row: RequestRow) =>
  row.hasUsage ? row.totalTokens.toLocaleString() : "—";
const cost = (row: RequestRow) =>
  row.hasUsage && row.costUsd > 0 ? `$${row.costUsd}` : "—";

function Detail({
  row,
  accounts,
  close,
}: {
  row: RequestRow;
  accounts: Map<string, Account>;
  close: () => void;
}) {
  const facts = [
    ["结果", outcomeLabel(row)],
    ["时间", dayjs(row.timestampMs).format("YYYY-MM-DD HH:mm:ss.SSS Z")],
    ["模型", row.model],
    ["Provider", row.provider],
    ["账号", accountName(accounts, row.accountRef)],
    ["账号引用", row.accountRef],
    ["请求 ID", row.requestId],
    ["会话 ID", row.sessionId],
    ["网关接口", row.endpoint],
    ["传输与耗时", timingLabel(row)],
    ["推理强度", row.reasoningEffort],
    ...(row.errorCode ? [["错误码", row.errorCode]] : []),
    ["用量来源", sourceLabel(row)],
    ...(row.hasUsage
      ? [
          ["普通输入", row.inputTokens.toLocaleString()],
          ["缓存读取", row.cacheReadInputTokens.toLocaleString()],
          ["缓存写入", row.cacheCreationInputTokens.toLocaleString()],
          ["普通输出", row.outputTokens.toLocaleString()],
          ["推理", row.reasoningOutputTokens.toLocaleString()],
          ["总 Tokens", tokens(row)],
          ["估算成本", cost(row)],
        ]
      : []),
  ];
  return (
    <Drawer open title="请求详情" onClose={close} width="min(480px, 100vw)">
      <dl className="request-facts">
        {facts.map(([label, value]) => (
          <div key={label}>
            <dt>{label}</dt>
            <dd>
              {value ? (
                <Typography.Text
                  copyable={[
                    "请求 ID",
                    "会话 ID",
                    "账号引用",
                    "错误码",
                  ].includes(label)}
                >
                  {value}
                </Typography.Text>
              ) : (
                "未记录"
              )}
            </dd>
          </div>
        ))}
      </dl>
    </Drawer>
  );
}

export default function RequestDetailsSection(props: RequestDetailsProps) {
  const { query, accounts, revision, compact } = props;
  const [params, setParams] = useSearchParams();
  const view = requestViews.find((key) => key === params.get("view")) ?? "all";
  const token = params.get("gatewayWindow");
  const delivery = deliveryViews.some((item) => item === view);
  const endpoint = delivery ? params.get("endpoint") || undefined : undefined;
  const accountRef = params.get("accountRef") || undefined;
  const sessionId =
    view === "without-session"
      ? undefined
      : params.get("sessionId") || undefined;
  const requestId = sessionId
    ? undefined
    : params.get("requestId") || undefined;
  const searchSession =
    view !== "without-session" &&
    (sessionId || params.get("searchBy") === "sessionId");
  const kind = searchSession ? "sessionId" : "requestId";
  const update = (
    patch: DetailFilter & {
      view?: RequestPage["view"];
      endpoint?: string;
      searchBy?: string;
    },
  ) => {
    if (
      [patch.sessionId, patch.requestId].some(
        (id) => id && /^(?:sk-|bearer\s)|[\r\n\0]/i.test(id),
      )
    ) {
      message.error("请输入有效的请求或会话 ID");
      return;
    }
    const next = new URLSearchParams(params);
    for (const [name, value] of Object.entries(patch)) {
      if (value) next.set(name, value);
      else next.delete(name);
    }
    if (
      token === null &&
      !params.has("usageWindow") &&
      query.from &&
      query.to
    ) {
      next.set(
        "usageWindow",
        `${dayjs(query.from).valueOf()}.${dayjs(query.to).valueOf()}`,
      );
      next.set("range", "today");
    }
    setParams(next, { replace: true });
  };
  const chooseView = (next: RequestPage["view"]) => {
    update({
      view: next,
      endpoint: ledgerViews.some((item) => item === next)
        ? undefined
        : endpoint,
      sessionId: next === "without-session" ? undefined : sessionId,
      searchBy:
        next !== "without-session" && searchSession ? "sessionId" : undefined,
    });
  };
  const options = [...accounts.values()]
    .filter((account) => !query.provider || account.provider === query.provider)
    .map((account) => ({
      value: account.accountRef,
      label: `${account.provider} · ${accountName(accounts, account.accountRef)}`,
    }));
  const pinned = useMemo(() => parseGatewayWindow(token), [token]);
  const applied = useMemo(
    () => ({
      accountRef,
      sessionId,
      requestId,
      endpoint,
      firstId: delivery ? pinned?.firstId : undefined,
      lastId: delivery ? pinned?.lastId : undefined,
    }),
    [accountRef, sessionId, requestId, endpoint, delivery, pinned],
  );
  const key = JSON.stringify([query, revision, applied, view]);
  return (
    <section
      className={`request-journal${compact ? " request-journal--compact" : ""}`}
      aria-label="网关请求明细"
    >
      <div className="request-filters">
        <div className="request-views" role="group" aria-label="请求类型">
          {[deliveryViews, ledgerViews].map((group) => (
            <div
              key={group[0]}
              role="group"
              aria-label={group === ledgerViews ? "按入账记录" : "按交付结果"}
            >
              {group.map((item) => (
                <Button
                  key={item}
                  size="small"
                  aria-pressed={item === view}
                  type={item === view ? "primary" : "default"}
                  onClick={() => chooseView(item)}
                >
                  {viewLabels[item]}
                </Button>
              ))}
            </div>
          ))}
        </div>
        <Select
          aria-label="筛选账号"
          allowClear
          showSearch
          optionFilterProp="label"
          placeholder="全部账号"
          value={accountRef}
          options={options}
          className="request-account"
          onChange={(value) => update({ accountRef: value })}
        />
        <div className="request-search">
          <Select
            aria-label="精确查询字段"
            value={kind}
            options={[
              { value: "requestId", label: "请求 ID" },
              {
                value: "sessionId",
                label: "会话 ID",
                disabled: view === "without-session",
              },
            ]}
            onChange={(value) =>
              update({
                requestId: undefined,
                sessionId: undefined,
                searchBy: value,
              })
            }
          />
          <Input.Search
            key={JSON.stringify([kind, sessionId, requestId])}
            aria-label="精确查询"
            placeholder="输入完整 ID"
            allowClear
            maxLength={kind === "requestId" ? 128 : 256}
            defaultValue={sessionId || requestId || ""}
            onSearch={(text) =>
              update({
                requestId: undefined,
                sessionId: undefined,
                [kind]: text.trim(),
              })
            }
          />
        </div>
        {(accountRef || sessionId || requestId) && (
          <Button
            type="link"
            onClick={() =>
              update({
                accountRef: undefined,
                sessionId: undefined,
                requestId: undefined,
                endpoint: undefined,
              })
            }
          >
            清除筛选
          </Button>
        )}
      </div>
      {delivery && (endpoint || pinned) && (
        <div className="request-scope">
          {pinned && (
            <span>
              首页快照 · 筛选前共 {pinned.lastId - pinned.firstId + 1} 条请求
            </span>
          )}
          {endpoint && (
            <Button
              size="small"
              onClick={() => update({ endpoint: undefined })}
              aria-label="清除接口筛选"
            >
              {endpoint} ×
            </Button>
          )}
        </div>
      )}
      <div className="request-caption">
        <span>{viewCaptions[view]}</span>
        <span>
          {dayjs(query.from).format("MM-DD HH:mm:ss")} 至{" "}
          {dayjs(query.to).format("MM-DD HH:mm:ss Z")}
        </span>
      </div>
      {props.filterError ? (
        <div role="status">{props.filterError}</div>
      ) : (
        <Results key={key} {...props} view={view} filters={applied} />
      )}
    </section>
  );
}

function Results({
  query,
  accounts,
  filters,
  view,
}: RequestDetailsProps & {
  filters: DetailFilter & DeliveryFilter;
  view: RequestPage["view"];
}) {
  const [cursors, setCursors] = useState([""]);
  const [page, setPage] = useState<RequestPage>();
  const [error, setError] = useState("");
  const [attempt, retry] = useState(0);
  const [row, open] = useState<RequestRow>();
  const cursor = cursors[cursors.length - 1];
  useEffect(() => {
    const controller = new AbortController();
    setError("");
    setPage(undefined);
    readRequestPage(query, view, filters, cursor, controller.signal)
      .then((data) => {
        if (!controller.signal.aborted) setPage(data);
      })
      .catch((reason) => {
        if (!controller.signal.aborted)
          setError(
            reason?.response?.data?.message ||
              reason?.message ||
              "请求明细读取失败",
          );
      });
    return () => controller.abort();
  }, [query, view, filters, cursor, attempt]);
  if (error)
    return (
      <div role="status">
        {error} <Button onClick={() => retry(attempt + 1)}>重试</Button>
      </div>
    );
  if (!page) return <div role="status">正在读取明细…</div>;
  const totals = page.totals;
  return (
    <>
      {page.droppedSinceStart > 0 && (
        <div role="status">
          本次启动后有 {page.droppedSinceStart}{" "}
          条请求结果未写入，入账数据独立保存。
        </div>
      )}
      {page.rows.length > 0 && (
        <div className="request-page-total">
          符合筛选共 {totals.total.toLocaleString()} 条 · 成功{" "}
          {totals.succeeded.toLocaleString()} · 失败{" "}
          {totals.failed.toLocaleString()}
          {totals.unobserved
            ? ` · 未确认交付 ${totals.unobserved.toLocaleString()}`
            : ""}
          {totals.withUsage
            ? ` · 关联用量 ${totals.withUsage.toLocaleString()} 条 · 合计 ${totals.totalTokens.toLocaleString()} Tokens`
            : " · 未关联用量"}
          {page.rows.length < totals.total
            ? ` · 当前页 ${page.rows.length} 条`
            : ""}
        </div>
      )}
      <div className="request-list">
        <div className="request-line request-heading" aria-hidden>
          <span>时间</span>
          <span>模型 / 账号</span>
          <span>接口 / 耗时</span>
          <span>结果</span>
          <span>Tokens / 估算</span>
        </div>
        {!page.rows.length && (
          <p role="status">
            {deliveryViews.some((item) => item === view)
              ? "该范围内没有匹配的请求结果。历史用量请看「网关入账」。"
              : "该范围内没有匹配的网关入账记录。"}
          </p>
        )}
        {page.rows.map((item) => (
          <button
            type="button"
            className="request-line"
            key={item.rowKey}
            onClick={() => open(item)}
          >
            <span>
              {date(item.timestampMs)}
              <small>{item.requestId || "未记录 ID"}</small>
            </span>
            <span title={item.model}>
              {item.model || "未记录模型"}
              <small>
                {[item.provider, accountName(accounts, item.accountRef)]
                  .filter(Boolean)
                  .join(" · ")}
              </small>
            </span>
            <span title={item.endpoint}>
              {item.endpoint || "未记录接口"}
              <small>{timingLabel(item)}</small>
            </span>
            <span data-outcome={item.outcome}>
              {outcomeLabel(item)}
              <small>{item.errorCode || sourceLabel(item)}</small>
            </span>
            <span>
              {tokens(item)}
              <small>{cost(item)}</small>
            </span>
          </button>
        ))}
      </div>
      <div className="request-pager">
        <Button
          icon={<LeftOutlined />}
          disabled={cursors.length < 2}
          onClick={() => setCursors(cursors.slice(0, -1))}
        >
          上一页
        </Button>
        <span>
          第 {cursors.length} 页 · 本页 {page.rows.length} 条
        </span>
        <Button
          icon={<RightOutlined />}
          disabled={!page.nextCursor}
          onClick={() => setCursors([...cursors, page.nextCursor])}
        >
          下一页
        </Button>
      </div>
      {row && (
        <Detail row={row} accounts={accounts} close={() => open(undefined)} />
      )}
    </>
  );
}
