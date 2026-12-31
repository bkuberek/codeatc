'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const fs = require('node:fs');

test('raw event subscribers receive each metadata event and unsubscribe without affecting peers', () => {
  let source;
  class EventSource {
    constructor() { source=this; this.handlers={}; }
    addEventListener(type,fn) {this.handlers[type]=fn;}
  }
  const window={EventSource,LabAPI:{eventStreamURL:'/v1/events/stream'},setTimeout,clearTimeout,setInterval,clearInterval};
  vm.runInNewContext(fs.readFileSync(require.resolve('./live.js'),'utf8'),{window});
  let first=0,second=0;
  const stop=window.LabLive.subscribe(()=>first++);
  window.LabLive.subscribe(()=>second++);
  const send=()=>source.handlers.event({data:JSON.stringify({type:'message.changed',data:{id:'m1'}})});
  send();send();stop();send();
  assert.equal(first,2);
  assert.equal(second,3);
});

// feed loads live.js with an EventSource and timers the test drives, and a session check that answers `answer()`.
function feed(answer) {
  const sources = [];
  class EventSource {
    constructor(url) { this.url = url; this.handlers = {}; this.readyState = 0; sources.push(this); }
    addEventListener(type, fn) { this.handlers[type] = fn; }
  }
  EventSource.CLOSED = 2;
  const timers = [];
  const window = {
    EventSource,
    LabAPI: { eventStreamURL: '/v1/events/stream', session: () => answer() },
    setTimeout: (fn, wait) => { timers.push({ fn, wait }); return timers.length; }, clearTimeout: () => {},
    setInterval: () => 0, clearInterval: () => {},
  };
  vm.runInNewContext(fs.readFileSync(require.resolve('./live.js'), 'utf8'), { window });
  window.LabLive.watch({ types: ['message.'] }, () => {});
  // close makes the browser give up on the stream, as it does when the console answers 502 behind its proxy.
  const close = () => { const s = sources[sources.length - 1]; s.readyState = 2; s.onerror(); };
  const fire = async () => { timers.shift().fn(); await new Promise((r) => setImmediate(r)); };
  return { window, sources, timers, close, fire };
}

test('after the feed closes, a failed session check tries again with a growing wait until the console is back', async () => {
  let ok = false;
  const f = feed(() => (ok ? Promise.resolve({ login: 'x' }) : Promise.reject(Object.assign(new Error('HTTP 502'), { status: 502, code: 'http_502' }))));
  assert.equal(f.sources.length, 1);
  f.close();
  assert.equal(f.window.LabLive.status(), 'closed');
  const waits = [];
  for (let i = 0; i < 6; i++) { waits.push(f.timers[0].wait); await f.fire(); }
  assert.deepEqual(waits, [5000, 10000, 20000, 40000, 60000, 60000]);
  assert.equal(f.sources.length, 1, 'no stream while the console is down');
  ok = true;
  await f.fire();
  assert.equal(f.sources.length, 2, 'the feed opens again once the session check succeeds');
  assert.equal(f.timers.length, 0, 'and nothing more is scheduled');
  // A later break starts again from the short wait.
  ok = false;
  f.close();
  assert.equal(f.timers[0].wait, 5000);
});

test('after the feed closes, a signed-out session check stops: the browser is on its way to sign in', async () => {
  const f = feed(() => Promise.reject(Object.assign(new Error('sign in'), { status: 401, code: 'session_required' })));
  f.close();
  await f.fire();
  assert.equal(f.timers.length, 0);
  assert.equal(f.sources.length, 1);
});
