'use strict';
let csrf='',busy=false,deleting=false;
let directoryRevision=0,nameReads;
const $=id=>document.getElementById(id);
const messages={invalid_credentials:'账号或密码不正确',rate_limited:'尝试过于频繁，请稍后再试',entitlement_required:'云服务已到期，请在桌面端续期',authentication_required:'登录已过期，请重新登录',csrf_required:'页面已过期，请刷新后重试',credentials_change_required:'请先在管理后台修改初始密码',gateway_web_offline:'电脑离线或尚未支持 Web 连接',gateway_online:'这台电脑已上线，无法删除。请在电脑端退出云账号后重试。',gateway_delete_pending:'这台电脑正在删除，请稍后刷新列表核对。'};
async function api(path,value,method=value===undefined?'GET':'POST',signal){
  const options={method,credentials:'same-origin',cache:'no-store',headers:{},signal};
  if(method!=='GET'&&method!=='HEAD')options.headers['X-CSRF-Token']=csrf;
  if(value!==undefined){options.headers['Content-Type']='application/json';options.body=JSON.stringify(value);}
  const response=await fetch('/_bridge/'+path,options);
  const data=await response.json();
  if(!response.ok){const error=Error(messages[data.code]||'暂时无法连接，请稍后重试');error.code=data.code;throw error;}
  return data;
}
function retireDirectory() {
  nameReads?.abort();
  nameReads = null;
  return ++directoryRevision;
}
async function resolveComputerNames(entries, revision, signal) {
  let next = 0;
  async function worker() {
    while (!signal.aborted && revision === directoryRevision && next < entries.length) {
      const {row, target} = entries[next++];
      const request = new AbortController();
      const cancel = () => request.abort();
      signal.addEventListener('abort', cancel, {once:true});
      const timeout = setTimeout(cancel, 8000);
      try {
        const response = await fetch('/d/' + encodeURIComponent(row.id) + '/api/auth', {
          credentials:'same-origin', cache:'no-store', redirect:'error',
          headers:{Accept:'application/json'}, signal:request.signal,
        });
        if (!response.ok) continue;
        const value = await response.json();
        const name = typeof value.computer?.name === 'string' ? value.computer.name.trim() : '';
        if (!signal.aborted && !request.signal.aborted && revision === directoryRevision &&
            value.authenticated === true && name && name.length <= 255 &&
            !/[\x00-\x1f\x7f-\x9f]/.test(name)) {
          target.textContent = name;
        }
      } catch (_) {
        // Optional display metadata never blocks the saved connection or changes its authority.
      } finally {
        clearTimeout(timeout);
        signal.removeEventListener('abort', cancel);
      }
    }
  }
  await Promise.all(Array.from({length:Math.min(4, entries.length)}, worker));
}
async function refresh(signal) {
  const revision = retireDirectory();
  const data = await api('gateways', undefined, 'GET', signal);
  if (revision !== directoryRevision) return;
  $('gateways').replaceChildren();
  $('entitlement').textContent = data.entitlement.active ? '' : '云服务尚未激活或已到期，请在桌面端兑换服务天数。';
  const entries = [];
  for (const row of data.gateways) {
    const item = $('gateway-template').content.cloneNode(true);
    const link = item.querySelector('.gateway-card');
    link.querySelector('.gateway-name').textContent = row.name;
    if (row.online && data.entitlement.active && row.name.trim().toLowerCase() === 'desktop') {
      entries.push({row, target:link.querySelector('.gateway-name')});
    }
    link.querySelector('.gateway-state').textContent = row.online
      ? data.entitlement.active ? '在线 · 可连接' : '在线 · 云服务待激活'
      : row.desktop_online ? '网页连接未就绪，请检查桌面端网页访问设置或版本' : '离线 · 请在电脑上启动网关';
    link.dataset.online = String(row.online);
    if (row.online && data.entitlement.active) link.href = '/d/' + encodeURIComponent(row.id) + '/';
    else link.setAttribute('aria-disabled', 'true');
    const remove = item.querySelector('.gateway-delete');
    remove.hidden = row.online !== false || row.desktop_online !== false;
    remove.disabled = deleting;
    remove.setAttribute('aria-label', '删除离线电脑“' + row.name + '”');
    remove.onclick = () => deleteGateway(row, remove, revision);
    $('gateways').append(item);
  }
  $('computer-count').textContent = String(data.gateways.length);
  $('empty').hidden = data.gateways.length !== 0;
  $('status').textContent = '';
  delete $('status').dataset.error;
  nameReads = new AbortController();
  void resolveComputerNames(entries, revision, nameReads.signal);
  return data;
}
async function deleteGateway(row, button, revision) {
  if (deleting || revision !== directoryRevision || button.hidden) return;
  if (!window.confirm('删除离线电脑“' + row.name + '”？\n\n该电脑将从云设备列表移除，原云接入和相关手机配对将失效。电脑上的聊天和文件会保留。')) return;
  deleting = true;
  $('refresh').disabled = $('logout').disabled = true;
  for (const control of $('gateways').querySelectorAll('.gateway-delete')) control.disabled = true;
  button.textContent = '删除中…';
  const request = new AbortController();
  const timeout = setTimeout(() => request.abort(), 15000);
  let confirmed = false, failure;
  try {
    try {
      const result = await api('gateways/' + encodeURIComponent(row.id), undefined, 'DELETE', request.signal);
      confirmed = result.deleted_gateway_id === row.id;
    } catch (error) {
      failure = error;
    }
    if (revision !== directoryRevision) return;
    // A lost DELETE response is reconciled by a read, never by replaying DELETE.
    const nextRevision = directoryRevision + 1;
    let data;
    const reload = new AbortController();
    const reloadTimeout = setTimeout(() => reload.abort(), 10000);
    try {
      data = await refresh(reload.signal);
    } catch (_) {
      if (nextRevision === directoryRevision) report(Error(confirmed
        ? '电脑已删除，但列表刷新失败，请刷新查看。' : '无法确认删除结果，请刷新电脑列表后核对。'));
      return;
    } finally {
      clearTimeout(reloadTimeout);
    }
    if (nextRevision !== directoryRevision || !data) return;
    if (failure?.code) {
      report(failure);
      return;
    }
    if (!data.gateways.some(item => item.id === row.id)) {
      $('status').textContent = '离线电脑已删除。';
    } else {
      report(Error('无法确认删除结果，请刷新电脑列表后核对。'));
    }
  } finally {
    clearTimeout(timeout);
    deleting = false;
    button.textContent = '删除';
    $('refresh').disabled = $('logout').disabled = false;
    for (const control of $('gateways').querySelectorAll('.gateway-delete')) control.disabled = false;
  }
}
async function start() {
  const revision = retireDirectory();
  const session = await api('session');
  if (revision !== directoryRevision) return;
  csrf = session.csrf;
  document.body.dataset.authenticated = String(session.authenticated);
  $('login').hidden = session.authenticated;
  $('computers').hidden = !session.authenticated;
  $('page-title').textContent = session.authenticated ? '选择一台电脑' : '连接你的电脑';
  $('page-description').textContent = session.authenticated
    ? '继续聊天、查看进度，处理待确认的操作。'
    : '使用与桌面客户端相同的云账号登录。';
  $('status').textContent = '';
  delete $('status').dataset.error;
  if (session.authenticated) {
    $('identity').textContent = session.login;
    await refresh();
  }
}
function report(error){$('status').textContent=error.message;$('status').dataset.error='true';}
$('login').onsubmit=async event=>{event.preventDefault();if(busy)return;busy=true;const button=event.target.querySelector('button');button.disabled=true;try{await api('login',{login:$('account').value,password:$('password').value});$('password').value='';await start();}catch(error){report(error);}finally{busy=false;button.disabled=false;}};
$('refresh').onclick=async()=>{if(deleting)return;const button=$('refresh');button.disabled=true;try{await refresh();}catch(error){report(error);}finally{button.disabled=false;}};
$('logout').onclick=async()=>{if(deleting)return;retireDirectory();try{await api('logout',{});await start();}catch(error){report(error);}};
window.addEventListener('pagehide', retireDirectory);
start().catch(report);
