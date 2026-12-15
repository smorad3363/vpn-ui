'use strict';
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
class Node {
 constructor(){this.children=[];this.handlers={};this.dataset={};this.hidden=false;this.disabled=false;this.open=false;this.attributes={};this.classList={toggle:(k,v)=>this[k]=v};}
 append(x){this.children.push(x)} replaceChildren(){this.children=[]}
 addEventListener(k,f){this.handlers[k]=f} setAttribute(k,v){this.attributes[k]=v}
 showModal(){this.open=true} close(){this.open=false}
 querySelectorAll(tag){return this.children.flatMap(n=>[...(n.tag===tag?[n]:[]),...n.querySelectorAll(tag)])}
 click(){if(!this.disabled)return this.handlers.click?.()}
}
const nodes={};const get=id=>nodes[id]||(nodes[id]=new Node());
const d=get('panel-alerts'),bell=new Node();
d.dataset={api:'/panel/sales',telegram:'/settings',title:'Alerts',seen:'Read',empty:'No unread alerts',archiveEmpty:'Archive empty',error:'Failed'};
let data=[{key:'a',seen:false,severity:4,at:1,detail:'A'},{key:'b',seen:false,severity:2,at:2,detail:'B'},{key:'c',seen:true,severity:4,at:3,detail:'C'}],fail=false;
const fetch=async(url,opt)=>{
 const u=new URL(url,'https://example.org');
 if(u.pathname.endsWith('/seen')){
  if(fail)return {ok:false};
  const b=JSON.parse(opt.body);data.forEach(a=>{if(b.all||a.key===b.key)a.seen=true});
  return {ok:true,json:async()=>({success:true})};
 }
 const archive=u.searchParams.get('view')==='archive';
 return {ok:true,json:async()=>({success:true,obj:{alerts:data.filter(a=>a.seen===archive),names:{},unreadCount:data.filter(a=>!a.seen).length,archiveCount:data.filter(a=>a.seen).length,criticalUnread:data.filter(a=>!a.seen&&a.severity>=4).length,page:1,pageSize:50}})};
};
const document={getElementById:get,querySelector:()=>bell,createElement:tag=>Object.assign(new Node(),{tag})};
vm.runInNewContext(fs.readFileSync('web/assets/js/panel-alerts.js','utf8'),{document,fetch,Intl,setInterval:()=>{}});
const tick=()=>new Promise(r=>setImmediate(r));
const rows=()=>get('panel-alert-rows').children;
(async()=>{
 await tick();assert.equal(get('panel-alert-count').textContent,'2');
 bell.click();await tick();assert.equal(rows().length,2);
 rows()[0].querySelectorAll('button')[0].click();await tick();assert.equal(rows().length,1);assert.equal(bell['panel-alert-critical'],false);
 get('panel-alert-archive').click();await tick();assert.equal(rows().length,2);assert(get('panel-alert-mark-all').hidden);
 get('panel-alert-unread').click();await tick();fail=true;get('panel-alert-mark-all').click();await tick();assert(!get('panel-alert-error').hidden);assert.equal(rows().length,1);
 fail=false;get('panel-alert-mark-all').click();await tick();assert.equal(rows()[0].textContent,'No unread alerts');assert(get('panel-alert-count').hidden);
 get('panel-alert-archive').click();await tick();assert.equal(rows().length,3);assert.equal(data.length,3);
 console.log('Alert unread, archive, individual/bulk read and failure handling passed');
})().catch(e=>{console.error(e);process.exitCode=1});
