import { h, bytes, plural, machineName, send } from "./ui.js";
import { openDeployDialog } from "./deploy-dialog.js";

function memory(n) {
  return `${Math.round(n / 2 ** 30)} GiB`;
}

const relative = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });

function ago(iso) {
  const seconds = (new Date(iso) - Date.now()) / 1000;
  for (const [unit, size] of [["day", 86400], ["hour", 3600], ["minute", 60]]) {
    if (Math.abs(seconds) >= size) return relative.format(Math.round(seconds / size), unit);
  }
  return relative.format(0, "minute");
}

function gpuLabel(g) {
  return `${g.vendor || "GPU"} ${g.vendor_id.replace(/^0x/, "")}:${g.device_id.replace(/^0x/, "")}`;
}

function firmware(f) {
  if (!f.firmware.uefi) return h("span", { class: "warn" }, "Legacy BIOS");
  if (f.firmware.secure_boot) return h("span", { class: "warn" }, "Secure Boot on");
  return "UEFI";
}

const stateLabels = {
  unprovisioned: "Unprovisioned",
  queued: "Queued",
  installing: "Installing",
  installed: "Installed",
  failed: "Install failed",
};

function hostState(host, dep) {
  if (dep?.state === "queued") return "queued";
  if (dep?.state === "running") return "installing";
  if (dep?.state === "failed") return "failed";
  return host.hostname ? "installed" : "unprovisioned";
}

// Why this host can't be deployed yet, if anything stands in the way.
function deployBlocker(f) {
  if (!f.firmware.uefi) return "WireHaven installs only on UEFI machines. Switch the firmware out of legacy BIOS mode.";
  if (f.firmware.secure_boot) return "Turn off Secure Boot in the firmware settings, then boot the machine from the network again.";
  if (!f.disks?.length) return "This machine reported no disks.";
  return null;
}

function deploymentPanel(host, dep, state, actions) {
  const panel = h("section", { class: "deploy-panel", "data-state": state }, h("h2", {}, "Deployment"));
  const log = dep && (state === "installing" || state === "failed")
    ? h("pre", { class: "log", "data-deployment": dep.id, tabindex: "0", "aria-label": "Install log" })
    : null;

  switch (state) {
    case "queued":
      panel.append(
        h("p", {}, "Queued to install as ", h("strong", {}, dep.hostname), ` on ${dep.disk}. Boot this machine from the network to start the install.`),
        h("div", { class: "actions" }, h("button", { class: "button quiet", onclick: () => actions.cancel(dep, false) }, "Cancel deployment")),
      );
      break;
    case "installing":
      panel.append(
        h("p", {}, "Installing as ", h("strong", {}, dep.hostname), ` on ${dep.disk}: `, dep.step || "starting"),
        log,
        h("div", { class: "actions" }, h("button", { class: "button quiet", onclick: () => actions.cancel(dep, true) }, "Cancel deployment")),
      );
      break;
    case "failed":
      panel.append(
        h("p", { class: "deploy-error" }, dep.error || "The install failed."),
        log,
        deployActions(host, "Deploy again", actions),
      );
      break;
    case "installed":
      panel.append(
        h("p", {}, "Installed as ", h("strong", {}, host.hostname), dep?.state === "succeeded" ? ` ${ago(dep.finished_at)}.` : "."),
        deployActions(host, "Reinstall", actions),
      );
      break;
    default:
      panel.append(
        h("p", {}, "Not installed yet."),
        deployActions(host, "Deploy Arch Linux", actions),
      );
  }
  return panel;
}

function deployActions(host, label, actions) {
  const blocker = deployBlocker(host.facts);
  return h("div", { class: "actions" },
    h("button", { class: "button primary", disabled: Boolean(blocker), onclick: () => actions.deploy(host) }, label),
    blocker ? h("small", {}, blocker) : null,
  );
}

function unit(host, dep, arrived, actions) {
  const f = host.facts;
  const disks = f.disks ?? [];
  const gpus = f.gpus ?? [];
  const totalDisk = disks.reduce((sum, d) => sum + d.size_bytes, 0);
  const state = hostState(host, dep);

  const summary = h("summary", {},
    h("span", { class: "state", "data-state": state },
      h("span", { class: "led", "aria-hidden": "true" }),
      h("span", {}, stateLabels[state], state === "installing" && dep.step ? h("small", {}, dep.step) : null),
    ),
    h("span", { class: "identity" }, h("strong", {}, host.hostname || machineName(f)), h("span", {}, host.boot_mac)),
    h("span", { class: "fact", "data-label": "Processor" }, f.cpu.model || "Unknown CPU", h("small", {}, plural(f.cpu.threads, "thread"))),
    h("span", { class: "fact", "data-label": "Memory" }, memory(f.memory_bytes)),
    h("span", { class: "fact", "data-label": "Graphics" }, gpus.length ? gpus.map(gpuLabel).join(", ") : h("small", {}, "None detected")),
    h("span", { class: "fact", "data-label": "Storage" }, disks.length ? bytes(totalDisk) : "No disks", disks.length ? h("small", {}, plural(disks.length, "disk")) : null),
    h("span", { class: "fact", "data-label": "Firmware" }, firmware(f), h("small", { class: "seen", title: new Date(host.last_seen).toLocaleString() }, `seen ${ago(host.last_seen)}`)),
  );

  const details = h("div", { class: "unit-details" },
    deploymentPanel(host, dep, state, actions),
    h("section", {},
      h("h2", {}, "Disks"),
      disks.length
        ? h("dl", {}, disks.flatMap((d) => [
            h("dt", {}, d.name),
            h("dd", {}, [bytes(d.size_bytes), d.model, d.serial && `serial ${d.serial}`, d.rotational && "spinning", d.removable && "removable"].filter(Boolean).join(", ")),
          ]))
        : h("p", {}, "No disks found. A host needs a disk before it can be deployed."),
    ),
    h("section", {},
      h("h2", {}, "Network"),
      h("dl", {}, (f.nics ?? []).flatMap((n) => [
        h("dt", {}, n.name),
        h("dd", {}, [n.mac, n.speed_mbps && `${n.speed_mbps} Mb/s`, n.mac === host.boot_mac && "boots from here"].filter(Boolean).join(", ")),
      ])),
    ),
    h("section", {},
      h("h2", {}, "Machine"),
      h("dl", {},
        h("dt", {}, "Model"), h("dd", {}, machineName(f)),
        h("dt", {}, "Serial"), h("dd", {}, f.serial || "Not reported"),
        h("dt", {}, "System UUID"), h("dd", {}, f.system_uuid || "Not reported"),
        h("dt", {}, "Registered"), h("dd", {}, new Date(host.first_seen).toLocaleString()),
      ),
    ),
  );

  return h("li", {}, h("details", { class: `unit${arrived ? " arrived" : ""}`, "data-id": host.id }, summary, details));
}

const maxLogLines = 1000;

class HostList extends HTMLElement {
  #events;
  #seen = null;
  // Install logs by deployment id, kept across re-renders: { seq, lines }.
  #logs = new Map();
  #logLoads = new Map();
  #actions = {
    deploy: (host) => openDeployDialog(host),
    cancel: (dep, running) => this.cancel(dep, running),
  };

  connectedCallback() {
    this.load();
    this.#events = new EventSource("/api/v1/events");
    this.#events.addEventListener("hosts", () => this.load());
    this.#events.addEventListener("log", (e) => this.loadLog(Number(e.data)));
    this.addEventListener("toggle", (e) => {
      if (e.target.open) e.target.querySelectorAll("pre.log").forEach((pre) => this.loadLog(Number(pre.dataset.deployment)));
    }, true);
  }

  disconnectedCallback() {
    this.#events?.close();
  }

  async load() {
    let hosts, deployments;
    try {
      [hosts, deployments] = await Promise.all([send("GET", "/api/v1/hosts"), send("GET", "/api/v1/deployments")]);
    } catch (err) {
      this.replaceChildren(h("div", { class: "notice error", role: "alert" },
        h("strong", {}, "Can't load hosts"),
        h("p", {}, `The WireHaven server didn't answer (${err.message}). Check that it's running, then reload.`),
      ));
      return;
    }
    this.render(hosts, new Map(deployments.map((d) => [d.host_id, d])));
  }

  async cancel(dep, running) {
    if (running && !confirm(`Stop tracking the install of ${dep.hostname}? The machine keeps running whatever it was doing, and its disk may be left half-installed.`)) return;
    try {
      await send("POST", `/api/v1/deployments/${dep.id}/cancel`);
    } catch (err) {
      alert(`Couldn't cancel the deployment: ${err.message}`);
    }
  }

  // loadLog fetches new lines for an install log that's on screen. Loads for the same
  // deployment run one after another so lines are never appended twice.
  loadLog(id) {
    if (!this.querySelector(`details[open] pre.log[data-deployment="${id}"]`)) return;
    const previous = this.#logLoads.get(id) ?? Promise.resolve();
    const next = previous.then(async () => {
      const log = this.#logs.get(id) ?? { seq: -1, lines: [] };
      const rows = await send("GET", `/api/v1/deployments/${id}/log${log.seq >= 0 ? `?after=${log.seq}` : ""}`).catch(() => []);
      for (const row of rows) {
        log.lines.push(row.line);
        log.seq = row.seq;
      }
      log.lines.splice(0, Math.max(0, log.lines.length - maxLogLines));
      this.#logs.set(id, log);
      this.paintLog(id);
    });
    this.#logLoads.set(id, next);
  }

  paintLog(id, followTail) {
    const pre = this.querySelector(`pre.log[data-deployment="${id}"]`);
    if (!pre) return;
    const atBottom = followTail ?? pre.scrollHeight - pre.scrollTop - pre.clientHeight < 24;
    pre.textContent = (this.#logs.get(id)?.lines ?? []).join("\n");
    if (atBottom) pre.scrollTop = pre.scrollHeight;
  }

  render(hosts, deployments) {
    const open = new Set([...this.querySelectorAll("details[open]")].map((d) => d.dataset.id));
    const scrolled = new Map([...this.querySelectorAll("pre.log")].map((pre) => [pre.dataset.deployment, {
      top: pre.scrollTop,
      atBottom: pre.scrollHeight - pre.scrollTop - pre.clientHeight < 24,
    }]));
    const previous = this.#seen;
    this.#seen = new Set(hosts.map((host) => String(host.id)));

    const counts = new Map();
    for (const host of hosts) {
      const state = hostState(host, deployments.get(host.id));
      counts.set(state, (counts.get(state) ?? 0) + 1);
    }
    document.getElementById("summary").textContent = hosts.length
      ? `${plural(hosts.length, "host")}: ${[...counts].map(([state, n]) => `${n} ${stateLabels[state].toLowerCase()}`).join(", ")}`
      : "";

    if (!hosts.length) {
      this.replaceChildren(h("div", { class: "notice" },
        h("strong", {}, "No hosts yet"),
        h("p", {}, "Set a machine to boot from the network. It appears here as soon as it registers."),
      ));
      return;
    }

    const rows = hosts.map((host) => {
      const row = unit(host, deployments.get(host.id), previous && !previous.has(String(host.id)), this.#actions);
      if (open.has(String(host.id))) row.querySelector("details").open = true;
      return row;
    });
    this.replaceChildren(h("ul", { class: "rack", "aria-label": "Hosts" },
      h("li", { class: "rack-head", "aria-hidden": "true" },
        h("span", {}, "State"), h("span", {}, "Machine"), h("span", {}, "Processor"),
        h("span", {}, "Memory"), h("span", {}, "Graphics"), h("span", {}, "Storage"), h("span", {}, "Firmware"),
      ),
      rows,
    ));

    for (const pre of this.querySelectorAll("details[open] pre.log")) {
      const id = Number(pre.dataset.deployment);
      const before = scrolled.get(pre.dataset.deployment);
      if (this.#logs.has(id)) {
        this.paintLog(id, before?.atBottom ?? true);
        if (before && !before.atBottom) pre.scrollTop = before.top;
      }
      this.loadLog(id);
    }
  }
}

customElements.define("wh-host-list", HostList);
