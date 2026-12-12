import type { ResolvedConsistencyIssueRecord } from '../technical-plan/types';

export function isClosed(record?: ResolvedConsistencyIssueRecord) {
  return !!record && (record.verification === 'manual' || record.verification === 'verified' || (!record.taskId && !record.verification));
}
export interface SpecialSummary {
  assetId?: string; blind: string; rejection: string; busy: boolean; synced: boolean;
  blindDone: boolean; rejectionDone: boolean; count: number;
}
