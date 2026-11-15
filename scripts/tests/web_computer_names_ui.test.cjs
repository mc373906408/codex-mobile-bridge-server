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
    append(fragment){this.children.push(fragment.link);}
    setAttribute(name,value){this[name]=value;}
    querySelector(selector){return this[selector];}
  }
  const ids=['gateways','entitlement','computer-count','empty','status','login','computers','page-title','page-description','identity','account','password','refresh','logout'];
  const nodes=new Map(ids.map(id=>[id,new Node()]));
  nodes.set('gateway-template',{content:{cloneNode(){const link=new Node();link['.gateway-name']=new Node();link['.gateway-state']=new Node();return {link,querySelector:selector=>selector==='.gateway-card'?link:null};}}});
  const requests=[],listeners=new Map(),timers=new Map();
  let timerId=0,signedIn=true,currentRows=rows,entitlement=active;
  const context=vm.createContext({
    document:{getElementById:id=>nodes.get(id),body:{dataset:{}}},
    window:{addEventListener:(event,fn)=>listeners.set(event,fn)},
    AbortController,encodeURIComponent,
    setTimeout:(fn,ms)=>{const id=++timerId;timers.set(id,{fn,ms});return id;},
    clearTimeout:id=>timers.delete(id),
    fetch:async(url,options={})=>{
      requests.push({url,options});
      let value;
      if(url==='/_bridge/session')value={authenticated:signedIn,login:'synthetic@example.test',csrf:'synthetic-csrf'};
      else if(url==='/_bridge/gateways')value={gateways:currentRows,entitlement:{active:entitlement}};
      else if(url==='/_bridge/logout'){signedIn=false;value={logged_out:true};}
      else return read(url,options).then(value=>({ok:true,json:async()=>value}));
      return {ok:true,json:async()=>value};
    },
  });
  vm.runInContext(source,context);
  await tick();
  return {nodes,requests,timers,
    names:()=>nodes.get('gateways').children.map(link=>link['.gateway-name'].textContent),
    links:()=>nodes.get('gateways').children.map(link=>link.href),
    reads:()=>requests.filter(call=>call.url.startsWith('/d/')),
    refresh:()=>nodes.get('refresh').onclick(),
    logout:()=>nodes.get('logout').onclick(),
    pagehide:()=>listeners.get('pagehide')(),
    setRows:rows=>{currentRows=rows;},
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
