# scripts/calls-rig/analyse.py OUT: the figures of one cut.sh run.
# Reads the rig's marks and the two pages' logs: for each step, how long
# each direction of sound and picture stood still, how long after the
# network came back it flowed again, and what the page was told meanwhile.
import json, sys
d = sys.argv[1]
marks = [l.split(None, 2) for l in open(f'{d}/marks.txt')]
marks = [(int(t), a, (n.strip() if n else '')) for t, a, *r in marks for n in [r[0] if r else '']]
def load(n):
    ticks, evs = [], []
    for l in open(f'{d}/{n}.log'):
        try: o = json.loads(l)
        except Exception: continue
        (evs if 'ev' in o else ticks).append(o)
    return ticks, evs
logs = {n: load(n) for n in 'ab'}
steps = []
for i, (t, a, n) in enumerate(marks):
    if a == 'start':
        end = next(tt for tt, aa, nn in marks[i+1:] if aa == 'end' and nn == n)
        nxt = next((tt for tt, aa, nn in marks[i+1:] if aa in ('start', 'done')), end + 60000)
        steps.append((n, t, end, nxt))
def flow(ticks, key, t0, t1, t2):
    # last growth at or before the step's start..., first growth after its end
    prev = None; stalls = []; last_grow = None; first_after = None; longest = 0; cur = None
    for o in ticks:
        if o['t'] < t0 - 2000 or o['t'] > t2: continue
        v = o[key]
        # A page that joins again counts from 0: a fall is no movement.
        if prev is not None and v > prev[1]:
            if cur is not None:
                longest = max(longest, o['t'] - cur); cur = None
            if o['t'] >= t1 and first_after is None: first_after = o['t']
        elif prev is not None and cur is None:
            cur = prev[0]
        prev = (o['t'], v)
    if cur is not None: longest = max(longest, prev[0] - cur)
    return longest, (first_after - t1 if first_after else None)
for n, t0, t1, t2 in steps:
    print(f'\n== {n}: {round((t1-t0)/1000,1)} s')
    for who in 'ab':
        ticks, evs = logs[who]
        for key, label in (('a', 'sound'), ('v', 'picture')):
            longest, after = flow(ticks, key, t0, t1, t2)
            print(f'  {who} receives {label}: longest standstill {longest/1000:.1f} s; flowing again {("%.1f s" % (after/1000)) if after is not None else "never"} after the end')
        es = [f"{(e['t']-t0)/1000:+.1f}s {e['ev']}" + (f"({e.get('q','')}{e.get('reason','')}{e.get('who','') and ' '+e['who']})" if e['ev'] in ('quality','Disconnected') else '') for e in evs if t0 <= e['t'] < t2 and e['ev'] != 'console']
        print(f'  {who} told: ' + ', '.join(es))
        lost = [o['lost'] for o in ticks if t0 <= o['t'] < t2]
        if lost: print(f'  {who} sound packets lost in the step: {lost[-1]-lost[0]}')
