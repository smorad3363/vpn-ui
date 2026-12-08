'use strict';
const fs = require('fs');
const assert = require('assert');
const html = fs.readFileSync('web/html/clients.html','utf8');
const css = fs.readFileSync('web/assets/css/components.css','utf8');
const start = html.indexOf('<script>\n  const app = new Vue');
assert(start >= 0);
const script = html.slice(start + '<script>'.length, html.lastIndexOf('</script>'))
  .replace(/\{\{\s*i18n\s+"[^"]+"\s*\}\}/g,'translation')
  .replace(/\{\{\s*\.me\s*\}\}/g,'1');
let vm;
const Vue = function(options) { vm = options; };
new Function('Vue','window','localStorage','themeSwitcher','persianDatepicker','ClientActionsMixin','RESELLER',script)(
  Vue,{innerWidth:390},{getItem:()=>null}, {},{}, {},{});
assert(vm);
assert(vm.computed.narrowClients.call({clientsWidth:390}));
assert(!vm.computed.narrowClients.call({clientsWidth:1400}));
assert(html.includes('v-if="!narrowClients"'));
assert(!html.includes(':scroll="{ x: 1100 }"'));
assert(html.includes('v-else class="bo-client-cards"'));
assert((html.match(/template "component\/clientsMembershipList"/g)||[]).length === 2);
assert(css.includes('min-width:44px;min-height:44px'));
const methods = vm.methods;
let downloaded, shown, copied;
global.AccountExport = { downloadOpenvpn: async (...args) => { downloaded = args; } };
global.Protocols = {WGC:'wg-c',WIREGUARD:'wireguard',AWG:'awg',SSH:'ssh',GRE:'gre'};
const row = {email:'test',memberships:[{protocol:'openvpn',inboundId:1}]};
const record = {id:1,isOpenvpn:true,toInbound:()=>({settings:{tcpEnable:true}})};
const ctx = {accountInbounds:()=>[record], accountClientIn:()=>[{email:'test'}],showAccountInfo:()=>{shown=true;},$message:{error:e=>{throw Error(e);}}};
(async () => {
  await methods.quickConfig.call(ctx,row);
  assert.deepStrictEqual(downloaded,[1,'test','tcp']);
  await methods.quickConfig.call(ctx,{...row,memberships:[{},{}]});
  assert(shown);
  record.isOpenvpn=false;record.protocol='vless';record.hasLink=()=>true;
  ctx.membershipCredentials=()=>[{value:'test-link'}];ctx.copyText=async v=>{copied=v;};
  await methods.quickConfig.call(ctx,row);
  assert.strictEqual(copied,'test-link');
  console.log('Client preview source and quick-action regression checks passed');
})().catch(err=>{console.error(err);process.exitCode=1;});
