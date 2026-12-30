//go:build browser

package browser

import (
	"testing"

	"github.com/chromedp/cdproto/network"
)

func TestSubscriptionsKeepsUnchangedCards(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	cookie := w.signIn()
	p := (&terminalWorld{world: w}).openTerminalPage(t, path, "desk", "dark", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	p.navigate(w.base + "/#/")
	p.waitFor(`window.LabAccounts && window.LabSelection`)
	p.read(`(() => {
   window.accountView = {machine:{id:'alpha',name:'alpha',reachable:true,login_supported:true},providers:['claude','codex'].map(provider=>({provider,present:true,sign_in:'signed_out',checked_at:Date.now(),windows:[{window_name:'five_hour',used_pct:34,resets_at:Date.now()+3600000}],sessions:[]}))};
   window.accountCalls=0;window.accountPending=[];
   LabAPI.machineSubscriptions=()=>{accountCalls++;return new Promise(resolve=>accountPending.push(resolve));};
   window.accountPanel=LabAccounts.panel(accountView.machine);document.body.appendChild(accountPanel.node);
   return 'ok';
 })()`)
	p.waitFor(`accountCalls===1`)
	p.read(`accountPending.shift()(structuredClone(accountView)); 'ok'`)
	p.waitFor(`document.querySelectorAll('.account-card').length===2`)
	p.read(`(() => {
   window.keptAccount=document.querySelector('.account-card[data-provider="codex"]');
   window.keptSign=keptAccount.querySelector('button');keptSign.focus();keptSign.dataset.kept='yes';
   window.oldChecked=keptAccount.querySelector('.account-checked').textContent;window.oldWindow=keptAccount.querySelector('.account-window-text').textContent;
   accountPanel.update();return 'ok';
 })()`)
	p.waitFor(`accountCalls===2`)
	// A refresh requested during the read must perform another read after it.
	p.read(`accountPanel.update();accountView.providers.forEach(a=>{a.checked_at=Date.now()-120000;a.windows[0].resets_at+=3600000;});accountPending.shift()(structuredClone(accountView)); 'ok'`)
	p.waitFor(`accountCalls===3`)
	if got := p.read(`String(document.querySelector('.account-card[data-provider="codex"]')===keptAccount && keptSign.isConnected && document.activeElement===keptSign && keptSign.dataset.kept==='yes' && keptAccount.querySelector('.account-checked').textContent!==oldChecked && keptAccount.querySelector('.account-window-text').textContent!==oldWindow)`); got != "true" {
		t.Fatal("unchanged account card or focus was replaced")
	}
	p.read(`accountView.providers[0].sign_in='signed_in';accountPending.shift()(structuredClone(accountView)); 'ok'`)
	p.waitFor(`document.querySelector('.account-card[data-provider="claude"] button').textContent==='Switch account'`)
	if got := p.read(`String(document.querySelector('.account-card[data-provider="codex"]')===keptAccount && document.activeElement===keptSign)`); got != "true" {
		t.Fatal("changing another account replaced the kept card")
	}
	p.read(`accountPanel.update(); 'ok'`)
	p.waitFor(`accountCalls===4`)
	p.read(`accountView.providers=accountView.providers.filter(a=>a.provider==='claude');accountPending.shift()(structuredClone(accountView)); 'ok'`)
	p.waitFor(`!keptAccount.isConnected && document.querySelectorAll('.account-card').length===1`)
}

func TestRadarKeepsUnchangedCardsAndItems(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	cookie := w.signIn()
	p := (&terminalWorld{world: w}).openTerminalPage(t, path, "desk", "dark", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	p.navigate(w.base + "/#/")
	p.waitFor(`window.LabRadar`)
	p.read(`(() => {
   window.cardTitle='Initial';window.relativeTime='1 minute';
   window.keptScope=LabRadar.scope({label:'Identity test'});document.body.appendChild(keptScope.node);
   window.keptBlips=['one','two'].map(id=>({id,sector:'alpha',label:id,title:'Task '+id,state:'idle',r:0.6,tone:'idle',card:()=>LabUtil.h('div',null,LabUtil.h('strong',{text:cardTitle}),LabUtil.h('span',{class:'radar-relative-time',text:relativeTime}))}));
   window.refreshKept=()=>keptScope.update(keptBlips,[{key:'alpha',name:'Alpha'}],'Two items');refreshKept();
   return 'ok';
 })()`)
	p.waitFor(`document.querySelector('.radar-item[data-blip="one"]')`)
	p.read(`String(__browserClick(document.querySelector('.radar-item[data-blip="one"]')))`)
	p.waitFor(`document.querySelector('.radar-card:not(.hidden) .radar-open')`)
	p.read(`(() => {
   window.keptRow=document.querySelector('.radar-item[data-blip="one"]');window.keptOther=document.querySelector('.radar-item[data-blip="two"]');
   window.keptOpen=document.querySelector('.radar-card .radar-open');window.keptContent=document.querySelector('.radar-card').firstChild;
   keptOpen.dataset.kept='yes';keptOpen.focus();relativeTime='2 minutes';refreshKept();return 'ok';
 })()`)
	if got := p.read(`String(keptRow===document.querySelector('.radar-item[data-blip="one"]') && keptOpen===document.querySelector('.radar-card .radar-open') && keptContent===document.querySelector('.radar-card').firstChild && keptOpen.dataset.kept==='yes' && document.activeElement===keptOpen && document.querySelector('.radar-card .radar-relative-time').textContent==='2 minutes')`); got != "true" {
		t.Fatal("radar replaced an unchanged card, button, row or focus")
	}
	p.read(`keptBlips[1].title='Changed';refreshKept(); 'ok'`)
	if got := p.read(`String(keptRow===document.querySelector('.radar-item[data-blip="one"]') && !keptOther.isConnected && keptOpen.isConnected)`); got != "true" {
		t.Fatal("radar did not replace only the changed row")
	}
	p.read(`cardTitle='Changed card';refreshKept(); 'ok'`)
	if got := p.read(`String(!keptOpen.isConnected && document.querySelector('.radar-card').textContent.includes('Changed card'))`); got != "true" {
		t.Fatal("changed radar card was kept")
	}
	p.read(`keptBlips=keptBlips.filter(b=>b.id!=='one');refreshKept(); 'ok'`)
	p.waitFor(`!keptRow.isConnected && document.querySelector('.radar-card').classList.contains('hidden')`)
	p.read(`keptScope.stop();keptScope.node.remove(); 'ok'`)
}

// Needs attention keeps its rows by identity: the owner's rows by their key, a blip's by its ID and what it shows, the head's
// texts in place; a row that changes is built again alone, and the order follows the rank.
func TestRadarKeepsUnchangedAttentionRows(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	cookie := w.signIn()
	p := (&terminalWorld{world: w}).openTerminalPage(t, path, "desk", "dark", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	p.navigate(w.base + "/#/")
	p.waitFor(`window.LabRadar`)
	p.read(`(() => {
   window.attScope=LabRadar.scope({label:'Attention identity', onAnswer:(id)=>{window.answered=id;}});document.body.appendChild(attScope.node);
   window.attHead={title:'Three',sub:''};
   window.attBlips=[
     {id:'one',attention:'Waiting for input',attentionRank:0,attentionTone:'warn',tone:'warn'},
     {id:'two',attention:'Unreachable',attentionRank:2,attentionTone:'bad',tone:'bad'},
     {id:'three',attention:'',attentionRank:9,attentionTone:'',tone:'idle'},
   ].map(b=>Object.assign({sector:'alpha',label:b.id,sub:'Sub '+b.id,title:'Task '+b.id,state:'idle',r:0.6,card:()=>LabUtil.h('div',null,b.id)},b));
   window.attRefresh=()=>attScope.update(attBlips,[{key:'alpha',name:'Alpha'}],'Three sessions',{head:attHead});
   window.attRows=()=>[...document.querySelectorAll('.radar-attention > *')];
   window.attNames=()=>attRows().map(r=>r.getAttribute('data-owner')||(r.querySelector('.radar-attention-name')||r).textContent);
   attScope.setOwnerItems(LabRadar.inboxRows(2,1));attRefresh();
   return 'ok';
 })()`)
	// The order: the owner's rows, then the blips' by rank; each blip row has its glyph, name and reason; the head says "Three".
	p.waitFor(`attNames().join() === 'inbox,approvals,one,two'`)
	if got := p.read(`String(attRows().slice(2).every((r) => r.matches('button.radar-attention-item') && !!r.querySelector('canvas.radar-glyph') && !!r.querySelector('.radar-attention-name') && !!r.querySelector('.radar-attention-reason')) &&
      document.querySelector('.radar-panel-title').textContent === 'Three' && document.querySelector('.radar-panel-sub').hidden && attRows()[2].querySelector('.radar-attention-reason').textContent === 'Waiting for input' &&
      attRows()[3].querySelector('.badge').classList.contains('badge-bad'))`); got != "true" {
		t.Fatal("the rows or the head are not what they should be")
	}
	// The same update again keeps every row, glyph, the head and the title's text node.
	p.read(`(() => { window.kept = {rows: attRows(), glyphs: attRows().slice(2).map((r) => r.querySelector('canvas')), head: document.querySelector('.radar-panel-head'), title: document.querySelector('.radar-panel-title').firstChild}; attRefresh(); return 'ok'; })()`)
	if got := p.read(`String(attRows().every((r, i) => r === kept.rows[i]) && attRows().slice(2).every((r, i) => r.querySelector('canvas') === kept.glyphs[i]) && document.querySelector('.radar-panel-head') === kept.head && document.querySelector('.radar-panel-title').firstChild === kept.title)`); got != "true" {
		t.Fatal("an update that changed nothing replaced a row, a glyph or the head")
	}
	// The owner's count changes in place; an owner row that goes leaves the rest where they are.
	p.read(`attScope.setOwnerItems(LabRadar.inboxRows(3,1)); window.inboxText = kept.rows[0].querySelector('.radar-attention-name').firstChild; 'ok'`)
	if got := p.read(`String(attRows()[0] === kept.rows[0] && attRows()[0].querySelector('.radar-attention-name').firstChild === inboxText && inboxText.data === '3 messages wait for your answer')`); got != "true" {
		t.Fatal("the Inbox row was replaced for a new count")
	}
	p.read(`attScope.setOwnerItems(LabRadar.inboxRows(0,1)); 'ok'`)
	if got := p.read(`String(attNames().join() === 'approvals,one,two' && attRows()[0] === kept.rows[1] && !kept.rows[0].isConnected)`); got != "true" {
		t.Fatal("removing the Inbox row did not keep the Approvals row")
	}
	p.read(`attScope.setOwnerItems(LabRadar.inboxRows(2,1)); 'ok'`)
	p.waitFor(`attNames().join() === 'inbox,approvals,one,two'`)
	// A change of what one row shows builds that row again and keeps the other; a better rank moves a row between the others.
	p.read(`(() => { window.kept = {rows: attRows()}; attBlips[1].sub = 'Changed'; attRefresh(); return 'ok'; })()`)
	if got := p.read(`String(attRows()[2] === kept.rows[2] && attRows()[3] !== kept.rows[3] && !kept.rows[3].isConnected && attRows()[3].textContent.includes('Changed'))`); got != "true" {
		t.Fatal("a changed row was kept, or an unchanged one replaced")
	}
	p.read(`(() => { window.kept = {rows: attRows()}; Object.assign(attBlips[2], {attention: 'Blocked', attentionRank: 1, attentionTone: 'warn'}); attRefresh(); return 'ok'; })()`)
	if got := p.read(`String(attNames().join() === 'inbox,approvals,one,three,two' && attRows()[2] === kept.rows[2] && attRows()[4] === kept.rows[3])`); got != "true" {
		t.Fatal("a new row did not go between the others, or moved them")
	}
	// The pressed state follows the selection, and a selected row is kept when the selection moves away and back.
	p.read(`String(__browserClick(attRows()[3])), ''`)
	p.waitFor(`attRows()[3].getAttribute('aria-pressed') === 'true' && attRows()[2].getAttribute('aria-pressed') === 'false'`)
	// An owner item (a Work item that waits on the owner): its row selects its blip while the blip is shown, offers Answer or "Not asked yet", and never
	// goes with a filter; its nodes stay while its text and its request change.
	p.read(`(() => {
   window.itemRow = (over) => Object.assign({key: 'item:one', badge: 'Waiting on you', text: 'one', sub: 'Task one · unblocks 2 items', blip: 'one', answer: null}, over);
   attBlips[0].attention = ''; attBlips[0].attentionRank = 9;
   attScope.setOwnerItems([itemRow()]); attRefresh(); return 'ok';
 })()`)
	p.waitFor(`attNames().join() === 'item:one,three,two'`)
	p.read(`(() => { const row = attRows()[0]; window.kept = {row, pick: row.querySelector('.radar-attention-pick'), text: row.querySelector('.radar-attention-name').firstChild, absent: row.querySelector('.work-not-asked')}; return 'ok'; })()`)
	if got := p.read(`String(kept.pick.matches('button[data-blip=one]') && !!kept.absent && kept.absent.textContent === 'Not asked yet' && !attRows()[0].querySelector('.work-answer'))`); got != "true" {
		t.Fatal("an owner item's row is not a button with 'Not asked yet'")
	}
	p.read(`attScope.setOwnerItems([itemRow({text: 'one!', answer: {id: 'req1', question: 'Raise it?'}})]); 'ok'`)
	p.waitFor(`!!attRows()[0].querySelector('.work-answer[data-request=req1]')`)
	if got := p.read(`String(attRows()[0] === kept.row && attRows()[0].querySelector('.radar-attention-pick') === kept.pick && attRows()[0].querySelector('.radar-attention-name').firstChild === kept.text && kept.text.data === 'one!' && attRows()[0].querySelector('.work-answer').title === 'Raise it?')`); got != "true" {
		t.Fatal("the owner item's row was replaced for a new request")
	}
	p.read(`window.answerNode = attRows()[0].querySelector('.work-answer'); attScope.setOwnerItems([itemRow({text: 'one!', answer: {id: 'req2', question: 'Raise it?'}})]); 'ok'`)
	if got := p.read(`String(attRows()[0].querySelector('.work-answer') === answerNode && answerNode.getAttribute('data-request') === 'req2')`); got != "true" {
		t.Fatal("a new request replaced the Answer button")
	}
	p.read(`String(__browserClick(answerNode)), ''`)
	p.waitFor(`window.answered === 'req2'`)
	// The blip goes (a filter hides it): the row stays, no longer a button, with its Answer; the blip is listed no more or less.
	p.read(`attBlips.splice(0, 1); attRefresh(); 'ok'`)
	p.waitFor(`attRows()[0].getAttribute('data-owner') === 'item:one' && !attRows()[0].querySelector('button[data-blip]') && attRows()[0] === kept.row && attRows()[0].querySelector('.work-answer') === answerNode`)
	// The cap: owner rows are never cut, and 25 blips with a reason fill the rest of 20 rows; with none of either, one note.
	p.read(`(() => {
   attScope.setOwnerItems([itemRow()]);
   attBlips = Array.from({length: 25}, (_, i) => ({id: 'b' + i, sector: 'alpha', label: 'b' + i, sub: '', title: 'x', state: 'idle', r: 0.6, tone: 'warn', attention: 'Blocked', attentionRank: 1, attentionTone: 'warn', card: () => LabUtil.h('div', null, 'x')}));
   attScope.setOwnerItems([]); attRefresh(); return 'ok';
 })()`)
	p.waitFor(`attRows().length === 21 && attRows().slice(0, 20).every((r) => r.matches('button.radar-attention-item')) && attRows()[20].textContent === '5 more need attention; Items lists every one.'`)
	p.read(`(() => { attScope.setOwnerItems(LabRadar.inboxRows(2, 1).concat([itemRow({blip: 'gone'})])); return 'ok'; })()`)
	p.waitFor(`attRows().length === 21 && attRows().filter((r) => r.matches('.radar-attention-owner')).length === 3 && attRows().filter((r) => r.matches('button.radar-attention-item')).length === 17 && attRows()[20].textContent === '8 more need attention; Items lists every one.'`)
	p.read(`attBlips = []; attScope.setOwnerItems([]); attRefresh(); 'ok'`)
	p.waitFor(`attRows().length === 1 && attRows()[0].textContent === 'Nothing needs attention.'`)
	// The head's second line shows and hides in place; the title's text node stays.
	p.read(`window.kept = {title: document.querySelector('.radar-panel-title').firstChild}; attHead = {title: 'Three', sub: 'Hands off'}; attRefresh(); 'ok'`)
	p.waitFor(`!document.querySelector('.radar-panel-sub').hidden && document.querySelector('.radar-panel-sub').textContent === 'Hands off' && document.querySelector('.radar-panel-title').firstChild === kept.title`)
	p.read(`attScope.stop();attScope.node.remove(); 'ok'`)
}

// A row of Needs attention after a row that goes keeps its place in the page: the focus stays on it, and a press held on it
// across the update still clicks (console-api.md, "Needs attention").
func TestRadarAttentionRowKeepsFocusAndPressAcrossARemoval(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	cookie := w.signIn()
	p := (&terminalWorld{world: w}).openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	p.navigate(w.base + "/#/")
	p.waitFor(`window.LabRadar`)
	p.read(`(() => {
   // The scope is fixed over the page, so the Sessions page loading under it never moves its rows.
   window.focScope=LabRadar.scope({label:'Attention focus'});focScope.node.style.cssText='position:fixed;inset:0;z-index:1000;overflow:auto;background:#fff';document.body.appendChild(focScope.node);
   window.focBlips=['one','two'].map(id=>({id,sector:'alpha',label:id,sub:'Sub '+id,title:'Task '+id,state:'idle',r:0.6,tone:'warn',
     attention:'Waiting for input',attentionRank:0,attentionTone:'warn',card:()=>LabUtil.h('div',null,id)}));
   focScope.setOwnerItems(LabRadar.inboxRows(2,1));focScope.update(focBlips,[{key:'alpha',name:'Alpha'}],'Two sessions');
   window.focRows=()=>[...focScope.node.querySelectorAll('.radar-attention > *')];
   window.focNames=()=>focRows().map(r=>r.getAttribute('data-owner')||r.getAttribute('data-blip'));
   const panel=focScope.node.querySelector('.radar-panel');if(panel.hidden)focScope.node.querySelector('.radar-panel-toggle').click();
   return 'ok';
 })()`)
	p.waitFor(`focNames().join() === 'inbox,approvals,one,two' && !focScope.node.querySelector('.radar-panel').hidden`)
	// The Inbox row goes while the focus is on the last row: the row stays the same node, in the page, with the focus.
	p.read(`window.focTwo = focRows()[3]; focTwo.focus(); focScope.setOwnerItems(LabRadar.inboxRows(0,1)); 'ok'`)
	if got := p.read(`String(focNames().join() === 'approvals,one,two' && focRows()[2] === focTwo && document.activeElement === focTwo)`); got != "true" {
		t.Fatalf("removing the Inbox row moved the focus off the row after it: %s", p.read(`focNames().join() + ' ' + (document.activeElement && (document.activeElement.getAttribute('data-blip') || document.activeElement.tagName))`))
	}
	// A press held on the same row while the Approvals row goes and an Inbox row of the same height comes in its place still
	// clicks (the row does not move on the screen, so only taking it out of the page could drop the click): it selects its blip.
	p.pressAcross(`.radar-attention-item[data-blip="two"]`, `focScope.setOwnerItems(LabRadar.inboxRows(1,0))`)
	p.waitFor(`focNames().join() === 'inbox,one,two' && focRows()[2] === focTwo && focTwo.getAttribute('aria-pressed') === 'true'`)
	p.read(`focScope.stop();focScope.node.remove(); 'ok'`)
}
