import { request as requestHttp } from 'node:http';
import { request as requestHttps } from 'node:https';

// Long post-processing stages can outlast fetch's response-header timeout.
export function requestStageValidation(url, payload, { signal, internalToken }) {
  const endpoint = new URL(url);
  const request = endpoint.protocol === 'https:' ? requestHttps : requestHttp;
  const body = JSON.stringify(payload);
  return new Promise((resolve, reject) => {
    const headers = {
      'Content-Type': 'application/json',
      'Content-Length': Buffer.byteLength(body),
    };
    if (internalToken) headers.Authorization = 'Bearer ' + internalToken;
    const req = request(endpoint, { method: 'POST', headers, signal }, (response) => {
      if (response.statusCode < 200 || response.statusCode >= 300) {
        response.resume();
        reject(new Error(`校验回调失败: HTTP ${response.statusCode}`));
        return;
      }
      const chunks = [];
      response.on('data', (chunk) => chunks.push(chunk));
      response.on('error', reject);
      response.on('end', () => {
        try {
          const envelope = JSON.parse(Buffer.concat(chunks).toString('utf8'));
          if (!envelope.ok) throw new Error(envelope.error?.message || '校验回调返回失败');
          resolve(envelope.data);
        } catch (error) {
          reject(error);
        }
      });
    });
    req.on('error', reject);
    req.end(body);
  });
}
