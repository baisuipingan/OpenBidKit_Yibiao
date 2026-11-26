import type { JsonCompletionRequest } from '../../src/shared/types/ai';
import type { DeveloperExpansionReplacePatch, DeveloperExpansionReplaceTestPayload, DeveloperExpansionReplaceTestResult } from '../../src/shared/types/ipc';

interface ExpansionRequest extends JsonCompletionRequest {
  normalizer(value: unknown): DeveloperExpansionReplacePatch;
  validator(value: DeveloperExpansionReplacePatch): void;
  repairMessagesBuilder(context: { invalidContent: string; issues: string[] }): JsonCompletionRequest['messages'];
}

export function createDeveloperExpansionReplaceTestService(options: {
  aiService: { collectJsonResponse(request: ExpansionRequest): Promise<DeveloperExpansionReplacePatch> };
}): {
  run(payload: DeveloperExpansionReplaceTestPayload): Promise<DeveloperExpansionReplaceTestResult>;
};
