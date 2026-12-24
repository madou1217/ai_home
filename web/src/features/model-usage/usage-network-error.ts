interface UsageErrorShape {
  name?: string;
  code?: string;
  message?: string;
  response?: {
    status?: number;
    data?: {
      error?: string | { code?: string };
      message?: string;
    };
  };
}

const NON_RETRYABLE_ERROR_CODES = new Set([
  'webui_unauthorized',
  'unauthorized',
  'management_key_not_configured',
  'model_usage_unavailable'
]);

const TIMEOUT_MESSAGE_PATTERN = /timeout of \d+ms exceeded/i;
const TRANSPORT_MESSAGE_PATTERNS = [
  /^(?:Network Error|Failed to fetch|Load failed)$/i,
  TIMEOUT_MESSAGE_PATTERN,
  /ERR_(?:NETWORK|CONNECTION|EMPTY_RESPONSE|INCOMPLETE_CHUNKED)/i
];

function asUsageError(error: unknown): UsageErrorShape {
  return (error && typeof error === 'object' ? error : {}) as UsageErrorShape;
}

function getResponseErrorCode(error: UsageErrorShape): string {
  const raw = error.response?.data?.error;
  if (typeof raw === 'string') return raw.trim();
  if (raw && typeof raw === 'object' && typeof raw.code === 'string') {
    return raw.code.trim();
  }
  return '';
}

function isTimeoutError(error: UsageErrorShape): boolean {
  const code = String(error.code || '').trim();
  if (code === 'ECONNABORTED' || code === 'ETIMEDOUT') return true;
  return TIMEOUT_MESSAGE_PATTERN.test(String(error.message || '').trim());
}

/** Determine whether a usage request error was triggered by explicit cancellation/abort. */
export function isUsageRequestCanceled(error: unknown): boolean {
  const err = asUsageError(error);
  const code = String(err.code || '').trim();
  const name = String(err.name || '').trim();
  const message = String(err.message || '').trim();
  return code === 'ERR_CANCELED'
    || name === 'AbortError'
    || name === 'CanceledError'
    || message === 'canceled';
}

/** Identify a 404 caused by an expired or lost in-memory dashboard query job (e.g. after server restart). */
export function isUsageDashboardJobNotFoundError(error: unknown): boolean {
  const err = asUsageError(error);
  if (Number(err.response?.status || 0) !== 404) return false;
  const code = getResponseErrorCode(err);
  return !code || code === 'model_usage_query_job_not_found';
}

/** Determine whether a failed usage request is a transient transport/gateway outage worth retrying. */
export function isRetryableUsageError(error: unknown): boolean {
  if (isUsageRequestCanceled(error)) return false;
  const err = asUsageError(error);
  if (err.response) {
    const status = Number(err.response.status || 0);
    const code = getResponseErrorCode(err);
    if (NON_RETRYABLE_ERROR_CODES.has(code)) return false;
    return status === 502 || status === 503 || status === 504;
  }
  const code = String(err.code || '').trim();
  if (code === 'ERR_NETWORK' || code === 'ECONNABORTED' || code === 'ETIMEDOUT') {
    return true;
  }
  const message = String(err.message || '').trim();
  return TRANSPORT_MESSAGE_PATTERNS.some((pattern) => pattern.test(message));
}

/** Translate raw Axios/browser transport errors into concise localized copy for the usage UI. */
export function formatUsageErrorMessage(
  error: unknown,
  fallback: string,
  options?: { autoRecovering?: boolean }
): string {
  const err = asUsageError(error);
  const serverMessage = typeof err.response?.data?.message === 'string'
    ? err.response.data.message.trim()
    : '';
  if (serverMessage) return serverMessage;

  if (isUsageDashboardJobNotFoundError(error)) {
    return '查询任务已失效，请重新加载';
  }
  if (isTimeoutError(err)) {
    return options?.autoRecovering ? '请求超时，连接恢复后将自动重试' : '请求超时，请稍后重试';
  }
  if (isRetryableUsageError(error)) {
    return options?.autoRecovering
      ? '暂时无法连接服务，连接恢复后将自动重试'
      : '暂时无法连接服务，请稍后重试';
  }

  const rawMessage = typeof err.message === 'string' ? err.message.trim() : '';
  return rawMessage || fallback;
}

/** Wait for `ms` milliseconds unless aborted via `signal`; returns false if aborted. */
export function waitWithAbort(ms: number, signal?: AbortSignal): Promise<boolean> {
  if (signal?.aborted) return Promise.resolve(false);
  return new Promise((resolve) => {
    let settled = false;
    const onAbort = () => {
      if (settled) return;
      settled = true;
      window.clearTimeout(timer);
      resolve(false);
    };
    const timer = window.setTimeout(() => {
      if (settled) return;
      settled = true;
      signal?.removeEventListener('abort', onAbort);
      resolve(true);
    }, ms);
    signal?.addEventListener('abort', onAbort, { once: true });
  });
}
