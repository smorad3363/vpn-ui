"""Populate provenance only from identity-verified jobs on explicit routes.
Run --apply against a database only after backup, with the panel stopped.
By default this script opens the database read-only and reports counts."""
import sqlite3, hashlib, json, collections, argparse
p=argparse.ArgumentParser()
p.add_argument('database')
p.add_argument('--apply',action='store_true')
args=p.parse_args()
c=sqlite3.connect(args.database if args.apply else 'file:'+args.database+'?mode=ro',uri=not args.apply)
settings={i:json.loads(s).get('clients',[]) for i,s in c.execute('select id,settings from inbounds')}
# Exact revision+host+bot prevents legacy one-route jobs being misattributed.
rows=c.execute("""select a.id,a.created_at,a.email,a.sub_id,j.identity,j.created_at,j.inbound_id,j.request_host,b.id,b.username
from accounts a join delivery_jobs j on j.email=a.email
join delivery_routes r on r.actor_id=j.actor_id and r.inbound_id=j.inbound_id
 and r.bot_id=j.bot_id and r.revision=j.binding_revision and r.domain=j.request_host
join delivery_bots b on b.id=j.bot_id
where r.domain<>'' and j.identity<>'' and abs(j.created_at-a.created_at)<=300000""").fetchall()
hits=collections.defaultdict(set)
for aid,created,email,sub,ident,jobtime,inb,host,bot,name in rows:
    cs=[v for v in settings.get(inb,[]) if v.get('email')==email and v.get('subId')==sub]
    if len(cs)!=1: continue
    h=hashlib.sha256((sub+'\0'+str(cs[0].get('id',''))+'\0'+email).encode()).hexdigest()
    if h!=ident: continue
    hits[aid].add((created,bot,name,host))
origins=[(aid,*next(iter(values))) for aid,values in hits.items() if len(values)==1]
print('Verified:',dict(collections.Counter(r[3] for r in origins)))
print('Unknown/unverified:',c.execute('select count(*) from accounts').fetchone()[0]-len(origins))
if args.apply:
    with c:
        c.execute('''create table if not exists account_sales_origins(account_id integer primary key,account_created_at integer not null,bot_id integer not null,bot_username text not null,request_host text not null)''')
        c.execute('create index if not exists idx_account_sales_origins_bot_id on account_sales_origins(bot_id)')
        c.executemany('insert or ignore into account_sales_origins(account_id,account_created_at,bot_id,bot_username,request_host) values(?,?,?,?,?)',origins)
        print('Persisted',c.execute('select count(*) from account_sales_origins').fetchone()[0])
c.close()
