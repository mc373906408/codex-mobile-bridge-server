'use strict';
const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm'),crypto=require('node:crypto');
const web=path.resolve(__dirname,'../../internal/api/web');
const user={id:'11111111-1111-4111-8111-111111111111',login:'client@example.test',expires_at:null};
function fixture(language='zh-CN',storage=new Map()){
  class Node {
    constructor(){this.events={};this.disabled=false;this.hidden=false;this.dataset={};this.value='';this.textContent='';this.open=false;this.children=[];}
    addEventListener(name,fn){this.events[name]=fn;}
    append(node){this.children.push(node);}
    replaceChildren(){this.children=[];}
    focus(){}
    showModal(){this.open=true;}
    close(){this.open=false;}
    reportValidity(){return true;}
  }
  const nodes=new Map(['topup-dialog','topup-form','topup-submit','topup-result','topup-resume','topup-close','topup-account','topup-expiry',
    'topup-accounts','topup-summary','topup-selection-result','topup-title','topup-days-field','topup-date-field','topup-help'].map(id=>[id,new Node()]));
  const form=nodes.get('topup-form');
  form.elements={days:new Node(),note:new Node(),mode:[new Node(),new Node()],target_date:new Node()};
  const calls=[],notices=[],texts=JSON.parse(fs.readFileSync(path.join(web,'locale_'+language+'.json'),'utf8'));
  let respond=async(_path,_method,input)=>({...input,account_id:user.id,expires_at:'2030-02-01T00:00:00Z'}),reloads=0,blocked=false;
  const context=vm.createContext({crypto,TextEncoder,sessionStorage:{getItem:key=>storage.get(key)||null,setItem:(key,value)=>{if(blocked)throw Error('blocked');storage.set(key,value);},removeItem:key=>storage.delete(key)}});
  vm.runInContext(fs.readFileSync(path.join(web,'topups.js'),'utf8'),context);
  const document={getElementById:id=>nodes.get(id),createElement:()=>new Node(),body:{dataset:{accountId:'test-admin'}}};
  const ui=context.createAdminTopups({document,t:(key,values={})=>texts[key].replace(/\{(\w+)\}/g,(_,k)=>values[k]??''),request:async(...args)=>{calls.push(args);return respond(...args);},notice:message=>notices.push(message),reload:async()=>reloads++,date:value=>value||texts.not_activated});
  return {ui,nodes,form,calls,notices,storage,texts,setResponse:fn=>respond=fn,blockStorage:()=>blocked=true,get reloads(){return reloads;},submit:()=>form.events.submit({preventDefault(){}})};
}
for(const language of ['zh-CN','en'])test('direct top-up names its account, defaults to 30 days and confirms the receipt in '+language,async()=>{
  const f=fixture(language);f.ui.open(user);assert.equal(f.form.elements.days.value,30);assert.match(f.nodes.get('topup-account').textContent,/client@example.test/);
  f.form.elements.days.value='7';f.form.elements.note.value=' support ';
  await f.submit();assert.equal(f.calls.length,1);assert.equal(f.calls[0][0],'/v1/admin/users/'+user.id+'/topups');assert.equal(f.calls[0][2].days,7);assert.equal(f.calls[0][2].note,'support');
  assert.equal(f.nodes.get('topup-dialog').open,false);assert.equal(f.reloads,1);assert.equal(f.storage.size,0);assert.match(f.notices[0],/7/);
});
test('a bulk top-up reviews each recipient, then recovers the exact batch after a partial receipt',async()=>{
  const other={id:'22222222-2222-4222-8222-222222222222',login:'other@example.test',expires_at:'2030-01-01'};
  const f=fixture();
  f.ui.open([user,other]);
  assert.deepEqual(f.nodes.get('topup-accounts').children.map(row=>row.textContent),[user.login,other.login]);
  f.form.elements.days.value='10';
  f.form.elements.days.events.input();
  assert.equal(f.nodes.get('topup-summary').textContent,'共 2 人，每人增加 10 天');
  const receipt=target=>({...target,days:10,expires_at:'2030-01-11T00:00:00Z'});
  f.setResponse(async(path,method,body)=>({topups:[receipt(body.targets[0])]}));
  await f.submit();
  assert.equal(f.calls.length,1);
  const [path,method,body]=f.calls[0];
  assert.equal(path,'/v1/admin/users/topups');
  assert.equal(method,'POST');
  assert.equal(body.days,10);
  assert.equal(body.targets.length,2);
  assert.notEqual(body.targets[0].request_id,body.targets[1].request_id);
  assert.equal(f.nodes.get('topup-result').textContent,f.texts.topup_uncertain);
  const next=fixture('en',f.storage);
  next.nodes.get('topup-resume').events.click();
  assert.equal(next.form.elements.days.disabled,true);
  next.setResponse(async(path,method,body)=>({topups:body.targets.map(receipt)}));
  await next.submit();
  assert.equal(JSON.stringify(next.calls),JSON.stringify(f.calls));
  assert.equal(next.storage.size,0);
  assert.equal(next.reloads,1);
  assert.equal(next.nodes.get('topup-selection-result').textContent,'Added 10 days each to 2 accounts.');
});
test('target date previews the Beijing cutoff and confirms server decisions after a lost response',async()=>{
  const second={id:'22222222-2222-4222-8222-222222222222',login:'other@example.test',expires_at:'2035-02-28T15:59:59Z'};
  const third={id:'33333333-3333-4333-8333-333333333333',login:'later@example.test',expires_at:'2035-03-01T00:00:01+08:00'};
  const f=fixture();
  f.ui.open([user,second,third]);
  const {mode,target_date,days}=f.form.elements;
  mode.value='date';mode[1].events.change();
  assert.equal(days.disabled,true);
  assert.equal(target_date.disabled,false);
  target_date.value='2035-02-28';target_date.events.input();
  assert.equal(f.nodes.get('topup-summary').textContent,'预计补齐 1 人，跳过 2 人');
  f.setResponse(async()=>{throw Error('lost response');});
  await f.submit();
  const body=f.calls[0][2];
  assert.equal(body.target_date,'2035-02-28');
  assert.equal('days' in body,false);
  const next=fixture('zh-CN',f.storage);
  next.nodes.get('topup-resume').events.click();
  assert.equal(next.form.elements.mode.value,'date');
  assert.equal(next.form.elements.target_date.disabled,true);
  assert.equal(next.form.elements.target_date.value,body.target_date);
  next.setResponse(async(path,method,request)=>({topups:request.targets.map((target,i)=>({
    ...target,target_date:request.target_date,previous_expires_at:i===2?third.expires_at:null,
    expires_at:i===2?third.expires_at:second.expires_at,skipped:i===2
  }))}));
  await next.submit();
  assert.equal(JSON.stringify(next.calls),JSON.stringify(f.calls));
  assert.match(next.notices[0],/2 人.*2035-02-28.*跳过 1 人/);
  assert.equal(next.storage.size,0);
});
test('uncertain top-up survives a reload and an explicit retry uses exactly the same request',async()=>{
  const f=fixture();f.ui.open(user);f.setResponse(async()=>{throw Error('lost response');});await f.submit();
  assert.equal(f.form.elements.days.disabled,true);assert.equal(f.nodes.get('topup-dialog').open,true);
  const next=fixture('en',f.storage);assert.equal(next.nodes.get('topup-resume').hidden,false);next.nodes.get('topup-resume').events.click();await next.submit();
  assert.deepEqual(JSON.parse(JSON.stringify(next.calls[0])),JSON.parse(JSON.stringify(f.calls[0])));assert.equal(next.storage.size,0);
});
test('pending submission blocks duplicates, edits and closing, then rejects an unrelated receipt',async()=>{
  const f=fixture();let finish;f.setResponse(()=>new Promise(resolve=>finish=resolve));f.ui.open(user);const pending=f.submit();await f.submit();
  assert.equal(f.calls.length,1);assert.equal(f.nodes.get('topup-close').disabled,true);assert.equal(f.form.elements.days.disabled,true);
  finish({account_id:'other-account',request_id:f.calls[0][2].request_id,days:30,expires_at:'2030-01-01'});await pending;
  assert.equal(f.storage.size,1);assert.equal(f.nodes.get('topup-dialog').open,true);assert.equal(f.reloads,0);
});
test('invalid days or blocked session storage never submit a top-up',async()=>{
  const f=fixture();f.ui.open(user);
  for(const value of ['0','-1','3651','1.5']){f.form.elements.days.value=value;await f.submit();}
  assert.equal(f.calls.length,0);f.form.elements.days.value='30';f.blockStorage();await f.submit();assert.equal(f.calls.length,0);
  assert.equal(f.nodes.get('topup-result').textContent,f.texts.topup_storage_failed);
});
