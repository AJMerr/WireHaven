// Host facts arrive from machines on the LAN, so every value is set as text, never parsed as HTML.
function h(tag, attrs = {}, ...children) {
  const el = document.createElement(tag);
  for (const [key, value] of Object.entries(attrs)) {
    if (value != null) el.setAttribute(key, value);
  }
  el.append(...children.flat().filter((c) => c != null && c !== false));
  return el;
}

const units = ["B", "KB", "MB", "GB", "TB", "PB"];

function bytes(n) {
  let i = 0;
  while (n >= 1000 && i < units.length - 1) {
    n /= 1000;
    i++;
  }
  return `${n >= 100 || i === 0 ? Math.round(n) : n.toFixed(1)} ${units[i]}`;
}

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

function plural(n, word) {
  return `${n} ${word}${n === 1 ? "" : "s"}`;
}

function title(f) {
  const name = [f.vendor, f.product].filter(Boolean).join(" ");
  return name || "Unidentified machine";
}

function gpuLabel(g) {
  return `${g.vendor || "GPU"} ${g.vendor_id.replace(/^0x/, "")}:${g.device_id.replace(/^0x/, "")}`;
}

function firmware(f) {
  if (!f.firmware.uefi) return h("span", { class: "warn" }, "Legacy BIOS");
  if (f.firmware.secure_boot) return h("span", { class: "warn" }, "Secure Boot on");
  return "UEFI";
}

function unit(host, arrived) {
  const f = host.facts;
  const disks = f.disks ?? [];
  const gpus = f.gpus ?? [];
  const totalDisk = disks.reduce((sum, d) => sum + d.size_bytes, 0);

  const summary = h("summary", {},
    h("span", { class: "state" }, h("span", { class: "led", "aria-hidden": "true" }), "Unprovisioned"),
    h("span", { class: "identity" }, h("strong", {}, title(f)), h("span", {}, host.boot_mac)),
    h("span", { class: "fact", "data-label": "Processor" }, f.cpu.model || "Unknown CPU", h("small", {}, plural(f.cpu.threads, "thread"))),
    h("span", { class: "fact", "data-label": "Memory" }, memory(f.memory_bytes)),
    h("span", { class: "fact", "data-label": "Graphics" }, gpus.length ? gpus.map(gpuLabel).join(", ") : h("small", {}, "None detected")),
    h("span", { class: "fact", "data-label": "Storage" }, disks.length ? bytes(totalDisk) : "No disks", disks.length ? h("small", {}, plural(disks.length, "disk")) : null),
    h("span", { class: "fact", "data-label": "Firmware" }, firmware(f), h("small", { class: "seen", title: new Date(host.last_seen).toLocaleString() }, `seen ${ago(host.last_seen)}`)),
  );

  const details = h("div", { class: "unit-details" },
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
        h("dt", {}, "Serial"), h("dd", {}, f.serial || "Not reported"),
        h("dt", {}, "System UUID"), h("dd", {}, f.system_uuid || "Not reported"),
        h("dt", {}, "Registered"), h("dd", {}, new Date(host.first_seen).toLocaleString()),
      ),
    ),
  );

  return h("li", {}, h("details", { class: `unit${arrived ? " arrived" : ""}`, "data-id": host.id }, summary, details));
}

class HostList extends HTMLElement {
  #events;
  #seen = null;

  connectedCallback() {
    this.load();
    this.#events = new EventSource("/api/v1/events");
    this.#events.addEventListener("hosts", () => this.load());
  }

  disconnectedCallback() {
    this.#events?.close();
  }

  async load() {
    let hosts;
    try {
      const res = await fetch("/api/v1/hosts");
      if (!res.ok) throw new Error(`${res.status} ${res.statusText}`);
      hosts = await res.json();
    } catch (err) {
      this.replaceChildren(h("div", { class: "notice error", role: "alert" },
        h("strong", {}, "Can't load hosts"),
        h("p", {}, `The WireHaven server didn't answer (${err.message}). Check that it's running, then reload.`),
      ));
      return;
    }
    this.render(hosts);
  }

  render(hosts) {
    const open = new Set([...this.querySelectorAll("details[open]")].map((d) => d.dataset.id));
    const previous = this.#seen;
    this.#seen = new Set(hosts.map((host) => String(host.id)));

    document.getElementById("summary").textContent = hosts.length
      ? `${plural(hosts.length, "host")}, ${hosts.length} unprovisioned`
      : "";

    if (!hosts.length) {
      this.replaceChildren(h("div", { class: "notice" },
        h("strong", {}, "No hosts yet"),
        h("p", {}, "Set a machine to boot from the network. It appears here as soon as it registers."),
      ));
      return;
    }

    const rows = hosts.map((host) => {
      const row = unit(host, previous && !previous.has(String(host.id)));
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
  }
}

customElements.define("wh-host-list", HostList);
