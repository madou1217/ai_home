interface NativeCore {
  invoke<T>(command: string, args?: Record<string, unknown>): Promise<T>;
}
const core = typeof window === 'undefined' ? undefined : (window as Window & { __TAURI__?: { core: NativeCore } }).__TAURI__?.core;

export const desktopRequirements = core && {
  scope: () => core.invoke<string>('task_requirement_scope'),
  create: <T>(server: string, taskId: string, title: string, description: string, source: string) =>
    core.invoke<T>('task_requirement_create', { server, taskId, title, description, source }),
  list: <T>(server: string, ids: string[]) => core.invoke<T[]>('task_requirement_list', { server, ids }),
  open: (server: string, id: string) => core.invoke<void>('task_requirement_open', { server, id }),
};
