"use strict";

const byId = id => document.getElementById(id);
const node = (tag, text, cls) => {
  const element = document.createElement(tag);
  if (text !== undefined) element.textContent = text;
  if (cls) element.className = cls;
  return element;
};
const format = new Intl.NumberFormat("it-IT");
const number = n => format.format(n);
const duration = ms => ms > 999 ? `${(ms / 1000).toFixed(2)} s` : `${ms} ms`;
let snapshot = null;
let paused = false;
let busy = false;

async function read(path) {
  const res = await fetch(path, {cache: "no-store", credentials: "same-origin"});
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}
function renderRequests() {
  if (!snapshot) return;
  const filter = byId("filter").value;
  const failed = req => !req.inFlight && (!req.status || req.status >= 400);
  const items = snapshot.requests.filter(req =>
    filter === "all" ||
    (filter === "active" && req.inFlight) ||
    (filter === "errors" && failed(req)) ||
    (filter === "completed" && !req.inFlight)
  );
  byId("total").textContent = number(snapshot.total);
  byId("active").textContent = number(snapshot.inFlight);
  byId("completed").textContent = number(snapshot.completed);
  byId("errors").textContent = number(snapshot.errors);
  byId("window").textContent = `${number(snapshot.requests.length)} / ${number(snapshot.capacity)} chiamate recenti conservate in memoria; nessun payload o URL effettivo.`;
  const fragment = document.createDocumentFragment();
  for (const req of items) {
    const row = node("tr");
    row.append(node("td", new Date(req.startedAt).toLocaleString("it-IT")), node("td", req.method), node("td", req.route === "unmatched" ? "Non riconosciuta" : req.route), node("td", req.requestId));
    const status = node("td");
    status.append(node("span", req.inFlight ? "In corso" : (req.status || "Interrotta"), `badge ${req.inFlight ? "pending" : failed(req) ? "bad" : "good"}`));
    row.append(status, node("td", duration(req.durationMs)));
    fragment.append(row);
  }
  byId("requests").replaceChildren(fragment);
  byId("empty").hidden = items.length > 0;
}
function stepList(steps) {
  const list = node("ul", undefined, "step-list");
  for (const step of steps) {
    const item = node("li");
    item.append(node("strong", step.id), node("span", ` · ${step.kind}`, "step-kind"));
    const options = [];
    if (step.conditional) options.push("Condizionale");
    if (step.dependency) options.push(`${step.method || ""} ${step.dependency}`);
    if (step.maxAttempts) options.push(`tentativi: ${step.maxAttempts}`);
    if (step.timeoutMs) options.push(`timeout: ${duration(step.timeoutMs)}`);
    if (step.maxConcurrency) options.push(`concorrenza: ${step.maxConcurrency}`);
    if (step.errorPolicy) options.push(`errori: ${step.errorPolicy}`);
    if (options.length) item.append(node("div", options.join(" · "), "flow-meta"));
    if (step.steps?.length) item.append(stepList(step.steps));
    list.append(item);
  }
  return list;
}
function renderFlows(config) {
  byId("service").textContent = `${config.service} · v${config.version}`;
  byId("flow-count").textContent = `${config.flows.length} endpoint`;
  byId("runtime").replaceChildren(
    node("span", `Limite chiamate concorrenti: ${config.runtime.maxConcurrentCalls || "nessuno"}`, "chip"),
    node("span", `Limite branch concorrenti: ${config.runtime.maxConcurrentBranches || "nessuno"}`, "chip")
  );
  for (const name of config.sourceFiles || []) {
    byId("runtime").append(node("span", `File: ${name}`, "chip"));
  }
  const deps = byId("dependencies");
  deps.replaceChildren();
  for (const dep of config.dependencies) {
    const settings = [dep.timeoutMs ? `Timeout ${duration(dep.timeoutMs)}` : "Timeout di default"];
    if (dep.oauth2) settings.push("OAuth2");
    if (dep.tls) settings.push("TLS configurato");
    if (dep.circuitBreaker) settings.push("Circuit breaker");
    deps.append(node("span", `${dep.name} · ${settings.join(" · ")}`, "chip"));
  }
  const flows = byId("flows");
  flows.replaceChildren();
  for (const flow of config.flows) {
    const details = node("details");
    const title = node("summary", `${flow.method} ${flow.route}`);
    title.append(node("small", ` · ${flow.name || "Flow senza nome"}`));
    details.append(title, node("p", `Timeout: ${flow.timeoutMs ? duration(flow.timeoutMs) : "default"} · Risposta: ${flow.responseStatus || 200} · ${flow.steps.length} step`, "flow-meta"));
    details.append(stepList(flow.steps));
    flows.append(details);
  }
  if (!config.flows.length) flows.append(node("p", "Nessun flow configurato."));
}
async function refresh(force = false) {
  if (busy || (paused && !force)) return;
  busy = true;
  try {
    snapshot = await read("/api/requests");
    renderRequests();
    byId("connection").textContent = paused ? "In pausa" : `Aggiornato alle ${new Date().toLocaleTimeString("it-IT")}`;
    byId("connection").className = paused ? "pending" : "good";
  } catch {
    byId("connection").textContent = "Monitor non raggiungibile";
    byId("connection").className = "bad";
  } finally {
    busy = false;
  }
}
async function loadFlows() {
  try {
    renderFlows(await read("/api/flows"));
  } catch {
    byId("service").textContent = "Definizioni non raggiungibili";
  }
}
byId("filter").addEventListener("change", renderRequests);
byId("refresh").addEventListener("click", () => { refresh(true); loadFlows(); });
byId("pause").addEventListener("click", () => {
  paused = !paused;
  byId("pause").textContent = paused ? "Riprendi" : "Pausa";
  byId("pause").setAttribute("aria-pressed", String(paused));
  if (paused) {
    byId("connection").textContent = "In pausa";
    byId("connection").className = "pending";
  } else refresh();
});
refresh();
loadFlows();
setInterval(refresh, 2000);
