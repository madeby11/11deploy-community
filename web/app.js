"use strict";
const callback = new URLSearchParams(location.search);
if (callback.has("code") || callback.has("state"))
  history.replaceState(null, "", "/#github");
const $ = (id) => document.getElementById(id);
const paths = {
  lock: "M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3M12 14v3",
  github:
    "M9 22v-3.3c-3 .9-4-1-4-1L3.5 16M15 22v-3.7c0-1-.4-1.6-.9-2 3-.4 6.2-1.4 6.2-6.4a5 5 0 0 0-1.3-3.4 4.8 4.8 0 0 0-.1-3.5S17.7 2.6 15 4a13 13 0 0 0-6 0C6.3 2.6 5.1 3 5.1 3a4.8 4.8 0 0 0-.1 3.5 5 5 0 0 0-1.3 3.4c0 5 3.2 6 6.2 6.4-.5.4-.9 1-.9 2",
  branch:
    "M6 3v12M9 18a3 3 0 1 1-6 0 3 3 0 0 1 6 0M21 6a3 3 0 1 1-6 0 3 3 0 0 1 6 0M18 9c0 6-12 2-12 6",
  moon: "M20.8 13a9 9 0 1 1-9.8-9.8A7 7 0 0 0 20.8 13Z",
  sun: "M17 12a5 5 0 1 1-10 0 5 5 0 0 1 10 0M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.4 1.4m11.2 11.2L19 19M5 19l1.4-1.4M17.6 6.4 19 5",
  arrow: "M5 12h14m-5-5 5 5-5 5",
  undo: "M3 5v6h6M4 11a8 8 0 1 1 1 7",
  bolt: "M13 2 4 14h7l-1 8 10-13h-8z",
  plus: "M12 5v14M5 12h14",
  close: "M6 6l12 12M6 18 18 6",
  up: "M12 16V3m-5 5 5-5 5 5M4 15v5h16v-5",
  search: "M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0m-2 5 6 6",
  exit: "M10 4H4v16h6m-1-8h12m-5-5 5 5-5 5",
  copy: "M9 9h11v12H9zM5 15H3V3h11v2",
  reload: "M20 10a8 8 0 1 0 0 5M20 4v6h-6",
  sites: "M3 4h18v16H3zM3 9h18M8 9v11",
  server: "M3 3h18v7H3zM3 14h18v7H3zM7 6.5h1M7 17.5h1",
  pulse: "M2 12h5l3-8 4 16 3-8h5",
  backup: "M4 5h16v4H4zM5 9v11h14V9m-9 4h4",
  link: "M6 18 18 6M7 6h11v11",
  file: "M6 3h8l5 5v13H6zM14 3v6h5M9 13h7m-7 4h5",
  box: "M12 2 2 7v10l10 5 10-5V7zM2 7l10 5 10-5M12 12v10M7 4.5l10 5",
};
function icon(name) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  const path = document.createElementNS(svg.namespaceURI, "path");
  for (const [k, v] of Object.entries({
    width: 16,
    height: 16,
    viewBox: "0 0 24 24",
    fill: "none",
    stroke: "currentColor",
    "stroke-width": 1.7,
    "stroke-linejoin": "round",
    "stroke-linecap": "round",
    "aria-hidden": true,
  }))
    svg.setAttribute(k, v);
  path.setAttribute("d", paths[name]);
  svg.append(path);
  return svg;
}
document
  .querySelectorAll("[data-icon]")
  .forEach((el) => el.prepend(icon(el.dataset.icon)));
function el(tag, cls, ...children) {
  const e = document.createElement(tag);
  e.className = cls;
  e.append(...children);
  return e;
}
const nav = document.querySelector("nav"),
  workspace = $("workspace"),
  form = $("deploy"),
  fields = form.elements;
let state,
  pending = false,
  timer,
  noticeTimer;
function notice(text) {
  $("notice").textContent = text;
  $("notice").hidden = false;
  clearTimeout(noticeTimer);
  noticeTimer = setTimeout(() => ($("notice").hidden = true), 3000);
}
async function api(action, body, json = false) {
  const res = await fetch("/api/" + action, {
    method: "POST",
    headers: {
      "X-11Deploy": "1",
      ...(json ? { "Content-Type": "application/json" } : {}),
      Authorization: "Bearer " + (sessionStorage.elevenDeploySession || ""),
    },
    body: json ? JSON.stringify(body) : body,
  });
  if (res.status === 401) {
    sessionStorage.removeItem("elevenDeploySession");
    location.reload();
    throw Error("Session expired");
  }
  if (!res.ok)
    throw Object.assign(Error((await res.text()).trim()), {
      status: res.status,
    });
  return res.json();
}
const direct = location.protocol === "https:";
const supportsKeys =
  direct &&
  !!window.PublicKeyCredential?.parseCreationOptionsFromJSON &&
  !!PublicKeyCredential.parseRequestOptionsFromJSON &&
  !!PublicKeyCredential.prototype.toJSON;
async function passkey(enroll, password) {
  const { options, request } = await api(
    enroll ? "passkey/enroll" : "passkey/begin",
    { password },
    true,
  );
  const credential = enroll
    ? await navigator.credentials.create({
        publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(
          options.publicKey,
        ),
      })
    : await navigator.credentials.get({
        publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(
          options.publicKey,
        ),
      });
  if (!credential) throw Error("Passkey request cancelled.");
  return api(
    enroll ? "passkey/save" : "passkey/finish",
    { request, credential: credential.toJSON() },
    true,
  );
}
function authError(error) {
  return error instanceof DOMException
    ? "Passkey unavailable or cancelled. Try again or use your password."
    : error.message;
}
async function signIn(withKey) {
  const f = $("signin");
  if (f.ariaBusy === "true") return;
  f.ariaBusy = "true";
  $("loginError").textContent = "";
  try {
    const data = withKey
      ? await passkey(false)
      : await api(
          "login",
          { username: $("userName").value, password: $("userPassword").value },
          true,
        );
    sessionStorage.elevenDeploySession = data.id;
    await refresh();
  } catch (error) {
    $("loginError").textContent = authError(error);
  } finally {
    f.ariaBusy = "false";
    $("userPassword").value = "";
  }
}
$("signin").onsubmit = (e) => {
  e.preventDefault();
  signIn(false);
};
$("keyLogin").onclick = () => signIn(true);
$("keyLogin").hidden = !supportsKeys;
$("keys").hidden = !direct;
$("addKey").hidden = !supportsKeys;
$("keys").onclick = () => {
  const form = $("keyForm");
  form.reset();
  $("keyResult").textContent = supportsKeys
    ? ""
    : "Use a browser with passkey support to add a device.";
  form.hidden = !form.hidden;
  $("keys").setAttribute("aria-expanded", String(!form.hidden));
  if (!form.hidden) $("keyPassword").focus();
};
$("cancelKeys").onclick = () => $("keys").click();
$("keyForm").onsubmit = async (e) => {
  e.preventDefault();
  const remove = e.submitter === $("removeKeys");
  if (remove && !confirm("Remove all passkeys and end other HTTPS sessions?"))
    return;
  const password = $("keyPassword").value;
  $("keyPassword").value = "";
  $("keyResult").textContent = "";
  $("addKey").disabled = $("removeKeys").disabled = true;
  try {
    if (remove) await api("passkey/remove", { password }, true);
    else await passkey(true, password);
    $("keyResult").textContent = remove
      ? "All passkeys removed."
      : "Passkey added. You can use it next time you sign in.";
  } catch (error) {
    $("keyResult").textContent = authError(error);
  } finally {
    $("addKey").disabled = $("removeKeys").disabled = false;
  }
};

async function pair() {
  $("sshLogin").hidden = false;
  clearInterval(timer);
  $("login").hidden = false;
  $("again").hidden = true;
  const data = await api("pair");
  sessionStorage.elevenDeploySession = data.id;
  $("code").textContent = "11deploy approve " + data.code;
  $("waiting").textContent = "Waiting for approval · Code valid for 3 minutes";
  timer = setInterval(refresh, 2000);
}
$("copy").onclick = async () => {
  await navigator.clipboard.writeText($("code").textContent);
  notice("Command copied");
};
$("again").onclick = () => pair().catch((e) => notice(e.message));
$("signout").onclick = async () => {
  await api("logout");
  sessionStorage.removeItem("elevenDeploySession");
  location.reload();
};
function fmt(t) {
  return new Date(t).toLocaleString("en-GB", {
    day: "numeric",
    month: "short",
    hour: "2-digit",
    minute: "2-digit",
  });
}
function metric(name, value, i) {
  return el(
    "div",
    "metric",
    el("span", "", icon(i), name),
    el("b", "", String(value)),
  );
}
function theme(mode) {
  document.documentElement.dataset.theme = mode;
  $("theme").replaceChildren(icon(mode === "dark" ? "sun" : "moon"));
}
theme(
  localStorage.theme ||
    (matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light"),
);
$("theme").onclick = () =>
  theme(
    (localStorage.theme =
      document.documentElement.dataset.theme === "dark" ? "light" : "dark"),
  );

function btn(label, click, symbol, cls = "") {
  const button = el("button", cls, label);
  if (symbol) button.prepend(icon(symbol));
  button.onclick = click;
  return button;
}
function badge(label, good) {
  return el("span", good ? "badge" : "badge bad", label);
}
function link(text, url, cls = "domain") {
  const a = el("a", cls, text, icon("link"));
  a.href = url;
  a.target = "_blank";
  a.rel = "noopener noreferrer";
  return a;
}
function siteLink(s) {
  return link(
    s.Domain,
    state.public
      ? "https://" + s.Domain
      : "http://" + s.Domain + ":" + state.port,
  );
}
const types = {
  github: ["GitHub", "github"],
  static: ["Upload", "up"],
  image: ["Docker", "box"],
};
function sourceOf(s) {
  return s.GitHub ? "github" : s.Image ? "image" : "static";
}
function emptyStart() {
  const section = el(
    "section",
    "welcome",
    el("h2", "", "Deploy your first site"),
  );
  const group = el("div", "choices");
  const help = {
    github: "Build from a repository",
    static: "Choose HTML or a ZIP",
    image: "Run a container image",
  };
  for (const [key, [name, symbol]] of Object.entries(types)) {
    const choice = btn("", () => (location.hash = "#new/" + key));
    choice.replaceChildren(
      el("span", "symbol " + key, icon(symbol)),
      el("div", "", el("b", "", name), el("small", "", help[key])),
      icon("arrow"),
    );
    group.append(choice);
  }
  section.append(group);
  return section;
}
function currentSection(name) {
  for (const a of nav.querySelectorAll("a")) {
    if (a.hash === "#" + name) a.setAttribute("aria-current", "page");
    else a.removeAttribute("aria-current");
  }
}
function render() {
  if (!state) return;
  const activity = location.hash === "#activity",
    backups = location.hash === "#backups",
    home = !activity && !backups;
  const title = activity ? "Activity" : backups ? "Backups" : "Sites";

  const sites = state.sites;
  $("title").textContent = title;
  document.title = "11Deploy · " + title;
  $("sub").textContent = backups
    ? "Local snapshots on this host. Restore to a new site from the terminal."
    : activity
      ? "Recent deployments, rollbacks and failed branch checks."
      : "Deploy projects and monitor their health.";
  $("scope").hidden = false;
  $("scope").className = state.gateway ? "online" : "offline";
  $("scope").textContent =
    (state.public ? "Public" : "Local") +
    " gateway" +
    (state.gateway ? "" : " offline");
  $("job").hidden = !state.job;
  $("job").textContent = state.job;
  $("host").hidden = !home;
  if (routePage()) {
    $("keyForm").reset();
    return;
  }
  updateHost();
  currentSection(title.toLowerCase());
  $("healthFilter").hidden = !home;

  $("scene").hidden = !home;
  $("summary").hidden = !home || !sites.length;
  if (!$("summary").hidden)
    $("metrics").replaceChildren(
      metric("Total sites", sites.length, "sites"),
      metric("Healthy", sites.filter((s) => s.Healthy).length, "pulse"),
      metric("Auto deploy", sites.filter((s) => s.GitHub?.auto).length, "bolt"),
      metric(
        "Backups",
        sites.reduce((count, s) => count + s.Backups.length, 0),
        "backup",
      ),
    );
  const q = $("search").value.trim().toLowerCase();
  $("search").placeholder = activity
    ? "Search sites or commits"
    : "Search sites";
  $("search").setAttribute(
    "aria-label",
    activity ? "Search sites or commits" : "Search sites or domains",
  );
  const health = home ? $("healthFilter").value : "";
  const rows = (
    activity
      ? state.activity.map((e) => ({ e }))
      : backups
        ? sites
            .flatMap((s) => s.Backups.map((t) => ({ s, t })))
            .sort((a, b) => b.t.localeCompare(a.t))
        : sites.map((s) => ({ s }))
  ).filter(
    ({ s, e }) =>
      (!health || s.Healthy === (health === "healthy")) &&
      (e
        ? [e.Name, e.Action, e.Commit, e.Release]
        : [s.Name, s.Domain, s.GitHub?.repo]
      )
        .join(" ")
        .toLowerCase()
        .includes(q),
  );
  const list = $("list");
  list.replaceChildren();
  document.querySelector(".toolbar").hidden = home && !sites.length;
  if (home && !sites.length) {
    list.append(emptyStart());
    return;
  }
  if (!rows.length) {
    list.append(
      el(
        "div",
        "empty",
        el(
          "span",
          "symbol",
          icon(q || health ? "search" : activity ? "pulse" : "backup"),
        ),
        el(
          "b",
          "",
          q || health
            ? "No matches"
            : activity
              ? "No activity yet"
              : "No backups yet",
        ),
        el(
          "p",
          "",
          q || health
            ? "Try a different search or filter."
            : activity
              ? "Your next deployment will appear here."
              : "Open a site and choose Back up now.",
        ),
      ),
    );
    return;
  }
  if (activity) {
    for (const { e } of rows) {
      const rev = (e.Commit || e.Release).slice(0, 8);
      const text = el(
        "div",
        "grow",
        el("b", "", e.Name),
        " · " + e.Action + " ",
        el("code", "", rev),
      );
      if (e.Error) text.append(el("p", "failure", e.Error));
      list.append(
        el(
          "div",
          "entry",
          el(
            "span",
            "symbol",
            icon(e.Action === "Rollback" ? "undo" : "branch"),
          ),
          text,
          badge(e.Error ? "Failed" : "Done", !e.Error),
          el("small", "", fmt(e.Time)),
        ),
      );
    }
    return;
  }
  const table = el("table", ""),
    body = el("tbody", "");
  const classes = ["", "", "compact", "optional", ""];
  const labels = backups
    ? ["Site", "Backed up", "Storage", "", "Actions"]
    : ["Site", "Status", "Source", "Deployed", "Actions"];
  table.append(
    el(
      "thead",
      "",
      el("tr", "", ...labels.map((v, i) => el("th", classes[i], v))),
    ),
    body,
  );
  for (const { s, t } of rows) {
    const g = s.GitHub,
      type = sourceOf(s);
    const identity = el(
      "div",
      "identity",
      el(
        "span",
        "symbol " + type,
        icon(g ? "github" : s.Image ? "box" : "file"),
      ),
      el("div", "", el("b", "", s.Name), siteLink(s)),
    );
    const source = el(
      "div",
      "source",
      g ? g.repo : s.Image ? "Docker image" : "Static files",
    );
    if (g?.private) source.prepend(privateIcon());
    if (g)
      source.append(
        el(
          "small",
          "",
          icon("branch"),
          g.branch,
          g.auto ? el("span", "auto", "Auto") : "",
        ),
      );
    const latest = el(
      "div",
      "",
      fmt(s.Created),
      el("code", "revision", (s.Commit || s.Release).slice(0, 8)),
    );
    const status = el(
      "div",
      "",
      badge(s.Healthy ? "Healthy" : "Failed", s.Healthy),
    );
    if (s.Blocked) status.append(el("small", "failure", "Update failed"));
    const cells = [
      identity,
      t ? fmt(t) : status,
      t ? "Local disk" : source,
      t ? "" : latest,
      btn("Manage", () => (location.hash = "#site/" + s.Name)),
    ];
    body.append(el("tr", "", ...cells.map((v, i) => el("td", classes[i], v))));
  }
  list.append(table);
}
function size(bytes) {
  if (bytes == null) return "—";
  return bytes >= 2 ** 30
    ? (bytes / 2 ** 30).toFixed(1) + " GiB"
    : Math.round(bytes / 2 ** 20) + " MiB";
}
function gauge(name, percent, detail) {
  const bar = el("progress", "");
  bar.setAttribute("aria-label", name);
  bar.max = 100;
  bar.value = percent ?? 0;
  return el(
    "div",
    "gauge",
    el(
      "div",
      "",
      name,
      el("strong", "", percent == null ? "—" : Math.round(percent) + "%"),
    ),
    bar,
    el("span", "", detail),
  );
}
function volume(name, v) {
  return gauge(
    name,
    v ? (100 * v.used) / v.total : null,
    v ? size(v.used) + " / " + size(v.total) : "Unavailable",
  );
}
let sampling = false;
async function updateHost() {
  if (
    sampling ||
    document.hidden ||
    !state ||
    $("overview").hidden ||
    $("host").hidden
  )
    return;
  sampling = true;
  try {
    const m = await api("metrics");
    $("system").textContent = m.os + " / " + m.arch + " · " + m.cpus + " vCPU";
    const hours = Math.floor(m.uptime / 3600);
    $("runtime").textContent =
      m.uptime == null
        ? ""
        : "Uptime " +
          Math.floor(hours / 24) +
          "d " +
          (hours % 24) +
          "h " +
          (Math.floor(m.uptime / 60) % 60) +
          "m";
    $("usage").replaceChildren(
      gauge(
        "CPU",
        m.cpu,
        m.load == null
          ? "Load unavailable"
          : "1 min load · " + m.load.toFixed(2),
      ),
      volume("Memory", m.memory),
      volume("Disk", m.disk),
      el(
        "div",
        "gauge rss",
        "Panel RSS",
        el("b", "", size(m.panelRss)),
        el("span", "", "11Deploy process"),
      ),
    );
  } catch (e) {
    $("usage").replaceChildren(
      el("span", "small", "Server metrics unavailable."),
    );
  } finally {
    sampling = false;
  }
}
setInterval(updateHost, 5000);
document.addEventListener("visibilitychange", updateHost);
let registrationTimer;
async function refresh() {
  if (pending) return;
  clearTimeout(registrationTimer);
  let retry = false;
  pending = true;
  $("refresh").classList.add("spinning");
  try {
    let registrationError;
    if (direct && callback.has("code") && callback.has("state")) {
      const payload = {
        code: callback.get("code"),
        state: callback.get("state"),
      };
      try {
        await github("app/finish", payload);
      } catch (e) {
        registrationError = e.message;
        retry = e.status === 409;
      }
      if (!retry) {
        callback.delete("code");
        callback.delete("state");
      }
    }
    state = await api("status");
    $("domains").hidden = !state.public;
    $("suffix").value = state.domainSuffix || "";
    clearInterval(timer);
    $("login").hidden = true;
    nav.hidden = $("dashboard").hidden = $("signout").hidden = false;
    $("updated").textContent =
      "Updated " + new Date().toLocaleTimeString("en-GB");
    render();
    if (registrationError) flashError(registrationError);
  } catch (e) {
    if (e.message === "Waiting for terminal approval") {
      if (!timer) {
        sessionStorage.removeItem("elevenDeploySession");
        await pair();
      }
    } else {
      notice(e.message);
      $("again").hidden = false;
    }
  } finally {
    pending = false;
    if (retry) registrationTimer = setTimeout(refresh, 5000);
    $("refresh").classList.remove("spinning");
  }
}
function toggle(id, visible) {
  const group = $(id);
  group.hidden = !visible;
  for (const f of group.querySelectorAll("input,select")) f.disabled = !visible;
}
$("domains").onclick = () => {
  const f = $("domainForm");
  f.hidden = !f.hidden;
  $("domains").setAttribute("aria-expanded", String(!f.hidden));
  if (!f.hidden) $("suffix").focus();
};
$("domainForm").onsubmit = async (e) => {
  e.preventDefault();
  const button = e.currentTarget.querySelector("button");
  button.disabled = true;
  try {
    await api(
      "domains",
      new URLSearchParams({
        base: state.domainSuffix,
        suffix: $("suffix").value,
      }),
    );
    $("domains").click();
    await refresh();
    notice("Default domain updated");
  } catch (e) {
    notice(e.message);
  } finally {
    button.disabled = false;
  }
};

function source() {
  const type = fields.type.value,
    git = type === "github",
    image = type === "image";
  for (const key of Object.keys(types)) toggle(key, type === key);
  toggle("automatic", git);
  toggle("gitOptions", git);
  toggle("output", git && fields.build.value === "npm");
  toggle(
    "port",
    image || (git && ["", "dockerfile"].includes(fields.build.value)),
  );
  const runtime =
    image || (git && ["", "dockerfile"].includes(fields.build.value));
  $("envGroup").hidden = !runtime;
  fields.environment.disabled = !runtime || fields.environment.readOnly;
  $("autoHint").textContent = state.githubApp
    ? "Deploy on push with a check every 5 minutes."
    : "Check for new commits every 5 minutes.";
  fields.file.required = type === "static";
  fields.repo.required = git;
  fields.image.required = fields.port.required = image;
  $("methodHelp").textContent = {
    "": "Looks for Dockerfile, package.json, then index.html.",
    npm: "Runs npm ci and npm run build on Node 22. Requires package-lock.json.",
    static: "Choose a folder with index.html and only public files.",
    dockerfile: "Builds the Dockerfile in your project folder.",
  }[fields.build.value];
}
let automaticBranch = false,
  customName = false,
  customDomain = false;
function suggestDomain() {
  if (state.domainSuffix && !customDomain)
    fields.domain.value = fields.name.value
      ? fields.name.value + "." + state.domainSuffix
      : "";
}
function suggest(raw) {
  if (customName) return;
  let slug = raw
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");
  if (slug && !/^[a-z]/.test(slug)) slug = "site-" + slug;
  fields.name.value = slug.slice(0, 31).replace(/-+$/, "");
  suggestDomain();
}
fields.name.oninput = () => {
  customName = !!fields.name.value;
  suggestDomain();
};
fields.domain.oninput = () => {
  customDomain = !!fields.domain.value;
};
fields.repo.oninput = () =>
  suggest(
    fields.repo.value
      .trim()
      .replace(/\/$/, "")
      .replace(/\.git$/, "")
      .split("/")
      .pop(),
  );
fields.image.oninput = () =>
  suggest(fields.image.value.trim().split("/").pop().split(/[:@]/)[0]);
fields.file.onchange = () =>
  suggest((fields.file.files[0]?.name || "").replace(/\.(zip|html)$/i, ""));
for (const radio of fields.type)
  radio.onchange = () => {
    if (!customName) suggest("");
    if (radio.checked) {
      resetCheck(false);
      history.replaceState(null, "", "#new/" + radio.value);
      fields.port.value = radio.value === "image" ? 8080 : "";
      $("advanced").open = radio.value === "image";
      source();
      ({
        github: fields.repo.oninput,
        static: fields.file.onchange,
        image: fields.image.oninput,
      })[radio.value]();
    }
  };
fields.build.onchange = source;
function populate(s, type = "github") {
  form.reset();
  $("envGroup").open = false;
  fields.environment.readOnly = !!s?.ExternalEnv;
  fields.environment.parentElement.hidden = !!s?.ExternalEnv;
  $("envCount").textContent = s?.Variables?.length || "";
  $("envNames").textContent = s?.ExternalEnv
    ? "Managed on the host."
    : (s?.Variables || []).join(" · ");
  automaticBranch = false;
  customName = customDomain = !!s;
  fields.base.value = s?.Release || "";
  fields.baseAuto.value = String(!!s?.GitHub?.auto);
  fields.name.readOnly = fields.domain.readOnly = !!s;
  fields.name.value = s?.Name || "";
  fields.domain.value = s?.Domain || "";
  $("domainHint").hidden = !!s || !state.public || !!state.domainSuffix;
  fields.domain.placeholder = state.public
    ? "studio.example.com"
    : "studio.localhost";
  fields.type.value = s ? sourceOf(s) : type;
  form.querySelector(".sources").hidden = !!s;
  const g = s?.GitHub;
  for (const k of ["repo", "branch", "directory", "output", "build"])
    fields[k].value = g?.[k] || "";
  fields.auto.checked = !!g?.auto;
  fields.port.value =
    fields.type.value === "image"
      ? s?.Port || 8080
      : g?.build === "dockerfile"
        ? s.Port
        : "";
  fields.image.value = g ? "" : s?.Image || "";
  fields.health.value = s?.Health || "/";
  $("advanced").open = fields.type.value === "image" || !!g;
  source();
  fields.repoID.value = g?.id || "";
  resetCheck(false);
}

let working = false,
  checking = 0,
  libraryEpoch = 0,
  repos = [],
  repoPage = 0,
  returnRoute = "",
  choice;
function privateIcon() {
  const lock = el("span", "privacy", icon("lock"));
  lock.title = "Private repository";
  lock.setAttribute("aria-label", lock.title);
  return lock;
}
function rows(dl, values) {
  dl.replaceChildren();
  for (const [label, value] of values)
    dl.append(el("div", "", el("dt", "", label), el("dd", "", value)));
}
function flashError(message) {
  $("error").textContent = message;
  if (message) $("error").scrollIntoView({ block: "nearest" });
}
function routePage() {
  stopLogs();
  $("buildTail").hidden = true;
  $("buildTail").textContent = "";
  const [route, key, sub] = location.hash.slice(1).split("/");
  const site = state.sites.find((s) => s.Name === key);
  const isGithub = route === "github";
  const isSite = route === "site" && site;
  const editing = isSite && sub === "deploy";
  const setup = route === "new" || editing;
  const active = !!(isGithub || isSite || setup);
  if (!setup && !(isGithub && returnRoute)) fields.environment.value = "";
  $("overview").hidden = active;
  workspace.hidden = !active;
  $("token").value = "";
  libraryEpoch++;
  checking++;
  $("checkRepo").disabled = false;
  $("error").textContent = "";
  $("repos").replaceChildren();
  repos = [];
  if (!active) {
    returnRoute = "";
    choice = null;
    return false;
  }
  const title = isGithub
    ? "GitHub"
    : editing
      ? "Deploy to " + site.Name
      : isSite
        ? site.Name
        : "New site";
  document.title = "11Deploy · " + title;
  $("heading").textContent = title;
  $("headingExtra").replaceChildren();
  $("back").href = editing
    ? "#site/" + site.Name
    : isGithub && returnRoute
      ? returnRoute
      : "#sites";
  const parentPage = editing
    ? site.Name
    : isGithub && returnRoute
      ? "Deployment"
      : "Sites";
  $("back").replaceChildren(icon("arrow"), parentPage);
  currentSection(isGithub ? "github" : "sites");
  form.hidden = !setup;
  $("details").hidden = !isSite || !!editing;
  $("connection").hidden = !isGithub;
  if (isGithub) {
    resetCheck(false);
    connection();
  } else {
    if (setup) {
      if (returnRoute !== location.hash)
        populate(
          editing ? site : null,
          Object.hasOwn(types, key) ? key : "github",
        );
      $("browse").textContent =
        state.githubAccess === "none"
          ? "Connect GitHub"
          : "Browse repositories";
      if (choice) {
        fields.repo.value = choice.full_name;
        fields.repo.oninput();
        fields.repoID.value = choice.id;
        fields.branch.value = choice.default_branch;
        automaticBranch = true;
        if (!customName) suggest(choice.full_name.split("/")[1]);
        verifyRepository();
      }
      preview();
    } else manage(site);
    returnRoute = "";
    choice = null;
  }
  $("heading").focus({ preventScroll: true });
  return true;
}
function preview() {
  const git = fields.type.value === "github";
  const method = {
    static: "Static files",
    dockerfile: "Dockerfile",
    npm: "npm · Static",
    "": "Auto detect",
  };
  rows($("preview"), [
    ["Site", fields.name.value || "—"],
    ["Domain", fields.domain.value || "—"],
    ...(git
      ? [
          ["Branch", fields.branch.value || "Default branch"],
          ["Build", method[fields.build.value]],
          [
            "Auto deploy",
            fields.auto.checked
              ? state.githubApp
                ? "On push"
                : "Every 5 min"
              : "Off",
          ],
        ]
      : [
          [
            "Source",
            fields.type.value === "image" ? "Docker image" : "Static files",
          ],
        ]),
    ["Health check", fields.health.value || "/"],
  ]);
  $("safety").textContent = fields.base.value
    ? "A backup is taken before switching traffic. Rollback keeps shared data intact."
    : "Traffic switches only after the new site passes its health check.";
}
function resetCheck(clearID) {
  checking++;
  $("checkRepo").disabled = false;
  $("checkRepo").textContent = "Check access";
  if (clearID) fields.repoID.value = "";
  $("verified").className = "";
  $("verified").textContent = "Use a trusted repository URL or owner/repo.";
}
function repoName() {
  return fields.repo.value.trim().replace(/^github\.com\//, "");
}
const github = (action, data = {}) => api("github/" + action, data, true);
async function verifyRepository() {
  if (!fields.repo.reportValidity()) return;
  const id = ++checking;
  $("checkRepo").disabled = true;
  $("checkRepo").textContent = "Checking…";
  $("verified").textContent = "Reading branch from GitHub…";
  $("verified").className = "";
  try {
    const info = await github("check", {
      repo: repoName(),
      branch: fields.branch.value.trim(),
    });
    if (id !== checking) return;
    if (fields.repoID.value && String(info.id) !== fields.repoID.value)
      throw Error("Repository identity changed. Choose the repository again.");
    fields.repoID.value = info.id;
    if (!fields.branch.value.trim()) automaticBranch = true;
    fields.branch.value = info.branch;
    $("verified").textContent =
      (info.private ? "Private" : "Public") +
      " · " +
      info.branch +
      " · " +
      info.commit.slice(0, 8) +
      " · Branch readable";
    $("verified").className = "verified";
    preview();
  } catch (e) {
    if (id === checking) {
      $("verified").className = "failure";
      $("verified").textContent = e.message;
    }
  } finally {
    if (id === checking) {
      $("checkRepo").disabled = false;
      $("checkRepo").textContent = "Check access";
    }
  }
}
$("browse").onclick = () => {
  returnRoute = location.hash;
};
$("checkRepo").onclick = verifyRepository;
fields.repo.addEventListener("input", () => {
  if (automaticBranch) fields.branch.value = "";
  automaticBranch = false;
  resetCheck(true);
});
fields.branch.oninput = () => {
  automaticBranch = false;
  resetCheck(false);
};
form.addEventListener("input", preview);
form.addEventListener("change", preview);
$("createApp").onclick = async () => {
  const button = $("createApp");
  button.disabled = true;
  try {
    const { manifest, state } = await github("app/start");
    const post = el("form", "");
    post.method = "POST";
    post.action =
      "https://github.com/settings/apps/new?state=" + encodeURIComponent(state);
    const field = el("input", "");
    field.type = "hidden";
    field.name = "manifest";
    field.value = JSON.stringify(manifest);
    post.append(field);
    document.body.append(post);
    post.submit();
    post.remove();
  } catch (e) {
    flashError(e.message);
  } finally {
    button.disabled = false;
  }
};
function connection(firstPage) {
  const connected = state.githubAccess !== "none",
    host = state.githubAccess === "host";
  $("setup").hidden = connected;
  $("appSetup").hidden = !direct;
  $("tokenSetup").open = !direct;
  $("install").hidden = !state.githubApp;
  if (state.githubApp)
    $("installLink").href =
      "https://github.com/apps/" +
      encodeURIComponent(state.githubApp) +
      "/installations/new";
  $("library").hidden = !connected;
  $("disconnect").hidden = !connected || host;
  $("removeConfirm").hidden = true;
  $("accessStatus").textContent = host
    ? "Managed on this host with github.token."
    : state.githubApp
      ? "Connected to " +
        state.githubApp +
        ". Installation tokens renew automatically."
      : connected
        ? "Token saved on this host. Disconnect to change accounts."
        : "Public repositories work without a token. For private projects, connect once on this host.";
  $("repoSearch").value = "";
  $("loadMore").hidden = true;
  if (connected) loadRepos(1, firstPage);
}
function drawRepos() {
  const q = $("repoSearch").value.trim().toLowerCase();
  const list = $("repos");
  list.replaceChildren();
  for (const repo of repos.filter((r) =>
    r.full_name.toLowerCase().includes(q),
  )) {
    const use = btn("Select", () => {
      choice = repo;
      location.hash = returnRoute || "#new/github";
    });
    const title = el(
      "div",
      "grow",
      el("b", "", repo.full_name),
      el("small", "", repo.default_branch || "No default branch"),
    );
    list.append(
      el(
        "div",
        "repoRow",
        repo.private ? privateIcon() : icon("github"),
        title,
        use,
      ),
    );
  }
  if (!list.childElementCount)
    list.append(
      el(
        "p",
        "",
        q
          ? "No matches in loaded repositories."
          : "No repositories found. Check the selected owner and repository permissions on GitHub.",
      ),
    );
}
async function loadRepos(page, firstPage) {
  const epoch = ++libraryEpoch;
  if (page === 1) {
    repos = [];
    $("repos").replaceChildren();
  }
  $("repoStatus").textContent = "Loading repositories…";
  $("reloadRepos").disabled = $("loadMore").disabled = true;
  try {
    const data = firstPage || (await github("repos", { page }));
    if (epoch !== libraryEpoch) return;
    repoPage = page;
    repos.push(...data.repos);
    $("loadMore").hidden = !data.more;
    $("repoStatus").textContent = "";
    drawRepos();
  } catch (e) {
    if (epoch === libraryEpoch) $("repoStatus").textContent = e.message;
  } finally {
    if (epoch === libraryEpoch)
      $("reloadRepos").disabled = $("loadMore").disabled = false;
  }
}
$("reloadRepos").onclick = () => loadRepos(1);
$("loadMore").onclick = () => loadRepos(repoPage + 1);
$("repoSearch").oninput = drawRepos;
$("disconnect").onclick = () => {
  $("removeConfirm").hidden = false;
  $("disconnect").hidden = true;
};
$("keep").onclick = () => {
  $("removeConfirm").hidden = true;
  $("disconnect").hidden = false;
};
async function changeConnection(remove) {
  if (working) return;
  working = true;
  flashError("");
  const data = remove
    ? { version: state.githubVersion }
    : { token: $("token").value };
  $("token").value = "";
  const button = remove ? $("remove") : $("connect").querySelector("button");
  button.disabled = true;
  $("progress").hidden = false;
  $("progress").textContent = remove
    ? "Disconnecting GitHub"
    : "Checking GitHub access";
  try {
    const response = await github(remove ? "disconnect" : "connect", data);
    state.githubAccess = remove ? "none" : "panel";
    state.githubApp = "";
    state.githubVersion = remove ? "" : response.version;
    repos = [];
    libraryEpoch++;
    $("repos").replaceChildren();
    if (location.hash === "#github") connection(remove ? null : response);
    notice(remove ? "GitHub disconnected" : "GitHub connected");
  } catch (e) {
    if (location.hash === "#github") flashError(e.message);
    else notice(e.message);
  } finally {
    working = false;
    button.disabled = false;
    $("progress").hidden = true;
  }
}
$("connect").onsubmit = (e) => {
  e.preventDefault();
  changeConnection(false);
};
$("remove").onclick = () => changeConnection(true);

let stopLogs = () => {};
function followLogs(name, source, output, run = "") {
  stopLogs();
  let active = true,
    timer;
  stopLogs = () => {
    active = false;
    clearTimeout(timer);
  };
  async function read() {
    if (!active) return;
    if (!document.hidden) {
      try {
        const text = await api(
          "logs",
          new URLSearchParams({ name, source, run }),
        );
        if (!active) return;
        const scroll =
          output.scrollHeight - output.scrollTop <= output.clientHeight + 32;
        if (output.id === "buildTail") output.hidden = !text;
        output.textContent =
          text ||
          (source === "app"
            ? "Waiting for application output…"
            : "No build output for this site in memory.");
        if (scroll) output.scrollTop = output.scrollHeight;
      } catch (e) {
        if (active && output.id !== "buildTail") output.textContent = e.message;
      }
    }
    if (active) timer = setTimeout(read, 2500);
  }
  read();
}
function logViewer(site) {
  const box = el("details", "logs", el("summary", "", "Live logs"));
  const output = el("pre", "console");
  output.tabIndex = 0;
  let selected = site.ExternalEnv ? "build" : "app";
  const app = btn("Application", () => show("app"));
  app.disabled = !!site.ExternalEnv;
  const build = btn("Last build", () => show("build"));
  const pause = btn("Pause", () => {
    if (pause.textContent === "Resume") show(selected);
    else {
      stopLogs();
      pause.textContent = "Resume";
    }
  });
  function show(source) {
    selected = source;
    app.setAttribute("aria-pressed", String(source === "app"));
    build.setAttribute("aria-pressed", String(source === "build"));
    output.textContent = "";
    pause.textContent = "Pause";
    followLogs(site.Name, source, output);
  }
  box.append(
    el("div", "row", app, build, pause),
    output,
    el(
      "small",
      "",
      site.ExternalEnv
        ? "Application logs are available on the host."
        : "Updates every 2.5 seconds. Logs may contain sensitive data.",
    ),
  );
  box.ontoggle = () => {
    if (!box.isConnected || working) return;
    if (box.open) show(selected);
    else stopLogs();
  };
  return box;
}

async function perform(action, body) {
  if (working) return;
  working = true;
  const start = location.hash;
  const name = body.get("name");
  const watch =
    action === "redeploy" ||
    (action === "deploy" && body.get("type") === "github");
  const output = $("buildTail");
  output.hidden = true;
  output.textContent = "";
  const viewer = $("details").querySelector(".logs");
  if (viewer) viewer.open = false;
  stopLogs();
  const run = watch ? crypto.randomUUID() : "";
  if (watch) {
    body.set("run", run);
    followLogs(name, "build", output, run);
  }
  $("error").textContent = "";
  $("progress").hidden = false;
  $("progress").textContent =
    {
      backup: "Saving backup",
      rollback: "Preparing rollback",
      auto: "Saving settings",
    }[action] || "Preparing deployment";
  $("progress").scrollIntoView({ block: "nearest" });
  const controls = Array.from(
    workspace.querySelectorAll(
      "button:enabled,input:enabled,select:enabled,textarea:enabled",
    ),
  );
  controls.forEach((c) => (c.disabled = true));
  const interval = setInterval(async () => {
    try {
      const stage = await api("progress");
      if (stage && working) $("progress").textContent = stage;
    } catch {}
  }, 1000);
  let ok = false;
  try {
    await api(action, body);
    ok = true;
    notice(
      {
        deploy: "Site deployed",
        redeploy: "Latest commit deployed",
        backup: "Backup saved",
        rollback: "Previous release restored",
        auto: "Auto deploy updated",
      }[action],
    );
  } catch (e) {
    flashError(e.message);
  } finally {
    clearInterval(interval);
    stopLogs();
    if (!ok && watch) {
      try {
        output.textContent = await api(
          "logs",
          new URLSearchParams({ name, source: "build", run }),
        );
        output.hidden = !output.textContent;
      } catch {}
    }
    working = false;
    controls.forEach((c) => (c.disabled = false));
    $("progress").hidden = true;
  }
  if (ok || location.hash !== start) {
    if (ok && location.hash === start && action === "deploy")
      history.replaceState(null, "", "#site/" + name);
    await refresh();
    window.scrollTo(0, 0);
  }
}
function manage(s) {
  const g = s.GitHub;
  const params = (extra = {}) =>
    new URLSearchParams({
      name: s.Name,
      base: s.Release,
      baseAuto: String(!!g?.auto),
      ...extra,
    });
  $("headingExtra").append(
    badge(s.Healthy ? "Healthy" : "Failed", s.Healthy),
    siteLink(s),
  );
  const dl = el("dl", "");
  rows(dl, [
    [
      "Source",
      g
        ? link(g.repo, "https://github.com/" + g.repo)
        : s.Image || "Static files",
    ],
    ...(g
      ? [
          ["Branch", g.branch],
          ["Build", g.build],
          ...(g.directory ? [["Project folder", g.directory]] : []),
          [
            "Auto deploy",
            g.auto
              ? state.githubApp
                ? "On push + polling"
                : "Every 5 minutes"
              : "Off",
          ],
        ]
      : []),
    ["Health check", s.Health],
    [
      "Active release",
      g
        ? link(
            s.Commit.slice(0, 8),
            "https://github.com/" + g.repo + "/commit/" + s.Commit,
          )
        : s.Release,
    ],
    ["Previous release", s.PreviousCommit.slice(0, 8) || s.Previous || "None"],
    ["Last backup", s.Backups.length ? fmt(s.Backups.at(-1)) : "None"],
    ...(s.Postgres ? [["PostgreSQL", "Enabled"]] : []),
    ...(s.Data ? [["Data volume", "/data"]] : []),
  ]);
  const left = el(
    "div",
    "sheet",
    el(
      "h2",
      "",
      icon(g ? "github" : "sites"),
      "Current release",
      g?.private ? privateIcon() : "",
    ),
    dl,
  );
  const edit = () => (location.hash = "#site/" + s.Name + "/deploy");
  const update = btn(
    g ? "Deploy latest commit" : "Deploy new release",
    () => (g ? perform("redeploy", params()) : edit()),
    "up",
    "primary",
  );
  const right = el(
    "aside",
    "sheet side actions",
    el("h2", "", icon("bolt"), "Actions"),
    update,
  );
  if (g)
    right.append(
      btn("Edit settings", edit),
      btn(g.auto ? "Pause auto deploy" : "Enable auto deploy", () =>
        perform("auto", params({ auto: g.auto ? "off" : "on" })),
      ),
    );
  right.append(btn("Back up now", () => perform("backup", params()), "backup"));
  const confirmBox = el(
    "div",
    "confirmation",
    el(
      "p",
      "",
      "Switch to " +
        (s.PreviousCommit.slice(0, 8) || s.Previous) +
        "? Auto deploy will be off. Shared data stays unchanged.",
    ),
  );
  const rollback = btn(
    "Roll back",
    () => {
      confirmBox.hidden = false;
      rollback.hidden = true;
    },
    "undo",
  );
  rollback.disabled = !s.Previous;
  confirmBox.hidden = true;
  confirmBox.append(
    el(
      "div",
      "columns",
      btn("Cancel", () => {
        confirmBox.hidden = true;
        rollback.hidden = false;
      }),
      btn(
        "Confirm rollback",
        () => perform("rollback", params({ previous: s.Previous })),
        null,
        "danger",
      ),
    ),
  );
  right.append(rollback, confirmBox);
  left.append(logViewer(s));
  if (s.Blocked)
    left.append(
      el(
        "p",
        "failure",
        "Update " +
          s.Blocked.slice(0, 8) +
          " failed. Push a fix or retry manually.",
      ),
    );
  const events = state.activity.filter((e) => e.Name === s.Name).slice(0, 5);
  if (events.length) {
    left.append(el("h2", "divider", icon("pulse"), "Recent activity"));
    for (const e of events) {
      const entry = el(
        "div",
        "siteEvent",
        el(
          "div",
          "row",
          el("b", "", e.Action),
          el("small", "", fmt(e.Time)),
          badge(e.Error ? "Failed" : "Done", !e.Error),
        ),
      );
      if (e.Error) entry.append(el("p", "failure", e.Error));
      left.append(entry);
    }
  }
  $("details").replaceChildren(left, right);
}
form.addEventListener(
  "invalid",
  (e) => {
    if ($("advanced").contains(e.target)) $("advanced").open = true;
  },
  true,
);
form.onsubmit = (e) => {
  e.preventDefault();
  const body = new FormData(form);
  if (fields.type.value === "github") {
    body.set("repo", repoName());
    body.set("branch", fields.branch.value.trim());
  }
  body.set("domain", fields.domain.value.trim().toLowerCase());
  perform("deploy", body);
};
$("add").onclick = () => (location.hash = "#new/github");
$("refresh").onclick = refresh;
$("search").oninput = render;
$("healthFilter").onchange = render;
window.onhashchange = () => {
  $("notice").hidden = true;
  $("search").value = "";
  $("healthFilter").value = "";
  if (working && !$("progress").hidden && $("connection").hidden) return;
  render();
  window.scrollTo(0, 0);
};
if (sessionStorage.elevenDeploySession) refresh();
else if (direct) {
  $("login").hidden = $("signin").hidden = false;
} else
  pair().catch((e) => {
    notice(e.message);
    $("again").hidden = false;
  });
