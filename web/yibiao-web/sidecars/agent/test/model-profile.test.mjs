import assert from 'node:assert/strict';
import { mkdtemp, mkdir, readFile, rm } from 'node:fs/promises';
import { createServer } from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { createPiSession } from '../src/session.mjs';
import { runTask } from '../src/runner.mjs';

test('Pi handles normal and streamed tools, usage, errors, and cancellation', { timeout: 30000 }, async (t) => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'pi-model-profile-'));
  const rounds = [];
  const redirectRequests = [];
  const calls = [];
  const usage = { prompt_tokens: 19, completion_tokens: 7, total_tokens: 26, prompt_tokens_details: { cached_tokens: 4 } };
  let pendingCancellation;
  const fixture = createServer(async (req, res) => {
    const parts = [];
    for await (const chunk of req) parts.push(chunk);
    const body = JSON.parse(Buffer.concat(parts).toString('utf8'));
    if (req.url === '/fixture-tool') {
      calls.push(body);
      res.setHeader('Content-Type', 'application/json');
      res.end(JSON.stringify({ ok: true, data: { text: 'fixture-tool-result' } }));
      return;
    }
    rounds.push({ path: req.url, auth: req.headers.authorization, body });
    if (req.url === '/unexpected') {
      redirectRequests.push(body);
      res.end();
      return;
    }
    if (req.url.startsWith('/redirect/')) {
      res.writeHead(307, { Location: '/unexpected' });
      res.end();
      return;
    }
    if (req.url.startsWith('/failure/')) {
      res.writeHead(400, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ error: { message: 'fixture rejected the request' } }));
      return;
    }
    if (req.url.startsWith('/malformed/')) {
      res.setHeader('Content-Type', 'application/json');
      res.end(JSON.stringify({ choices: [{ index: 0, message: { role: 'assistant' } }] }));
      return;
    }
    if (req.url.startsWith('/cancel/')) {
      res.setHeader('Content-Type', body.stream ? 'text/event-stream' : 'application/json');
      res.flushHeaders();
      res.once('close', pendingCancellation.closed);
      pendingCancellation.started();
      return;
    }
    const tool = body.tools?.find(({ function: declaration }) =>
      declaration.name === 'fixture_tool' || declaration.name === 'diagnostic_echo');
    const callTool = tool && !body.messages.some((message) => message.role === 'tool');
    const reply = { id: 'chatcmpl-fixture', created: 1, model: 'fixture' };
    if (!body.stream) {
      const message = { role: 'assistant', content: callTool ? null : 'fixture reply' };
      if (callTool) {
        message.tool_calls = [{
          id: 'call_fixture', type: 'function',
          function: { name: tool.function.name, arguments: JSON.stringify({ value: 'expected' }) },
        }];
      }
      res.setHeader('Content-Type', 'application/json');
      res.end(JSON.stringify({ ...reply, choices: [{ index: 0, message, finish_reason: callTool ? 'tool_calls' : 'stop' }], usage }));
      return;
    }
    res.setHeader('Content-Type', 'text/event-stream');
    const adjacent = req.url.startsWith('/adjacent/');
    const spacing = adjacent ? '\r\n' : '\n\n';
    const send = (delta, finishReason = null) => {
      const event = JSON.stringify({
        ...reply,
        object: 'chat.completion.chunk',
        choices: [{ index: 0, delta, finish_reason: finishReason }],
      });
      if (req.url.startsWith('/multiline/')) {
        res.write('data: {\ndata: ' + event.slice(1) + '\n\n');
      } else {
        res.write('data: ' + event + spacing);
      }
    };
    if (req.url.startsWith('/bad-stream/')) {
      res.end('data: {broken}\n\n');
      return;
    }
    if (callTool) {
      const name = tool.function.name;
      const args = JSON.stringify({ value: name === 'diagnostic_echo' ? diagnosticValue : 'expected' });
      send({ role: 'assistant', tool_calls: [{ index: 0, id: 'call_fixture', type: 'function', function: { name, arguments: args.slice(0, 7) } }] });
      send({ tool_calls: [{ index: 0, function: { arguments: args.slice(7) } }] });
      send({}, 'tool_calls');
    } else {
      send({ role: 'assistant', content: 'fixture reply' }, 'stop');
    }
    res.write('data: ' + JSON.stringify({ ...reply, choices: [], usage }) + spacing);
    res.end('data: [DONE]\n\n');
  });
  await new Promise((resolve) => fixture.listen(0, '127.0.0.1', resolve));
  t.after(async () => {
    fixture.closeAllConnections();
    await new Promise((resolve) => fixture.close(resolve));
    await rm(root, { recursive: true, force: true });
  });
  const endpoint = 'http://127.0.0.1:' + fixture.address().port;
  const provider = { baseUrl: endpoint + '/v1', model: 'fixture', apiKey: 'fixture-provider-key' };
  const diagnosticValue = 'YB-PI-00000000000000000000000000000000';
  const tool = {
    name: 'fixture_tool',
    description: 'Returns a fixture value.',
    callbackUrl: endpoint + '/fixture-tool',
    parameters: { type: 'object', properties: { value: { type: 'string' } }, required: ['value'] },
  };
  const create = async (name, modelConfig, options = {}) => {
    const workspaceDir = path.join(root, name);
    const agentDir = path.join(workspaceDir, '.pi');
    await mkdir(agentDir, { recursive: true });
    return createPiSession({ workspaceDir, agentDir, provider, modelConfig, ...options });
  };
  const run = async (created) => {
    try {
      const events = [];
      const unsubscribe = created.session.subscribe((event) => events.push(event));
      try {
        await created.session.prompt('Run the fixture tool if available.');
      } finally {
        unsubscribe();
      }
      assert.ok(events.some((event) => event.type === 'message_end' &&
        event.message?.role === 'assistant' &&
        event.message.content.some((content) => content.text === 'fixture reply')));
      return events;
    } finally {
      created.session.dispose();
    }
  };

  const advanced = { contextLengthLimit: 100000, outputTokenLimit: 3210, temperature: 0, reasoningEffort: 'xhigh' };
  for (const requestMode of ['stream', 'normal']) {
    rounds.length = 0;
    calls.length = 0;
    const configured = await create(requestMode, { ...advanced, requestMode }, {
      customTools: [tool], activeTools: ['fixture_tool'],
    });
    configured.setIdentity('fixture-session', 'fixture-task');
    assert.equal(configured.snapshot.model.maxTokens, 3210);
    const events = await run(configured);
    assert.ok(events.some((event) => event.type === 'tool_execution_end' && event.toolName === 'fixture_tool' && event.isError === false));
    assert.deepEqual(calls, [{ args: { value: 'expected' }, sessionId: 'fixture-session', taskId: 'fixture-task' }]);
    assert.equal(rounds.length, 2);
    for (const { path: requestPath, auth, body } of rounds) {
      assert.equal(requestPath, '/v1/chat/completions');
      assert.equal(auth, 'Bearer fixture-provider-key');
      assert.equal(body.stream, requestMode === 'stream');
      assert.equal(body.max_completion_tokens, 3210);
      assert.equal(body.temperature, 0);
      assert.equal(body.reasoning_effort, 'xhigh');
      assert.equal(body.max_tokens, undefined);
      assert.equal(body.stream_options, undefined);
    }
    assert.ok(rounds[1].body.messages.some((message) =>
      message.role === 'tool' && message.tool_call_id === 'call_fixture' &&
      JSON.stringify(message.content).includes('fixture-tool-result')));
    const replies = events.filter((event) => event.type === 'message_end' && event.message?.role === 'assistant');
    assert.equal(replies.length, 2);
    for (const { message } of replies) {
      assert.equal(message.usage.input, 15);
      assert.equal(message.usage.output, 7);
      assert.equal(message.usage.cacheRead, 4);
      assert.equal(message.usage.totalTokens, 26);
    }

    const failure = await create(requestMode + '-failure', { requestMode }, {
      provider: { ...provider, baseUrl: endpoint + '/failure/v1' },
    });
    try {
      failure.session.settingsManager.setRetryEnabled(false);
      await failure.session.prompt('Return a provider error.');
      const last = failure.session.agent.state.messages.at(-1);
      assert.equal(last.stopReason, 'error');
      assert.match(last.errorMessage, /fixture rejected the request/);
    } finally {
      failure.session.dispose();
    }

    const cancel = await create(requestMode + '-cancel', { requestMode }, {
      provider: { ...provider, baseUrl: endpoint + '/cancel/v1' },
    });
    try {
      const { promise: started, resolve: resolveStarted } = Promise.withResolvers();
      const { promise: closed, resolve: resolveClosed } = Promise.withResolvers();
      pendingCancellation = { started: resolveStarted, closed: resolveClosed };
      const running = cancel.session.prompt('Wait until cancelled.');
      await started;
      await cancel.session.abort();
      await running;
      await closed;
      assert.equal(cancel.session.agent.state.messages.at(-1).stopReason, 'aborted');
    } finally {
      cancel.session.dispose();
    }
  }

  for (const kind of ['adjacent', 'multiline']) {
    calls.length = 0;
    const configured = await create(kind, { ...advanced, requestMode: 'stream' }, {
      provider: { ...provider, baseUrl: endpoint + '/' + kind + '/v1' },
      customTools: [tool],
      activeTools: ['fixture_tool'],
    });
    const events = await run(configured);
    assert.equal(calls.length, 1);
    const assistant = events.filter((event) => event.type === 'message_end' && event.message?.role === 'assistant');
    assert.equal(assistant[0].message.stopReason, 'toolUse');
    assert.equal(assistant[1].message.usage.totalTokens, 26);
  }

  const broken = await create('bad-stream', { requestMode: 'stream' }, {
    provider: { ...provider, baseUrl: endpoint + '/bad-stream/v1' },
  });
  try {
    broken.session.settingsManager.setRetryEnabled(false);
    await assert.rejects(runTask({
      session: broken,
      stages: [{ id: 'planning', prompt: 'Plan the document.', maxRetries: 0 }],
    }), /JSON|Unexpected|position/);
  } finally {
    broken.session.dispose();
  }

  for (const [name, message] of [
    ['malformed', /缺少有效的助手消息或结束原因/],
    ['redirect', /模型服务意外重定向/],
  ]) {
    const failure = await create('normal-' + name, { requestMode: 'normal' }, {
      provider: { ...provider, baseUrl: endpoint + '/' + name + '/v1' },
    });
    try {
      failure.session.settingsManager.setRetryEnabled(false);
      await failure.session.prompt('Return an invalid response.');
      const last = failure.session.agent.state.messages.at(-1);
      assert.equal(last.stopReason, 'error');
      assert.match(last.errorMessage, message);
    } finally {
      failure.session.dispose();
    }
  }
  assert.deepEqual(redirectRequests, []);

  rounds.length = 0;
  // The SDK detects Together's compatibility mode from this URL fragment.
  const legacyGateway = { ...provider, baseUrl: endpoint + '/api.together.ai/v1' };
  await run(await create('legacy gateway', {
    contextLengthLimit: 100000, outputTokenLimit: 1024,
  }, { provider: legacyGateway }));
  assert.equal(rounds.length, 1);
  assert.equal(rounds[0].body.max_tokens, 1024);
  assert.equal(rounds[0].body.max_completion_tokens, undefined);

  rounds.length = 0;
  await run(await create('legacy', { contextLengthLimit: 100000, reasoningEffort: 'unknown' }));
  assert.equal(rounds.length, 1);
  assert.equal(rounds[0].body.max_tokens, 32768);
  assert.equal(rounds[0].body.max_completion_tokens, undefined);
  assert.equal(rounds[0].body.temperature, undefined);
  assert.equal(rounds[0].body.reasoning_effort, undefined);

  rounds.length = 0;
  await run(await create('diagnostic', advanced, { diagnosticValue }));
  assert.equal(await readFile(path.join(root, 'diagnostic', 'self-check-output.txt'), 'utf8'), diagnosticValue + '\n');
  assert.equal(rounds.length, 2);
  for (const { body } of rounds) {
    assert.equal(body.max_tokens, 128);
    assert.equal(body.max_completion_tokens, undefined);
    assert.equal(body.temperature, undefined);
    assert.equal(body.reasoning_effort, undefined);
  }
});
