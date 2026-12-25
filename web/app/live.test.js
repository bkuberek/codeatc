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
