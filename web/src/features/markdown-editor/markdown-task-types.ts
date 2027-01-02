import type { RequirementStatus } from '../requirements/requirements-api';

export interface TaskRequirement {
  id: string;
  server: string;
  title: string;
  status: RequirementStatus;
  updatedAt: number;
  done: boolean;
  /** Start of the fetch (or arrival of a push) when server millisecond stamps tie. */
  observedAt?: number;
}

export interface MarkdownTask {
  id: string;
  workspace: string;
  groupId?: string;
  title: string;
  done: boolean;
  /** Indexed union of explicit attachments and links in saved Markdown. */
  documentKeys: string[];
  explicitDocumentKeys?: string[];
  inlineDocumentKeys?: string[];
  createdAt: number;
  updatedAt: number;
  /** Original row order when a Markdown checklist was imported in one operation. */
  batchPosition: number;
  /** Written before sending a create request so a retry targets the same board. */
  requirementServer?: string;
  requirement?: TaskRequirement;
}

export interface MarkdownTaskGroup {
  id: string;
  workspace: string;
  name: string;
  createdAt: number;
  updatedAt: number;
}
