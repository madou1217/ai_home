import type {
  Dispatch,
  MutableRefObject,
  SetStateAction,
} from 'react';
import { useCallback, useLayoutEffect, useRef, useState } from 'react';
import { message } from 'antd';
import { legacyChatAccountCatalogAPI } from '@/services/legacy-chat-account-catalog';
import {
  CHAT_ACCOUNT_LIST_LOAD_MESSAGE_KEY,
  clearLoadFailureMessage,
  showLoadFailureMessage,
} from '@/services/load-failure-message.js';
import type { Account, ChatAccount, Provider } from '@/types';
import {
  isChatSelectableAccount,
  pickChatAccount,
} from './account-selection-policy';
import { useChatDevice } from './use-chat-device';
import { readCachedChatAccounts, writeCachedChatAccounts } from './chat-cache';

export interface ChatAccountCatalog {
  readonly accounts: Account[];
  readonly accountsRef: MutableRefObject<Account[]>;
  readonly loadFailed: boolean;
  readonly selectedAccount: ChatAccount | null;
  readonly setSelectedAccount: Dispatch<SetStateAction<ChatAccount | null>>;
  readonly selectAccountForProvider: (provider: Provider) => void;
}

export function useChatAccountCatalog(
  preferredProvider?: Provider,
  preferredAccountRef?: string,
  allowSharedNativeSession = false,
): ChatAccountCatalog {
  const binding = useChatDevice();
  const [accounts, setAccounts] = useState<Account[]>(readInitialAccounts);
  const [loadFailed, setLoadFailed] = useState(false);
  const [selectedAccount, setSelectedAccount] = useState<ChatAccount | null>(null);
  const accountsRef = useRef<Account[]>(accounts);
  const preferredProviderRef = useRef(preferredProvider);
  const sharedNativeSessionRef = useRef(allowSharedNativeSession);
  const snapshotReceivedAtRef = useRef(0);
  const httpRequestRef = useRef(0);
  preferredProviderRef.current = preferredProvider;
  sharedNativeSessionRef.current = allowSharedNativeSession;

  const loadedFor = useRef(binding);
  const switching = loadedFor.current !== binding;
  useLayoutEffect(() => {
    if (loadedFor.current === binding) return;
    loadedFor.current = binding;
    const initial = readInitialAccounts();
    accountsRef.current = initial;
    snapshotReceivedAtRef.current = 0;
    setAccounts(initial);
    setSelectedAccount(null);
    setLoadFailed(false);
  }, [binding]);

  const applyAccounts = useCallback((incoming: Account[]) => {
    if (!binding.matches()) return;
    const usable = incoming.filter(isChatSelectableAccount);
    accountsRef.current = usable;
    setAccounts(usable);
    setSelectedAccount((current) => pickChatAccount(
      current,
      usable,
      preferredProviderRef.current,
      undefined,
      sharedNativeSessionRef.current,
    ));
  }, [binding]);
  const loadAccounts = useAccountCatalogLoader({
    matches: binding.matches,
    applyAccounts,
    httpRequestRef,
    setLoadFailed,
    snapshotReceivedAtRef,
  });
  useAccountCatalogWatch({
    matches: binding.matches,
    accountsRef,
    applyAccounts,
    httpRequestRef,
    loadAccounts,
    snapshotReceivedAtRef,
  });
  const selectAccountForProvider = useCallback((provider: Provider) => {
    setSelectedAccount((current) => pickChatAccount(
      current, accountsRef.current, provider, undefined, sharedNativeSessionRef.current,
    ));
  }, []);
  const resolvedSelectedAccount = pickChatAccount(
    selectedAccount,
    accounts,
    preferredProvider,
    preferredAccountRef,
    allowSharedNativeSession,
  );

  return {
    accounts: switching ? [] : accounts,
    accountsRef,
    loadFailed: !switching && loadFailed,
    selectedAccount: switching ? null : resolvedSelectedAccount,
    setSelectedAccount,
    selectAccountForProvider,
  };
}

interface CatalogRequestClock {
  readonly matches: () => boolean;
  readonly httpRequestRef: MutableRefObject<number>;
  readonly snapshotReceivedAtRef: MutableRefObject<number>;
}

interface CatalogLoaderDependencies extends CatalogRequestClock {
  readonly applyAccounts: (accounts: Account[]) => void;
  readonly setLoadFailed: Dispatch<SetStateAction<boolean>>;
}

interface CatalogWatchDependencies extends CatalogRequestClock {
  readonly accountsRef: MutableRefObject<Account[]>;
  readonly applyAccounts: (accounts: Account[]) => void;
  readonly loadAccounts: () => Promise<void>;
}

function useAccountCatalogLoader(dependencies: CatalogLoaderDependencies): () => Promise<void> {
  const {
    applyAccounts,
    httpRequestRef,
    setLoadFailed,
    snapshotReceivedAtRef,
  } = dependencies;
  return useCallback(async () => {
    if (!dependencies.matches()) return;
    const cached = readCachedChatAccounts();
    const requestId = ++httpRequestRef.current;
    const snapshotReceivedAt = snapshotReceivedAtRef.current;
    if (cached.length) applyAccounts(cached);
    try {
      const { accounts } = await legacyChatAccountCatalogAPI.list();
      if (isStaleRequest(dependencies, requestId, snapshotReceivedAt)) return;
      clearAccountLoadFailure();
      applyAccounts(accounts);
      writeCachedChatAccounts(accounts);
      setLoadFailed(false);
    } catch (error) {
      if (isStaleRequest(dependencies, requestId, snapshotReceivedAt)) return;
      setLoadFailed(cached.length === 0);
      if (cached.length === 0) showAccountLoadFailure(error);
    }
  }, [applyAccounts, httpRequestRef, setLoadFailed, snapshotReceivedAtRef]);
}

function useAccountCatalogWatch(dependencies: CatalogWatchDependencies): void {
  const {
    accountsRef,
    applyAccounts,
    httpRequestRef,
    loadAccounts,
    snapshotReceivedAtRef,
  } = dependencies;
  useLayoutEffect(() => {
    let closed = false;
    const current = () => !closed && dependencies.matches();
    const fallbackTimer = window.setTimeout(() => {
      if (snapshotReceivedAtRef.current > 0) return;
      void loadAccounts();
    }, 2500);
    const watcher = legacyChatAccountCatalogAPI.watch({
      onSnapshot: ({ accounts }) => {
        if (!current()) return;
        snapshotReceivedAtRef.current = Date.now();
        clearAccountLoadFailure();
        applyAccounts(accounts);
      },
      onAccount: (account) => current() && applyAccountUpdate(accountsRef, applyAccounts, account),
      onAccountRemoved: ({ accountRef }) => current() && applyAccounts(
        accountsRef.current.filter((account) => account.accountRef !== accountRef),
      ),
      onError: () => {
        if (!current() || snapshotReceivedAtRef.current > 0) return;
        void loadAccounts();
      },
    });
    return () => {
      closed = true;
      httpRequestRef.current += 1;
      window.clearTimeout(fallbackTimer);
      watcher.close();
    };
  }, [accountsRef, applyAccounts, httpRequestRef, loadAccounts, snapshotReceivedAtRef]);
}

function applyAccountUpdate(
  accountsRef: MutableRefObject<Account[]>,
  applyAccounts: (accounts: Account[]) => void,
  account: Account,
): void {
  const remaining = accountsRef.current.filter(
    (current) => current.accountRef !== account.accountRef,
  );
  applyAccounts(isChatSelectableAccount(account) ? [...remaining, account] : remaining);
}

function isStaleRequest(
  clock: CatalogRequestClock,
  requestId: number,
  snapshotReceivedAt: number,
): boolean {
  return !clock.matches() || requestId !== clock.httpRequestRef.current
    || snapshotReceivedAt !== clock.snapshotReceivedAtRef.current;
}

function readInitialAccounts(): Account[] {
  return readCachedChatAccounts().filter(isChatSelectableAccount);
}

function clearAccountLoadFailure(): void {
  clearLoadFailureMessage(message, CHAT_ACCOUNT_LIST_LOAD_MESSAGE_KEY);
}

function showAccountLoadFailure(error: unknown): void {
  const detail = String(error instanceof Error ? error.message : error || '');
  const upstreamFailed = detail.includes('server_proxy_upstream_failed')
    || detail.includes('fetch failed')
    || detail.includes('Network');
  showLoadFailureMessage(
    message,
    CHAT_ACCOUNT_LIST_LOAD_MESSAGE_KEY,
    upstreamFailed ? '远端 server 连接异常，账号未加载，请稍后点刷新重试' : '加载账号失败',
  );
}
