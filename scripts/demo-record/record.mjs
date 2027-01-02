#!/usr/bin/env node
// Records the CodeATC demo for the website (docs/specs/demo.md, "Recorder"): it starts `atc-tower demo` (or uses one
// that runs), drives the web UI through the storyboard below, and writes screenshots, clips, posters and index.json.
//
//   node record.mjs [--out DIR] [--bin PATH] [--demo-dir DIR] [--listen ADDR] [--browser PATH] [--only a,b] [--no-clips]
//                   [--schemes light,dark]
//
// The media go outside the repository; nothing here writes into it.

import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright-core';

const here = path.dirname(fileURLToPath(import.meta.url));
const repo = path.resolve(here, '..', '..');

// --- options ---

function parseArgs(argv) {
  const opts = {
    out: path.join(os.homedir(), 'development', 'codeatc-workspace', 'codeatc-website', 'public', 'media', 'demo'),
    bin: path.join(repo, 'bin', 'atc-tower'),
    demoDir: path.join(os.tmpdir(), 'atc-demo-record'),
    listen: '127.0.0.1:18741',
    browser: '',
    only: null,
    clips: true,
    shots: true,
    schemes: ['light', 'dark'],
  };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    const next = () => argv[++i];
    if (a === '--out') opts.out = path.resolve(next());
    else if (a === '--bin') opts.bin = path.resolve(next());
    else if (a === '--demo-dir') opts.demoDir = path.resolve(next());
    else if (a === '--listen') opts.listen = next();
    else if (a === '--browser') opts.browser = next();
    else if (a === '--only') opts.only = new Set(next().split(','));
    else if (a === '--no-clips') opts.clips = false;
    else if (a === '--no-shots') opts.shots = false;
    else if (a === '--schemes') opts.schemes = next().split(',').filter((x) => x === 'light' || x === 'dark');
    else { console.error(`unknown option ${a}`); process.exit(2); }
  }
  if (opts.out.startsWith(repo + path.sep)) {
    console.error('demo-record: the media go outside the repository; give another --out');
    process.exit(2);
  }
  return opts;
}

// findBrowser is the Chromium headless shell Playwright keeps in ~/.cache/ms-playwright, newest first.
function findBrowser(given) {
  if (given) return given;
  const cache = path.join(os.homedir(), '.cache', 'ms-playwright');
  const dirs = fs.existsSync(cache) ? fs.readdirSync(cache).filter((d) => d.startsWith('chromium_headless_shell-')).sort().reverse() : [];
  for (const d of dirs) {
    for (const exe of ['chrome-headless-shell-linux64/chrome-headless-shell', 'chrome-headless-shell-mac-arm64/chrome-headless-shell', 'chrome-headless-shell-mac-x64/chrome-headless-shell']) {
      const p = path.join(cache, d, exe);
      if (fs.existsSync(p)) return p;
    }
  }
  throw new Error('no Chromium headless shell in ~/.cache/ms-playwright: install one or give --browser');
}

function hasFfmpeg() {
  return spawnSync('ffmpeg', ['-hide_banner', '-version'], { stdio: 'ignore' }).status === 0 &&
    spawnSync('ffprobe', ['-hide_banner', '-version'], { stdio: 'ignore' }).status === 0;
}

// duration is a media file's length in seconds, to a tenth, as ffprobe reads it from the file.
function duration(file) {
  const r = spawnSync('ffprobe', ['-v', 'error', '-show_entries', 'format=duration', '-of', 'default=noprint_wrappers=1:nokey=1', file], { encoding: 'utf8' });
  const seconds = Number.parseFloat(r.stdout);
  if (r.status !== 0 || !Number.isFinite(seconds)) throw new Error('ffprobe could not read the length of ' + file);
  return Math.round(seconds * 10) / 10;
}

// variant is the file and ID suffix of a scheme: none for light, the scheme's first media, and -dark for dark.
const variant = (scheme) => (scheme === 'dark' ? '-dark' : '');

const sleep = (millis) => new Promise((r) => setTimeout(r, millis));

// --- the demo ---

async function startDemo(opts) {
  const infoFile = path.join(opts.demoDir, 'demo.json');
  if (fs.existsSync(infoFile)) {
    const info = JSON.parse(fs.readFileSync(infoFile, 'utf8'));
    if (await reachable(info)) {
      console.log(`using the demo running at ${info.url}`);
      return { info, stop: async () => {} };
    }
  }
  if (!fs.existsSync(opts.bin)) throw new Error(`no ${opts.bin}: run make build first, or give --bin`);
  console.log('starting the demo...');
  const child = spawn(opts.bin, ['demo', '--dir', opts.demoDir, '--listen', opts.listen], { stdio: ['ignore', 'ignore', 'inherit'] });
  const deadline = Date.now() + 180_000;
  while (Date.now() < deadline) {
    if (child.exitCode !== null) throw new Error(`the demo exited with ${child.exitCode}`);
    if (fs.existsSync(infoFile)) {
      const info = JSON.parse(fs.readFileSync(infoFile, 'utf8'));
      if (await reachable(info)) {
        return {
          info,
          stop: async () => {
            child.kill('SIGINT');
            await new Promise((r) => child.once('exit', r));
          },
        };
      }
    }
    await sleep(500);
  }
  child.kill('SIGINT');
  throw new Error('the demo did not start within 3 minutes');
}

async function reachable(info) {
  return new Promise((resolve) => {
    director(info, 'GET', '/story').then(() => resolve(true), () => resolve(false));
  });
}

// director calls the demo director's Unix socket.
function director(info, method, route) {
  return new Promise((resolve, reject) => {
    const req = http.request({ socketPath: info.director, path: route, method, timeout: 5000 }, (res) => {
      let body = '';
      res.on('data', (c) => (body += c));
      res.on('end', () => (res.statusCode < 300 ? resolve(body ? JSON.parse(body) : {}) : reject(new Error(`${route}: ${res.statusCode}`))));
    });
    req.on('error', reject);
    req.end();
  });
}

// --- the browser ---

const SIZES = {
  desktop: { viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1, suffix: 'desk', device: 'desk' },
  retina: { viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2, suffix: 'desk-2x', device: 'desk' },
  phone: { viewport: { width: 390, height: 844 }, deviceScaleFactor: 3, isMobile: true, hasTouch: true, suffix: 'phone', device: 'phone' },
  // A phone on its side: the radar's frame is 500 px or less on its side, so it is immersive. Only the scenes that name
  // it (sizes, or a clip's size) are taken at it, under the phone's suffix.
  side: { viewport: { width: 844, height: 390 }, deviceScaleFactor: 3, isMobile: true, hasTouch: true, suffix: 'phone', device: 'phone' },
};

async function signedInState(browser, info) {
  const ctx = await browser.newContext({ viewport: SIZES.desktop.viewport });
  const page = await ctx.newPage();
  await page.goto(info.url + '/sign-in');
  await page.fill('input[type=password]', info.token);
  await Promise.all([page.waitForURL((u) => !u.pathname.startsWith('/sign-in')), page.press('input[type=password]', 'Enter')]);
  const state = await ctx.storageState();
  await ctx.close();
  return state;
}

// api reads an owner route from inside the page, which holds the session cookie.
async function api(page, route) {
  return page.evaluate(async (r) => {
    const res = await fetch(r, { credentials: 'same-origin' });
    if (!res.ok) throw new Error(r + ': ' + res.status);
    return res.json();
  }, route);
}

// quiet waits for the view to render and the network to quiet.
async function quiet(page, millis = 1500) {
  await page.waitForLoadState('networkidle', { timeout: 8000 }).catch(() => {});
  await page.waitForTimeout(millis);
}

// --- what the storyboard needs to know ---

async function facts(page) {
  const [projects, machines, sessions] = await Promise.all([api(page, '/v1/projects'), api(page, '/v1/machines'), api(page, '/v1/sessions')]);
  const project = (slug) => (projects.projects || []).find((p) => p.slug === slug);
  const machine = (name) => (machines.machines || []).find((m) => m.name === name);
  const live = (sessions.sessions || []).filter((s) => s.state !== 'ended');
  const lane = (pred) => (live.find(pred) || {}).lane_id;
  return {
    quill: project('quill'), kepler: machine('kepler'), harbor: project('harbor'), lumen: project('lumen'), tidewater: project('tidewater'),
    orion: machine('orion'), atlas: machine('atlas'), vega: machine('vega'),
    harborCoordinator: lane((s) => s.role === 'coordinator' && s.project_id === (project('harbor') || {}).id),
    busyWorker: lane((s) => s.role === 'worker' && s.state === 'working' && s.provider === 'claude'),
    codexWorker: lane((s) => s.role === 'worker' && s.state === 'working' && s.provider === 'codex'),
  };
}

async function waitFor(what, check, timeoutMs = 120_000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (await check()) return true;
    await sleep(1000);
  }
  console.warn(`  (gave up waiting for ${what})`);
  return false;
}

// --- the storyboard ---
// Each scene goes somewhere and may act there. A screenshot scene is taken at three sizes; a clip scene is recorded
// for its seconds, with a poster frame taken at its pick moment.

const SCREENSHOTS = [
  // kepler's cap of two is full early in a run; the still shows the runways whatever its count is by then.
  { name: 'runway', wait: false, title: 'Runways', caption: "Each machine's arc on the rim shows its workers against its cap, whatever the filters show; kepler's cap is two.",
    go: async (p) => {
      await sessionsAs(p, 'radar');
      await p.locator('.radar-sectors li').filter({ hasText: /^kepler: \d+\/2 workers/ }).waitFor({ state: 'attached' });
      await p.locator('.radar-scope').evaluate(el => window.scrollTo(0, el.getBoundingClientRect().top + window.scrollY - 116));
    } },
  { name: 'launch-queue', wait: false, title: 'A queued launch', caption: 'The docs switcher waits for capacity while Quill is paused.',
    go: async (p, f) => {
      await p.goto('/#/projects/' + f.quill.id + '?tab=approvals');
      await p.getByText('Queued launches', { exact: true }).waitFor();
      await scrollTo(p, 'section:has-text("Queued launches")');
    } },
  { name: 'ground-stop', wait: false, title: 'Project ground stop', caption: 'Quill is paused with its queued launch held for the owner.',
    go: async (p, f) => {
      await p.goto('/#/projects/' + f.quill.id);
      await p.getByRole('button', { name: /Resume/ }).first().waitFor();
    } },
  { name: 'work-lanes', wait: false, title: 'Work lanes and review heads', caption: 'Search and Publishing lanes, with an approved head that has gone stale.',
    go: async (p, f) => {
      await workAs(p, { ...f, harbor: f.quill }, 'board');
      await p.getByText('Admonition blocks', { exact: true }).first().waitFor();
      await p.getByText('stale', { exact: true }).first().waitFor();
    } },
  { name: 'notifications', wait: false, title: 'Notification destinations', caption: 'A disabled demo webhook destination, configured without external delivery.',
    go: async (p) => {
      await p.goto('/#/settings');
      await p.getByRole('heading', { name: 'Demo alerts', exact: true }).waitFor();
      await p.locator('.notification-destination').first().evaluate(el => window.scrollTo(0, el.getBoundingClientRect().top + window.scrollY - 116));
    } },
  { name: 'context', wait: false, title: 'Near compaction', caption: 'The payments worker is at 92 percent context fill.',
    go: async (p) => {
      await p.waitForFunction(async () => (await (await fetch('/v1/sessions')).json()).sessions.some(s => s.context_pct >= 92));
      const data = await api(p, '/v1/sessions');
      const session = data.sessions.find(s => s.context_pct >= 92);
      await p.goto('/#/sessions/' + session.lane_id);
      await p.locator('.page-head h1').filter({ hasText: session.title }).waitFor();
    } },
  { name: 'nested', wait: false, title: 'A nested session', caption: 'An observed inventory helper links back to its managed parent.',
    go: async (p) => {
      const data = await api(p, '/v1/sessions');
      const session = data.sessions.find(s => s.parent_lane_id);
      if (!session) throw new Error('nested helper missing');
      await p.goto('/#/sessions/' + session.lane_id);
      await p.locator('.page-head h1').filter({ hasText: session.title }).waitFor();
    } },
  // A coordinator lights its project: hovering its row in the panel dims every blip outside its team and draws the
  // team's lines.
  { name: 'team-light', wait: false, title: 'A coordinator lights its team', caption: 'Hovering the Harbor coordinator lights its workers, planner and reviewer; the rest of the fleet dims.',
    go: async (p) => {
      await sessionsAs(p, 'radar');
      await lightCoordinator(p, 'harbor');
    } },
  { name: 'attention', wait: false, title: 'Needs attention', caption: 'The panel lists what waits for the owner: inbox answers, approvals and a session waiting for input, with its card.',
    go: async (p) => {
      await sessionsAs(p, 'radar');
      await pickWaiting(p);
    } },
  { name: 'radio', wait: false, title: 'Radio traffic', caption: 'Messages between the coordinator, workers and reviewer appear live on the radar.',
    go: (p) => sessionsAs(p, 'radar'),
    ready: (p) => p.locator('[data-radio]').first().waitFor({ state: 'attached', timeout: 120000 }) },
  { name: 'sessions', title: 'Every session, live', caption: 'Twenty-odd Claude Code and Codex sessions across six machines, each with its state, project, branch and context use.', go: (p) => sessionsAs(p, 'list') },
  { name: 'radar', title: 'The radar command center', caption: 'Every session on one scope: a sector per machine, closer to the centre as its work gets done, the counts by state in the bar, and a panel with what needs you.', go: (p) => sessionsAs(p, 'radar'), wait: 3000, ready: waitingShown },
  { name: 'radar-side', sizes: ['side'], title: 'The radar on a phone on its side', caption: 'Turned on its side, a phone gives the radar the whole screen, with the bar along its edge.', go: (p) => sessionsAs(p, 'radar'), wait: 3000, ready: waitingShown },
  { name: 'machines', title: 'The fleet', caption: 'Six machines, Linux and macOS, with their health, load, memory, worker caps and the sessions on each.', go: (p) => p.goto('/#/machines') },
  { name: 'machine', title: 'One machine', caption: 'A machine page: its health, tools, capacity, the last day of CPU, load and memory, and what ran there.', go: (p, f) => p.goto('/#/machines/' + f.orion.id) },
  { name: 'machine-health', title: 'Machine health', caption: 'A machine at a warning: CPU, load, memory, swap, pressure and disks now, and the last day of each.', go: (p, f) => p.goto('/#/machines/' + f.vega.id) },
  { name: 'project', title: 'A project and its coordinator', caption: 'Harbor: its state in one line, what needs you, its work by stream, its crew, and a tab for each of its parts.', go: (p, f) => p.goto('/#/projects/' + f.harbor.id + '?tab=overview') },
  { name: 'work', title: 'Work in columns', caption: 'The tracker read live from the checkout, in columns by state, with its filters and the sessions on each item.', go: (p, f) => workAs(p, f, 'board') },
  { name: 'work-radar', title: 'The work radar', caption: 'Every item of the tracker on a radar: from the backlog at the edge to done at the centre, with the sessions on each.', go: (p, f) => workAs(p, f, 'radar'), wait: 3000 },
  { name: 'files', title: 'The file browser', caption: 'Read-only browsing of a project\'s checkouts, worktrees and folders on any machine.', go: async (p, f) => { await p.goto('/#/projects/' + f.harbor.id); await quiet(p, 800); await p.click('button[data-tab=files]'); await quiet(p, 2500); await scrollTo(p, '.ptab-panel'); } },
  { name: 'stats', title: 'Stats', caption: 'Thirty days of tokens, cost estimates, launches and outcomes for one project.', go: async (p, f) => { await p.goto('/#/projects/' + f.harbor.id + '?tab=activity'); await quiet(p, 800); await scrollToTop(p, '.stats-panel'); } },
  { name: 'roles', title: 'Roles', caption: 'Planners and reviewers beside the coordinator and workers, each with its own brief and provider.', go: async (p, f) => { await p.goto('/#/projects/' + f.harbor.id + '?tab=setup'); await quiet(p, 800); await scrollTo(p, 'section:has(h2:text-is("Roles"))'); } },
  { name: 'inbox', title: 'The inbox', caption: 'Messages from coordinators and workers, threaded, with the questions that wait for an answer; its unread count shows on its tab.', go: (p) => p.goto('/#/inbox') },
  { name: 'project-colour', wait: false, title: 'A project\'s colour', caption: 'Project settings: pick a colour from the palette or type your own; the project\'s dot and its sessions\' stripe follow it.',
    go: async (p, f) => {
      await p.goto('/#/projects/' + f.harbor.id + '/settings?section=general');
      await p.locator('.color-field').first().waitFor();
      await quiet(p, 800);
      // The General section from its heading, with the palette, the preview and the field for a colour of one's own.
      await scrollToTop(p, 'section:has(.color-field), .color-field');
    } },
  { name: 'approvals', title: 'Approvals', caption: 'A worker\'s question, escalated by its coordinator, with an HTML table attached; and a launch that waits for clearance.', go: (p) => p.goto('/#/approvals') },
  { name: 'usage', title: 'Usage', caption: 'Tokens and API-equivalent cost by machine, project and provider, with each provider\'s subscription windows.', go: (p) => p.goto('/#/usage') },
  { name: 'schedules', title: 'Schedules', caption: 'Prompts, launches and coordinator runs the console starts on a schedule.', go: (p) => p.goto('/#/schedules') },
  { name: 'pane', title: 'A coordinator at work', caption: 'The pane of the Harbor coordinator: it reads the backlog, checks the fleet and launches workers.', go: (p, f) => p.goto('/#/sessions/' + f.harborCoordinator + '/pane') },
  { name: 'terminal', title: 'The terminal', caption: 'Attach to any session\'s terminal from the browser, on a desk or a phone.', go: (p, f) => p.goto('/terminal?lane=' + (f.busyWorker || f.harborCoordinator)), wait: 3000 },
];

const CLIPS = [
  { name: 'fleet-overview', seconds: 16, title: 'Fleet overview', caption: 'The machines page with each machine\'s health, then one machine: CPU, load, memory and what runs there.',
    run: async (p, f) => { await p.goto('/#/machines'); await quiet(p); await p.waitForTimeout(5000); await p.goto('/#/machines/' + f.orion.id); await quiet(p); await slowScroll(p, 900, 6000); } },
  { name: 'live-sessions', seconds: 20, title: 'Live sessions', caption: 'States, context and activity change as the agents work, with no refresh.',
    run: async (p) => { await sessionsAs(p, 'list'); await quiet(p); await p.waitForTimeout(8000); await slowScroll(p, 700, 6000); } },
  // The command center: the scope with its panel; the Harbor coordinator lights its team, a waiting session is picked
  // from Needs attention, the bar spotlights the working ones, then the keyboard steps through a few blips.
  { name: 'radar', seconds: 26, featured: true, title: 'The radar command center', caption: 'A coordinator lights its team, a waiting session is picked from Needs attention, and the bar spotlights the working ones.',
    prepare: async (p) => { await sessionsAs(p, 'radar'); await quiet(p, 1500); await scrollTo(p, '.radar-scope'); },
    run: async (p) => {
      await p.waitForTimeout(3500);
      await lightCoordinator(p, 'harbor');
      await p.waitForTimeout(4000);
      await p.mouse.move(5, 5);
      await p.waitForTimeout(1000);
      await pickWaiting(p);
      await p.waitForTimeout(4500);
      const working = p.locator('.radar-hud-item[data-tone=ok]').first();
      if (await working.count()) { await working.click(); await p.waitForTimeout(3500); await working.click(); }
      await p.focus('.radar-scope');
      for (let i = 0; i < 3; i++) { await p.keyboard.press('ArrowRight'); await p.waitForTimeout(1800); }
      await p.keyboard.press('Escape');
    } },
  { name: 'coordinator-launch', seconds: 30, poster: 24, restart: true, featured: true, title: 'A coordinator launches workers', caption: 'The Harbor coordinator reads the ready work, checks the fleet and launches two workers on two machines.',
    run: async (p, f) => { await p.goto('/#/sessions/' + f.harborCoordinator + '/pane'); await quiet(p, 500); await p.waitForTimeout(24000); } },
  // The four clips of Harbor's page each open on their own part of it (prepare runs before the clip starts), so no two
  // first frames are the same page.
  { name: 'work-board', seconds: 14, poster: 4, title: 'The Work board', caption: 'Beads issues by state, ready and blocked, with the sessions working on each.',
    prepare: (p, f) => workAs(p, f, 'board'),
    run: async (p) => { await p.waitForTimeout(3000); await slowScroll(p, 500, 5000); await p.waitForTimeout(4000); } },
  { name: 'work-radar', seconds: 14, title: 'The work radar', caption: 'Every item of the tracker on a radar, from the backlog at the edge to done at the centre, with the sessions on each.',
    prepare: (p, f) => workAs(p, f, 'radar'),
    run: async (p) => {
      await p.waitForTimeout(3500);
      await p.focus('.radar-scope').catch(() => {});
      for (let i = 0; i < 3; i++) { await p.keyboard.press('ArrowRight'); await p.waitForTimeout(2500); }
      await p.keyboard.press('Escape');
    } },
  { name: 'roles', seconds: 12, title: 'Roles', caption: 'A standing planner and an on-demand reviewer of the other provider.',
    prepare: async (p, f) => { await p.goto('/#/projects/' + f.harbor.id + '?tab=setup'); await quiet(p, 800); await scrollTo(p, 'section:has(h2:text-is("Roles"))'); },
    run: async (p) => { await p.waitForTimeout(11000); } },
  { name: 'file-browser', seconds: 20, poster: 15, title: 'The file browser', caption: 'Browse a checkout on any machine and read a file, without a shell.',
    prepare: async (p, f) => { await p.goto('/#/projects/' + f.harbor.id); await quiet(p, 800); await p.click('button[data-tab=files]'); await quiet(p, 2500); await scrollTo(p, '.ptab-panel'); },
    run: async (p) => {
      await p.waitForTimeout(1500);
      for (const name of ['internal', 'orders', 'handler.go']) {
        // A row of the listing is a button whose name also carries the entry's size and age: match its name part.
        const link = p.locator('.browse-row', { has: p.locator('.browse-name', { hasText: new RegExp('^' + name.replace('.', '\\.') + '/?$') }) }).first();
        if (await link.count()) { await link.click(); await quiet(p, 2200); }
      }
      await p.waitForTimeout(3000);
    } },
  { name: 'stats', seconds: 18, poster: 7, title: 'Stats', caption: 'Thirty days of tokens and estimated cost, launches and how sessions ended.',
    prepare: async (p, f) => { await p.goto('/#/projects/' + f.harbor.id + '?tab=activity'); await quiet(p, 800); await scrollToTop(p, '.stats-panel'); },
    run: async (p) => { await p.waitForTimeout(3000); const r30 = p.getByRole('button', { name: '30d' }).or(p.getByRole('radio', { name: '30d' })).first(); if (await r30.count()) { await r30.click(); } await quiet(p, 3000); await slowScroll(p, 600, 6000); } },
  { name: 'terminal', seconds: 20, title: 'The terminal', caption: 'Attach to a running agent from the browser and watch it work.',
    run: async (p, f) => { await p.goto('/terminal?lane=' + (f.busyWorker || f.harborCoordinator)); await p.waitForTimeout(18000); } },
  { name: 'approvals', seconds: 16, title: 'Approvals', caption: 'A supervised coordinator\'s launch waits for clearance; one click lets it through.',
    run: async (p) => {
      await p.goto('/#/approvals'); await quiet(p, 3000);
      const approve = p.getByRole('button', { name: 'Approve', exact: true }).first();
      if (await approve.count()) { await approve.scrollIntoViewIfNeeded(); await p.waitForTimeout(1500); await approve.click(); }
      await p.waitForTimeout(6000);
    } },
  { name: 'inbox-answer', seconds: 22, title: 'Answer a question', caption: 'A worker asks which retention window to use, with a table attached; the owner answers from the browser.',
    run: async (p) => {
      await p.goto('/#/approvals'); await quiet(p, 2500);
      const card = p.locator('.req-option', { hasText: '90 days' }).first();
      if (await card.count()) {
        await card.scrollIntoViewIfNeeded(); await p.waitForTimeout(4000);
        await card.click(); await p.waitForTimeout(3000);
      }
      await p.goto('/#/inbox'); await quiet(p, 5000);
    } },
];

const PHONE_CLIPS = [
  { name: 'phone-sessions', seconds: 12, title: 'Sessions on a phone', caption: 'The same console at phone size: every session and what it is doing.',
    run: async (p) => { await sessionsAs(p, 'list'); await quiet(p); await slowScroll(p, 1200, 8000); } },
  { name: 'phone-radar-side', size: 'side', seconds: 15, title: 'The radar on a phone on its side', caption: 'A phone on its side gives the radar the whole screen: the scope, the bar along its edge and the live traffic.',
    run: async (p) => { await sessionsAs(p, 'radar'); await quiet(p, 1500); await p.waitForTimeout(12000); } },
  { name: 'phone-terminal', seconds: 15, title: 'A terminal on a phone', caption: 'An agent\'s terminal, attached from a phone.',
    run: async (p, f) => { await p.goto('/terminal?lane=' + (f.codexWorker || f.harborCoordinator)); await p.waitForTimeout(13000); } },
];

// workAs opens Harbor's Work page as a list, columns ('board') or the radar, the mode its panel keeps in the browser.
async function workAs(page, f, mode) {
  await page.goto('/#/machines');
  await page.evaluate((m) => {
    const key = 'lab-ui-project-work';
    const prefs = JSON.parse(localStorage.getItem(key) || '{}');
    prefs.mode = m;
    localStorage.setItem(key, JSON.stringify(prefs));
  }, mode);
  await page.goto('/#/projects/' + f.harbor.id + '/work');
  await quiet(page, 2500);
  await scrollTo(page, mode === 'radar' ? '.radar-scope' : '.work-board-frame, .work-list');
}

// sessionsAs opens the Sessions page as a list or as the radar: the page reads the browser's choice when it opens, so
// it is stored from another page first.
async function sessionsAs(page, view) {
  await page.goto('/#/machines');
  await page.evaluate((v) => localStorage.setItem('lab-ui-sessions-view', JSON.stringify({ view: v })), view);
  await page.goto('/#/');
}

// lightCoordinator hovers a project's coordinator in the radar's panel, which lights its team, and waits for the light.
async function lightCoordinator(page, slug) {
  const row = page.locator('.radar-item', { hasText: slug + '-coordinator' }).first();
  await row.waitFor({ timeout: 60000 });
  await row.scrollIntoViewIfNeeded();
  await row.hover();
  await page.waitForFunction(() => Number(document.querySelector('.radar-scope')?.dataset.teamLight) > 0);
}

// waitingShown waits until the radar's Needs attention lists a session that waits, so a still of the command center
// shows one.
async function waitingShown(page) {
  await page.locator('.radar-attention-item:not(.radar-attention-owner)').first().waitFor({ timeout: 120000 });
  await page.waitForTimeout(800);
}

// pickWaiting picks the first session of the panel's Needs attention, and brings the panel back to the top, where its
// card shows above the list.
async function pickWaiting(page) {
  const item = page.locator('.radar-attention-item:not(.radar-attention-owner)').first();
  await item.waitFor({ timeout: 120000 });
  await item.click();
  const card = page.locator('.radar-card').first();
  await card.waitFor();
  await page.waitForTimeout(800);
  // The panel's scroller (its body, or the panel on a phone's page) goes back to its top, where the card is.
  await card.evaluate((el) => {
    for (let e = el.parentElement; e && e !== document.body; e = e.parentElement) if (e.scrollTop > 0) e.scrollTop = 0;
  });
  await page.waitForTimeout(600);
}

async function scrollTo(page, selector) {
  const el = page.locator(selector).first();
  if (await el.count()) await el.scrollIntoViewIfNeeded().catch(() => {});
  await page.waitForTimeout(600);
}

// scrollToTop brings the top of an element under the sticky bars, where scrollTo would show the bottom of a tall one.
async function scrollToTop(page, selector) {
  const el = page.locator(selector).first();
  if (await el.count()) await el.evaluate((e) => window.scrollTo(0, e.getBoundingClientRect().top + window.scrollY - 116)).catch(() => {});
  await page.waitForTimeout(600);
}

async function slowScroll(page, pixels, millis) {
  const steps = Math.max(1, Math.round(millis / 50));
  for (let i = 0; i < steps; i++) {
    await page.mouse.wheel(0, pixels / steps);
    await page.waitForTimeout(50);
  }
}

// --- output ---

function pngSize(file) {
  const b = fs.readFileSync(file);
  return { width: b.readUInt32BE(16), height: b.readUInt32BE(20) };
}

function ffmpeg(args) {
  const r = spawnSync('ffmpeg', ['-hide_banner', '-loglevel', 'error', '-y', ...args], { stdio: 'inherit' });
  if (r.status !== 0) throw new Error('ffmpeg failed: ' + args.join(' '));
}

// still writes a PNG as WebP when ffmpeg can, and returns the file it kept.
function still(png, withFfmpeg) {
  if (!withFfmpeg) return png;
  const webp = png.replace(/\.png$/, '.webp');
  ffmpeg(['-i', png, '-c:v', 'libwebp', '-quality', '82', '-compression_level', '6', webp]);
  fs.rmSync(png);
  return webp;
}

async function shoot(browser, state, info, scenes, scheme, opts, index, withFfmpeg) {
  const dir = opts.out;
  for (const sizeName of ['desktop', 'retina', 'phone', 'side']) {
    const size = SIZES[sizeName];
    const sized = scenes.filter((scene) => (scene.sizes || ['desktop', 'retina', 'phone']).includes(sizeName));
    if (!sized.some((scene) => !opts.only || opts.only.has(scene.name))) continue;
    const ctx = await browser.newContext({ ...size, baseURL: info.url, storageState: state, colorScheme: scheme });
    const page = await ctx.newPage();
    await page.goto('/#/');
    await quiet(page, 500);
    const f = await facts(page);
    for (const scene of sized) {
      if (opts.only && !opts.only.has(scene.name)) continue;
      try {
        await scene.go(page, f);
        if (scene.wait !== false) await quiet(page, scene.wait || 2000);
        if (scene.ready) await scene.ready(page, f);
        const id = `${scene.name}-${size.suffix}${variant(scheme)}`;
        const png = path.join(dir, `${id}.png`);
        await page.screenshot({ path: png });
        const dims = pngSize(png);
        const file = still(png, withFfmpeg);
        index.push({ id, kind: 'screenshot', title: scene.title, caption: scene.caption, src: path.basename(file), width: dims.width, height: dims.height, device: size.device, scale: size.deviceScaleFactor, scheme, size: fs.statSync(file).size });
        console.log(`  screenshot ${path.basename(file)}`);
      } catch (err) {
        console.warn(`  screenshot ${scene.name}-${size.suffix} failed: ${err.message}`);
      }
    }
    await ctx.close();
  }
}

// record films each scene. The clip starts once the scene's prepare (when it has one) has brought the page to where the
// clip opens; its poster is the clip's first frame, or the frame at the scene's poster seconds; its duration is the
// encoded file's, as ffprobe reads it.
async function record(browser, state, info, scenes, sizeName, scheme, opts, index, withFfmpeg) {
  const dir = opts.out;
  const raw = fs.mkdtempSync(path.join(os.tmpdir(), 'demo-record-'));
  for (const scene of scenes) {
    if (opts.only && !opts.only.has(scene.name)) continue;
    const size = SIZES[scene.size || sizeName];
    try {
      if (scene.restart) {
        await director(info, 'POST', '/story/restart');
        await sleep(1500);
      }
      // A page to learn the facts, outside the recording.
      const probe = await browser.newContext({ ...size, baseURL: info.url, storageState: state, colorScheme: scheme });
      const pp = await probe.newPage();
      await pp.goto('/#/');
      await quiet(pp, 300);
      const f = await facts(pp);
      await probe.close();

      const ctx = await browser.newContext({ ...size, deviceScaleFactor: 1, baseURL: info.url, storageState: state, colorScheme: scheme, recordVideo: { dir: raw, size: size.viewport } });
      const opened = Date.now();
      const page = await ctx.newPage();
      let done;
      if (scene.prepare) {
        await scene.prepare(page, f);
        await quiet(page, 300);
      } else {
        done = scene.run(page, f);
        // The clip starts when the first view has rendered.
        await page.waitForLoadState('domcontentloaded');
        await quiet(page, 300);
      }
      const start = (Date.now() - opened) / 1000;
      await (done || scene.run(page, f));
      // A scene that ends early holds its last view, so the clip fills the length the storyboard gives it.
      const left = scene.seconds - ((Date.now() - opened) / 1000 - start);
      if (left > 0) await page.waitForTimeout(Math.ceil(left * 1000) + 300);
      const name = scene.name + variant(scheme);
      const posterFile = path.join(dir, `${name}-poster.png`);
      if (!withFfmpeg) await page.screenshot({ path: posterFile });
      const video = page.video();
      await ctx.close();
      const webmRaw = await video.path();
      const out = { webm: path.join(dir, `${name}.webm`), mp4: path.join(dir, `${name}.mp4`) };
      const formats = [];
      const item = { id: name, kind: 'clip', title: scene.title, caption: scene.caption, width: size.viewport.width, height: size.viewport.height, device: size.device, scheme };
      if (scene.featured) item.featured = true;
      if (withFfmpeg) {
        const trim = ['-ss', start.toFixed(2), '-i', webmRaw, '-t', String(scene.seconds), '-r', '30'];
        ffmpeg([...trim, '-an', '-c:v', 'libvpx-vp9', '-b:v', '0', '-crf', '36', '-row-mt', '1', '-deadline', 'good', '-cpu-used', '4', out.webm]);
        ffmpeg([...trim, '-an', '-c:v', 'libx264', '-preset', 'slow', '-crf', '24', '-pix_fmt', 'yuv420p', '-movflags', '+faststart', out.mp4]);
        formats.push({ type: 'video/mp4', src: path.basename(out.mp4), size: fs.statSync(out.mp4).size });
        formats.push({ type: 'video/webm', src: path.basename(out.webm), size: fs.statSync(out.webm).size });
        Object.assign(item, { src: path.basename(out.mp4), duration: duration(out.mp4), size: fs.statSync(out.mp4).size });
        // The poster is a frame of the clip itself: the first, or the scene's chosen moment.
        const at = Math.min(scene.poster || 0, Math.max(item.duration - 0.5, 0));
        ffmpeg(['-ss', at.toFixed(2), '-i', out.mp4, '-frames:v', '1', posterFile]);
      } else {
        fs.copyFileSync(webmRaw, out.webm);
        formats.push({ type: 'video/webm', src: path.basename(out.webm), size: fs.statSync(out.webm).size });
        Object.assign(item, { src: path.basename(out.webm), size: fs.statSync(out.webm).size });
      }
      item.poster = path.basename(still(posterFile, withFfmpeg));
      item.formats = formats;
      index.push(item);
      console.log(`  clip ${name}`);
    } catch (err) {
      console.warn(`  clip ${scene.name} (${scheme}) failed: ${err.message}`);
    }
  }
  fs.rmSync(raw, { recursive: true, force: true });
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  const withFfmpeg = hasFfmpeg();
  if (!withFfmpeg) console.warn('ffmpeg is not on the PATH: clips stay WebM as Playwright wrote them, untrimmed');
  fs.mkdirSync(opts.out, { recursive: true });
  const demo = await startDemo(opts);
  const browser = await chromium.launch({ executablePath: findBrowser(opts.browser) });
  const index = [];
  try {
    const state = await signedInState(browser, demo.info);
    // Wait for the story's observable facts, rather than a fixed startup delay.
    const settled = await browser.newContext({ baseURL: demo.info.url, storageState: state });
    const probe = await settled.newPage();
    await probe.goto('/#/');
    await probe.waitForFunction(async () => {
      const { sessions } = await (await fetch('/v1/sessions')).json();
      return sessions.some(s => s.parent_lane_id) && sessions.some(s => s.for_lane && s.state !== 'ended') &&
        sessions.some(s => s.context_pct >= 92) && !sessions.some(s => s.state === 'starting' || s.state === 'pending');
    }, null, { timeout: 120000 });
    await settled.close();
    for (const scheme of opts.schemes) {
      if (opts.shots) {
        console.log(`screenshots, ${scheme}`);
        await shoot(browser, state, demo.info, SCREENSHOTS, scheme, opts, index, withFfmpeg);
      }
    }
    // The clips change the demo (an approval, an answer), so each scheme films the whole list before the next: the
    // story asks again in a later run, and the dark films wait for it.
    for (const scheme of opts.schemes) {
      if (opts.clips) {
        console.log(`clips, ${scheme}`);
        await record(browser, state, demo.info, CLIPS, 'desktop', scheme, opts, index, withFfmpeg);
        await record(browser, state, demo.info, PHONE_CLIPS, 'phone', scheme, opts, index, withFfmpeg);
      }
    }
  } finally {
    await browser.close();
    await demo.stop();
  }
  // The website's media contract (codeatc-website docs/media.md): clips first, then screenshots.
  const doc = {
    version: 1,
    base: '/media/demo/',
    generated_at: new Date().toISOString(),
    generator: 'codeatc scripts/demo-record',
    note: 'Synthetic data from atc-tower demo: every machine, project, session and line of output is invented.',
    items: [...index.filter((i) => i.kind === 'clip'), ...index.filter((i) => i.kind === 'screenshot')],
  };
  const indexFile = path.join(opts.out, 'index.json');
  if (opts.only && fs.existsSync(indexFile)) {
    const old = JSON.parse(fs.readFileSync(indexFile, 'utf8'));
    const ids = new Set(doc.items.map((i) => i.id));
    const items = [...(old.items || []).filter((i) => !ids.has(i.id)), ...doc.items];
    doc.items = [...items.filter((i) => i.kind === 'clip'), ...items.filter((i) => i.kind !== 'clip')];
  }
  fs.writeFileSync(indexFile, JSON.stringify(doc, null, 2) + '\n');
  console.log(`wrote ${index.length} items to ${opts.out}`);
}

main().catch((err) => {
  console.error('demo-record:', err.message);
  process.exit(1);
});
