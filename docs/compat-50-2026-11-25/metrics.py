import math,statistics
from urllib.parse import urlsplit

def gate(status,body,marker,host,effective):
    return 200<=status<300 and bool(marker) and marker.encode() in body and urlsplit(effective).hostname==host

def summarize(values):
    v=sorted(x for x in values if x is not None)
    return dict(n=len(v),min=v[0],median=statistics.median(v),p95=v[math.ceil(.95*len(v))-1],max=v[-1],total=sum(v)) if v else {'n':0}
