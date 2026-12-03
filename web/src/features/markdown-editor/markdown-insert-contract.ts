export type MarkdownClipKind = 'text' | 'link' | 'image' | 'file';

export interface MarkdownClipCursor {
  id: string;
  pinned: boolean;
  lastSeenAtMs: number;
}

export interface MarkdownClip extends MarkdownClipCursor {
  kind: MarkdownClipKind;
  preview: string;
  mime?: string;
  files?: string[];
  materialized?: boolean;
  sourceApp?: string;
  sourceDevice?: string;
  thumbnailDataUrl?: string;
}

export interface MarkdownClipQuery {
  q?: string;
  kind?: MarkdownClipKind;
  limit: number;
  after?: MarkdownClipCursor;
  before?: number;
}

export interface MarkdownTranslationModel {
  id: string;
  provider: string;
}

export interface TranslationOptions {
  target: string;
  languages: { value: string; label: string }[];
  models?: MarkdownTranslationModel[];
}

export interface MarkdownToolServices {
  listClips(query: MarkdownClipQuery, signal: AbortSignal): Promise<MarkdownClip[]>;
  readClip(item: MarkdownClip, signal: AbortSignal): Promise<string>;
  translationOptions(signal: AbortSignal): Promise<TranslationOptions>;
  translate(text: string, target: string, signal: AbortSignal, onProgress: (text: string) => void, model?: MarkdownTranslationModel): Promise<string>;
  openClipboard(): void | Promise<void>;
  subscribeScope?(onChange: () => void): () => void;
}
