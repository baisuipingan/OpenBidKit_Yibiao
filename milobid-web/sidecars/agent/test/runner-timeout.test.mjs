import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';

import { runTask } from '../src/runner.mjs';

test('runTask aborts streaming Pi session on idle timeout before retrying', async () => {
  const workspaceDir = await fs.mkdtemp(path.join(os.tmpdir(), 'milobid-runner-timeout-'));
  try {
    let isStreaming = false;
    let promptCalls = 0;
    let abortCalls = 0;
    let resolveHangingPrompt = null;
    const subscribers = new Set();
    const events = [];

    const mockSession = {
      setActiveTools() {},
      session: {
        messages: [],
        subscribe(fn) {
          subscribers.add(fn);
          return () => subscribers.delete(fn);
        },
        async prompt() {
          promptCalls += 1;
          if (isStreaming) {
            throw new Error('Agent is already processing.');
          }
          isStreaming = true;
          if (promptCalls === 1) {
            // Simulate a silent hang on attempt 1 that only stops when abort() is called.
            await new Promise((resolve) => {
              resolveHangingPrompt = resolve;
            });
            return;
          }
          // Attempt 2 succeeds cleanly and writes the expected stage artifact.
          for (const fn of subscribers) {
            fn({ type: 'turn_start' });
          }
          await fs.writeFile(path.join(workspaceDir, 'score-analysis.md'), '# ok\n', 'utf8');
          mockSession.session.messages = [{ role: 'assistant', content: [{ type: 'text', text: 'done' }] }];
          isStreaming = false;
        },
        async abort() {
          abortCalls += 1;
          isStreaming = false;
          resolveHangingPrompt?.();
          resolveHangingPrompt = null;
        },
        abortCompaction() {},
        async dispose() {},
      },
    };

    const result = await runTask({
      session: mockSession,
      taskId: 'task-timeout-retry',
      workspaceDir,
      idleTimeoutMs: 120,
      timeoutMs: 5000,
      stages: [
        {
          id: 'score-analysis',
          outputFile: 'score-analysis.md',
          maxRetries: 2,
          prompt: 'analyze scores',
        },
      ],
      onEvent: (ev) => events.push(ev),
    });

    assert.equal(result.success, true);
    assert.equal(promptCalls, 2);
    assert.equal(abortCalls, 1);
    assert.ok(events.some((ev) => ev.type === 'idle_timeout'));
    assert.ok(events.some((ev) => ev.type === 'execution_retry'));
  } finally {
    await fs.rm(workspaceDir, { recursive: true, force: true });
  }
});
