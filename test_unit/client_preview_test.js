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
assert((html.match(/template "component\/clientsMembershipList"/g)||[]).length === 1);
assert(css.includes('min-width:44px;min-height:44px'));
const methods = vm.methods;
let downloaded, shown, copied;
global.AccountExport = { downloadOpenvpn: async (...args) => { downloaded = args; } };
global.Protocols = {WGC:'wg-c',WIREGUARD:'wireguard',AWG:'awg',SSH:'ssh',GRE:'gre'};
const row = {email:'test',memberships:[{protocol:'openvpn',inboundId:1}]};
const record = {id:1,isOpenvpn:true,toInbound:()=>({settings:{tcpEnable:true}})};
const ctx = {accountInbounds:()=>[record], accountClientIn:()=>[{email:'test'}],showAccountInfo:()=>{shown=true;},$message:{error:e=>{throw Error(e);}},hasDirectOpenvpn:methods.hasDirectOpenvpn};
const sharedMenu = html.match(/\{\{ define "component\/clientsSecondaryActions" \}\}([\s\S]*?)\{\{ end \}\}/)[1];
assert.deepStrictEqual([...sharedMenu.matchAll(/<a-menu-item key="([^"]+)"/g)].map(m=>m[1]),['exportTxt','exportPdf','reset','delete']);
assert.strictEqual((html.match(/template "component\/clientsSecondaryActions"/g)||[]).length,1);
assert(!/<a-menu-item key="(?:edit|sub|freeze)"/.test(html));
assert(methods.hasDirectOpenvpn.call(ctx,row,record));
assert(!methods.hasDirectOpenvpn.call(ctx,{...row,memberships:[{},{}]},record));
assert(!methods.hasDirectOpenvpn.call(ctx,row,{...record,id:2}));
assert(!methods.hasDirectOpenvpn.call(ctx,row,{...record,toInbound:()=>({settings:{tcpEnable:false}})}));
assert(!methods.hasDirectOpenvpn.call({...ctx,accountClientIn:()=>[]},row,record));
const icons = fs.readFileSync('web/html/component/clientActionIcons.html','utf8');
assert(icons.includes(':exclude-tcp="hasDirectOpenvpn(row, record)"'));
let downloadComponent;
new Function('Vue',icons.slice(icons.indexOf('<script>')+8,icons.indexOf('</script>')))({component:(name,options)=>{downloadComponent=options;}});
const transports = function(ctx) { return downloadComponent.computed.transports.call({udpEnabled:true,card:false,...ctx}); };
const both = {toInbound:()=>({settings:{tcpEnable:true,udpEnable:true}})};
assert.deepStrictEqual(transports({record:both,excludeTcp:true}),['udp']);
assert.deepStrictEqual(transports({record:both,excludeTcp:false}),['udp','tcp']);
// The browser-only UDP download is independent of the public inbound flags.
// A false/absent udpEnable remains the legacy TCP-only API advertisement;
// the private endpoint enforces whether the UDP daemon is enabled.
assert.deepStrictEqual(transports({record,excludeTcp:true}),['udp']);
assert.deepStrictEqual(transports({record,excludeTcp:false}),['udp','tcp']);
assert.deepStrictEqual(transports({record:both,card:true,udpEnabled:true}),['tcp','udp']);
assert.deepStrictEqual(transports({record:both,card:true,udpEnabled:false}),['tcp']);
const legacyTcpOnly = {toInbound:()=>({settings:{tcpEnable:true,udpEnable:false}})};
assert.deepStrictEqual(transports({record:legacyTcpOnly,excludeTcp:true}),['udp']);
assert.deepStrictEqual(transports({record:legacyTcpOnly,excludeTcp:false}),['udp','tcp']);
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
