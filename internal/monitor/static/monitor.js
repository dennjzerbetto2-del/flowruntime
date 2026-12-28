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

// Persistent draft editor. The in-memory copy stays intact on conflicts/errors.
let editorState = null;
let draftBundle = null;
let selectedFile = "";
let dirty = false;
let editorBusy = false;
let editorConflict = false;
const editorStatus = (message, failed = false) => {
  byId("editor-status").textContent = message;
  byId("editor-status").className = failed ? "bad" : "good";
};
function editorControls() {
  const available = !!editorState && !editorBusy;
  for (const id of ["editor-file","editor-yaml","editor-add"]) byId(id).disabled = !available;
  byId("editor-refresh").disabled = editorBusy;
  byId("editor-remove").disabled = !available || selectedFile === draftBundle?.root;
  byId("editor-save").disabled = !available || !dirty || editorConflict;
  byId("editor-reload").disabled = !available || dirty || editorConflict ||
    (editorState?.draft.revision === editorState?.active.revision &&
      (editorState?.appliedRevision ?? editorState?.active.revision) === editorState?.draft.revision);
  if (!editorState) return;
  const applied = editorState.appliedRevision ?? editorState.active.revision;
  byId("revisions").textContent = `Bozza DB: r${editorState.draft.revision} · Attiva DB: r${editorState.active.revision} · Replica: r${applied}${dirty ? " · Modifiche non salvate" : ""}`;
}
function showEditorFile() {
  const files = byId("editor-file");
  files.replaceChildren();
  for (const name of Object.keys(draftBundle.files).sort()) {
    const option = node("option", name === draftBundle.root ? name + " (radice)" : name);
    option.value = name;
    files.append(option);
  }
  if (!Object.hasOwn(draftBundle.files,selectedFile)) selectedFile = draftBundle.root;
  files.value = selectedFile;
  byId("editor-label").textContent = `Contenuto YAML: ${selectedFile}`;
  byId("editor-yaml").value = draftBundle.files[selectedFile] ?? "";
  editorControls();
}
function acceptEditorState(state) {
  editorState = state;
  draftBundle = {root:state.draft.bundle.root, files:Object.assign(Object.create(null),state.draft.bundle.files)};
  dirty = false;
  editorConflict = false;
  showEditorFile();
}
async function configRequest(method, path, body) {
  const options = {method,cache:"no-store",credentials:"same-origin"};
  if (body !== undefined) {
    options.headers = {"Content-Type":"application/json","X-FlowRuntime-Editor":"1"};
    options.body = JSON.stringify(body);
  }
  const response = await fetch(path,options);
  if (!response.ok) {
    const error = new Error(`Operazione non riuscita (HTTP ${response.status})`);
    error.status = response.status;
    try {
      const result = await response.json();
      if (typeof result.error === "string") error.message = result.error;
    } catch {}
    throw error;
  }
  return response.json();
}
async function loadEditor(initial = false) {
  if (editorBusy || (dirty && !window.confirm("Scartare le modifiche locali e rileggere la bozza dal database?"))) return;
  editorBusy = true; editorControls();
  try {
    acceptEditorState(await configRequest("GET","/api/config"));
    byId("config-editor").hidden = false;
    editorStatus("Bozza caricata.");
  } catch (error) {
    if (initial && error.status === 404) return; // monitor read-only
    byId("config-editor").hidden = false;
    editorStatus(error.message,true);
  } finally { editorBusy = false; editorControls(); }
}
async function mutateEditor(reload) {
  if (editorBusy || !editorState || editorConflict || (reload ? dirty : !dirty)) return;
  if (reload && !window.confirm("Validare e attivare la bozza salvata? Le nuove chiamate useranno la configurazione aggiornata se valida.")) return;
  editorBusy = true; editorControls();
  try {
    const expectedRevision = editorState.draft.revision;
    const state = await configRequest(reload ? "POST" : "PUT",reload ? "/api/config/reload" : "/api/config",
      reload ? {expectedRevision} : {expectedRevision,bundle:draftBundle});
    acceptEditorState(state);
    editorStatus(reload ? "Configurazione attivata." : "Bozza salvata nel database. Nessun reload eseguito.");
    if (reload) await loadFlows();
  } catch (error) {
    if (error.status === 409) editorConflict = true;
    editorStatus(error.message,true);
  } finally { editorBusy = false; editorControls(); }
}
byId("editor-file").addEventListener("change",event => { selectedFile = event.target.value; showEditorFile(); });
byId("editor-yaml").addEventListener("input",event => {
  draftBundle.files[selectedFile] = event.target.value;
  dirty = true; editorControls();
});
byId("editor-add").addEventListener("click",() => {
  const name = window.prompt("Nome relativo del file (esempio: flows/catalog.yaml)");
  if (name === null) return;
  if (!name || name.length > 512 || name !== name.trim() || !/\.ya?ml$/i.test(name) ||
      /[\\:\u0000-\u001f\u007f]/.test(name) || name.split("/").some(part => !part || part === "." || part === "..") ||
      Object.hasOwn(draftBundle.files,name)) {
    editorStatus("Nome relativo YAML non valido o già presente.",true); return;
  }
  if (Object.keys(draftBundle.files).length >= 64) { editorStatus("Massimo 64 file.",true); return; }
  draftBundle.files[name] = "# Aggiungi la definizione e il riferimento nel file radice.\n";
  selectedFile = name; dirty = true; showEditorFile();
  editorStatus("File aggiunto alla bozza locale.");
});
byId("editor-remove").addEventListener("click",() => {
  if (selectedFile === draftBundle.root || !window.confirm(`Rimuovere ${selectedFile} dalla bozza locale? Aggiorna anche i riferimenti YAML.`)) return;
  delete draftBundle.files[selectedFile];
  selectedFile = draftBundle.root; dirty = true; showEditorFile();
});
byId("editor-refresh").addEventListener("click",() => loadEditor());
byId("editor-save").addEventListener("click",() => mutateEditor(false));
byId("editor-reload").addEventListener("click",() => mutateEditor(true));
window.addEventListener("beforeunload",event => {
  if (dirty || editorBusy) { event.preventDefault(); event.returnValue = ""; }
});
loadEditor(true);
