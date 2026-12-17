/** Signed ui@1 contribution: ui/<contributionId>/main.js and optional main.css. */
export interface PluginViewAction {
  name: string;
  label: string;
  mode: 'read' | 'write' | 'confirm';
}
export interface PluginViewDescriptor {
  schemaVersion: 1;
  title: string;
  actions: PluginViewAction[];
  /** Optional read action invoked with {} before disabling or removing an instance. */
  retireAction?: string;
}
export type PluginViewInvocation = { schemaVersion: 1; kind: 'describe' } | {
  schemaVersion: 1;
  kind: 'call';
  action: string;
  requestId: string;
  phase: 'preview' | 'execute';
  params: Record<string, unknown>;
  revision?: string;
};
export interface PluginRetirementInfo { summary: string; }
export interface PluginViewPreview { summary: string; revision: string; }
/** Injected into the isolated view as window.aih. No management access. */
export interface PluginViewBridge {
  call<T = unknown>(action: string, params?: Record<string, unknown>): Promise<T>;
}
