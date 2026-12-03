import type { RequirementStage } from './requirement-stage-types';

export type RequirementTimelineView = 'activity' | 'raw';
export type RequirementTimelineScope = 'all' | 'steps' | 'decisions';
export type RequirementTimelineStage = 'all' | RequirementStage;

export interface RequirementTimelineFilters {
  view: RequirementTimelineView;
  scope: RequirementTimelineScope;
  stage: RequirementTimelineStage;
  runId?: string;
}

export interface RequirementEventsQuery extends RequirementTimelineFilters {
  limit?: number;
  before?: string;
  after?: string;
}

export interface RequirementEventsPage extends RequirementTimelineFilters {
  direction: 'before' | 'after';
  order: 'desc' | 'asc';
  limit: number;
  hasMore: boolean;
  nextCursor?: string;
  beforeCursor?: string;
  afterCursor?: string;
}
