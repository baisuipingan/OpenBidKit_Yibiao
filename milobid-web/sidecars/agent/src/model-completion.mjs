import { randomUUID } from 'node:crypto';
import { createServer } from 'node:http';
import { createInterface } from 'node:readline';
import { Readable } from 'node:stream';
import { pipeline } from 'node:stream/promises';

const BODY_LIMIT = 64 * 1024 * 1024;
const requests = new Map();
let serverPromise;

async function readJSON(body) {
  const chunks = [];
  let size = 0;
  for await (const chunk of body) {
    size += chunk.length;
    if (size > BODY_LIMIT) throw new Error('模型请求或响应超过 64 MB');
    chunks.push(chunk);
  }
  try {
    return JSON.parse(Buffer.concat(chunks).toString('utf8'));
  } catch {
    throw new Error('模型请求或响应不是有效 JSON');
  }
}

function completionSSE(reply) {
  const choices = Array.isArray(reply?.choices) ? reply.choices : [];
  const choice = choices.find((item) => item?.index === 0) ?? choices[0];
  const message = choice?.message;
  const finish = choice?.finish_reason;
  if (typeof finish !== 'string' || !finish || (!message || (message.role != null && message.role !== 'assistant')) ||
      (message.content != null && typeof message.content !== 'string') || message.function_call != null) {
    throw new Error('模型普通响应缺少有效的助手消息或结束原因');
  }
  const toolCalls = message.tool_calls ?? [];
  if (!Array.isArray(toolCalls) || ['tool_calls', 'function_call'].includes(finish) !== (toolCalls.length > 0)) {
    throw new Error('模型普通响应的工具调用与结束原因不一致');
  }
  const seen = new Set();
  const indexedTools = toolCalls.map((tool, index) => {
    const { id, type, function: fn } = tool ?? {};
    if (typeof id !== 'string' || !id || seen.has(id) || type !== 'function' ||
        typeof fn?.name !== 'string' || !fn.name || typeof fn.arguments !== 'string') {
      throw new Error('模型普通响应包含无效工具调用');
    }
    let args;
    try {
      args = JSON.parse(fn.arguments);
    } catch {
      throw new Error('模型普通响应包含无效工具参数');
    }
    if (!args || typeof args !== 'object' || Array.isArray(args)) throw new Error('工具参数必须为 JSON 对象');
    seen.add(id);
    return { index, id, type, function: fn };
  });
  const delta = { ...message, role: 'assistant' };
  if (indexedTools.length) delta.tool_calls = indexedTools;
  else delete delta.tool_calls;
  const base = {
    id: reply.id,
    model: reply.model,
    object: 'chat.completion.chunk',
    created: reply.created,
  };
  const chunks = [
    { ...base, choices: [{ index: 0, delta, finish_reason: null }] },
    { ...base, choices: [{ index: 0, delta: {}, finish_reason: finish }] },
  ];
  const usage = reply.usage ?? choice.usage;
  if (usage && typeof usage === 'object' && !Array.isArray(usage)) {
    chunks.push({ ...base, choices: [], usage });
  }
  return chunks.map((chunk) => 'data: ' + JSON.stringify(chunk) + '\n\n').join('') + 'data: [DONE]\n\n';
}

function respondError(res, status, message) {
  if (res.destroyed || res.headersSent) return;
  res.writeHead(status, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify({ error: { message } }));
}

function validEventData(data) {
  if (data.trim() === '[DONE]') return true;
  try {
    JSON.parse(data);
    return true;
  } catch {
    return false;
  }
}

async function* frameCompletionStream(body) {
  const reader = createInterface({ input: Readable.fromWeb(body), crlfDelay: Infinity });
  let lines = [];
  let singleData;
  let dataLines = 0;
  let size = 0;
  try {
    for await (const line of reader) {
      if (line === '') {
        if (lines.length) yield lines.join('\n') + '\n\n';
        lines = [];
        singleData = undefined;
        dataLines = 0;
        size = 0;
        continue;
      }
      if (line.startsWith('data:')) {
        const data = line.slice(5);
        // A pair of complete records needs a separator. Keep multiline JSON intact.
        if (singleData !== undefined && validEventData(singleData) && validEventData(data)) {
          yield lines.join('\n') + '\n\n';
          lines = [];
          dataLines = 0;
          size = 0;
        }
        singleData = dataLines === 0 ? data : undefined;
        dataLines += 1;
      }
      size += Buffer.byteLength(line) + 1;
      if (size > BODY_LIMIT) throw new Error('模型流式事件超过 64 MB');
      lines.push(line);
    }
    if (lines.length) yield lines.join('\n') + '\n\n';
  } finally {
    reader.close();
  }
}

async function handleCompletion(req, res) {
  const token = /^Bearer ([a-z0-9-]+)$/.exec(req.headers.authorization ?? '')?.[1];
  const request = requests.get(token);
  if (!request || req.method !== 'POST' || req.url !== request.path + '/chat/completions') {
    respondError(res, 404, '模型会话不存在');
    req.resume();
    return;
  }
  requests.delete(token);
  const disconnected = new AbortController();
  res.once('close', () => disconnected.abort());
  const signal = AbortSignal.any([disconnected.signal, ...(request.signal ? [request.signal] : [])]);
  try {
    const payload = await readJSON(req);
    if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
      respondError(res, 400, '模型请求必须为 JSON 对象');
      return;
    }
    if (request.normal) {
      payload.stream = false;
      delete payload.stream_options;
    }
    let response;
    try {
      response = await fetch(request.endpoint, {
        method: 'POST',
        redirect: 'manual',
        headers: { Authorization: 'Bearer ' + request.apiKey, 'Content-Type': 'application/json', Accept: payload.stream ? 'text/event-stream' : 'application/json' },
        body: JSON.stringify(payload),
        signal,
      });
    } catch {
      if (signal.aborted) return;
      respondError(res, 502, '无法连接文本模型服务');
      return;
    }
    if (response.status >= 300 && response.status < 400) {
      await response.body?.cancel();
      respondError(res, 502, '模型服务意外重定向');
      return;
    }
    if (response.ok && response.headers.get('content-type')?.toLowerCase().includes('text/event-stream') && response.body && payload.stream) {
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      res.flushHeaders();
      await pipeline(frameCompletionStream(response.body), res, { signal });
      return;
    }
    let reply;
    try {
      reply = await readJSON(response.body);
    } catch (error) {
      if (response.ok) throw error;
    }
    if (!response.ok || reply?.error) {
      const message = reply?.error?.message;
      const safeMessage = typeof message === 'string'
        ? message.replaceAll(request.apiKey, '[REDACTED]').slice(0, 500)
        : '模型服务返回 HTTP ' + response.status;
      respondError(res, response.ok ? 502 : response.status, safeMessage);
      return;
    }
    const events = completionSSE(reply);
    if (!signal.aborted) {
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      res.end(events);
    }
  } catch (error) {
    if (!signal.aborted) respondError(res, 502, error.message);
  }
}

function loopbackPort() {
  if (!serverPromise) {
    serverPromise = new Promise((resolve, reject) => {
      const server = createServer(handleCompletion);
      server.once('error', reject);
      server.listen(0, '127.0.0.1', () => {
        server.unref();
        resolve(server.address().port);
      });
    }).catch((error) => {
      serverPromise = undefined;
      throw error;
    });
  }
  return serverPromise;
}

// Pi still builds the provider payload and consumes its completed event stream.
export async function createModelCompletionTransport(baseURL, { normal = false } = {}) {
  const endpoint = new URL(baseURL);
  if (!['http:', 'https:'].includes(endpoint.protocol) || endpoint.username || endpoint.password ||
      endpoint.search || endpoint.hash) {
    throw new Error('需要有效的模型服务地址');
  }
  endpoint.pathname = endpoint.pathname.replace(/\/+$/, '');
  if (!endpoint.pathname.endsWith('/chat/completions')) endpoint.pathname += '/chat/completions';
  const port = await loopbackPort();
  // Preserve the host used by pi-ai to infer provider compatibility.
  const path = '/model/' + endpoint.host + endpoint.pathname.slice(0, -'/chat/completions'.length);
  return (streamSimple, model, context, options) => {
    if (!options.apiKey) throw new Error('缺少文本模型 API Key');
    const token = randomUUID();
    requests.set(token, { path, endpoint, normal, apiKey: options.apiKey, signal: options.signal });
    try {
      const stream = streamSimple({ ...model, baseUrl: 'http://127.0.0.1:' + port + path }, context, {
        ...options,
        apiKey: token,
        maxRetries: 0,
      });
      void stream.result().then(() => requests.delete(token), () => requests.delete(token));
      return stream;
    } catch (error) {
      requests.delete(token);
      throw error;
    }
  };
}
