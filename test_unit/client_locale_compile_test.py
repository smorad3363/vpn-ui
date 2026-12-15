"""Compile the localized client list and dialog with the matching Vue compiler."""
import html, json, os, re, subprocess, tomllib
from pathlib import Path
src=Path('web/html/clients.html').read_text()
modal=Path('web/html/modals/account_info_modal.html').read_text()
icons=Path('web/html/component/clientActionIcons.html').read_text()
defs={}
for contents in (src, icons):
    for m in re.finditer(r'{{\s*define\s+"([^"]+)"\s*}}([\s\S]*?){{\s*end\s*}}',contents):
        defs[m[1]]=m[2]
def expand(s):
    for _ in range(8):
        n=re.sub(r'{{\s*template\s+"([^"]+)"(?:\s+\.)?\s*}}',lambda m:defs.get(m[1],''),s)
        if n==s: break
        s=n
    return s
table=src[src.index('<a-table v-if="!narrowClients"'):src.index('</a-table>',src.index('<a-table v-if="!narrowClients"'))+10]
card=src[src.index('<section v-else class="bo-client-cards"'):src.index('</section>\n              </a-card>')+10]
dialog=modal[modal.index('<a-modal id="account-info-modal"'):modal.index('<script>')]
en=tomllib.loads(Path('web/translation/translate.en_US.toml').read_text())
fragments={}
for loc in sorted(Path('web/translation').glob('translate.*.toml')):
    d=tomllib.loads(loc.read_text())
    def resolve(m):
        v=d;e=en
        for k in m[1].split('.'):
            v=v.get(k,{}) if isinstance(v,dict) else {};e=e.get(k,{}) if isinstance(e,dict) else {}
        return html.escape(v if isinstance(v,str) else e if isinstance(e,str) else m[1],quote=True)
    for name,fragment in [('list',table+card),('dialog',dialog)]:
        rendered=re.sub(r'{{\s*i18n\s+"([^"]+)"\s*}}',resolve,expand(fragment))
        rendered=re.sub(r'{{[^}]*}}','',rendered)
        fragments[loc.stem+'-'+name]='<div>'+rendered+'</div>'
assert fragments
subprocess.run(['node','-e',"""
const c=require('vue-template-compiler'),fs=require('fs');
const fragments=JSON.parse(fs.readFileSync(0,'utf8'));
for(const [name,src] of Object.entries(fragments)){
 const x=c.compile(src,{delimiters:['[[',']]']});
 if(x.errors.length)throw Error(name+': '+x.errors.join('; '));
 new Function(x.render);
}
console.log(Object.keys(fragments).length+' localized templates compiled');
"""],input=json.dumps(fragments),text=True,check=True)
