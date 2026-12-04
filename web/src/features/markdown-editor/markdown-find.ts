import type { editor, IDisposable, IEvent } from 'monaco-editor/editor/editor.api';

interface FindState {
  readonly isRevealed: boolean;
  readonly matchesCount: number;
  readonly matchesPosition: number;
  readonly searchString: string;
  readonly onFindReplaceStateChange: IEvent<{
    isRevealed: boolean; matchesCount: boolean; matchesPosition: boolean; searchString: boolean;
  }>;
}

interface FindController extends editor.IEditorContribution {
  getState(): FindState;
  closeFindWidget(): void;
}

export function bindMarkdownFind(instance: editor.IStandaloneCodeEditor, visibility: (open: boolean) => void) {
  const controller = instance.getContribution<FindController>('editor.contrib.findController');
  const state = controller?.getState();
  const dom = instance.getDomNode();
  const subscription: IDisposable | undefined = state?.onFindReplaceStateChange(change => {
    if (change.isRevealed) visibility(state.isRevealed);
    if (change.isRevealed || change.searchString || change.matchesCount || change.matchesPosition) {
      const count = state.matchesCount > 0 ? `${state.matchesPosition || '–'}/${state.matchesCount}` : '0';
      dom?.style.setProperty('--md-find-count', JSON.stringify(state.searchString ? count : ''));
    }
  });
  return {
    open(replace: boolean) {
      instance.focus();
      instance.trigger('markdown', replace ? 'editor.action.startFindReplaceAction' : 'actions.find', {});
    },
    close() { controller?.closeFindWidget(); },
    dispose() { subscription?.dispose(); visibility(false); },
  };
}
