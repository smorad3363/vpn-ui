const assert = require('node:assert/strict');
const fs = require('node:fs');
const request = require('../web/assets/js/sales-delivery.js');
(async () => {
  const calls = [];
  global.fetch = async (url, opts) => {
    calls.push({url, opts});
    return {ok:true, json:async()=>({success:true,obj:{bots:[]}})};
  };
  const routes = [
    ['/bots/add',{token:'fake-token',description:'demo'}],
    ['/bots/delete',{id:1}],
    ['/bindings/save',{actorId:1,inboundId:2,botId:3,transport:'both'}],
    ['/bindings/toggle',{id:1,enabled:false}],
    ['/bindings/delete',{id:1}],
    ['/jobs/retry',{id:'job-1'}]
  ];
  for (const [path,data] of routes) {
    await request('/private/',path,data);
    const {url,opts}=calls.at(-1);
    assert.equal(url,'/private/panel/sales/delivery'+path);
    assert.equal(opts.headers['Content-Type'],'application/json');
    assert.equal(opts.method,'POST');
    assert.equal(opts.credentials,'same-origin');
    assert.deepEqual(JSON.parse(opts.body),data);
  }
  await request('/private/','');
  assert.equal(calls.at(-1).opts.body,undefined);
  global.fetch=async()=>({ok:true,json:async()=>({success:false,msg:'Registration failed'})});
  await assert.rejects(request('/','/bots/add',{}),/Registration failed/);
  const template=fs.readFileSync('web/html/settings/panel/telegram.html','utf8');
  assert.match(template,/width:100%/);
  assert.match(template,/Token: •••/);
  assert.match(template,/TCP \+ UDP/);
  assert.doesNotMatch(template,/delivery\.binding\.host/);
  assert.match(template,/delivery\.binding\.domain/);
  assert.match(template,/Last 10 unsuccessful deliveries/);
  assert.match(template,/retryDelivery/);
  assert.match(template,/toggleDeliveryBinding/);
  const settings=fs.readFileSync('web/html/settings.html','utf8');
  assert.match(settings,/sd-heading h3[^}]*color:var\(--text\)/);
  assert.match(settings,/sd-muted[^}]*color:var\(--text-2\)/);
  assert.doesNotMatch(template,/bot\.ciphertext|bot\.token/);
  console.log('Sales delivery browser request contract passed');
})().catch(err=>{console.error(err);process.exitCode=1;});
