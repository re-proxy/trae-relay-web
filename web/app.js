'use strict';
const $=id=>document.getElementById(id);
const el=(tag,text,cls)=>{const x=document.createElement(tag);if(text!==undefined)x.textContent=text;if(cls)x.className=cls;return x};
const PAGES=[
{id:'accounts',label:'账号',path:'/',desc:'账号健康、剩余积分与每日签到'},
{id:'models',label:'模型',path:'/models',desc:'上游模型目录与客户端别名'},
{id:'keys',label:'API 接入',path:'/keys',desc:'客户端密钥与 Base URL'},
{id:'usage',label:'使用记录',path:'/usage',desc:'最近 500 次请求'}
];
const PAGE_ALIAS={'/accounts':'/','/access':'/keys'};
let S=null,attempt='',authorization=null,pinnedKey='';
let sessionVersion=0,interactionDepth=0,uiRevision=0,lastStateUpdate=0,lastBalanceAttempt=0,statePollError='',balancePollError='',renderedPageData='',renderedPath='';
const accountMore=new Set();

function currentPage(){const p=PAGE_ALIAS[location.pathname]||location.pathname;return PAGES.find(x=>x.path===p)||PAGES[0];}
function endpoint(){return location.origin+'/v1';}
let noticeTimer;
function notice(text){const n=$('notice');n.textContent=text;n.hidden=false;clearTimeout(noticeTimer);noticeTimer=setTimeout(()=>{n.hidden=true;},5000);}
function fmt(v){return v===undefined||v===null?'—':Number(v).toLocaleString();}
function clock(iso){return iso?new Date(iso).toLocaleString():'';}
function localDay(){const d=new Date();return d.getFullYear()+String(d.getMonth()+1).padStart(2,'0')+String(d.getDate()).padStart(2,'0');}
function checkinLabel(a){if(a.checkin_day!==localDay())return {text:'今日未签到',cls:''};switch(a.checkin_result){case 0:return {text:'今日已签到，积分已入账',cls:'green'};case 1:return {text:'今日已签到',cls:'green'};case -2:return {text:'账号不支持签到',cls:''};case -3:return {text:'已提交，积分确认中',cls:''};default:return {text:'签到失败，稍后重试',cls:'warn'};}}

async function api(path,body,signal){const res=await fetch('/admin/'+path,{method:body===undefined?'GET':'POST',headers:body===undefined?{}:{'Content-Type':'application/json'},body:body===undefined?undefined:JSON.stringify(body),credentials:'same-origin',signal});const data=await res.json().catch(()=>({}));if(!res.ok){if(res.status===401)showLogin();throw Error(data.error?.message||'请求失败');}return data;}
async function action(fn){interactionDepth++;uiRevision++;try{await fn();}catch(e){notice(e.message);}finally{interactionDepth--;if(S&&!document.hidden)poller.wake();}}
function button(text,fn,cls){const b=el('button',text,cls);b.onclick=()=>action(async()=>{b.disabled=true;try{await fn();}finally{b.disabled=false;}});return b;}
function iconButton(text,label,fn){const b=button(text,fn,'icon');b.title=label;b.setAttribute('aria-label',label);return b;}
function link(text,path){const a=el('a',text);a.href=path;a.onclick=go;return a;}

function go(event){const a=event.currentTarget;if(event.metaKey||event.ctrlKey||event.shiftKey||event.altKey)return;event.preventDefault();if(a.pathname===location.pathname){render();return;}history.pushState({},'',a.pathname);render();}

function showLogin(){sessionVersion++;poller.stop();lastBalanceAttempt=0;statePollError='';balancePollError='';modelDrafts.clear();modelProbes.clear();modelExpanded.clear();modelView.intelligence=null;accountMore.clear();S=null;attempt='';authorization=null;pinnedKey='';const p=$('password'),c=$('callback');if(p)p.value='';if(c)c.value='';render();}
async function refresh(){const version=sessionVersion;const next=await api('state');if(version!==sessionVersion)return;S=next;lastStateUpdate=Date.now();statePollError='';render();if(!document.hidden)poller.start();}

/* ---------- automatic refresh ---------- */
function canAutoRender(){
const content=$('content');
const page=currentPage().id;
if((page==='accounts'&&authorization)||(page==='keys'&&pinnedKey)||(page==='models'&&modelDrafts.size)||interactionDepth||content.contains(document.activeElement))return false;
return !Array.from(content.querySelectorAll('.keyForm input')).some(input=>input.value.trim());
}
function pageData(state,page){if(page==='accounts')return [state.accounts,state.checkin_enabled,state.checkin_at,state.account_mode,state.in_flight,state.max_concurrent];if(page==='models')return [state.models,state.settings,state.efficiency_enabled,state.efficiency];if(page==='keys')return state.keys;return state.usage;}
async function autoRefresh(signal){
const version=sessionVersion,revision=uiRevision;
if(S.accounts.some(account=>account.enabled)&&Date.now()-lastBalanceAttempt>=60000){
lastBalanceAttempt=Date.now();
try{const result=await api('balance/refresh',{},signal);lastBalanceAttempt=balanceCheckedAt(result);balancePollError=result.complete?'':'部分账号余额未提供，查看账号详情';}
catch(error){if(signal.aborted)throw error;balancePollError='余额更新失败：'+error.message;}
}
const next=await api('state',undefined,signal);
if(signal.aborted||version!==sessionVersion||revision!==uiRevision||!S)return;
const page=currentPage().id;
const changed=renderedPageData!==JSON.stringify(pageData(next,page));
const efficiencyChanged=page==='models'&&JSON.stringify(S.efficiency)!==JSON.stringify(next.efficiency);
S=next;lastStateUpdate=Date.now();statePollError='';
if(changed&&canAutoRender())render();
else{
if(efficiencyChanged){
const previous=$('content').querySelector('.efficiencyPanel');
if(previous){
const sliderFocused=document.activeElement===$('minimum-intelligence');
previous.replaceWith(efficiencyPanel(next.efficiency));
if(sliderFocused)$('minimum-intelligence')?.focus({preventScroll:true});
}
}
renderService();
}
}
const poller=new ConsolePoller({enabled:()=>!!S&&!document.hidden&&!interactionDepth,run:autoRefresh,onError:error=>{if(S){statePollError='信息更新失败：'+error.message;renderService();}}});
document.addEventListener('visibilitychange',()=>{if(document.hidden)poller.stop();else if(S)poller.wake();});
window.addEventListener('online',()=>{if(S&&!document.hidden)poller.wake();});
window.addEventListener('pagehide',()=>poller.stop());
window.addEventListener('pageshow',()=>{if(S&&!document.hidden)poller.wake();});

/* ---------- page furniture ---------- */
function pageHead(page,extra,actions){const head=el('header',undefined,'pageHead'),title=el('div');title.append(el('h1',page.label),el('p',page.desc+(extra?' · '+extra:'')));const box=el('div',undefined,'pageActions');for(const a of actions)box.append(a);head.append(title,box);return head;}
function emptyBox(title,text,steps){const box=el('section',undefined,'empty');box.append(el('h2',title),el('p',text));if(steps){const ol=el('ol');for(const s of steps)ol.append(el('li',s));box.append(ol);}return box;}
function fact(label,value,note,cls){const d=el('div');d.append(el('dt',label),el('dd',value,cls));if(note)d.append(el('p',note,'factNote'));return d;}

/* ---------- accounts ---------- */
const ACCOUNT_MODES=[
{id:'failover',label:'耗尽后切换',hint:'按下方顺序优先使用第一个账号；它积分耗尽、凭据失效或被限流时自动切到下一个，恢复后再回到队首。'},
{id:'balance',label:'负载均衡',hint:'每次请求在全部启用账号间轮流分发，适合把并发摊到多个账号上。'}
];
function poolMode(){return S&&S.account_mode==='balance'?'balance':'failover';}
function isCooling(a){return !!a.cooling_until&&new Date(a.cooling_until).getTime()>Date.now();}
function relativeTime(value){if(!value)return '';const time=new Date(value);if(Number.isNaN(time.getTime()))return '';const seconds=(Date.now()-time.getTime())/1000;if(seconds<60)return '刚刚';if(seconds<3600)return Math.floor(seconds/60)+' 分钟前';if(seconds<86400)return Math.floor(seconds/3600)+' 小时前';return time.toLocaleDateString();}
function enabledAccounts(s){return s.accounts.filter(a=>a.enabled);}
function dispatchState(s){
const mode=poolMode(),enabled=enabledAccounts(s),healthy=enabled.filter(a=>!a.exhausted&&!isCooling(a));
return {mode,enabled,healthy,cooling:enabled.filter(isCooling).length,drained:enabled.filter(a=>a.exhausted).length,current:mode==='failover'?(healthy[0]||enabled[0]||null):null};
}
function dispatchPanel(s){
const state=dispatchState(s),box=el('section',undefined,'panel dispatchPanel'),head=el('div',undefined,'panelHead'),info=el('div');
info.append(el('h2','调度'),el('p',ACCOUNT_MODES.find(item=>item.id===state.mode).hint,'panelHint'));
const group=el('div',undefined,'modeSwitch');group.setAttribute('role','group');group.setAttribute('aria-label','多账号模式');
for(const item of ACCOUNT_MODES){
const b=el('button',item.label);
b.type='button';b.title=item.hint;
b.setAttribute('aria-pressed',String(item.id===state.mode));
if(item.id===state.mode)b.className='on';
b.onclick=()=>action(async()=>{
if(poolMode()===item.id)return;
await api('account-mode',{mode:item.id});
await refresh();
const count=S?enabledAccounts(S).length:0;
notice('已切换为「'+item.label+'」'+(count>1?'':'，当前只有 '+count+' 个启用账号，效果要再启用一个账号才明显'));
});
group.append(b);
}
head.append(info,group);
const stats=el('dl',undefined,'dispatchStats');
const add=(label,value)=>{
const d=el('div');d.append(el('dt',label),el('dd',String(value)));stats.append(d);
};
add(state.mode==='failover'?'当前接管':'账号池',state.mode==='failover'?(state.current?state.current.name:'—'):state.enabled.length+' 个启用');
add('健康',state.healthy.length);
add('冷却',state.cooling);
add('耗尽',state.drained);
add('进行中',s.in_flight||0);
box.append(head,stats);
let note='';
if(!state.enabled.length)note='没有启用的账号，请求会返回 503 no_enabled_account。';
else if(state.enabled.length===1)note='只启用了一个账号，两种模式暂时没有区别；再启用一个账号才会接管或分流。';
else if(!state.healthy.length)note=state.cooling? '所有账号正在限流冷却，新请求会直接使用其中一个，不会等待。' : '所有启用账号都已标记耗尽，请求仍会按顺序尝试并返回账号自身的错误。';
else if(state.drained)note='已耗尽的账号排在最后兜底，恢复余额或点「恢复调度」后回到轮转。';
if(note)box.append(el('p',note,'panelNote'));
if(state.drained){
const actions=el('div',undefined,'panelActions');
actions.append(button('清除 '+state.drained+' 个耗尽标记',async()=>{
if(!confirm('清除这 '+state.drained+' 个账号的「耗尽」标记？它们会立即重新参与转发，若余额仍为 0 会被再次标记。'))return;
const r=await api('account',{action:'recover-all'});
await refresh();
notice('已恢复 '+r.recovered+' 个账号');
},'ghost'));
box.append(actions);
}
return box;
}
function accountsPage(page){
const s=S,root=el('div',undefined,'page');
root.append(pageHead(page,`${s.accounts.length} 个账号 · ${enabledAccounts(s).length} 个启用`,[button('刷新',refresh),button('＋ 添加账号',startLogin,'primary')]));
if(!s.accounts.length)root.append(emptyBox('还没有账号','添加账号并完成官方授权，这条中继才开始转发请求。',['点击「添加账号」，在打开的页面完成 Trae 官方登录','登录后浏览器会跳到本机回调地址，复制地址栏里的完整 URL','粘贴回来提交，凭据加密保存在服务器']));
else root.append(dispatchPanel(s),accountsSection(s));
if(authorization)root.append(authPanel());
return root;
}
function accountsSection(s){
const shown=enabledAccounts(s).length,section=el('section',undefined,'sectionBlock'),head=el('div',undefined,'sectionHead');
head.append(el('h2','账号'),el('span',`${s.accounts.length} 个 · ${shown} 个启用`,'sectionMeta'));
const grid=el('div',undefined,'accountGrid');
s.accounts.forEach((a,i)=>grid.append(accountCard(a,s,i)));
section.append(head,grid);
return section;
}
function accountCard(a,s,index){
const failover=poolMode()==='failover',cooling=isCooling(a),enabledCount=enabledAccounts(s).length,busy=s.in_flight||0;
const card=el('article',undefined,'accountCard'+(a.enabled?'':' off'));
const head=el('div',undefined,'accountHead'),identity=el('div'),avatar=el('span',a.name.slice(0,1).toUpperCase(),'avatar'),title=el('div');
title.append(el('strong',a.name),el('small',a.scope==='saas'?'企业 SaaS · '+a.tenant_name:'TRAE CN / 个人账号'));
identity.className='identity';identity.append(avatar,title);
const badges=el('div',undefined,'accountBadges');
if(a.exhausted)badges.append(el('span',a.exhaust_reason==='auth_failed'?'凭据失效':'积分耗尽','pill bad'));
else if(cooling){const badge=el('span','限流冷却','pill');badge.title='上游限流，'+new Date(a.cooling_until).toLocaleTimeString()+' 后重新参与轮转';badges.append(badge);}
badges.append(el('span',a.enabled?'已启用':'未启用',a.enabled?'pill active':'pill'));
head.append(identity,badges);card.append(head);
if(failover&&s.accounts.length>1){
const bar=el('div',undefined,'priorityBar');
bar.append(el('span','优先级 '+(index+1),'priorityIndex'));
if(index>0){
bar.append(iconButton('↑','提升 '+a.name+' 的优先级',async()=>{await api('account',{id:a.id,action:'move',delta:-1});await refresh();}));
bar.append(iconButton('⇤','设为队首',async()=>{await api('account',{id:a.id,action:'top'});await refresh();notice(a.name+' 已设为队首');}));
}
if(index<s.accounts.length-1)bar.append(iconButton('↓','降低 '+a.name+' 的优先级',async()=>{await api('account',{id:a.id,action:'move',delta:1});await refresh();}));
card.append(bar);
}
const facts=el('dl',undefined,'facts');
facts.append(fact('账号连通性',a.check?(a.check.ok?'连接正常':'验证失败'):'尚未验证',a.check?(a.check.ok?a.check.model_count+' 个模型 · '+a.check.latency_ms+' ms':a.check.error)+' · '+clock(a.check.checked_at):'点击「验证连通性」读取账号身份与模型目录',a.check?.ok?'green':''));
const bal=a.balance;
facts.append(fact(a.scope==='saas'?'套餐额度 / CNY':'剩余积分',bal?.ok?(bal.kind==='personal'?fmt(bal.remaining):bal.plan_quota!==undefined?'¥'+fmt(bal.plan_quota):'控制台查看'):bal?'查询失败':'—',bal?(bal.ok?clock(bal.checked_at):bal.error):'点击「查询余额」向官方接口读取',bal?.ok?'':bal?'warn':''));
if(a.scope!=='saas'){const label=checkinLabel(a);facts.append(fact('每日签到',label.text,a.checkin_off?'已关闭自动签到':'自动签到 · 每天 '+(s.checkin_at||'')+'（服务端时间）',label.cls));}
facts.append(fact('进行中',String(a.busy||0),'并发上限 '+(s.max_concurrent||'—'),a.busy?'green':''));
card.append(facts);
const failure=a.last_failure,recent=failure&&failure.at&&Date.now()-new Date(failure.at).getTime()<30*60*1000;
if(failure&&(a.exhausted||cooling||recent)){
const line=el('p',undefined,'failureLine');
line.append(el('span','上次上游失败'),el('code',(failure.status?'HTTP '+failure.status+' ':'')+(failure.code?'code '+failure.code:'上游拒绝')),el('small',[relativeTime(failure.at),failure.message].filter(Boolean).join(' · ')));
card.append(line);
}
if(a.scope==='saas'){const usage=el('a','在官方控制台查看实际消费 ↗');usage.href='https://console.enterprise.trae.cn/personal/usage';usage.target='_blank';usage.rel='noopener noreferrer';usage.className='inlineLink';card.append(usage);}
const primary=el('div',undefined,'cardActions');
primary.append(button(a.enabled?'停用':'启用',async()=>{
if(a.enabled&&enabledCount===1&&!confirm('这是唯一启用的账号，停用后所有请求会返回 503 no_enabled_account。仍要停用？'))return;
await api('account',{id:a.id,action:a.enabled?'disable':'enable'});
await refresh();
notice((a.enabled?'已停用 ':'已启用 ')+a.name);
},a.enabled?'':'primary'));
if(a.exhausted)primary.append(button('恢复调度',async()=>{
const remaining=a.balance&&a.balance.ok&&a.balance.kind!=='enterprise'?a.balance.remaining:undefined;
if(remaining===0&&!confirm('当前余额为 0，恢复后下一次请求可能会再次标记为耗尽。仍要恢复？'))return;
await api('account',{id:a.id,action:'recover'});
await refresh();
notice('已让 '+a.name+' 重新参与转发');
},'primary'));
primary.append(button('验证连通性',async()=>{const r=await api('account/check',{id:a.id});notice(r.ok?'身份和模型目录验证通过（未发送生成请求）':'验证失败：'+r.error);await refresh();}),button('查询余额',async()=>{const r=await api('account/balance',{id:a.id});notice(r.ok?'余额信息已更新':'查询失败：'+r.error);await refresh();}));
const more=el('div',undefined,'cardActions moreActions');
more.hidden=!accountMore.has(a.id);
if(a.scope!=='saas')more.append(button('立即签到',async()=>{const r=await api('account/checkin',{id:a.id});notice(r.message||('签到结果 '+r.result));await refresh();}),button(a.checkin_off?'开启自动签到':'关闭自动签到',async()=>{await api('account/checkin',{id:a.id,action:'auto',enabled:!!a.checkin_off});await refresh();}));
more.append(button('重命名',async()=>{const name=prompt('账号名称',a.name);if(name){await api('account',{id:a.id,action:'rename',name});await refresh();}}));
const remove=button('删除',async()=>{if(confirm('删除「'+a.name+'」的加密凭据？删除后需要重新授权，无法恢复。')){await api('account',{id:a.id,action:'delete'});await refresh();notice('已删除 '+a.name);}});
remove.disabled=busy>0;
remove.title=remove.disabled?'有请求进行中，完成后才能删除账号':'删除后该账号的登录状态不可恢复';
more.append(remove);
const toggle=el('button',more.hidden?'更多操作 ▾':'收起操作 ▴','ghost');
toggle.type='button';
toggle.setAttribute('aria-expanded',String(!more.hidden));
toggle.onclick=()=>{more.hidden=!more.hidden;if(more.hidden)accountMore.delete(a.id);else accountMore.add(a.id);toggle.textContent=more.hidden?'更多操作 ▾':'收起操作 ▴';toggle.setAttribute('aria-expanded',String(!more.hidden));};
primary.append(toggle);
card.append(primary,more);
return card;
}

async function startLogin(){const p=await api('login/start',{});authorization={id:p.id,url:p.url};attempt=p.id;render();const panel=document.querySelector('.authPanel');if(panel)panel.scrollIntoView({behavior:'smooth',block:'center'});}

function authPanel(){
const box=el('section',undefined,'authPanel'),head=el('div',undefined,'authHead');head.append(el('h2','完成官方授权'),el('span','登录链接 30 分钟有效','pill'));
box.append(head);
const ol=el('ol'),one=el('li'),oneLink=el('a','打开 Trae 官方登录页面 ↗');oneLink.href=authorization.url;oneLink.target='_blank';oneLink.rel='noreferrer noopener';one.append(oneLink);ol.append(one,el('li','完成登录后，浏览器会跳转本机回调地址。若显示无法访问，复制地址栏中的完整 URL。'),el('li','将地址粘贴到下方。回调地址含一次性凭据，请仅提交到本管理页。'));
box.append(ol,el('p','容器不监听浏览器本机回调端口。此远程粘贴流程尚未使用真实账号验证。','fine'));
const form=el('form',undefined,'authForm'),nameLabel=el('label','账号名称'),name=el('input');name.maxLength=120;name.placeholder='例如：个人开发账号';
const cbLabel=el('label','完整回调 URL'),callback=el('textarea');callback.required=true;callback.placeholder='http://127.0.0.1:…/authorize?…';callback.spellcheck=false;callback.autocomplete='off';
nameLabel.append(name);cbLabel.append(callback);
const actions=el('div',undefined,'actions'),submit=el('button','提交并加密保存','primary'),cancel=el('button','取消');
submit.type='submit';cancel.type='button';cancel.onclick=()=>{authorization=null;attempt='';render();};actions.append(submit,cancel);
form.append(nameLabel,cbLabel,actions);
form.onsubmit=e=>{e.preventDefault();action(async()=>{submit.disabled=true;try{await api('login/complete',{id:authorization.id,callback:callback.value,name:name.value});authorization=null;attempt='';notice('授权已保存，启用账号后即可刷新模型目录');await refresh();}finally{submit.disabled=false;}});};
box.append(form);return box;
}

/* ---------- models ---------- */
const modelDrafts=new Map();
const modelProbes=new Map();
const modelView={q:'',filter:'all',intelligence:null,indexVersion:null};
const modelExpanded=new Set();
function rateText(v){return typeof v==='number'&&Number.isFinite(v)&&v>=0?v.toLocaleString(undefined,{maximumFractionDigits:6})+'×':null;}
function rateWindow(w){
if(!w)return '';
const days=['一','二','三','四','五','六','日'],names=Array.isArray(w.weekdays)?w.weekdays.map(d=>days[d-1]).filter(Boolean):[];
const timeLabel=n=>String(Math.floor(n/60)).padStart(2,'0')+':'+String(n%60).padStart(2,'0');
const span=Number.isFinite(w.start_minute)&&Number.isFinite(w.end_minute)?timeLabel(w.start_minute)+'–'+(w.end_minute<w.start_minute?'次日':'')+timeLabel(w.end_minute):'';
return [names.length?'周'+names.join('、'):'',span].filter(Boolean).join(' ');
}
function pricingPanel(m,max){
const box=el('div',undefined,'rates'),p=max?m.max_pricing:m.pricing;
const offPeak=p?.activity_type==='off_peak';
const main=el('div',undefined,'main'),base=rateText(offPeak?p.standard_rate:p?.catalog_rate);
main.append(el('span',(max?'MAX ':'')+(offPeak?'忙时倍率':'基础倍率')),el('strong',base||'—'));
if(!base)main.append(el('small','上游未提供'));
box.append(main);
if(p){
const detail=el('div',undefined,'detail');
const add=(label,value)=>{if(!value)return;const d=el('div');d.append(el('span',label),el('strong',value));detail.append(d);};
if(!offPeak&&p.standard_rate!==p.catalog_rate)add('常规',rateText(p.standard_rate));
add('会员',rateText(p.member_rate));
add(offPeak?'闲时':'活动',rateText(p.activity_rate));
add('活动会员',rateText(p.activity_member_rate));
if(detail.children.length)box.append(detail);
const notes=[];
const windows=(p.off_peak_windows||[]).map(rateWindow).filter(Boolean).join(' / ');
if(offPeak&&windows)notes.push('北京时间闲时 '+windows);
if(p.member_rate!==undefined||p.activity_rate!==undefined)notes.push('会员与活动价需满足上游条件，本页不推算实际扣费。');
if(notes.length)box.append(el('p',notes.join(' '),'cond'));
}
if(!p)box.append(el('p','该档位未返回倍率，不会按 0 或另一档位价格处理。','cond'));
return box;
}
function efficiencyPanel(data){
const box=el('section',undefined,'efficiencyPanel'),title=el('h2','最低每任务预估消耗');
title.id='efficiency-title';
box.setAttribute('aria-labelledby',title.id);
box.append(title);
const messages={
unconfigured:'配置免费的 ARTIFICIAL_ANALYSIS_API_KEY 后即可比较。',
loading:'正在同步 Intelligence 评分和任务 Token 用量…',
unavailable:'评测数据暂时无法读取，服务端会自动重试。'
};
const source=el('a','Artificial Analysis');
source.href='https://artificialanalysis.ai/';
source.target='_blank';
source.rel='noopener noreferrer';
const footer=el('p','评分来源 ','fine');
footer.append(source);
if(data?.version)footer.append(' · Intelligence Index v'+data.version);
if(data?.updated_at)footer.append(' · 评分更新于 '+clock(data.updated_at));
const taskSource=el('a','Requesty Coding Benchmark');
taskSource.href='https://www.requesty.ai/coding-benchmark';
taskSource.target='_blank';
taskSource.rel='noopener noreferrer';
footer.append(' · Token 来源 ',taskSource);
if(data?.agent)footer.append(' · '+data.agent);
if(messages[data?.status||'unconfigured']){
box.append(el('p',messages[data?.status||'unconfigured'],'fine'),footer);
return box;
}
const {candidates,enabled,version,status}=data;
if(status==='stale')box.append(el('p','评测数据同步遇到问题，正在使用上次成功的数据。','fine'));
const min=0,max=100;
if(modelView.indexVersion!==version){modelView.indexVersion=version;modelView.intelligence=null;}
const result=el('div',undefined,'efficiencyResult');
result.setAttribute('role','status');
const slider=el('input');
slider.id='minimum-intelligence';
slider.type='range';
slider.min=min;
slider.max=max;
slider.step='0.1';
slider.value=Math.min(max,Math.max(min,modelView.intelligence??min));
const label=el('label','最低 Intelligence');
label.htmlFor=slider.id;
const value=el('output');
value.setAttribute('for',slider.id);
value.setAttribute('aria-hidden','true');
const heading=el('div',undefined,'efficiencyControlHead');
heading.append(label,value);
const control=el('div',undefined,'efficiencyControl');
const bounds=el('div',undefined,'efficiencyControlBounds');
bounds.setAttribute('aria-hidden','true');
bounds.append(el('span',String(min)),el('span',String(max)));
control.append(heading,slider,bounds);
const usage=new Intl.NumberFormat('zh-CN',{notation:'compact',maximumFractionDigits:2});
function recommend(){
const threshold=Number(slider.value);
modelView.intelligence=threshold;
value.value=fmt(threshold);
slider.setAttribute('aria-valuetext',fmt(threshold)+' 分');
const winner=candidates.find(model=>model.intelligence>=threshold);
if(!winner){
let message='没有达到该 Intelligence 门槛的可比较模型。';
if(!enabled)message='暂无启用的模型。';
else if(!candidates.length)message='暂无同时具备匹配评分、公开任务用量和当前时段倍率的已启用模型。';
result.replaceChildren(el('p',message,'fine'));
return;
}
const identity=el('div');
identity.append(el('h3',winner.name),el('code',winner.id));
const cost=el('div',undefined,'efficiencyRate');
cost.append(el('span','每任务预估消耗'),el('strong',usage.format(winner.cost_per_task)));
const details=[winner.max?'Max':'标准',winner.effort&&'思考 '+winner.effort,'Intelligence '+fmt(winner.intelligence),usage.format(winner.tokens_per_task)+' Token/任务 × '+rateText(winner.rate)+(winner.off_peak?' 闲时':' 常规'),'榜单默认配置 · '+winner.task_agent];
result.replaceChildren(identity,cost,el('p',details.filter(Boolean).join(' · '),'fine'));
}
slider.oninput=recommend;
recommend();
const highest=Math.max(...candidates.map(model=>model.intelligence));
const coverage=candidates.length?`同一 Agent 下可比较 ${candidates.length} / ${enabled} 个已启用模型，其中最高 Intelligence 为 ${fmt(highest)}。`:'';
box.append(result,control,el('p',coverage+' 预估值为平均 Token/任务 × Trae 当期倍率。峰谷时段按北京时间，闲时价按非会员口径。','fine'),footer);
return box;
}
function modelsPage(page){
const root=el('div',undefined,'page'),s=S;
const refreshCatalog=async()=>{notice('正在请求上游模型目录…');await api('models/refresh',{});notice('模型目录已更新');await refresh();};
const efficiencyToggle=el('label',undefined,'switch'),efficiencyCheck=el('input');efficiencyCheck.type='checkbox';efficiencyCheck.checked=!!s.efficiency_enabled;efficiencyCheck.setAttribute('aria-label','启用最低每任务预估消耗');efficiencyToggle.append(efficiencyCheck,el('span',s.efficiency_enabled?'每任务建议已开启':'每任务建议已关闭'));
efficiencyCheck.onchange=()=>action(async()=>{const enabled=efficiencyCheck.checked;efficiencyCheck.disabled=true;try{await api('efficiency',{enabled});await refresh();notice(enabled?'已开启每任务建议':'已关闭每任务建议');}catch(error){efficiencyCheck.checked=!!S?.efficiency_enabled;efficiencyCheck.disabled=false;throw error;}});
root.append(pageHead(page,s.models.length?s.models.length+' 个可选':'',[button('刷新',refresh),button('刷新模型目录',refreshCatalog,'primary'),efficiencyToggle]));
if(!s.models.length){root.append(emptyBox('模型目录还没有加载','模型清单来自启用账号的实时上游目录，未加载前不会提供虚构模型。',['确认至少一个账号已启用','点击「刷新模型目录」向上游读取','读取失败会保留上次成功的目录']));return root;}
if(s.efficiency_enabled)root.append(efficiencyPanel(s.efficiency));

const view=modelView;
const bar=el('div',undefined,'toolbar');
const search=el('input');search.type='search';search.placeholder='搜索名称、ID 或提供方';search.setAttribute('aria-label','搜索模型');search.value=view.q;
const filter=el('select');filter.setAttribute('aria-label','筛选模型');
for(const [value,label] of [['all','全部模型'],['enabled','已启用'],['vision','图片'],['reasoning','思考'],['max','Max']]){const o=el('option',label);o.value=value;filter.append(o);}
const count=el('span','','count');
search.oninput=()=>{view.q=search.value.trim().toLowerCase();paint();};
filter.onchange=()=>{view.filter=filter.value;paint();};
filter.value=view.filter;bar.append(search,filter,count);
root.append(bar,el('p','倍率是上游目录给出的计费基数，不是每百万 token 的货币价格。','fine'));

const grid=el('section',undefined,'mGrid');
root.append(grid);
const matches=m=>{
const q=view.q;
if(q&&!(m.display_name+' '+m.id+' '+(m.provider||'')).toLowerCase().includes(q))return false;
switch(view.filter){case 'enabled':return !(s.settings[m.id]||{}).disabled;case 'vision':return !!m.vision;case 'reasoning':return !!(m.efforts&&m.efforts.length);case 'max':return !!m.max;default:return true;}
};
const snapshot=m=>{const st=s.settings[m.id]||{};return {disabled:!!st.disabled,alias:st.alias||'',effort:st.effort||'',max:!!st.max,benchmark_id:st.benchmark_id||'',task_agent_name:st.task_agent_name||'',task_model_name:st.task_model_name||''};};
function paint(){
grid.textContent='';
const shown=s.models.filter(matches);
count.textContent=shown.length+' / '+s.models.length+' 个';
if(!shown.length){grid.append(emptyBox('没有匹配的模型','换个关键词或切回「全部模型」继续浏览。',null));return;}
for(const m of shown)grid.append(modelCard(m));
}
function modelCard(m){
const draft=modelDrafts.get(m.id)||snapshot(m),st=draft;
const original=snapshot(m),initialDirty=['disabled','alias','effort','max','benchmark_id','task_agent_name','task_model_name'].some(k=>st[k]!==original[k]);
const card=el('article',undefined,st.disabled?'mCard off':'mCard');
const head=el('div',undefined,'mHead'),title=el('div',undefined,'mTitle');
title.append(el('small',(m.provider||'上游目录')+' · '+m.function),el('h3',m.display_name),el('code',m.id));
const enabled=el('input');enabled.type='checkbox';enabled.checked=!st.disabled;enabled.setAttribute('aria-label',m.display_name+' 启用');
const toggle=el('label',undefined,'switch');toggle.append(enabled,el('span',st.disabled?'已停用':'启用'));
head.append(title);
const tags=el('div',undefined,'tags');
tags.append(el('span',st.max&&m.max?'Max':'标准','tag'+(st.max&&m.max?' on':'')));
if(m.vision)tags.append(el('span','图片','tag'));
if(m.efforts&&m.efforts.length)tags.append(el('span','思考 · '+(st.effort||m.default_effort||'默认'),'tag'));
if(m.context)tags.append(el('span',Math.round(m.context/1000)+'K 上下文','tag'));
title.append(tags);card.append(head,pricingPanel(m,st.max&&m.max));

const fields=el('div',undefined,'mFields');
const aliasField=el('label'),alias=el('input');alias.value=st.alias;alias.placeholder='客户端请求名，例如 gpt-4o';alias.setAttribute('aria-label',m.display_name+' 别名');aliasField.append(el('span','API 别名'),alias);
const effortField=el('label'),effort=el('select');effort.setAttribute('aria-label',m.display_name+' 思考档位');const def=el('option','跟随默认');def.value='';effort.append(def);for(const e of m.efforts||[]){const o=el('option',e);o.value=e;effort.append(o);}effort.value=st.effort;effortField.append(el('span','思考档位'),effort);
fields.append(aliasField,effortField);

const mappingTitle=el('p','评测映射（留空时自动匹配）','fine');
const benchmarkField=el('label'),benchmark=el('select');benchmark.setAttribute('aria-label',m.display_name+' Intelligence 评分映射');
const autoBenchmark=el('option','自动匹配');autoBenchmark.value='';benchmark.append(autoBenchmark);
for(const option of s.efficiency?.benchmark_options||[]){const item=el('option',option.name+' · '+fmt(option.intelligence));item.value=option.id;benchmark.append(item);}
if(st.benchmark_id&&!Array.from(benchmark.options).some(option=>option.value===st.benchmark_id)){const item=el('option','已保存映射 · '+st.benchmark_id);item.value=st.benchmark_id;benchmark.append(item);}
benchmark.value=st.benchmark_id;benchmarkField.append(el('span','Intelligence 评分型号'),benchmark);
const taskField=el('label'),taskModel=el('select');taskModel.setAttribute('aria-label',m.display_name+' 任务 Token 映射');
const autoTask=el('option','自动匹配');autoTask.value='';taskModel.append(autoTask);
for(const option of s.efficiency?.task_model_options||[]){const efforts=(option.efforts||[]).map(effort=>effort==='default'?'榜单默认配置':effort).join('/');const label=option.agent+' · '+option.label+(efforts?' · '+efforts:'');const item=el('option',label);item.value=JSON.stringify([option.agent_id,option.name]);taskModel.append(item);}
const savedTaskMapping=st.task_agent_name&&st.task_model_name?JSON.stringify([st.task_agent_name,st.task_model_name]):'';
if(savedTaskMapping&&!Array.from(taskModel.options).some(option=>option.value===savedTaskMapping)){const item=el('option','已保存映射 · '+st.task_agent_name+' / '+st.task_model_name);item.value=savedTaskMapping;taskModel.append(item);}
taskModel.value=savedTaskMapping;taskField.append(el('span','任务榜单 Agent / Token 型号'),taskModel);
const selectedTaskMapping=()=>{try{return taskModel.value?JSON.parse(taskModel.value):['',''];}catch{return['',''];}};
const efficiencyFields=el('div',undefined,'efficiencyFields');efficiencyFields.hidden=!s.efficiency_enabled;efficiencyFields.append(mappingTitle,benchmarkField,taskField);fields.append(efficiencyFields);


const maxLabel=el('label',undefined,'switch'+(m.max?'':' off')),maxBox=el('input');maxBox.type='checkbox';maxBox.checked=st.max;maxBox.disabled=!m.max;maxBox.setAttribute('aria-label',m.display_name+' Max 模式');maxLabel.append(maxBox,el('span','Max 模式'));
const bottom=el('div',undefined,'mBottom'),hint=el('span',initialDirty?'未保存':'','draft');const save=button('保存偏好',async()=>{
const [taskAgentName,taskModelName]=selectedTaskMapping();
const saved={disabled:!enabled.checked,alias:alias.value,effort:effort.value,max:maxBox.checked,benchmark_id:benchmark.value,task_agent_name:taskAgentName,task_model_name:taskModelName};
await api('model',{id:m.id,setting:saved});
s.settings={...s.settings,[m.id]:saved};if(S&&S!==s)S.settings={...S.settings,[m.id]:saved};
const edited={disabled:!enabled.checked,alias:alias.value,effort:effort.value,max:maxBox.checked,benchmark_id:benchmark.value,task_agent_name:taskAgentName,task_model_name:taskModelName};
if(Object.keys(saved).some(key=>saved[key]!==edited[key]))modelDrafts.set(m.id,edited);else modelDrafts.delete(m.id);
notice('已保存 '+m.display_name+' 的偏好');paint();
await refresh();
});
save.disabled=!initialDirty;
const editor=el('div',undefined,'mEditor');editor.id='model-editor-'+encodeURIComponent(m.id);editor.hidden=!modelExpanded.has(m.id);editor.append(fields,maxLabel);
const expand=el('button',editor.hidden?'匹配与偏好 ▾':'收起 ▴');expand.type='button';expand.setAttribute('aria-label',m.display_name+' 匹配与偏好');expand.setAttribute('aria-controls',editor.id);expand.setAttribute('aria-expanded',String(!editor.hidden));expand.onclick=()=>{editor.hidden=!editor.hidden;if(editor.hidden)modelExpanded.delete(m.id);else modelExpanded.add(m.id);expand.textContent=editor.hidden?'匹配与偏好 ▾':'收起 ▴';expand.setAttribute('aria-expanded',String(!editor.hidden));};
const savedProbe=modelProbes.get(m.id);
const probe=el('span',savedProbe?savedProbe.text:'','probe'+(savedProbe&&!savedProbe.ok?' bad':''));
if(savedProbe&&savedProbe.detail)probe.title=savedProbe.detail;
const test=el('button','测试','ghost');
test.type='button';
test.title='发送一条最小的真实请求确认模型可用（会消耗少量积分）';
test.onclick=()=>action(async()=>{
test.disabled=true;
const previous=probe.textContent;
probe.textContent='测试中…';probe.className='probe';
try{
const r=await api('model/test',{id:m.id});
const ok=r.ok===true,code=r.code||r.error||'probe_failed';
const tried=(r.attempts||[]).map(item=>item.account+' '+item.code).join(' · ');
const detail=(ok?[r.account?'账号 '+r.account:'',r.reply||'']:[r.message||'',r.account?'账号 '+r.account:'']).concat(tried?['尝试 '+tried]:[]).filter(Boolean).join(' · ');
const state={ok,text:ok?'可用 · '+fmt(r.latency_ms)+' ms':'不可用 · '+code,detail};
modelProbes.set(m.id,state);
probe.textContent=state.text;probe.className='probe'+(ok?'':' bad');probe.title=detail;
notice(ok?'模型可用：'+m.display_name+'（'+fmt(r.latency_ms)+' ms）':'模型不可用：'+code);
}catch(error){probe.textContent=previous;throw error;}
finally{test.disabled=false;}
});
bottom.append(toggle,hint,probe,test,save,expand);

const touch=()=>{
const [taskAgentName,taskModelName]=selectedTaskMapping();
const base=snapshot(m),next={disabled:!enabled.checked,alias:alias.value,effort:effort.value,max:maxBox.checked,benchmark_id:benchmark.value,task_agent_name:taskAgentName,task_model_name:taskModelName};
const dirty=Object.keys(next).some(key=>next[key]!==base[key]);
if(dirty)modelDrafts.set(m.id,next);else modelDrafts.delete(m.id);
toggle.lastChild.textContent=next.disabled?'已停用':'启用';
card.className=next.disabled?'mCard off':'mCard';
hint.textContent=dirty?'未保存':'';
save.disabled=!dirty;
paint2(m,next,tags,card);
};
function paint2(m,next,tagsNode,cardNode){
// Max 只影响倍率与标签，就地更新避免失焦
tagsNode.firstChild.textContent=next.max&&m.max?'Max':'标准';
const old=cardNode.querySelector('.rates');if(old)old.replaceWith(pricingPanel(m,next.max&&m.max));
}
enabled.onchange=touch;maxBox.onchange=touch;alias.oninput=touch;effort.onchange=touch;benchmark.onchange=touch;taskModel.onchange=touch;
card.append(bottom,editor);
return card;
}
paint();
return root;
}

/* ---------- keys ---------- */
function keysPage(page){
const s=S,root=el('div',undefined,'page');
root.append(pageHead(page,s.keys.length?s.keys.length+' 把可用':'',[button('刷新',refresh)]));
const endpointBox=el('section',undefined,'endpointBox');
const copy=el('button','复制','copy');copy.onclick=()=>action(async()=>{try{await navigator.clipboard.writeText(endpoint());notice('已复制 '+endpoint());}catch{notice('复制失败，请手动选中 Base URL');}});
const urlRow=el('div',undefined,'endpointRow');urlRow.append(el('span','BASE URL'),el('code',endpoint()),copy);
endpointBox.append(urlRow,el('p','OpenAI 兼容：地址填到客户端的 Base URL，密钥填到 Authorization 的 Bearer 位置，或放进 X-API-Key 请求头。','fine'));
root.append(endpointBox);

const form=el('form',undefined,'keyForm'),label=el('label','密钥名称'),name=el('input');name.maxLength=120;name.placeholder='例如：开发工作站';name.required=true;
label.append(name);const submit=el('button','＋ 创建 API Key','primary');submit.type='submit';form.append(label,submit);
const box=el('div',undefined,'newKeyBox'),key=el('input');key.readOnly=true;key.value=pinnedKey;box.hidden=!pinnedKey;
const boxLabel=el('label','新密钥只显示这一次，现在复制保存');boxLabel.append(key);
const boxActions=el('div',undefined,'actions'),copyKey=el('button','复制密钥','primary'),hide=el('button','已保存，隐藏');
copyKey.type='button';hide.type='button';boxActions.append(copyKey,hide);box.append(boxLabel,boxActions);
copyKey.onclick=()=>action(async()=>{try{await navigator.clipboard.writeText(pinnedKey);notice('密钥已复制');}catch{notice('复制失败，请手动选中密钥');}});
hide.onclick=()=>{pinnedKey='';key.value='';box.hidden=true;};
form.onsubmit=e=>{e.preventDefault();action(async()=>{submit.disabled=true;try{const r=await api('key',{action:'create',name:name.value});pinnedKey=r.api_key;key.value=pinnedKey;box.hidden=false;name.value='';notice('已创建密钥，请复制保存');await refresh();}finally{submit.disabled=false;}});};
root.append(form,box);

const list=el('section',undefined,'list');
if(!s.keys.length)list.append(emptyBox('还没有访问密钥','创建一把密钥交给客户端，它和管理密码互相独立，可以单独停用或撤销。'));
for(const k of s.keys){const row=el('div',undefined,'row'),info=el('div',undefined,'rowInfo');info.append(el('strong',k.name),el('code','••••••'+k.suffix),el('span',k.enabled?'可用':'已停用',k.enabled?'pill active':'pill'));
const actions=el('div',undefined,'actions');actions.append(button(k.enabled?'停用':'启用',async()=>{await api('key',{id:k.id,action:k.enabled?'disable':'enable'});await refresh();}),button('重命名',async()=>{const n=prompt('密钥名称',k.name);if(n){await api('key',{id:k.id,action:'rename',name:n});await refresh();}}),button('撤销',async()=>{if(confirm('撤销该密钥？使用它的客户端将失去访问权限。')){await api('key',{id:k.id,action:'delete'});await refresh();}}));
row.append(info,actions);list.append(row);}
root.append(list,el('p','密钥加密保存，界面只显示末六位。最多保留 32 把，撤销后无法恢复。','fine'));
return root;
}

/* ---------- usage ---------- */
function usagePage(page){
const s=S,root=el('div',undefined,'page');
root.append(pageHead(page,s.usage.length?`${s.usage.length} 条`:'',[button('刷新',refresh)]));
if(!s.usage.length){root.append(emptyBox('还没有请求记录','客户端每调用一次接口，这里就会多一行，包含模型、token 与耗时，便于排查失败。',['在客户端填写 Base URL 与 API Key','发出一次 chat/completions 或 responses 请求','回到这里确认状态与耗时']));return root;}
const wrap=el('div',undefined,'scroll'),table=el('table'),thead=el('thead'),tr=el('tr');
for(const h of ['时间','模型','输入','输出','缓存','状态','耗时'])tr.append(el('th',h));
thead.append(tr);const tbody=el('tbody');
for(const u of [...s.usage].reverse()){const row=el('tr'),t=u.tokens||{};row.append(el('td',new Date(u.time).toLocaleString()),el('td',u.model),el('td',fmt(t.prompt_tokens),'num'),el('td',fmt(t.completion_tokens),'num'),el('td',fmt(t.prompt_tokens_details?.cached_tokens),'num'));
const status=el('td');status.append(el('span',u.success?'成功':'失败 / 取消',u.success?'pill active':'pill bad'));row.append(status,el('td',u.duration_ms+' ms','num'));tbody.append(row);}
table.append(thead,tbody);wrap.append(table);root.append(wrap,el('p','Token 为上游报告值，不推算积分或费用。超过 500 条时最旧的记录会被丢弃。','fine'));
return root;
}

/* ---------- shell ---------- */
function renderService(){
const box=$('service');box.replaceChildren();
const live=el('div',undefined,S?'liveRow':'liveRow off');live.append(el('span',undefined,'dot'),el('strong',S?'服务在线':'未登录'));box.append(live);
if(!S){box.append(el('p','登录后显示进行中请求与账号数量。','svcHint'));return;}
const dl=el('dl',undefined,'svc');
for(const [k,v] of [['进行中',S.in_flight],['启用账号',S.accounts.filter(a=>a.enabled).length],['可选模型',S.models.length],['API Key',S.keys.length]]){const d=el('div');d.append(el('dt',k),el('dd',String(v)));dl.append(d);}
box.append(dl);
const state=statePollError||balancePollError;
const auto=el('div',undefined,'autoRefreshStatus');auto.setAttribute('role','status');auto.append(el('span','自动更新 · 信息 15 秒 / 余额 60 秒'),el('small',state||('最近更新 '+(lastStateUpdate?new Date(lastStateUpdate).toLocaleTimeString():'等待中'))));if(state)auto.classList.add('warn');box.append(auto);
}

function render(){
const page=currentPage(),path=location.pathname;
document.title=page.label+' · Trae Relay Web';
const nav=$('nav');nav.replaceChildren();
for(const p of PAGES){const a=el('a',p.label);a.href=p.path;if(p.id===page.id){a.className='on';a.setAttribute('aria-current','page');}a.onclick=go;nav.append(a);}
$('logout').hidden=!S;$('login').hidden=!!S;
const content=$('content');
if(!S){content.hidden=true;content.replaceChildren();renderedPath='';renderService();return;}
content.hidden=false;
renderedPageData=JSON.stringify(pageData(S,page.id));
// Keep the reader where they were when a poll or an action re-renders the same
// page; a navigation starts at the top.
const previousScroll=window.scrollY;
const samePage=path===renderedPath;
content.replaceChildren(({accounts:accountsPage,models:modelsPage,keys:keysPage,usage:usagePage})[page.id](page));
if(samePage&&previousScroll>0)window.scrollTo(0,previousScroll);
else if(!samePage)window.scrollTo(0,0);
renderedPath=path;
content.classList.remove('swap');void content.offsetWidth;content.classList.add('swap');
renderService();
}

$('loginForm').onsubmit=e=>{e.preventDefault();action(async()=>{await api('login',{password:$('password').value});$('password').value='';notice('已进入控制台',false);await refresh();});};
$('logout').onclick=()=>action(async()=>{await api('logout',{});showLogin();notice('已退出管理');});
$('footerURL').textContent=location.origin;$('footerURL').title=location.origin;
window.addEventListener('popstate',()=>render());
render();
$('login').hidden=false;
refresh().catch(()=>{});
