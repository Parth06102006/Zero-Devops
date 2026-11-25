"""Resolve git identities and verify deploy directories before running the cohort."""
import concurrent.futures as cf, csv, json, os, re, subprocess as sp
from pathlib import Path
D=Path(__file__).resolve().parent; W=Path('/tmp/zd50-dd5fe43'); HIST=D.parents[2]/'Zero-Devops-worker-refresh/docs/worker-build-refresh-2026-11-23'
def cmd(*args):return sp.check_output(args,timeout=180,text=True,stderr=sp.PIPE,env={**os.environ,'GIT_TERMINAL_PROMPT':'0','GIT_LFS_SKIP_SMUDGE':'1'}).strip()
def load(path):return json.loads(path.read_text())
def norm(s):return s.lower().removesuffix('.git').replace('tiangolo/full-stack-fastapi-template','fastapi/full-stack-fastapi-template')
prior=load(HIST/'new-candidates.json'); cohorts=load(HIST/'frozen-inventory.json')['cohorts']; old={norm(r['repo']) for r in prior+[r for c in cohorts.values() for r in c['records'] if r.get('repo')]}; rows=[]
for n in ['express-hello-world','fastapi-template-frontend','fumadocs-next-min','blazor-server-helloworld','lithium-django']:
    r=next(r for r in prior if r['name']==n); p=load(HIST/f'new-worker-results/cases/{n}/result.json'); assert p['complete'] and p['source_sha']==r['sha']; rows.append(dict(repo=r['repo'],path=p['worker_path'],probe=r['probe'],marker=r['expected_marker'],sha=r['sha'],name=n,group='retest',prior=f'new-worker-results/cases/{n}/result.json',port=r['port']))
for r in csv.DictReader((D/'selection.tsv').open(),delimiter='\t'):
    assert norm(r['repo']) not in old,r;rows.append(dict(r,name=r['repo'].replace('/','-').lower(),group='new'))
assert len(rows)==len({norm(r['repo']) for r in rows})==50

def pin(r):
    target=W/r['name']; url='https://github.com/'+r['repo']+'.git';target.mkdir(exist_ok=True)
    try:
        if r['group']=='retest':
            local=HIST/'reference-results/source-worktrees'/r['name'];assert cmd('git','-C',str(local),'rev-parse','HEAD')==r['sha']; source=local
        else:
            cmd('git','init','-q','--bare',str(target));git=lambda *a:cmd('git','-C',str(target),*a)
            if not (target/'FETCH_HEAD').exists() or not (target/'FETCH_HEAD').stat().st_size:git('-c','http.lowSpeedLimit=2000','-c','http.lowSpeedTime=40','fetch','-q','--depth=1','--no-tags',url,'HEAD')
            r['sha']=git('rev-parse','FETCH_HEAD');source=target
        r['tree']=cmd('git','-C',str(source),'rev-parse',r['sha']+'^{tree}');r['source']=str(source); assert re.fullmatch('[0-9a-f]{40}',r['sha']); typ=cmd('git','-C',str(source),'cat-file','-t',r['sha']+':'+('' if r['path']=='.' else r['path'])); assert typ=='tree',typ
        print('PIN',r['name'],flush=True)
    except Exception as e:r['pin_error']=(getattr(e,'stderr','') or str(e))[-700:];print('ERROR',r['repo'],r['pin_error'],flush=True)
with cf.ThreadPoolExecutor(4) as pool:list(pool.map(pin,rows))
(D/'screen.json').write_text(json.dumps(rows,indent=2)+'\n');assert not any(r.get('pin_error') for r in rows)
