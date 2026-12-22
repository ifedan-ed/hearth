#!/usr/bin/env python3
"""Check the Helm chart's render against the server it deploys.

Run by scripts/ci/chart-check.sh with the chart rendered to JSON (one
array of objects per values file). Each check names what drifted, so a
change to the server that the chart does not follow fails CI:

- both roles: Deployments <release>-web and <release>-jobs with
  HEARTH_ROLE web and jobs, MIGRATE_ON_START false, the HPA on web only,
  a PodDisruptionBudget per role, the migration Job a pre-install and
  pre-upgrade hook running `hearth migrate`;
- every *_FILE setting internal/config reads is mounted by the
  full example (examples/full.yaml): its variable names a file under the
  secrets volume, and that volume holds the file, in the pods and in the
  migration Job;
- every setting the chart passes (variables and ConfigMap keys) is one
  internal/config reads: a renamed or removed setting fails; the
  settings its load always requires are in every container;
- /healthz is the liveness probe and /readyz the readiness probe of both
  roles, and each role's terminationGracePeriodSeconds covers its preStop
  sleep, its own SHUTDOWN_SECONDS (role config over shared, else the
  server's default) and the waits after it, read from the one source,
  internal/stopping/budget.json; the values' `stopping` block, which the
  chart computes the grace from, equals that source;
- the settings are release resources, not hooks, and the migration Job
  (a pre-install hook) reads only hooks made before it or the
  operator's own Secrets;
- the root file system is read-only and every folder a setting points
  into is a mounted volume; SCRATCH_DIR (every temporary file) is a
  generic ephemeral volume, which fails a write when full instead of
  evicting the pod as an emptyDir does.

Standard library only (the workflow's python3, run with -I).
"""

import argparse
import json
import os
import re
import sys

failures = []


def check(ok, what):
    """Record a failed check; print a passed one."""
    if ok:
        print(f"ok    {what}")
    else:
        print(f"FAIL  {what}")
        failures.append(what)


def config_source(config_dir):
    """internal/config's Go source, every file but the tests: the settings
    are read in config.go and in files beside it (mailconsole.go)."""
    names = sorted(n for n in os.listdir(config_dir) if n.endswith(".go") and not n.endswith("_test.go"))
    return "\n".join(open(os.path.join(config_dir, n)).read() for n in names)


def settings_read(config_dir):
    """The settings internal/config reads: every quoted upper-case name in
    its source.

    Broader than the reads themselves (a name in an error message counts),
    which only matters for names nobody would set anyway."""
    return set(re.findall(r'"([A-Z][A-Z0-9_]{2,})"', config_source(config_dir)))


def always_required(config_dir):
    """The settings config's load requires in every install: its own
    r.required, r.key and r.publicURL calls (those in the helpers it calls
    hold only when their feature is on)."""
    src = config_source(config_dir)
    body = src[src.index("\nfunc load("):]
    body = body[:body.index("\n}\n")]
    return set(re.findall(r'r\.(?:required|key|publicURL)\("([A-Z0-9_]+)"\)', body))


def secret_files(config_dir):
    """The *_FILE settings internal/config reads."""
    return {n for n in settings_read(config_dir) if n.endswith("_FILE")}


def stop_figures(budget_json, reporter_go, config_dir):
    """The server's own stop from the one source, internal/stopping's
    budget.json (generated from its step table; TestBudgetFileCurrent
    keeps it current, and `hearth stop-budget --json` prints the same):
    the seconds each role waits once the requests' grace is over. Plus
    the figures the chart's values must equal or exceed: the default
    SHUTDOWN_SECONDS (internal/config) and the error reporter's flush at
    exit (internal/observe)."""
    budget = json.load(open(budget_json))
    after = budget["afterGraceSeconds"]
    fig = {"afterGraceSeconds": {"web": after["web"], "jobs": after["jobs"]}}
    m = re.search(r'r\.int\("SHUTDOWN_SECONDS",\s*(\d+)', config_source(config_dir))
    fig["shutdownSecondsDefault"] = int(m.group(1))
    m = re.search(r"func \(r \*Reporter\) Flush\(\) \{.*?Flush\((\d+) \* time\.Second\)", open(reporter_go).read(), re.S)
    fig["reporterFlush"] = int(m.group(1))
    fig["steps"] = ", ".join(f"{st['name']} {st['seconds']}s ({'/'.join(st['roles'])})" for st in budget["steps"])
    return fig


def check_stopping_values(values, fig):
    """The chart's `stopping` values are the code's figures."""
    st = values.get("stopping", {})
    check(st.get("afterGraceSeconds") == fig["afterGraceSeconds"],
          f"values stopping.afterGraceSeconds = {st.get('afterGraceSeconds')}, internal/stopping's {fig['afterGraceSeconds']}")
    check(st.get("shutdownSecondsDefault") == fig["shutdownSecondsDefault"],
          f"values stopping.shutdownSecondsDefault = {st.get('shutdownSecondsDefault')}, internal/config's {fig['shutdownSecondsDefault']}")
    check(isinstance(st.get("exitMargin"), int) and st["exitMargin"] > fig["reporterFlush"],
          f"values stopping.exitMargin {st.get('exitMargin')} exceeds the error reporter's flush at exit ({fig['reporterFlush']} s)")


def by_kind(objs, kind):
    return [o for o in objs if o and o.get("kind") == kind]


def named(objs, kind, name):
    found = [o for o in by_kind(objs, kind) if o["metadata"]["name"] == name]
    return found[0] if found else None


def env_of(container):
    return {e["name"]: e.get("value") for e in container.get("env", [])}


def projected_paths(pod_spec):
    """Paths in the projected secrets volume."""
    for v in pod_spec.get("volumes", []):
        if v["name"] == "secrets":
            return {i["path"] for s in v["projected"]["sources"] for i in s["secret"]["items"]}
    return set()


def hook(obj):
    """The obj's Helm hooks and weight, or None for a release resource."""
    ann = obj["metadata"].get("annotations") or {}
    if "helm.sh/hook" not in ann:
        return None
    return set(ann["helm.sh/hook"].split(",")), int(ann.get("helm.sh/hook-weight", "0"))


def references(pod_spec, container):
    """The ConfigMaps and Secrets a pod reads: (kind, name) pairs."""
    refs = set()
    for f in container.get("envFrom", []):
        if "configMapRef" in f:
            refs.add(("ConfigMap", f["configMapRef"]["name"]))
        if "secretRef" in f:
            refs.add(("Secret", f["secretRef"]["name"]))
    for e in container.get("env", []):
        ref = (e.get("valueFrom") or {}).get("secretKeyRef")
        if ref:
            refs.add(("Secret", ref["name"]))
    for v in pod_spec.get("volumes", []):
        for src in (v.get("projected") or {}).get("sources", []):
            if "secret" in src:
                refs.add(("Secret", src["secret"]["name"]))
        if "secret" in v:
            refs.add(("Secret", v["secret"]["secretName"]))
        if "configMap" in v:
            refs.add(("ConfigMap", v["configMap"]["name"]))
    return refs


def check_hooks(objs, name):
    """Settings are release resources (a rollback restores them, an
    uninstall removes them, an upgrade never deletes and remakes them);
    the migration Job, a pre-install hook, reads only what exists before
    it: hooks of a lower weight, or what the chart does not make (the
    operator's Secrets)."""
    for kind, n in (("ConfigMap", "hearth-config"), ("Secret", "hearth-secrets")):
        o = named(objs, kind, n)
        if o is not None:
            check(hook(o) is None, f"{name}: {kind} {n} is a release resource, not a hook")
    job = named(objs, "Job", "hearth-migrate")
    if job is None:
        return
    _, weight = hook(job)
    spec = job["spec"]["template"]["spec"]
    for kind, n in sorted(references(spec, spec["containers"][0])):
        o = named(objs, kind, n)
        if o is None:
            check(True, f"{name}: the Job reads {kind} {n}, the operator's")
            continue
        h = hook(o)
        check(h is not None and "pre-install" in h[0] and h[1] < weight,
              f"{name}: the Job reads {kind} {n}, a hook made before it")


def check_meetings(objs, name, full, shared, containers):
    """Only selected providers have mounts. Logging changes only on OAuth callback paths."""
    providers = {"google": "google_meet", "zoom": "zoom", "microsoft": "teams", "webex": "webex"}
    clients = [p for p in providers if full or name == f"meeting-{p}"]
    expected = {f"CONFERENCE_{p.upper()}_CLIENT_ID" for p in clients}
    files = {f"CONFERENCE_{p.upper()}_CLIENT_SECRET_FILE": ("hearth-meetings", f"conference-{p}-client-secret")
             for p in clients}
    if full or name == "bigbluebutton":
        expected.add("BIGBLUEBUTTON_URL")
        files["BIGBLUEBUTTON_SECRET_FILE"] = ("hearth-bigbluebutton", "bigbluebutton-secret")
    if full:
        files["BIGBLUEBUTTON_CA_FILE"] = ("hearth-bigbluebutton", "bigbluebutton-ca.pem")
        expected.add("PLUGNMEET_URL")
        for suffix, key in (("API_KEY", "api-key"), ("API_SECRET", "api-secret"), ("CA", "ca.pem")):
            files[f"PLUGNMEET_{suffix}_FILE"] = ("hearth-meetings", "plugnmeet-" + key)
    prefixes = ("CONFERENCE_", "BIGBLUEBUTTON_", "PLUGNMEET_")
    check({k for k in shared if k.startswith(prefixes)} == expected and all(shared.get(k) for k in expected),
          f"{name}: only selected meeting IDs and origins in the ConfigMap")
    for who, (spec, container) in containers.items():
        env = env_of(container)
        if name.startswith("meeting-"):
            check(env.get("PUBLIC_URL") == "https://hearth.example.org:8443",
                  f"{name}: {who} keeps the public callback port")
        settings = expected | set(files) if who == "migration Job" else set(files)
        check({k for k in env if k.startswith(prefixes)} == settings and
              (who != "migration Job" or all(env.get(k) == shared.get(k) for k in expected)),
              f"{name}: {who} has the expected meeting settings")
        mounts = {(s["secret"]["name"], item["key"], item["path"])
                  for volume in spec["volumes"] if volume["name"] == "secrets"
                  for s in volume["projected"]["sources"] for item in s["secret"]["items"]}
        for setting, (secret, key) in files.items():
            check(env.get(setting) == f"/run/hearth/secrets/{key}" and (secret, key, key) in mounts,
                  f"{name}: {who} mounts {setting} from the named Secret")
    callback = named(objs, "Ingress", "hearth-meeting-callbacks")
    if not clients or name == "full-external":
        check(callback is None, f"{name}: no extra callback Ingress")
        return
    main = named(objs, "Ingress", "hearth")
    check(bool(main and callback), f"{name}: dedicated meeting callbacks alongside normal routes")
    if not main or not callback:
        return
    root = main["spec"]["rules"][0]
    rule = callback["spec"]["rules"][0]
    if name.startswith("meeting-"):
        check(root["host"] == rule["host"] == "hearth.example.org" and
              main["spec"].get("tls") == [{"hosts": ["hearth.example.org"], "secretName": "hearth-tls"}],
              f"{name}: Ingress rules and TLS use the hostname alone")
    paths = rule["http"]["paths"]
    check(rule["host"] == root["host"] and len(paths) == len(clients) and
          {p["path"] for p in paths} == {f"/api/v1/meeting-connections/{providers[c]}/callback" for c in clients} and
          all(p["pathType"] == "Exact" and p["backend"] == root["http"]["paths"][0]["backend"] for p in paths),
          f"{name}: exact callbacks use Hearth's host and service")
    annotations = callback["metadata"]["annotations"]
    normal = main["metadata"]["annotations"]
    for action in ("enable-access-log", "enable-rewrite-log"):
        key = "nginx.ingress.kubernetes.io/" + action
        check(annotations.get(key) == "false" and key not in normal, f"{name}: {action} off only for callbacks")
    check(all(annotations.get(k) == v for k, v in normal.items()), f"{name}: callbacks keep route protections")


def check_render(objs, name, config_dir, fig, full):
    """The checks for one render; `full` adds the ones needing every companion."""
    cm = named(objs, "ConfigMap", "hearth-config")
    shared = (cm or {}).get("data", {})
    required = always_required(config_dir)
    check_hooks(objs, name)
    job = named(objs, "Job", "hearth-migrate")
    containers = {}
    if job:
        containers["migration Job"] = (job["spec"]["template"]["spec"], job["spec"]["template"]["spec"]["containers"][0])
    for role in ("web", "jobs"):
        d = named(objs, "Deployment", f"hearth-{role}")
        if d:
            containers[role] = (d["spec"]["template"]["spec"], d["spec"]["template"]["spec"]["containers"][0])
    check_meetings(objs, name, full, shared, containers)
    for who, (spec, c) in containers.items():
        # What the container really gets: its env and the rendered
        # ConfigMaps it reads.
        have = set(env_of(c))
        for kind, n in references(spec, c):
            o = named(objs, kind, n)
            if kind == "ConfigMap" and o is not None:
                have |= set(o.get("data", {}))
        missing = sorted(required - have)
        check(not missing, f"{name}: {who} has every setting internal/config always requires ({', '.join(missing) or ', '.join(sorted(required))})")
    pods = {}
    for role in ("web", "jobs"):
        d = named(objs, "Deployment", f"hearth-{role}")
        check(d is not None, f"{name}: Deployment hearth-{role}")
        if d is None:
            continue
        spec = d["spec"]["template"]["spec"]
        c = spec["containers"][0]
        env = env_of(c)
        pods[role] = (spec, c, env)
        check(env.get("HEARTH_ROLE") == role, f"{name}: {role} runs HEARTH_ROLE={role}")
        check(env.get("MIGRATE_ON_START") == "false", f"{name}: {role} never migrates (MIGRATE_ON_START=false)")
        check(c.get("livenessProbe", {}).get("httpGet", {}).get("path") == "/healthz", f"{name}: {role} liveness on /healthz")
        check(c.get("readinessProbe", {}).get("httpGet", {}).get("path") == "/readyz", f"{name}: {role} readiness on /readyz")
        check(c["securityContext"].get("readOnlyRootFilesystem") is True, f"{name}: {role} read-only root")
        mounts = [m["mountPath"] for m in c.get("volumeMounts", [])]
        check("/tmp" in mounts, f"{name}: {role} has a writable /tmp")
        # Temporary files go to SCRATCH_DIR, on a claim of the pod's own:
        # full, a write fails; an emptyDir past its size would evict the
        # pod with every request on it.
        vols = {v["name"]: v for v in spec.get("volumes", [])}
        at = {m["mountPath"]: vols.get(m["name"], {}) for m in c.get("volumeMounts", [])}
        scratch = env.get("SCRATCH_DIR")
        check(bool(scratch) and "ephemeral" in at.get(scratch, {}),
              f"{name}: {role} SCRATCH_DIR={scratch} is a volume of its own that fails writes when full (ephemeral claim)")
        # Every folder a setting points into is a volume (the root is
        # read-only): the settings ending in _DIR, the Typst mirror and
        # its fonts.
        values = dict(shared)
        values.update({k: v for k, v in env.items() if v is not None})
        for k, v in sorted(values.items()):
            # The restore guard's folder is web's alone (serve.go,
            # startWeb); the other roles need only the setting.
            if k == "SYNC_LINEAGE_DIR" and role != "web":
                continue
            if (k.endswith("_DIR") or k in ("TYPST_PACKAGES", "TYPST_SHARED_FONTS")) and v.startswith("/") \
                    and not v.startswith("/usr/"):
                check(any(v == m or v.startswith(m.rstrip("/") + "/") for m in mounts),
                      f"{name}: {role} {k}={v} is on a mounted volume")
        # The SHUTDOWN_SECONDS the process runs with: its own variable
        # (role config) over the ConfigMap's, else the server's default.
        shutdown = int(env.get("SHUTDOWN_SECONDS") or shared.get("SHUTDOWN_SECONDS") or fig["shutdownSecondsDefault"])
        pre = c.get("lifecycle", {}).get("preStop", {}).get("sleep", {}).get("seconds", 0)
        waits = fig["afterGraceSeconds"][role]
        need = pre + shutdown + waits + fig["reporterFlush"]
        grace = spec.get("terminationGracePeriodSeconds", 30)
        check(grace >= need, f"{name}: {role} grace {grace}s covers preStop {pre} + SHUTDOWN_SECONDS {shutdown} + internal/stopping's waits {waits} + the reporter's flush {fig['reporterFlush']} = {need}s")
        # Every setting passed is one the server reads.
        known = settings_read(config_dir)
        # POD_IP is not a setting: the pod's address from the downward
        # API, which INTERNAL_LISTEN names as $(POD_IP).
        for k in sorted((set(env) | set(shared)) - {"POD_IP"}):
            if k not in known:
                check(False, f"{name}: {role} passes {k}, which internal/config does not read")
    hpas = by_kind(objs, "HorizontalPodAutoscaler")
    check([h["spec"]["scaleTargetRef"]["name"] for h in hpas] == ["hearth-web"], f"{name}: one HPA, on web")
    pdbs = {p["spec"]["selector"]["matchLabels"].get("app.kubernetes.io/component") for p in by_kind(objs, "PodDisruptionBudget")}
    check(pdbs == {"web", "jobs"}, f"{name}: a PodDisruptionBudget per role ({sorted(x for x in pdbs if x)})")
    check(job is not None, f"{name}: the migration Job")
    if job:
        hooks = job["metadata"].get("annotations", {}).get("helm.sh/hook", "")
        check(set(hooks.split(",")) == {"pre-install", "pre-upgrade"}, f"{name}: the Job is a pre-install, pre-upgrade hook")
        jc = job["spec"]["template"]["spec"]["containers"][0]
        check(jc.get("args") == ["migrate"], f"{name}: the Job runs `hearth migrate`")
    if not full:
        return
    # Every secret file the server reads is mounted, in some role and in
    # the Job (it loads the whole configuration).
    for f in sorted(secret_files(config_dir)):
        where = []
        for role, (spec, c, env) in pods.items():
            v = env.get(f)
            if v and v.startswith("/run/hearth/secrets/") and v.rsplit("/", 1)[1] in projected_paths(spec):
                where.append(role)
        check(bool(where), f"{name}: {f} is mounted ({', '.join(where) or 'nowhere'})")
        if job:
            jspec = job["spec"]["template"]["spec"]
            jenv = env_of(jspec["containers"][0])
            v = jenv.get(f)
            if "web" in where:
                check(bool(v) and v.rsplit("/", 1)[1] in projected_paths(jspec), f"{name}: {f} is mounted in the migration Job")
    sm = by_kind(objs, "ServiceMonitor")
    check(len(sm) == 1, f"{name}: a ServiceMonitor")
    if sm:
        sel = sm[0]["spec"]["selector"]["matchLabels"]
        covered = set()
        for s in by_kind(objs, "Service"):
            labels = s["metadata"].get("labels", {})
            if all(labels.get(k) == v for k, v in sel.items()) and any(p.get("name") == "metrics" for p in s["spec"]["ports"]):
                covered.add(s["spec"]["selector"].get("app.kubernetes.io/component"))
        check(covered == {"web", "jobs"}, f"{name}: the ServiceMonitor covers both roles' metrics ({sorted(x for x in covered if x)})")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--config", required=True, help="the folder internal/config")
    ap.add_argument("--budget", required=True, help="internal/stopping/budget.json")
    ap.add_argument("--reporter", required=True, help="internal/observe/reporter.go")
    ap.add_argument("--values", required=True, help="the chart's values.yaml as JSON")
    ap.add_argument("--render", action="append", required=True,
                    help="NAME=FILE: a render as a JSON array; NAME full or starting full- gets the full checks")
    a = ap.parse_args()
    fig = stop_figures(a.budget, a.reporter, a.config)
    print(f"internal/stopping's waits after the requests' grace: {fig['afterGraceSeconds']} ({fig['steps']})")
    check_stopping_values(json.load(open(a.values)), fig)
    for r in a.render:
        name, path = r.split("=", 1)
        check_render(json.load(open(path)), name, a.config, fig, full=name == "full" or name.startswith("full-"))
    if failures:
        print(f"{len(failures)} check(s) failed", file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
