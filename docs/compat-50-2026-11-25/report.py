"""Regenerate the table from completed case records. --watch follows the one campaign PID."""
import hashlib,json,sys,time
from collections import Counter
from pathlib import Path
from metrics import summarize
D=Path(__file__).resolve().parent

def emit():
    m=json.loads((D/'manifest.json').read_text()); assert len(m)==len(set(x['repo'].lower() for x in m))==50 and hashlib.sha256((D/'manifest.json').read_bytes()).hexdigest()==(D/'manifest.sha256').read_text().split()[0]; rows=[];table=[]
    for x in m:
        p=D/'results'/x['name']/'result.json';l=f"[{x['repo']}](https://github.com/{x['repo']}/tree/{x['sha']}"+('' if x['path']=='.' else '/'+x['path'])+')'; prefix=f"| {l} | {x['group']} |"
        if not p.exists():table.append(prefix+' pending | — | — | — | — | — | — |');continue
        r=json.loads(p.read_text());assert (r['repo'],r['sha'],r['group'])==(x['repo'],x['sha'],x['group']) and r['success']==bool(r.get('archive_bytes') and (r.get('local') or {}).get('ok') and (r.get('cross') or {}).get('ok'));rows.append(r)
        def stat(scope):
            q=r.get(scope);return ('—' if not q else f"{q.get('status') or 'no HTTP'} / {'pass' if q['ok'] else 'fail'}")
        table.append(prefix+f" [{r['outcome']}](results/{x['name']}/result.json) | "+('%.1f'%(r['archive_bytes']/2**20) if r.get('archive_bytes') else '—')+f" | {r['worker_seconds']:.2f} | {r['rx_bytes']/2**20:.3f} | {r['tx_bytes']/2**20:.3f} | {stat('local')} | {stat('cross')} |")
    success=sum(x['success'] for x in rows); images=[r for r in rows if r.get('archive_bytes')]; counts=Counter(x['outcome'] for x in rows);N=len(rows);ok=lambda r,k:(r.get(k) or {}).get('ok',False);prefix='Final' if N==50 else 'Live checkpoint (not final)'; lines=[f'# {prefix}: 50-app worker campaign', '',f'Worker: `dd5fe43bceab27eac91d6f4a6f165e4e7c99aa0d`. **{N}/50 measured**; {len(images)} image archives; {success} dual HTTP passes. '+(f'**Overall success: {success}/50 = {2*success}%.**' if N==50 else f'No final success rate yet; {50-N} outstanding.'),'','| Group | Frozen | Measured | Images | Local marker passes | Cross-container marker passes | Dual passes |','|---|---:|---:|---:|---:|---:|---:|']
    for g in ['new','retest','all']:
        rs=[r for r in rows if g=='all' or r['group']==g];lines.append(f"| {g} | {sum(g=='all' or x['group']==g for x in m)} | {len(rs)} | {sum(bool(r.get('archive_bytes')) for r in rs)} | {sum(ok(r,'local') for r in rs)} | {sum(ok(r,'cross') for r in rs)} | {sum(r['success'] for r in rs)} |")
    lines+=['','Terminal stages: '+', '.join(f'{k}: {v}' for k,v in sorted(counts.items())), '', '## Measurements','', '| Metric | n | Median | p95 | Min | Max | Total |','|---|---:|---:|---:|---:|---:|---:|']
    sets=[('Worker prepare/build/export wall s (all measured)',[r['worker_seconds'] for r in rows]),('Build + local archive export s (images)',[r['build_export_seconds'] for r in images]),('Docker archive MiB (images)',[r['archive_bytes']/2**20 for r in images]),('Build window RX MiB (all measured)',[r['rx_bytes']/2**20 for r in rows]),('Build window TX MiB (all measured)',[r['tx_bytes']/2**20 for r in rows])]
    for k in ['local','cross']:
        checks=[r[k] for r in rows if ok(r,k)];sets.extend([(k+' successful probe total ms',[q['seconds']*1000 for q in checks]),(k+' successful probe TTFB ms',[q['ttfb_seconds']*1000 for q in checks]),(k+' successful probe response bytes',[q['bytes'] for q in checks])]);
    summary={}
    for label,values in sets:
        z=summarize(values);summary[label]=z;lines+=['| '+label+f" | {z['n']} | "+' | '.join('%.2f'%z[k] if k in z else '—' for k in ['median','p95','min','max','total'])+' |']
    lines+=['','## Method and limits','','45 repositories not in the historical inventories plus 5 previously failing apps, one app per repository, immutable pins. No replacement after freeze. Convenience sample of services, starter apps, dashboards and browser apps, not an estimate of compatibility across GitHub. The old failures count in the 50; retest results here are fresh measurements, not copied.','', 'The runner calls the actual worker preparation, framework selection, Buildah build/export and SSR fallback through a compiled test overlay. Tagged base images and unlocked dependencies can change. Each case starts with empty build storage. RX/TX are **outer builder eth0 counter deltas during worker preparation/build/export**, including registry pulls, dependency downloads and protocol overhead; they exclude source acquisition, HTTP probes and transfers to a production registry. An archive is a local docker-archive file, not registry-compressed size or incremental layer usage.','', 'Runtime uses image ENTRYPOINT + CMD, no per-app overrides, no external service provisioning or production credentials. Local and separate-container GETs must end at the same target host with 2xx and a case-specific literal body marker. The runtime discovers listening ports in the isolated network namespace; no real host ports, public upload or queue. Timing is curl wall time per recorded probe, not a throughput or load benchmark. A served HTML shell is not browser interaction. Apps needing databases/configuration may not work under this default-start test. Registry/tooling failures and missing checks must not be conflated with application incompatibility.','', '## Frozen apps','', '| App | Group | Outcome | Archive MiB | Worker s | RX MiB | TX MiB | Local | Cross |','|---|---|---|---:|---:|---:|---:|---|---|',*table];
    if N==50:
        where=lines.index('## Measurements');lines[where:where]=['## What failed after a successful build','', 'Of 32 images, 17 never opened an HTTP port and one returned HTTP 500 to both probes (the Cloud Run shell example). Six startup logs report missing `/app/main.py`; five report `npm` missing a `start` script. Those two signals account for 11 of the 17 no-listener cases. These are startup diagnoses, not verified fixes. The NGINX demo build stopped at noninteractive base-image name resolution in Buildah, not app compilation.', '', 'The five historical failures contributed four images and two dual-probe passes: the FastAPI frontend and Fumadocs Next. Express (missing `start`) and Lithium Django (missing `main.py`) built but did not serve. Blazor Server was not detected. The new apps were not independently reference-built: failures measure default worker compatibility in this environment, not whether an app can be made to run elsewhere.', '', 'The local HTTP probe always ran first; the cross-container probe could benefit from warm startup. Do not interpret the latency difference as a network speedup.', '']
    for name,text in [('REPORT.md','\n'.join(lines)+'\n'),('summary.json',json.dumps(dict(planned=50,measured=N,images=len(images),dual_passes=success,success_rate=success/50 if N==50 else None,outcomes=dict(counts),metrics=summary),indent=2)+'\n')]:p=D/name;tmp=p.with_suffix('.tmp');tmp.write_text(text);tmp.replace(p)
    return N
if __name__=='__main__':
    if '--watch' in sys.argv:
        pid=int((D/'runner.pid').read_text());
        while emit()<50:
            stat=Path('/proc')/str(pid)/'stat'
            if not stat.exists() or stat.read_text().split()[2]=='Z':break
            time.sleep(5)
    else:emit()
