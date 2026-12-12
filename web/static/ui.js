// Host facts and install logs arrive from machines on the LAN, so every value is set as
// text, never parsed as HTML.
export function h(tag, attrs = {}, ...children) {
  const el = document.createElement(tag);
  for (const [key, value] of Object.entries(attrs)) {
    if (value == null || value === false) continue;
    if (key.startsWith("on")) el.addEventListener(key.slice(2), value);
    else el.setAttribute(key, value === true ? "" : value);
  }
  el.append(...children.flat().filter((c) => c != null && c !== false));
  return el;
}

const units = ["B", "KB", "MB", "GB", "TB", "PB"];

export function bytes(n) {
  let i = 0;
  while (n >= 1000 && i < units.length - 1) {
    n /= 1000;
    i++;
  }
  return `${n >= 100 || i === 0 ? Math.round(n) : n.toFixed(1)} ${units[i]}`;
}

export function plural(n, word) {
  return `${n} ${word}${n === 1 ? "" : "s"}`;
}

export function machineName(f) {
  return [f.vendor, f.product].filter(Boolean).join(" ") || "Unidentified machine";
}

// The value the admin retypes to confirm a disk: its serial, or its name when it has none.
export function diskConfirmation(disk) {
  return disk.serial || disk.name;
}

export async function send(method, url, body) {
  const res = await fetch(url, {
    method,
    headers: body ? { "Content-Type": "application/json" } : {},
    body: body ? JSON.stringify(body) : undefined,
  });
  if (!res.ok) throw new Error((await res.text()).trim() || `${res.status} ${res.statusText}`);
  return res.status === 204 ? null : res.json();
}
