// Run on an interactive Windows desktop: node tests/desktop/d-layer.mjs [--exe PATH] [--out DIR]
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { mkdir, writeFile, mkdtemp } from 'node:fs/promises';
import net from 'node:net';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseArgs } from 'node:util';
import { setTimeout as delay } from 'node:timers/promises';
import { connect } from './cdp.mjs';

const root = fileURLToPath(new URL('../../', import.meta.url));
const { values } = parseArgs({ options: { exe: { type: 'string', default: 'build/windows-amd64-redesign/CPA Quota.exe' }, out: { type: 'string', default: 'build/d-layer' } } });
const exe = path.resolve(root, values.exe), out = path.resolve(root, values.out);
for (const dir of [process.env.APPDATA, process.env.LOCALAPPDATA].filter(Boolean)) {
  const rel = path.relative(dir, out);
  assert(rel.startsWith(`..${path.sep}`) || path.isAbsolute(rel), 'Output must be outside the real user profile directories');
}
const screenshots = path.join(out, 'screenshots');
await mkdir(screenshots, { recursive: true });
const profile = await mkdtemp(path.join(out, 'profile-'));
const temp = path.join(profile, 'temp');
await mkdir(temp);
const isolatedEnv = { ...process.env, TEMP: temp, TMP: temp };
const names = ['initial-window', 'minimum-clamp', 'compact-layout', 'keyboard', 'themes', 'deep-links', 'toast', 'chat-scroll', 'single-instance'];
const report = { started: new Date().toISOString(), exe, profile, checks: names.map(name => ({ name, status: 'not-run' })) };
const quote = s => `'${String(s).replaceAll("'", "''")}'`;
function ps(code) {
  const command = `[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false); $ProgressPreference='SilentlyContinue'; $ErrorActionPreference='Stop'; try { ${code} } catch { [Console]::Error.WriteLine($_.Exception.Message); exit 1 }`;
  try {
    return execFileSync('powershell.exe', ['-NoProfile', '-NonInteractive', '-EncodedCommand', Buffer.from(command, 'utf16le').toString('base64')], { cwd: root, env: isolatedEnv, encoding: 'utf8', windowsHide: true, stdio: ['ignore', 'pipe', 'pipe'] }).trim();
  } catch (e) { throw Error(e.stderr?.trim() || `PowerShell exited with ${e.status}`); }
}
const script = (file, args) => JSON.parse(ps(`& ${quote(path.join(root, file))} ${args}`));
const launch = args => script('scripts/desktop/launch.ps1', `-Exe ${quote(exe)} -ProfileDir ${quote(profile)} ${args}`);
let app, cdp;
const windowInfo = (args = '') => script('tests/desktop/window.ps1', `-AppPid ${app.pid} ${args}`);
const resize = (w, h) => windowInfo(`-Width ${w} -Height ${h}`);
async function freePort() {
  const server = net.createServer();
  await new Promise((resolve, reject) => server.once('error', reject).listen(0, '127.0.0.1', resolve));
  const { port } = server.address();
  await new Promise((resolve, reject) => server.close(err => err ? reject(err) : resolve()));
  return port;
}
async function record(row, fn) {
  try { await fn(row); row.status = 'pass'; }
  catch (e) { row.status = 'fail'; row.error = e.message; }
}
const check = (n, fn) => record(report.checks[n - 1], fn);
const q = selector => `document.querySelector(${JSON.stringify(selector)})`;
const tid = id => q(`[data-testid="${id}"]`);
const active = id => `!!${q(`[data-workspace="${id}"]:not([hidden])`)}`;
const wait = (expr, timeout) => cdp.waitFor(expr, timeout);
async function click(el) {
  await wait(`${el}?.getClientRects().length && !${el}.disabled`);
  await cdp.eval(`${el}.click()`);
}
async function workspace(id) {
  const label = { chat: '对话', quotas: '额度', settings: '设置', usage: '用量' }[id];
  await click(`[...document.querySelectorAll('nav button')].find(b => b.textContent.trim() === ${JSON.stringify(label)} && b.getClientRects().length)`);
  await wait(active(id));
}
async function settings(id) {
  await workspace('settings');
  await click(tid(`settings-nav-${id}`));
  await wait(`${q(`[data-settings-section="${id}"]`)}?.getClientRects().length`);
}
async function shot(row, name) {
  await cdp.eval('new Promise(done => requestAnimationFrame(() => requestAnimationFrame(() => done(true))))');
  await cdp.screenshot(path.join(screenshots, name));
  (row.screenshots ??= []).push(`screenshots/${name}`);
}
async function keyboard(row) {
  row.shortcuts = [];
  const palette = `!!${tid('command-palette')}`, help = `!!${tid('shortcuts-help')}`;
  async function key(name, keys, expected, prepare) {
    const result = { name }; row.shortcuts.push(result);
    await record(result, async () => {
      await prepare?.();
      assert(!await cdp.eval(expected), 'Expected shortcut effect already present');
      windowInfo(`-Keys ${quote(keys)}`);
      await wait(expected, 2200);
    });
    return result.status === 'pass';
  }
  await key('Ctrl+K', '17,75', palette);
  await key('Esc (palette)', '27', `!(${palette})`);
  await key('Ctrl+/', '17,191', help);
  await key('Esc (help)', '27', `!(${help})`);
  await key('Ctrl+,', '17,188', active('settings'), () => workspace('quotas'));
  await key('Ctrl+N', '17,78', active('chat'), () => workspace('settings'));
  await workspace('chat');
  const sidebar = `${tid('chat-conversation-sidebar')}?.getClientRects().length > 0`;
  await key('Ctrl+[', '17,219', `(${sidebar}) !== ${await cdp.eval(sidebar)}`);
  const model = `document.activeElement?.matches('[data-testid="chat-model-picker-search"]') || !!document.activeElement?.closest('#chat-inference-setup-card')`;
  await key('Ctrl+Shift+M', '17,16,77', model);
  row.modelFocus = await cdp.eval('document.activeElement?.getAttribute("data-testid")');
  assert(row.shortcuts.every(s => s.status === 'pass'), 'See individual SendInput results');
}
async function themes(row) {
  await settings('appearance');
  row.colors = {};
  for (const [mode, label] of Object.entries({ light: '浅色', dark: '深色', system: '跟随系统' })) {
    const button = `[...document.querySelectorAll('[aria-label="外观主题模式"] button')].find(b => b.textContent === '${label}')`;
    await click(button);
    await wait(`${button}.getAttribute('aria-pressed') === 'true'`);
    const dark = mode === 'system' ? `matchMedia('(prefers-color-scheme: dark)').matches` : String(mode === 'dark');
    await wait(`document.documentElement.classList.contains('dark') === (${dark})`);
    row.colors[mode] = await cdp.eval(`getComputedStyle(${q('#workspace-main')}.parentElement).backgroundColor`);
    await shot(row, `theme-${mode}.png`);
  }
  assert.notEqual(row.colors.light, row.colors.dark, 'Shell background unchanged');
}
async function deepLinks(row) {
  row.targets = [];
  for (const [target, destination] of Object.entries({ quotas: 'quotas', usage: 'usage', chat: 'chat', accounts: 'quotas', connection: 'settings' })) {
    const result = { target, destination }; row.targets.push(result);
    await record(result, async () => {
      await settings('advanced');
      const input = tid('desktop-deeplink-input');
      // Use the real controlled form; its submit handler invokes DesktopService.handleDeepLink.
      await cdp.eval(`Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(${input}, 'cpaquota://open?workspace=${target}'); ${input}.dispatchEvent(new Event('input',{bubbles:true}));`);
      await click(tid('desktop-deeplink-submit-btn'));
      await wait(active(destination));
      if (target === 'accounts') await wait(`${tid('quota-page')}?.dataset.quotaView === 'table'`);
      if (destination === 'settings') await wait(`${q(`[data-settings-section="${target}"]`)}?.getClientRects().length`);
    });
  }
  assert(row.targets.every(t => t.status === 'pass'), 'See individual deep-link results');
}
async function secondInstance(row) {
  const env = { ...isolatedEnv, APPDATA: path.join(profile, 'roaming'), LOCALAPPDATA: path.join(profile, 'local'), WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS: `--remote-debugging-port=${app.cdpPort} --remote-debugging-address=127.0.0.1` };
  const second = spawn(exe, [], { cwd: path.dirname(exe), env, stdio: 'ignore' });
  await new Promise((ok, bad) => second.once('spawn', ok).once('error', bad));
  const exited = new Promise(resolve => second.once('exit', resolve));
  row.secondPid = second.pid;
  try {
    // A live PID alone is not a working second window. Confirm a second rendered CDP target.
    for (let i = 0; i < 30 && second.exitCode === null; i++) {
      const list = await (await fetch(`http://127.0.0.1:${app.cdpPort}/json/list`, {signal: AbortSignal.timeout(2000)})).json();
      row.pageCount = list.filter(t => t.type === 'page' && t.url && t.url !== 'about:blank').length;
      if (row.pageCount >= 2) break;
      await delay(200);
    }
    row.secondExitCode = second.exitCode;
    if (second.exitCode !== null) {
      row.behavior = `Second process exited (${second.exitCode}); no persistent second instance`;
      assert.equal(second.exitCode, 0, 'Second process failed; not proof of a single-instance policy');
    } else {
      row.secondHwnd = Number(ps(`(Get-Process -Id ${second.pid}).MainWindowHandle.ToInt64()`));
      row.behavior = row.secondHwnd && row.pageCount >= 2 ? 'Two simultaneous windows/pages on the same isolated profile' : 'Second process alive; second app window not confirmed';
      assert(row.secondHwnd && row.pageCount >= 2, row.behavior);
    }
  } finally {
    // Use the ChildProcess handle, not a name or a shared-profile-wide kill.
    if (second.exitCode === null) { second.kill(); await exited; }
  }
}
try {
  app = launch(`-Profile isolated -KeepRunning -CdpPort ${await freePort()}`);
  report.pid = app.pid; report.port = app.cdpPort;
  assert.equal(path.resolve(app.profileDir), profile);
  report.processStartTicks = ps(`$p=Get-Process -Id ${app.pid}; if ($p.Path -ine ${quote(exe)}) { throw 'Unexpected launched image' }; $p.StartTime.ToUniversalTime().Ticks.ToString()`);
  cdp = await connect(app.cdpPort);
  await wait(`!!${q('#workspace-main')}`, 10000);
  await check(1, async row => { row.bounds = windowInfo(); const [w,h] = row.bounds.outerDip; assert(w >= 1200 && h >= 800, 'Expected at least 1200x800 DIPs'); });
  await check(2, async row => { row.requestDip = [600,400]; row.bounds = resize(600,400); const [w,h] = row.bounds.outerDip; assert(w >= 720 && h >= 520, 'Expected clamp to at least 720x520 DIPs'); });
  await check(3, async row => {
    try {
      await cdp.eval(`${tid('onboarding-later-btn')}?.click()`);
      row.bounds = resize(800,540);
      await wait(`Math.abs(innerWidth - ${row.bounds.clientPx[0] / row.bounds.scale}) <= 1`);
      await shot(row, 'compact-800x540.png');
      assert(row.bounds.outerDip.every((v,i) => Math.abs(v - [800,540][i]) <= 1));
    } finally { resize(1200,800); }
  });
  await check(5, themes);
  await check(6, deepLinks);
  await check(7, async row => {
    await settings('library');
    await click(tid('library-memory-enabled-switch'));
    const toast = tid('toast-success');
    assert(!await cdp.eval(`!!${toast}`));
    await click(tid('library-save-btn'));
    row.text = await wait(`${toast}?.innerText`);
    assert(row.text.includes('记忆与技能已保存'));
    const since = Date.now();
    await wait(`!${toast}`, 9000);
    row.observedVisibleMs = Date.now() - since;
  });
  await check(8, async row => {
    await workspace('chat');
    row.layout = await cdp.eval(`(() => {const main=document.querySelector('#workspace-main'), composer=${tid('chat-composer')}, rect=composer.getBoundingClientRect(), page=document.scrollingElement; return {overflow:getComputedStyle(main).overflow, viewport:innerHeight, composerTop:rect.top, composerBottom:rect.bottom, pageScroll:page.scrollTop, pageHeight:page.scrollHeight, pageClient:page.clientHeight};})()`);
    const g = row.layout;
    assert(g.overflow === 'hidden' && g.composerTop >= 0 && g.composerBottom > g.composerTop && g.composerBottom <= g.viewport+1 && g.pageScroll === 0 && g.pageHeight <= g.pageClient+1, 'Composer or page overflow outside viewport');
  });
  await check(9, secondInstance);
  // Check native input last: a lost foreground window or renderer crash must not mask unrelated results.
  await check(4, async row => { await cdp.eval(`${tid('onboarding-later-btn')}?.click()`); await keyboard(row); });
} catch (e) { report.error = e.message; }
finally {
  try { cdp?.close(); } finally {
    if (app) {
      try { report.cleanup = launch(`-StopPid ${app.pid}`); }
      catch (e) {
        report.cleanup = { error: e.message };
        // A browser crash can leave only the host. Never fall back on an arbitrary launcher error.
        if (e.message.includes('no descendant WebView2 process') && /^\d+$/.test(report.processStartTicks)) {
          try {
            ps(`$p=Get-Process -Id ${app.pid}; $null=$p.Handle; if ($p.Path -ine ${quote(exe)} -or $p.StartTime.ToUniversalTime().Ticks.ToString() -ne '${report.processStartTicks}') { throw 'Host identity changed; refusing cleanup' }; $p.Kill(); if (!$p.WaitForExit(5000)) { throw 'Host did not exit' }`);
            report.cleanup = { ...launch(`-StopPid ${app.pid}`), fallback: 'Verified original host path and creation time after WebView2 disappeared' };
          } catch (fallback) { report.cleanup.fallbackError = fallback.message; }
        }
      }
    }
  }
  report.finished = new Date().toISOString();
  await writeFile(path.join(out, 'report.json'), JSON.stringify(report, null, 2)+'\n');
  for (const r of report.checks) console.log(`${r.status.padEnd(7)} ${r.name}${r.error ? ': '+r.error : ''}`);
  if (report.error) console.error(report.error);
  console.log('Cleanup:', report.cleanup, '\nReport:', path.join(out, 'report.json'));
  if (report.checks.some(r => r.status !== 'pass') || report.cleanup?.remainingProcessCount !== 0 || report.error) process.exitCode = 1;
}
