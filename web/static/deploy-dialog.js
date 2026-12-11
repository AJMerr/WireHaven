import { h, bytes, diskConfirmation, send } from "./ui.js";

function field(label, control, hint) {
  return h("label", { class: "field" }, h("span", {}, label), control, hint ? h("small", {}, hint) : null);
}

function diskLabel(d) {
  return [d.name, bytes(d.size_bytes), d.model, d.removable && "removable"].filter(Boolean).join(", ");
}

// openDeployDialog asks for what to install on host and queues the deployment.
export function openDeployDialog(host) {
  const disks = [...(host.facts.disks ?? [])].sort((a, b) => a.removable - b.removable || b.size_bytes - a.size_bytes);
  const localZone = Intl.DateTimeFormat().resolvedOptions().timeZone;

  const hostname = h("input", { name: "hostname", required: true, autocomplete: "off", spellcheck: "false", pattern: "[a-z0-9]([a-z0-9\\-]{0,61}[a-z0-9])?", value: host.hostname || "" });
  const disk = h("select", { name: "disk", required: true }, disks.map((d) => h("option", { value: d.name }, diskLabel(d))));
  const username = h("input", { name: "username", required: true, autocomplete: "off", spellcheck: "false", pattern: "[a-z_][a-z0-9_\\-]{0,31}" });
  const password = h("input", { name: "password", type: "password", required: true, autocomplete: "new-password" });
  const repeat = h("input", { name: "repeat", type: "password", required: true, autocomplete: "new-password" });
  const timezone = h("select", { name: "timezone" }, Intl.supportedValuesOf("timeZone").map((z) => h("option", { value: z, selected: z === localZone }, z)));
  const locale = h("input", { name: "locale", required: true, value: "en_US.UTF-8", spellcheck: "false" });
  const keymap = h("input", { name: "keymap", required: true, value: "us", spellcheck: "false" });
  const confirmHostname = h("input", { name: "confirm_hostname", required: true, autocomplete: "off", spellcheck: "false" });
  const confirmDisk = h("input", { name: "confirm_disk", required: true, autocomplete: "off", spellcheck: "false" });
  const confirmDiskLabel = h("span");
  const erasing = h("p");
  const error = h("p", { class: "form-error", role: "alert" });
  const submit = h("button", { type: "submit", class: "button danger" }, "Erase disk and deploy");

  const selectedDisk = () => disks.find((d) => d.name === disk.value);

  function update() {
    const d = selectedDisk();
    const confirmation = d ? diskConfirmation(d) : "";
    confirmDiskLabel.replaceChildren(`Type the disk ${d?.serial ? "serial" : "name"} `, h("code", {}, confirmation));
    erasing.replaceChildren("Everything on ", h("strong", {}, d ? diskLabel(d) : "the disk"), " will be erased, including other operating systems.");
    repeat.setCustomValidity(repeat.value && repeat.value !== password.value ? "The passwords don't match." : "");
    submit.disabled = !hostname.value || confirmHostname.value !== hostname.value || confirmDisk.value !== confirmation;
  }

  const form = h("form", { method: "dialog", oninput: update, onchange: update },
    h("header", {},
      h("h2", {}, host.hostname ? `Reinstall ${host.hostname}` : "Deploy Arch Linux"),
      h("p", {}, "Installs Arch Linux with KDE Plasma. The install starts the next time this machine boots from the network."),
    ),
    h("fieldset", {}, h("legend", {}, "Machine"),
      field("Hostname", hostname, "Lowercase letters, digits and hyphens."),
      field("Disk", disk),
    ),
    h("fieldset", {}, h("legend", {}, "Account"),
      field("Username", username, "Can use sudo."),
      field("Password", password),
      field("Repeat password", repeat),
    ),
    h("fieldset", {}, h("legend", {}, "Region"),
      field("Timezone", timezone),
      field("Locale", locale),
      field("Keyboard layout", keymap),
    ),
    h("fieldset", { class: "danger-zone" }, h("legend", {}, "Confirm"),
      erasing,
      h("label", { class: "field" }, h("span", {}, "Type the hostname"), confirmHostname),
      h("label", { class: "field" }, confirmDiskLabel, confirmDisk),
    ),
    error,
    h("footer", {},
      h("button", { type: "button", class: "button quiet", onclick: () => dialog.close() }, "Cancel"),
      submit,
    ),
  );

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (!form.reportValidity()) return;
    submit.disabled = true;
    error.textContent = "";
    try {
      await send("POST", `/api/v1/hosts/${host.id}/deployments`, {
        hostname: hostname.value,
        disk: disk.value,
        username: username.value,
        password: password.value,
        timezone: timezone.value,
        locale: locale.value,
        keymap: keymap.value,
        confirm_hostname: confirmHostname.value,
        confirm_disk: confirmDisk.value,
      });
      dialog.close();
    } catch (err) {
      error.textContent = `Couldn't queue the deployment: ${err.message}`;
      update();
    }
  });

  const dialog = h("dialog", { class: "deploy-dialog", "aria-label": "Deploy Arch Linux", onclose: () => dialog.remove() }, form);
  document.body.append(dialog);
  update();
  dialog.showModal();
}
