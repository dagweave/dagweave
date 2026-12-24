// Seed data for the "before" captures: real workflows from the Go API, runs and triggers mocked at the network.
const ago = (m) => new Date(Date.now() - m * 60000).toISOString();
export function build(wfs) {
  const by = (n) => wfs.find((w) => w.name === n)?.id ?? wfs[0].id;
  const spec = [
    ["ci-example", "FAILED", 12, 3.4, "cron", "build-image", "exit code 1: go test ./... failed in pkg/store"],
    ["ci-example", "RUNNING", 2, 0, "webhook"],
    ["ci-example", "SUCCEEDED", 190, 4.1, "webhook"],
    ["ci-example", "FAILED", 410, 2.9, "webhook", "build-image", "exit code 1: go test ./... failed in pkg/store"],
    ["ci-example", "SUCCEEDED", 600, 4.4, "manual"],
    ["map-reduce", "SUCCEEDED", 45, 12.2, "cron"],
    ["map-reduce", "SUCCEEDED", 1485, 11.8, "cron"],
    ["map-reduce", "ERROR", 2925, 0.5, "cron", "split", "pod deleted: node pressure eviction"],
    ["data-transformations", "QUEUED", 1, 0, "manual"],
    ["data-transformations", "PENDING", 3, 0, "manual"],
    ["data-transformations", "SUCCEEDED", 300, 7.7, "manual"],
    ["retry-backoff", "FAILED", 75, 6.0, "api", "flaky", "exit code 1 after 5 attempts"],
    ["retry-backoff", "SUPERSEDED", 800, 1.0, "api"],
    ["dag-diamond", "SUCCEEDED", 20, 1.3, "manual"],
    ["dag-diamond", "SUCCEEDED", 1300, 1.2, "manual"],
    ["artifact-passing", "SUCCEEDED", 130, 2.0, "github"],
    ["artifact-passing", "FAILED", 1500, 0.6, "github", "consume-artifact", "artifact message not found in s3://acme-ci/artifacts"],
    ["hello-world", "SUCCEEDED", 60, 0.2, "cron"],
    ["hello-world", "SUCCEEDED", 120, 0.2, "cron"],
    ["hello-world", "SUCCEEDED", 180, 0.2, "cron"],
    ["coinflip", "SUCCEEDED", 500, 0.4, "manual"],
    ["loops", "SUCCEEDED", 900, 0.9, "manual"],
    ["exit-handlers", "SUCCEEDED", 1000, 0.5, "manual"],
    ["exit-handlers", "FAILED", 1700, 0.7, "manual", "intentional-fail", "exit code 1"],
  ];
  const runs = spec.map(([wn, phase, startedMin, durMin, source, causeNode, causeMsg], i) => {
    const started = ago(startedMin);
    const done = phase === "SUCCEEDED" || phase === "FAILED" || phase === "ERROR" || phase === "SUPERSEDED";
    return {
      id: "run-" + String(i + 1).padStart(3, "0"), workflowId: by(wn), workflowName: wn, connectorId: "c1",
      phase, source, actorEmail: source === "manual" ? "priya@acme.dev" : undefined,
      startedAt: phase === "QUEUED" ? undefined : started,
      createdAt: started,
      finishedAt: done ? new Date(Date.parse(started) + durMin * 60000).toISOString() : undefined,
      rootCauseNode: causeNode, rootCauseMessage: causeMsg,
    };
  });
  const detail = (r) => {
    const names = r.workflowName === "ci-example" ? ["checkout", "unit-tests", "build-image", "push-image", "notify"]
      : ["prepare", "step-a", "step-b", "collect"];
    const t0 = Date.parse(r.createdAt);
    const nodes = names.map((n, i) => {
      let phase = "SUCCEEDED";
      if (r.phase === "RUNNING") phase = i < 2 ? "SUCCEEDED" : i === 2 ? "RUNNING" : "PENDING";
      else if (r.phase === "QUEUED" || r.phase === "PENDING") phase = "PENDING";
      else if (r.phase === "FAILED" || r.phase === "ERROR") phase = n === r.rootCauseNode || (!r.rootCauseNode && i === 2) ? "FAILED" : i > 2 ? "PENDING" : "SUCCEEDED";
      return { id: r.id + "-n" + i, name: n, phase, hasPod: true, startedAt: new Date(t0 + i * 40000).toISOString(),
        finishedAt: phase === "SUCCEEDED" || phase === "FAILED" ? new Date(t0 + i * 40000 + 38000).toISOString() : undefined,
        message: phase === "FAILED" ? r.rootCauseMessage : undefined };
    });
    return { ...r, connectorName: "prod-eks", nodes, params: { image: "ghcr.io/acme/api", branch: "main", retries: "3" }, message: r.phase === "FAILED" ? r.rootCauseMessage : undefined,
      triggeredBy: { kind: r.source }, artifactViewer: false };
  };
  const logFor = (r, nodeIdx) => {
    const lines = [];
    const T = (s) => new Date(Date.parse(r.createdAt) + s * 1000).toISOString().slice(11, 23);
    for (let i = 0; i < 4200; i++) {
      const lvl = i % 97 === 0 ? "WARN" : "INFO";
      lines.push(T(i / 8) + " " + lvl + " [worker-" + (i % 8) + "] " + (i % 211 === 0 ? "retrying request to registry.acme.dev (attempt " + (1 + (i % 3)) + "/3)" : "compiled package pkg/mod" + (i % 340) + "/svc" + (i % 17) + " in " + (20 + (i * 7) % 400) + "ms"));
    }
    if (r.phase === "FAILED") {
      lines.push(T(560) + " ERROR --- FAIL: TestStoreCommit (0.84s)", "    store_test.go:212: expected 3 rows, got 2", "panic: runtime error: index out of range [2] with length 2", "goroutine 41 [running]:", "acme/pkg/store.(*Tx).Commit(0xc0001a2000)", "\t/src/pkg/store/tx.go:88 +0x1c5", "exit code 1");
    }
    return lines.join("\n");
  };
  const triggers = [
    { id: "t1", workflowId: by("ci-example"), workflowName: "ci-example", connectorId: "c1", namespace: "ci", type: "webhook", enabled: true, signed: true, webhookUrl: "https://dagweave.acme.dev/hooks/t1", lastFiredAt: ago(2), lastRunId: "run-002" },
    { id: "t2", workflowId: by("map-reduce"), workflowName: "map-reduce", connectorId: "c1", namespace: "data", type: "cron", enabled: true, cronSpec: "*/30 * * * *", concurrencyPolicy: "Forbid", nextFireAt: new Date(Date.now() + 14 * 60000).toISOString(), lastFiredAt: ago(45), lastRunId: "run-006" },
    { id: "t3", workflowId: by("hello-world"), workflowName: "hello-world", connectorId: "c1", namespace: "default", type: "cron", enabled: false, cronSpec: "0 * * * *", lastError: "connector prod-eks was offline at 03:00" },
    { id: "t4", workflowId: by("artifact-passing"), workflowName: "artifact-passing", connectorId: "c1", namespace: "ci", type: "github", enabled: true, gitRepo: "acme/flows", gitBranch: "main", lastFiredAt: ago(130), lastRunId: "run-016" },
  ];
  const health = wfs.map((w) => {
    const rs = runs.filter((r) => r.workflowId === w.id);
    const f = rs.filter((r) => r.phase === "FAILED" || r.phase === "ERROR").length;
    const s = rs.filter((r) => r.phase === "SUCCEEDED").length;
    return { workflowId: w.id, workflowName: w.name, total: rs.length, succeeded: s, failed: f, errored: 0, running: rs.filter((r) => r.phase === "RUNNING").length, queued: 0, successRate: rs.length ? s / Math.max(1, s + f) : 0, runtimeP50Sec: 180, runtimeP95Sec: 400, runtimeSamples: s, failedRuntimeP50Sec: 90, failedRuntimeSamples: f, recentTerminal: s + f, recentFailed: f, priorTerminal: s + f, priorFailed: 0 };
  });
  const connectors = [{ id: "c1", name: "prod-eks", status: "online", kind: "cluster", connectorVersion: "0.1.6", lastSeenAt: ago(0), servedInstances: [] }];
  return { runs, detail, logFor, triggers, health, connectors, by };
}
