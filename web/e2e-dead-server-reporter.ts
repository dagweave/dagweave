// A run whose server was killed and a run the diff broke both exit 1 and both
// print failures, so only the arithmetic separates them and a human was doing it.
// This does the subtraction, reads the port pair before teardown closes it, and
// says which happened. It never changes the status: a killed run still fails.

import net from "node:net";
import path from "node:path";
import { readFileSync } from "node:fs";
import type { FullConfig, Reporter, Suite, TestCase, TestResult } from "@playwright/test/reporter";

type Options = { apiPort: number; webPort: number };

const RULE = "=".repeat(78);

// A RST to a SYN, which a live server has no transient version of. A reset does.
const REFUSAL = /ERR_CONNECTION_REFUSED|ECONNREFUSED/;

// The port keeps a spec that stubs a refusal against some other host out of the count.
function isOurRefusal(message: string, ports: number[]): boolean {
  return REFUSAL.test(message) && ports.some((p) => message.includes(`:${p}`));
}

function accepting(port: number): Promise<boolean> {
  return new Promise((resolve) => {
    const sock = net.connect({ host: "127.0.0.1", port });
    const done = (up: boolean) => {
      sock.destroy();
      resolve(up);
    };
    sock.setTimeout(2000);
    sock.once("connect", () => done(true));
    sock.once("timeout", () => done(false));
    sock.once("error", () => done(false));
  });
}

// Global kills only, and dmesg is closed here, so a delta is evidence not proof.
function oomKills(): number | null {
  try {
    const line = readFileSync("/proc/vmstat", "utf8")
      .split("\n")
      .find((l) => l.startsWith("oom_kill "));
    const n = line ? Number(line.slice("oom_kill ".length)) : NaN;
    return Number.isFinite(n) ? n : null;
  } catch {
    return null;
  }
}

export default class DeadServerReporter implements Reporter {
  private apiPort: number;
  private webPort: number;
  private ports: number[];
  private root: Suite | undefined;
  private planned = 0;
  private refused = new Set<TestCase>();
  private pairAtDeath: Promise<{ api: boolean; web: boolean }> | undefined;
  private oomAtStart: number | null = null;

  constructor(options: Options) {
    this.apiPort = options.apiPort;
    this.webPort = options.webPort;
    this.ports = [options.apiPort, options.webPort];
  }

  onBegin(_config: FullConfig, suite: Suite) {
    this.root = suite;
    this.planned = suite.allTests().length;
    this.oomAtStart = oomKills();
  }

  onTestEnd(test: TestCase, result: TestResult) {
    if (!result.errors.some((e) => isOurRefusal(e.message ?? "", this.ports))) return;
    this.refused.add(test);
    // Read the pair now. By onEnd Playwright has torn both servers down.
    if (!this.pairAtDeath) {
      this.pairAtDeath = Promise.all([accepting(this.apiPort), accepting(this.webPort)]).then(
        ([api, web]) => ({ api, web }),
      );
    }
  }

  async onEnd() {
    if (!this.root) return;
    const tests = this.root.allTests();
    const failed = tests.filter((t) => t.outcome() === "unexpected");
    const killed = failed.filter((t) => this.refused.has(t));
    if (killed.length === 0) return;

    const passed = tests.filter((t) => t.outcome() === "expected").length;
    const flaky = tests.filter((t) => t.outcome() === "flaky").length;
    const skipped = tests.filter((t) => t.outcome() === "skipped").length;
    const pair = this.pairAtDeath ? await this.pairAtDeath : undefined;
    const oomAtEnd = oomKills();

    const first = killed[0];
    const rest = failed.length - killed.length;

    const out: string[] = [
      "",
      RULE,
      "E2E: THE SERVER DIED DURING THIS RUN. Do not bisect the diff.",
      RULE,
      `  ${this.planned} planned = ${passed} passed + ${failed.length} failed + ${flaky} flaky + ${skipped} skipped.`,
      skipped > 0
        ? `  ${skipped} of them never ran, so the count is short as well as red.`
        : "  Those add up, so every test ran and the count is not the tell here.",
      "",
      rest === 0
        ? `  All ${failed.length} failures carry a connection refusal on this run's own`
        : `  ${killed.length} of the ${failed.length} failures carry a refusal on this run's own`,
      "  ports, which is not a thing a diff can cause. The first is:",
      "",
      `    ${where(first)}`,
      `    ${first.title}`,
      "",
      rest === 0
        ? "  Everything below it in file order is the cascade behind that one."
        : `  The other ${rest} failed some other way. Read those, and nothing else here.`,
    ];

    if (pair) {
      out.push(
        "",
        "  The pair, read the moment the first refusal landed:",
        `    :${this.apiPort}  go api  ${pair.api ? "accepting" : "not accepting"}`,
        `    :${this.webPort}  next    ${pair.web ? "accepting" : "not accepting"}`,
      );
      if (pair.api !== pair.web) {
        out.push(
          "  One of the pair went and the other did not, which is not what anything",
          "  acting on a port pair does.",
        );
      }
    }

    if (this.oomAtStart !== null && oomAtEnd !== null) {
      const kills = oomAtEnd - this.oomAtStart;
      out.push("");
      if (kills > 0) {
        out.push(
          `  /proc/vmstat counted ${kills} oom kill${kills === 1 ? "" : "s"} on this box inside this run's own`,
          "  window, so memory is the likely cause. It stays inference: dmesg is closed to",
          "  this user, and that counter is the whole box rather than this checkout.",
        );
      } else {
        out.push(
          "  /proc/vmstat counted no oom kill on this box during the run, so this was not",
          "  the box out of memory. Something else took the server.",
        );
      }
    }

    out.push(
      "",
      "  One browser suite at a time on this box. Re-run this alone before you read",
      "  the diff.",
      RULE,
      "",
    );
    console.log(out.join("\n"));
  }
}

function where(test: TestCase): string {
  const file = path.relative(process.cwd(), test.location.file);
  return `${file}:${test.location.line}:${test.location.column}`;
}
