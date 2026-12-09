'use strict';
const test=require('node:test'),assert=require('node:assert/strict');
const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
const source=fs.readFileSync(path.resolve(__dirname,'../../internal/api/web/web_client.js'),'utf8');
const tick=()=>new Promise(resolve=>setImmediate(resolve));
function deferred(){let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no;});return {promise,resolve,reject};}
function gateway(id,values={}){return {id,name:'Desktop',online:true,desktop_online:true,...values};}
function auth(name){return {authenticated:true,computer:{name}};}

async function fixture(rows,read=async()=>auth('Host'),active=true){
  class Node{
    constructor(){this.dataset={};this.children=[];this.textContent='';this.hidden=false;this.value='';}
    replaceChildren(){this.children=[];}
    append(fragment){fragment.link.removeButton=fragment.remove;this.children.push(fragment.link);}
    setAttribute(name,value){this[name]=value;}
    querySelector(selector){return this[selector];}
    querySelectorAll(selector){return selector==='.gateway-delete'?this.children.map(link=>link.removeButton):[];}
  }
  const ids=['gateways','entitlement','computer-count','empty','status','login','computers','page-title','page-description','identity','account','password','refresh','logout'];
  const nodes=new Map(ids.map(id=>[id,new Node()]));
  nodes.set('gateway-template',{content:{cloneNode(){const link=new Node(),remove=new Node();link['.gateway-name']=new Node();link['.gateway-state']=new Node();return {link,remove,querySelector:selector=>selector==='.gateway-card'?link:selector==='.gateway-delete'?remove:null};}}});
  const requests=[],listeners=new Map(),timers=new Map();
  let timerId=0,signedIn=true,currentRows=rows,entitlement=active;
  let readDirectory=()=>({gateways:currentRows,entitlement:{active:entitlement}});
  let confirms=true,deleteRequest=async id=>{currentRows=currentRows.filter(row=>row.id!==id);return {deleted_gateway_id:id};};
  const confirmations=[];
  const context=vm.createContext({
    document:{getElementById:id=>nodes.get(id),body:{dataset:{}}},
    window:{addEventListener:(event,fn)=>listeners.set(event,fn),confirm:text=>{confirmations.push(text);return confirms;}},
    AbortController,encodeURIComponent,
    setTimeout:(fn,ms)=>{const id=++timerId;timers.set(id,{fn,ms});return id;},
    clearTimeout:id=>timers.delete(id),
    fetch:async(url,options={})=>{
      requests.push({url,options});
      let value;
      if(url==='/_bridge/session')value={authenticated:signedIn,login:'synthetic@example.test',csrf:'synthetic-csrf'};
      else if(url==='/_bridge/gateways')value=await readDirectory(options);
      else if(url==='/_bridge/logout'){signedIn=false;value={logged_out:true};}
      else if(url.startsWith('/_bridge/gateways/')&&options.method==='DELETE'){
        value=await deleteRequest(decodeURIComponent(url.slice('/_bridge/gateways/'.length)),options);
        return {ok:!value.code,json:async()=>value};
      }
      else return read(url,options).then(value=>({ok:true,json:async()=>value}));
      return {ok:true,json:async()=>value};
    },
  });
  vm.runInContext(source,context);
  await tick();
  return {nodes,requests,timers,confirmations,
    names:()=>nodes.get('gateways').children.map(link=>link['.gateway-name'].textContent),
    links:()=>nodes.get('gateways').children.map(link=>link.href),
    reads:()=>requests.filter(call=>call.url.startsWith('/d/')),
    refresh:()=>nodes.get('refresh').onclick(),
    logout:()=>nodes.get('logout').onclick(),
    pagehide:()=>listeners.get('pagehide')(),
    setRows:rows=>{currentRows=rows;},
    setConfirm:value=>{confirms=value;},
    setDelete:handler=>{deleteRequest=handler;},
    setDirectory:handler=>{readDirectory=handler;},
    deletes:()=>requests.filter(call=>call.options.method==='DELETE'),
    deleteButtons:()=>nodes.get('gateways').children.map(link=>link.removeButton),
    remove:index=>nodes.get('gateways').children[index].removeButton.onclick(),
  };
}

test('two saved Desktop cards show their own authenticated system names without navigation',async()=>{
  const result=deferred();
  const f=await fixture([gateway('one'),gateway('two')],async(url)=>{await result.promise;return auth(url.includes('/one/')?'OFFICE-PC':'Mac.local');});
  assert.deepEqual(f.names(),['Desktop','Desktop']);
  assert.deepEqual(f.links(),['/d/one/','/d/two/']);
  assert.equal(f.nodes.get('status').textContent,'');
  result.resolve();await tick();
  assert.deepEqual(f.names(),['OFFICE-PC','Mac.local']);
  for(const {url,options} of f.reads()){
    assert.match(url,/^\/d\/(one|two)\/api\/auth$/);
    assert.equal(options.credentials,'same-origin');assert.equal(options.cache,'no-store');
    assert.equal(options.redirect,'error');assert.equal(options.method,undefined);assert.equal(options.body,undefined);
    assert.equal(options.headers.Authorization,undefined);assert.equal(options.headers['X-CSRF-Token'],undefined);
  }
  assert.equal(f.requests.filter(r=>r.options.method==='POST').length,0);
});

test('custom names, offline computers and expired cloud accounts do not trigger name reads',async()=>{
  const f=await fixture([gateway('custom',{name:'My desk'}),gateway('offline',{online:false}),gateway('direct',{online:false,desktop_online:true})]);
  assert.equal(f.reads().length,0);assert.deepEqual(f.names(),['My desk','Desktop','Desktop']);
  const expired=await fixture([gateway('expired')],async()=>auth('Host'),false);
  assert.equal(expired.reads().length,0);assert.equal(expired.links()[0],undefined);
});

test('failed or unauthenticated metadata keeps the existing names and connection links',async()=>{
  const f=await fixture([gateway('one'),gateway('two')],async(url)=>{
    if(url.includes('/one/'))throw Error('offline');
    return {...auth('Untrusted'),authenticated:false};
  });
  assert.deepEqual(f.names(),['Desktop','Desktop']);assert.deepEqual(f.links(),['/d/one/','/d/two/']);
  assert.equal(f.nodes.get('status').textContent,'');assert.equal(f.timers.size,0);
});

test('name discovery limits concurrent requests and aborts each slow lookup',async()=>{
  const pending=[];
  const f=await fixture(Array.from({length:7},(_,i)=>gateway(String(i))),(_url,options)=>new Promise((_yes,no)=>{
    pending.push(options.signal);
    options.signal.addEventListener('abort',()=>no(Error('aborted')),{once:true});
  }));
  assert.equal(f.reads().length,4);assert.equal(f.timers.size,4);
  const firstTimers=[...f.timers.values()];assert.ok(firstTimers.every(timer=>timer.ms===8000));
  for(const timer of firstTimers)timer.fn();await tick();
  assert.ok(pending.slice(0,4).every(signal=>signal.aborted));assert.equal(f.reads().length,7);
  f.pagehide();await tick();assert.ok(pending.every(signal=>signal.aborted));assert.equal(f.timers.size,0);
  assert.equal(f.nodes.get('computer-count').textContent,'7');
});

for(const action of ['refresh','logout','pagehide'])test('late names cannot repaint a retired directory after '+action,async()=>{
  const reply=deferred();
  const f=await fixture([gateway('one')],()=>reply.promise);
  const old=f.nodes.get('gateways').children[0]['.gateway-name'];
  if(action==='refresh'){f.setRows([gateway('one',{name:'Updated directory'})]);await f.refresh();}
  else if(action==='logout')await f.logout();
  else f.pagehide();
  assert.equal(f.reads()[0].options.signal.aborted,true);
  reply.resolve(auth('Stale system name'));await tick();
  assert.equal(old.textContent,'Desktop');
  if(action==='refresh')assert.deepEqual(f.names(),['Updated directory']);
  if(action==='logout')assert.equal(f.nodes.get('computers').hidden,true);
});

test('invalid text is rejected and HTML-like names are assigned as plain text',async()=>{
  const names=['   ','invalid\nname','x'.repeat(256),'<img src=x onerror=alert(1)>'];
  const f=await fixture(names.map((_,i)=>gateway(String(i))),async(url)=>auth(names[Number(url.split('/')[2])]));
  assert.deepEqual(f.names(),['Desktop','Desktop','Desktop',names[3]]);
  assert.ok(f.nodes.get('gateways').children.every(link=>link['.gateway-name'].children.length===0));
});

test('only a definitively offline desktop has a delete action',async()=>{
  const f=await fixture([gateway('offline',{online:false,desktop_online:false}),gateway('online'),
    gateway('web-disabled',{online:false,desktop_online:true}),gateway('unknown',{online:false,desktop_online:undefined})]);
  assert.deepEqual(f.deleteButtons().map(button=>button.hidden),[false,true,true,true]);
  for(const index of [1,2,3])await f.remove(index);
  assert.equal(f.deletes().length,0);assert.equal(f.confirmations.length,0);
});

test('deletion requires confirmation and uses scoped CSRF DELETE once',async()=>{
  const f=await fixture([gateway('offline',{name:'Old laptop',online:false,desktop_online:false}),gateway('keep',{name:'Current laptop'})]);
  f.setConfirm(false);await f.remove(0);
  assert.equal(f.deletes().length,0);assert.equal(f.nodes.get('computer-count').textContent,'2');
  f.setConfirm(true);await f.remove(0);
  assert.equal(f.deletes().length,1);
  const {url,options}=f.deletes()[0];
  assert.equal(url,'/_bridge/gateways/offline');assert.equal(options.credentials,'same-origin');
  assert.equal(options.headers['X-CSRF-Token'],'synthetic-csrf');assert.equal(options.body,undefined);
  assert.match(f.confirmations[1],/Old laptop/);assert.match(f.confirmations[1],/手机配对将失效/);
  assert.deepEqual(f.names(),['Current laptop']);assert.equal(f.nodes.get('computer-count').textContent,'1');
  assert.equal(f.nodes.get('status').textContent,'离线电脑已删除。');
});

test('deleting the last offline computer shows the empty state',async()=>{
  const f=await fixture([gateway('last',{online:false,desktop_online:false})]);
  await f.remove(0);
  assert.equal(f.nodes.get('empty').hidden,false);assert.equal(f.nodes.get('computer-count').textContent,'0');
});

test('an in-flight deletion disables duplicate actions, refresh and logout',async()=>{
  const pending=deferred();
  const f=await fixture([gateway('one',{online:false,desktop_online:false}),gateway('two',{online:false,desktop_online:false})]);
  f.setDelete(()=>pending.promise);
  const deletion=f.remove(0);
  assert.ok(f.deleteButtons().every(button=>button.disabled));
  assert.equal(f.nodes.get('refresh').disabled,true);assert.equal(f.nodes.get('logout').disabled,true);
  await f.remove(0);await f.remove(1);await f.refresh();await f.logout();
  assert.equal(f.deletes().length,1);assert.equal(f.confirmations.length,1);
  f.setRows([gateway('two',{online:false,desktop_online:false})]);
  pending.resolve({deleted_gateway_id:'one'});await deletion;
  assert.equal(f.nodes.get('refresh').disabled,false);assert.equal(f.nodes.get('logout').disabled,false);
  assert.equal(f.deleteButtons()[0].disabled,false);
});

test('a desktop that reconnects is preserved and refreshed after a conflict',async()=>{
  const f=await fixture([gateway('one',{online:false,desktop_online:false})]);
  f.setDelete(async()=>{f.setRows([gateway('one')]);return {code:'gateway_online'};});
  await f.remove(0);
  assert.equal(f.deletes().length,1);assert.equal(f.deleteButtons()[0].hidden,true);
  assert.match(f.nodes.get('status').textContent,/已上线，无法删除/);
  assert.equal(f.nodes.get('status').dataset.error,'true');
});

test('an explicit CSRF rejection is not mistaken for successful deletion after an account change',async()=>{
  const f=await fixture([gateway('one',{online:false,desktop_online:false})]);
  f.setDelete(async()=>{f.setRows([]);return {code:'csrf_required'};});
  await f.remove(0);
  assert.equal(f.deletes().length,1);assert.match(f.nodes.get('status').textContent,/页面已过期/);
  assert.equal(f.nodes.get('status').dataset.error,'true');
});

for(const removed of [false,true])test('unknown DELETE outcome reconciles by read without replay: removed='+removed,async()=>{
  const row=gateway('one',{online:false,desktop_online:false});
  const f=await fixture([row]);
  f.setDelete(async()=>{if(removed)f.setRows([]);throw Error('network lost');});
  await f.remove(0);
  assert.equal(f.deletes().length,1);
  assert.equal(f.requests.filter(call=>call.url==='/_bridge/gateways').length,2);
  assert.match(f.nodes.get('status').textContent,removed?/已删除/:/无法确认删除结果/);
});

test('a late deletion response cannot repaint a retired page',async()=>{
  const pending=deferred();
  const f=await fixture([gateway('one',{online:false,desktop_online:false})]);
  f.setDelete(()=>pending.promise);
  const deletion=f.remove(0);f.pagehide();pending.resolve({deleted_gateway_id:'one'});await deletion;
  assert.equal(f.requests.filter(call=>call.url==='/_bridge/gateways').length,1);
  assert.equal(f.nodes.get('status').textContent,'');
});

test('delete timeout still reconciles by a fresh read and unlocks controls',async()=>{
  const f=await fixture([gateway('one',{online:false,desktop_online:false})]);
  f.setDelete((_id,options)=>new Promise((_yes,no)=>options.signal.addEventListener('abort',()=>no(Error('timeout')))));
  const deletion=f.remove(0);
  [...f.timers.values()].find(timer=>timer.ms===15000).fn();
  await deletion;
  assert.equal(f.deletes().length,1);assert.match(f.nodes.get('status').textContent,/无法确认删除结果/);
  assert.equal(f.nodes.get('refresh').disabled,false);assert.equal(f.nodes.get('logout').disabled,false);
  assert.equal(f.timers.size,0);
});

test('list reconciliation has its own deadline after a confirmed deletion',async()=>{
  const f=await fixture([gateway('one',{online:false,desktop_online:false})]);
  f.setDelete(async()=>{
    f.setDirectory(options=>new Promise((_yes,no)=>options.signal.addEventListener('abort',()=>no(Error('read timeout')))));
    return {deleted_gateway_id:'one'};
  });
  const deletion=f.remove(0);await tick();
  [...f.timers.values()].find(timer=>timer.ms===10000).fn();await deletion;
  assert.equal(f.deletes().length,1);assert.match(f.nodes.get('status').textContent,/已删除，但列表刷新失败/);
  assert.equal(f.nodes.get('refresh').disabled,false);assert.equal(f.nodes.get('logout').disabled,false);
  assert.equal(f.timers.size,0);
});
