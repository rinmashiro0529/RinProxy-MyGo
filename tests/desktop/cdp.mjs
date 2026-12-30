import http from 'node:http';
import { writeFile } from 'node:fs/promises';
import { setTimeout as delay } from 'node:timers/promises';

function pages(port) {
  return new Promise((resolve, reject) => {
    const req = http.get({ host: '127.0.0.1', port, path: '/json/list', timeout: 3000 }, res => {
      let text = '';
      res.setEncoding('utf8').on('data', chunk => text += chunk).on('error', reject).on('end', () => {
        try {
          if (res.statusCode !== 200) throw Error(`CDP discovery: HTTP ${res.statusCode}`);
          resolve(JSON.parse(text).filter(t => t.type === 'page'));
        } catch (error) { reject(error); }
      });
    });
    req.on('timeout', () => req.destroy(Error('CDP discovery timeout'))).on('error', reject);
  });
}

// Connect only to a single page on the isolated launcher's loopback port.
export async function connect(port) {
  let targets;
  const deadline = Date.now() + 10000;
  do {
    targets = await pages(port);
    if (targets.length) break;
    await delay(100);
  } while (Date.now() < deadline);
  if (targets.length !== 1) throw Error(`Expected one page; found ${targets.length}`);
  const url = new URL(targets[0].webSocketDebuggerUrl);
  if (url.protocol !== 'ws:' || !['localhost', '127.0.0.1'].includes(url.hostname) || +url.port !== port) throw Error('Unexpected CDP endpoint');
  url.hostname = '127.0.0.1';
  const ws = new WebSocket(url);
  let sequence = 0;
  const pending = new Map();
  ws.onmessage = ({ data }) => {
    const { id, result, error } = JSON.parse(data);
    pending.get(id)?.(error ? Error(error.message) : null, result);
  };
  ws.onclose = () => { for (const settle of pending.values()) settle(Error('CDP disconnected')); };
  await new Promise((resolve, reject) => {
    const timer = setTimeout(() => { ws.close(); reject(Error('WebSocket connect timeout')); }, 5000);
    ws.onopen = () => { clearTimeout(timer); resolve(); };
    ws.onerror = () => { clearTimeout(timer); reject(Error('WebSocket connection failed')); };
  });
  function send(method, params = {}) {
    if (ws.readyState !== WebSocket.OPEN) return Promise.reject(Error(`CDP disconnected before ${method}`));
    return new Promise((resolve, reject) => {
      const id = ++sequence;
      const timer = setTimeout(() => settle(Error(`${method} timed out`)), 10000);
      function settle(error, value) {
        clearTimeout(timer);
        pending.delete(id);
        if (error) reject(error); else resolve(value);
      }
      pending.set(id, settle);
      try { ws.send(JSON.stringify({ id, method, params })); } catch (error) { settle(error); }
    });
  }
  async function evaluate(expression) {
    const { result, exceptionDetails } = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (exceptionDetails) throw Error(result.description ?? exceptionDetails.text);
    return result.value;
  }
  return {
    eval: evaluate,
    async waitFor(expr, timeoutMs = 4000) {
      const until = Date.now() + timeoutMs;
      do {
        const value = await evaluate(expr);
        if (value) return value;
        await delay(75);
      } while (Date.now() < until);
      throw Error(`Timeout waiting for ${expr}`);
    },
    async screenshot(filePath) {
      const { data } = await send('Page.captureScreenshot', { format: 'png' });
      await writeFile(filePath, Buffer.from(data, 'base64'));
    },
    close() { ws.close(); },
  };
}
