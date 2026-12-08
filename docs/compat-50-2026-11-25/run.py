"""Cold per-case worker measurement. Run serially; never attaches to the worker queue."""
import fcntl, hashlib, json, os, shutil, subprocess as s, sys, time
from datetime import datetime,timezone
from pathlib import Path
from metrics import gate
D=Path(__file__).resolve().parent; ROOT=D.parents[1]; T=Path('/tmp/zd50-dd5fe43'); NS='zd50-dd5fe43'; W=NS+'-case'; P=NS+'-probe'; IMAGE='quay.io/buildah/stable@sha256:4f47edc1eace7a3fcbafb2c4bb784d13225986c1253e321f68c7229a33d628a0'; RESULTS=D/'results'; RESULTS.mkdir(exist_ok=True)
def now():return datetime.now(timezone.utc).isoformat()
def run(*args,**kw):return s.run(list(map(str,args)),check=True,stdout=s.PIPE,stderr=s.PIPE,timeout=kw.pop('timeout',45),**kw).stdout
def docker(*a,**kw):return run('docker',*a,**kw)
def inside(*a):return docker('exec',W,*a)
def label(n):return docker('inspect','--format','{{index .Config.Labels "zd.campaign"}}',n).strip().decode()
def owned():assert label(W)==NS and label(P)==NS

def atomic(p,data):q=p.with_suffix('.writing');q.write_text(json.dumps(data,indent=2,ensure_ascii=False)+'\n');q.replace(p)
def digest(p):return hashlib.sha256(p.read_bytes()).hexdigest()
def guard():
    if shutil.disk_usage('/').free < 10*1024**3:raise RuntimeError('host free disk below 10 GiB')
    kb=int(Path('/proc/meminfo').read_text().split('MemAvailable:')[1].split()[0]);
    if kb<600*1024:raise RuntimeError('host available memory below 600 MiB')
def ports():
    out=inside('cat','/proc/net/tcp','/proc/net/tcp6').decode(); return {int(p[1].split(':')[-1],16) for l in out.splitlines() if len(p:=l.split())>4 and p[3]=='0A'}
def traffic():return tuple(map(int,inside('cat','/sys/class/net/eth0/statistics/rx_bytes','/sys/class/net/eth0/statistics/tx_bytes').split()))
def probe(container,host,port,row):
    url=f'http://{host}:{port}{row["probe"]}';fmt=b'\nZD50METRICS\t';cmd=['docker','exec',container,'curl','-sS','--noproxy','*','--location','--max-redirs','3','--proto','=http','--proto-redir','=http','--max-filesize','4194304','--max-time','4','-w',fmt.decode()+'%{http_code}\t%{time_total}\t%{time_starttransfer}\t%{size_download}\t%{url_effective}',url];p=s.run(cmd,capture_output=True,timeout=10);body,sep,meta=p.stdout.rpartition(fmt); cols=meta.decode(errors='replace').split('\t');code=int(cols[0]) if sep and len(cols)==5 and cols[0].isdigit() else 0;v=dict(ok=False,port=port,status=code or None,curl_rc=p.returncode)
    if code and len(cols)==5:v.update(ok=not p.returncode and gate(code,body,row['marker'],host,cols[4]),seconds=float(cols[1]),ttfb_seconds=float(cols[2]),bytes=int(cols[3]),effective=cols[4],sha256=hashlib.sha256(body).hexdigest(),marker=row['marker'].encode() in body)
    return v

def case(row,src):
    guard(); n=row['name']; key=RESULTS/n; key.mkdir(exist_ok=False);r=dict(name=n,repo=row['repo'],sha=row['sha'],group=row['group'],started=now(),success=False); atomic(key/'progress.json',r); print(now(),'START',n,flush=True)
    docker('run','-d','--name',W,'--label','zd.campaign='+NS,'--network',NS,'--user','build','--device','/dev/fuse','--security-opt','seccomp=unconfined','--security-opt','apparmor=unconfined','--memory','4g','--memory-swap','4g','--cpus','1.75','--pids-limit','512','--entrypoint','sleep',IMAGE,'infinity')
    try:
        owned(); j=json.loads(docker('inspect',W))[0];assert not j['HostConfig']['Privileged'] and not j['HostConfig']['PortBindings'] and all(m['Type']=='volume' for m in j['Mounts']) and list(j['NetworkSettings']['Networks'])==[NS];pid=j['State']['Pid'];net=['sudo','-n','nsenter','-t',str(pid),'-n','nft'];assert run('sudo','readlink',f'/proc/{pid}/ns/net')!=run('readlink','/proc/self/ns/net');run(*net,'-f',D/'egress.nft')
        for f,dst in [(D/'storage.conf','/home/build/.config/containers/storage.conf'),(T/'measure','/tmp/measure'),(ROOT/'worker-server/templates','/tmp/templates')]:docker('cp',str(f),W+':'+dst)
        assert json.loads(inside('buildah','info'))['host']['rootless'];inside('mkdir','/tmp/src');assert run('git','-C',src,'rev-parse',row['sha']+'^{tree}').decode().strip()==row['tree'];
        with s.Popen(['git','-C',src,'archive',row['sha']],stdout=s.PIPE) as git:
            docker('exec','-i','-w','/tmp/src',W,'tar','--no-same-owner','-xf','-',stdin=git.stdout,timeout=180);git.stdout.close();assert git.wait()==0
        before=traffic();t=time.monotonic();
        with (key/'build.log').open('wb') as f:
            p=s.Popen(['docker','exec','-e','APP_DIR='+row['path'],'-w','/tmp',W,'/tmp/measure','-test.timeout','16m','-test.run','^TestCampaignFifty$','-test.v'],stdout=f,stderr=s.STDOUT)
            while p.poll() is None:
                try:p.wait(timeout=3)
                except s.TimeoutExpired:guard();assert time.monotonic()-t<1000,'measurement deadline'
        after=traffic();r.update(worker_seconds=time.monotonic()-t,rx_bytes=after[0]-before[0],tx_bytes=after[1]-before[1]);assert r['rx_bytes']>=0 and r['tx_bytes']>=0
        phase=json.loads(inside('cat','/tmp/zd50-result.json'));r.update(phase)
        if p.returncode or phase['stage']!='built':
            assert p.returncode and phase.get('error'), 'worker harness stopped without a terminal error'; txt=(key/'build.log').read_text(errors='replace').lower();r['outcome']='prepare-failed' if phase['stage']=='prepare' else 'build-failed';
            if any(x in txt for x in ['toomanyrequests:','pull rate limit','rate limit exceeded','initializing source docker://']):r['outcome']='registry-incomplete'
        else:
            cfg=json.loads(inside('buildah','inspect','localhost/zd50:case'))['OCIv1']['config'];cmd=(cfg.get('Entrypoint') or [])+(cfg.get('Cmd') or []);r['image_cmd']=cmd; assert r['archive_bytes']>0;on=ports();inside('buildah','from','--name','service','localhost/zd50:case');run(*net,'insert','rule','inet','zd50','output','oifname','!=','lo','ct','state','new','reject');chosen=None; local=cross=None; discovered=set();preferred={int(x.split('/')[0]) for x in cfg.get('ExposedPorts',{}) if x.split('/')[0].isdigit()};
            if cmd:
                with (key/'runtime.log').open('wb') as f:
                    app=s.Popen(['docker','exec',W,'buildah','run','--network','host','service','--',*cmd],stdout=f,stderr=s.STDOUT)
                    try:
                        until=time.monotonic()+65
                        while time.monotonic()<until and app.poll() is None:
                            discovered=ports()-on
                            for port in sorted(discovered,key=lambda x:(x not in preferred,x))[:12]:
                                local=probe(W,'127.0.0.1',port,row);cross=probe(P,W,port,row);chosen=port
                                if local['ok'] and cross['ok']:break
                            if (local and local['ok'] and cross['ok']) or (local and cross and local['status'] and cross['status']):break
                            time.sleep(1)
                    finally:
                        if app.poll() is None:app.terminate()
                        app.wait(timeout=8)
            r.update(local=local,cross=cross,port=chosen,listeners=sorted(discovered),success=bool(local and local['ok'] and cross and cross['ok']));r['outcome']='http-pass' if r['success'] else ('http-failed' if chosen else 'startup-no-listener')
        r['finished']=now();atomic(key/'result.json',r);print(now(),'DONE',n,r['outcome'],round(r['worker_seconds'],1),flush=True)
    finally:
        if label(W)==NS:docker('rm','-f','-v',W,timeout=150)

if __name__=='__main__':
    lock=(D/'runner.lock').open('a');fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB); manifest=json.loads((D/'manifest.json').read_text());assert digest(D/'manifest.json')==(D/'manifest.sha256').read_text().split()[0];assert len(manifest)==len({r['repo'].lower() for r in manifest})==50;assert run('git','-C',ROOT,'rev-parse','HEAD').decode().strip()=='dd5fe43bceab27eac91d6f4a6f165e4e7c99aa0d';assert digest(T/'measure')==(D/'overlay-binary.sha256').read_text().split()[0];assert label(P)==NS; screen={r['name']:r['source'] for r in json.loads((D/'screen.json').read_text())};
    for row in manifest:
        result=RESULTS/row['name']/'result.json'
        if result.exists():assert json.loads(result.read_text())['sha']==row['sha'];continue
        case(row,screen[row['name']]);
    print(now(),'COMPLETE',flush=True)
