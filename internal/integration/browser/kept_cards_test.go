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
