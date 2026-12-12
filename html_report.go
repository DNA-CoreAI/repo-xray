package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

func WriteHTMLReport(outPath string, rep *XrayReport) error {
	payload, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	// Safely escape </script> inside embedded JSON
	safeJSON := strings.ReplaceAll(string(payload), "</", `<\/`)

	html := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>Repo X-Ray · Polyglot Architecture X-Ray</title>
<style>
  :root {
    --bg: #0b1020; --card: #121a2f; --border: #233054; --text: #e6edf7;
    --muted: #8ea0c2; --accent: #38bdf8; --danger: #f43f5e; --warn: #f59e0b; --ok: #10b981;
  }
  * { box-sizing: border-box; }
  body { margin: 0; font-family: "Segoe UI", system-ui, sans-serif; background: var(--bg); color: var(--text); }
  header { padding: 16px 24px; border-bottom: 1px solid var(--border); display: flex; justify-content: space-between; align-items: center; background: #0f1629; }
  header h1 { margin: 0; font-size: 18px; letter-spacing: 0.4px; }
  header .meta { font-size: 12px; color: var(--muted); font-family: Consolas, monospace; }
  .wrap { padding: 18px 24px; max-width: 1600px; margin: 0 auto; }
  .kpis { display: grid; grid-template-columns: repeat(auto-fit, minmax(175px, 1fr)); gap: 12px; margin-bottom: 18px; }
  .kpi { background: var(--card); border: 1px solid var(--border); border-radius: 10px; padding: 12px 14px; }
  .kpi .lbl { font-size: 11px; color: var(--muted); text-transform: uppercase; }
  .kpi .val { font-size: 24px; font-weight: 700; margin-top: 4px; font-family: Consolas, monospace; }
  .kpi .sub { font-size: 11px; color: var(--muted); margin-top: 3px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .val.danger { color: var(--danger); }
  .val.warn { color: var(--warn); }
  .val.accent { color: var(--accent); }
  .val.ok { color: var(--ok); }
  .tabs { display: flex; gap: 8px; margin-bottom: 14px; flex-wrap: wrap; }
  .tab { background: var(--card); border: 1px solid var(--border); color: var(--text); padding: 8px 16px; border-radius: 8px; cursor: pointer; font-size: 13px; }
  .tab.active { background: #1d325c; border-color: var(--accent); color: #fff; font-weight: 600; }
  .panel { display: none; background: var(--card); border: 1px solid var(--border); border-radius: 12px; padding: 16px; }
  .panel.active { display: block; }
  .toolbar { display: flex; gap: 10px; align-items: center; margin-bottom: 12px; flex-wrap: wrap; }
  input[type=text], select { background: #0b1020; border: 1px solid var(--border); color: var(--text); padding: 6px 10px; border-radius: 6px; font-size: 12px; }
  .btn { background: #172342; border: 1px solid var(--border); color: var(--text); padding: 6px 12px; border-radius: 6px; cursor: pointer; font-size: 12px; }
  .btn.active { border-color: var(--accent); background: #1d3560; }
  #dsmWrap { position: relative; overflow: auto; max-height: 760px; border: 1px solid var(--border); border-radius: 8px; background: #090e1c; }
  #treemap { position: relative; width: 100%%; height: 620px; border: 1px solid var(--border); border-radius: 8px; overflow: hidden; background: #090e1c; }
  .tm-node { position: absolute; border: 1px solid rgba(11,16,32,0.85); padding: 4px 6px; overflow: hidden; cursor: pointer; transition: filter 0.12s; }
  .tm-node:hover { filter: brightness(1.18); z-index: 5; outline: 1px solid #fff; }
  .tm-name { font-size: 11px; font-weight: 600; color: #fff; text-shadow: 0 1px 2px rgba(0,0,0,0.8); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .tm-sub { font-size: 10px; color: rgba(255,255,255,0.85); font-family: Consolas, monospace; }
  table { width: 100%%; border-collapse: collapse; font-size: 12px; }
  th, td { text-align: left; padding: 7px 10px; border-bottom: 1px solid #1c2847; font-family: Consolas, monospace; }
  th { color: var(--muted); position: sticky; top: 0; background: #10182d; }
  .table-scroll { max-height: 620px; overflow: auto; border: 1px solid var(--border); border-radius: 8px; }
  .pill { display: inline-block; padding: 2px 7px; border-radius: 999px; font-size: 10px; font-weight: 600; }
  .pill.cross { background: rgba(244,63,94,0.2); color: #fb7185; border: 1px solid rgba(244,63,94,0.45); }
  .pill.local { background: rgba(16,185,129,0.16); color: #34d399; }
  .pill.hidden { background: rgba(245,158,11,0.2); color: #fbbf24; border: 1px solid rgba(245,158,11,0.45); }
  #tooltip { position: fixed; pointer-events: none; background: rgba(8,12,24,0.96); border: 1px solid var(--accent); border-radius: 8px; padding: 10px 12px; font-size: 12px; max-width: 440px; z-index: 999; display: none; box-shadow: 0 8px 24px rgba(0,0,0,0.5); }
</style>
</head>
<body>
<header>
  <h1>Repo X-Ray · Polyglot Whole-Repo Architecture X-Ray (Go / Python / TS-JS / DNA-IR)</h1>
  <div class="meta" id="hdrMeta"></div>
</header>
<div class="wrap">
  <div class="kpis" id="kpis"></div>
  <div class="tabs">
    <button class="tab active" onclick="showTab('treemapPanel', this)">1. Rot Hotspot Treemap</button>
    <button class="tab" onclick="showTab('dsmPanel', this)">2. File-Level DSM Matrix</button>
    <button class="tab" onclick="showTab('statePanel', this)">3. Shared-State Write Sites &amp; Locks</button>
    <button class="tab" onclick="showTab('cochangePanel', this)">4. Git Co-Change Hidden Coupling</button>
    <button class="tab" onclick="showTab('sccPanel', this)">5. Cycles &amp; SCC Decomposition</button>
  </div>

  <div id="treemapPanel" class="panel active">
    <div class="toolbar">
      <button class="btn active" id="tmRotBtn" onclick="setTreemapMode('rot')">Rot Score (1+log)</button>
      <button class="btn" id="tmStaticBtn" onclick="setTreemapMode('static')">Static Debt (LOC×CC)</button>
      <button class="btn" id="tmLiveBtn" onclick="setTreemapMode('live')">Live Churn Heat</button>
      <span id="tmFormulaHint" style="font-size:12px;color:var(--muted)">area = file LOC, color = LOC × MaxCC × (1 + log(1+GitChurn)); zero-churn static complexity bombs no longer render green</span>
    </div>
    <div id="treemap"></div>
  </div>

  <div id="dsmPanel" class="panel">
    <div class="toolbar">
      <label style="font-size:12px;color:var(--muted)">Scope:</label>
      <select id="dsmLimit" onchange="renderDSM()">
        <option value="40" selected>Top 40 coupled files</option>
        <option value="70">Top 70 coupled files</option>
        <option value="999">All files</option>
      </select>
      <span style="font-size:12px;color:var(--muted)">rows = caller (From), columns = dependency (To); <span style="color:#fb7185">red = bidirectional cycle</span>，<span style="color:#38bdf8">blue = one-way reference</span></span>
    </div>
    <div id="dsmWrap"><canvas id="dsmCanvas"></canvas></div>
  </div>

  <div id="statePanel" class="panel">
    <div class="toolbar">
      <button class="btn active" id="stCrossBtn" onclick="setStateFilter('cross')">Cross-file wild writes only</button>
      <button class="btn" id="stAllBtn" onclick="setStateFilter('all')">All write sites</button>
      <button class="btn" id="stVarBtn" onclick="setStateFilter('pkg_var')">Package vars</button>
      <button class="btn" id="stFieldBtn" onclick="setStateFilter('struct_field')">Struct fields</button>
      <button class="btn" id="stLockBtn" onclick="setStateFilter('mutex_lock')">Mutex locks</button>
      <input type="text" id="stSearch" placeholder="Filter by state / file / function..." oninput="renderStateTable()" style="width:260px" />
      <span id="stCount" style="font-size:12px;color:var(--muted)"></span>
    </div>
    <div class="table-scroll">
      <table>
        <thead><tr><th>Kind</th><th>State/Lock</th><th>Owner file</th><th>Writer file</th><th>Writer func</th><th>Line</th><th>Op</th><th>Cross-file</th></tr></thead>
        <tbody id="stateBody"></tbody>
      </table>
    </div>
  </div>

  <div id="cochangePanel" class="panel">
    <div class="toolbar">
      <span style="font-size:12px;color:var(--muted)">File pairs co-committed ≥ 3 times in the recent Git window; "hidden coupling" means no static AST edge exists yet the pair keeps changing together</span>
    </div>
    <div class="table-scroll">
      <table>
        <thead><tr><th>File A</th><th>File B</th><th>Co-commits</th><th>A/B commits</th><th>Jaccard</th><th>AST edge</th></tr></thead>
        <tbody id="coBody"></tbody>
      </table>
    </div>
  </div>

  <div id="sccPanel" class="panel">
    <div class="toolbar">
      <span style="font-size:12px;color:var(--muted)">File-level Tarjan strongly connected components (SCC) and bidirectional cycle pairs</span>
    </div>
    <div id="sccList"></div>
  </div>
</div>
<div id="tooltip"></div>

<script>
const DATA = %s;
const tip = document.getElementById('tooltip');

function showTip(e, html) {
  tip.innerHTML = html;
  tip.style.display = 'block';
  const x = Math.min(window.innerWidth - 460, e.clientX + 14);
  const y = Math.min(window.innerHeight - 240, e.clientY + 14);
  tip.style.left = Math.max(8, x) + 'px';
  tip.style.top = Math.max(8, y) + 'px';
}
function hideTip() { tip.style.display = 'none'; }

function showTab(id, btn) {
  document.querySelectorAll('.panel').forEach(p => p.classList.remove('active'));
  document.querySelectorAll('.tab').forEach(t => t.classList.remove('active'));
  document.getElementById(id).classList.add('active');
  btn.classList.add('active');
  if (id === 'dsmPanel') renderDSM();
}

// Header & KPIs
const S = DATA.summary;
document.getElementById('hdrMeta').textContent = DATA.repo_path + '  |  HEAD ' + (DATA.git_head || 'n/a');
const langStr = Object.entries(S.languages || {}).map(([k, v]) => k + ':' + v).join(' · ') || ('skipped: ' + S.skipped_parse_files);
const kpiDefs = [
  ['Source files (non-test)', S.total_files, langStr, 'accent'],
  ['Total lines of code', S.total_loc.toLocaleString(), S.total_functions + ' functions/methods', 'accent'],
  ['File dependency edges', S.total_file_edges, 'bidirectional pairs: ' + S.bidirectional_cycles, S.bidirectional_cycles > 0 ? 'danger' : 'ok'],
  ['Tarjan SCCs', S.tarjan_scc_count, 'largest: ' + S.largest_scc_size + ' files (1-edge peelable: ' + (S.scc_peelable_cost1 || 0) + ')', S.largest_scc_size > 5 ? 'danger' : 'warn'],
  ['Cross-file wild writes', S.cross_file_state_writes, (S.wild_write_states || 0) + ' shared states · cross-file locks: ' + (S.cross_file_lock_acquires || 0), S.cross_file_state_writes > 0 ? 'warn' : 'ok'],
  ['Max cyclomatic complexity', S.max_complexity, S.max_complexity_func, S.max_complexity > 40 ? 'danger' : 'warn'],
  ['Hidden co-change pairs', S.hidden_cochange_pairs, 'co-committed ≥3× with no AST edge', S.hidden_cochange_pairs > 0 ? 'warn' : 'ok'],
];
document.getElementById('kpis').innerHTML = kpiDefs.map(([l, v, sub, cls]) =>
  '<div class="kpi"><div class="lbl">' + l + '</div><div class="val ' + cls + '">' + v + '</div><div class="sub" title="' + sub + '">' + sub + '</div></div>'
).join('');

// 1. Treemap (simple slice-and-dice recursive layout weighted by LOC)
function rotColor(ratio) {
  // 0 -> emerald (#10b981), 0.5 -> amber (#d97706), 1.0 -> crimson (#be123c)
  const r = ratio < 0.5 ? Math.round(16 + ratio * 2 * (217 - 16)) : Math.round(217 + (ratio - 0.5) * 2 * (190 - 217));
  const g = ratio < 0.5 ? Math.round(150 + ratio * 2 * (119 - 150)) : Math.round(119 + (ratio - 0.5) * 2 * (18 - 119));
  const b = ratio < 0.5 ? Math.round(110 + ratio * 2 * (6 - 110)) : Math.round(6 + (ratio - 0.5) * 2 * (60 - 6));
  return 'rgb(' + r + ',' + g + ',' + b + ')';
}
function layoutTreemap(items, x, y, w, h, out) {
  if (!items.length || w <= 1 || h <= 1) return;
  if (items.length === 1) { out.push({ item: items[0], x, y, w, h }); return; }
  const total = items.reduce((a, b) => a + b.loc, 0);
  let acc = 0, split = 0;
  for (let i = 0; i < items.length; i++) {
    acc += items[i].loc;
    split = i + 1;
    if (acc >= total * 0.5) break;
  }
  if (split >= items.length) split = items.length - 1;
  const left = items.slice(0, split), right = items.slice(split);
  const frac = left.reduce((a, b) => a + b.loc, 0) / total;
  if (w >= h) {
    layoutTreemap(left, x, y, w * frac, h, out);
    layoutTreemap(right, x + w * frac, y, w * (1 - frac), h, out);
  } else {
    layoutTreemap(left, x, y, w, h * frac, out);
    layoutTreemap(right, x, y + h * frac, w, h * (1 - frac), out);
  }
}
let treemapMode = 'rot';
function setTreemapMode(m) {
  treemapMode = m;
  ['tmRotBtn', 'tmStaticBtn', 'tmLiveBtn'].forEach(id => document.getElementById(id).classList.remove('active'));
  const map = { rot: 'tmRotBtn', static: 'tmStaticBtn', live: 'tmLiveBtn' };
  document.getElementById(map[m]).classList.add('active');
  const hints = {
    rot: 'area = LOC, color = rot score LOC × MaxCC × (1 + log(1+GitChurn)) — zero-churn static bombs keep a non-zero floor instead of washing out green',
    static: 'area = LOC, color = pure static debt LOC × MaxCC / 100 — ignores Git churn entirely, built to expose latent complexity bombs',
    live: 'area = LOC, color = live churn heat LOC × MaxCC × log(1+GitChurn) — highlights only recently and frequently changed hotspots',
  };
  document.getElementById('tmFormulaHint').textContent = hints[m];
  renderTreemap();
}
function metricForMode(f) {
  if (treemapMode === 'static') return f.static_debt ?? (f.loc * Math.max(1, f.max_cc) / 100);
  if (treemapMode === 'live') return f.live_heat ?? f.rot_score;
  return f.rot_score;
}
function renderTreemap() {
  const el = document.getElementById('treemap');
  const W = el.clientWidth || 1200, H = el.clientHeight || 620;
  const sorted = [...DATA.files].sort((a, b) => b.loc - a.loc);
  const maxVal = Math.max(1, ...sorted.map(f => Math.log1p(metricForMode(f))));
  const rects = [];
  layoutTreemap(sorted, 0, 0, W, H, rects);
  el.innerHTML = '';
  rects.forEach(({ item, x, y, w, h }) => {
    const d = document.createElement('div');
    d.className = 'tm-node';
    d.style.left = x + 'px'; d.style.top = y + 'px'; d.style.width = w + 'px'; d.style.height = h + 'px';
    const val = metricForMode(item);
    const ratio = Math.min(1, Math.log1p(val) / maxVal);
    d.style.background = rotColor(ratio);
    if (w > 54 && h > 24) {
      d.innerHTML = '<div class="tm-name">' + item.file + '</div>' +
        (h > 40 ? '<div class="tm-sub">' + item.loc + 'L · CC=' + item.max_cc + ' · C=' + item.commits + '</div>' : '');
    }
    d.onmousemove = (e) => {
      const tops = (item.top_funcs || []).slice(0, 4).map(f => f.name + ' (CC=' + f.complexity + ', ' + f.lines + 'L)').join('<br/>');
      showTip(e,
        '<b>' + item.file + '</b> ' + (item.in_largest_scc ? '<span class="pill cross">in largest SCC</span>' : '<span class="pill local">outside cycles</span>') +
        '<br/>LOC: ' + item.loc + ' | Funcs: ' + item.func_count + ' | MaxCC: ' + item.max_cc + '<br/>' +
        'Git: ' + item.commits + ' commits (+' + item.lines_added + '/-' + item.lines_deleted + ')<br/>' +
        'Rot score: <b>' + item.rot_score + '</b> | static debt: ' + (item.static_debt ?? '-') + ' | live heat: ' + (item.live_heat ?? '-') + '<br/>' +
        'Coupling: Out=' + item.out_degree + ' / In=' + item.in_degree + '<br/><hr style="border-color:#233054"/>' + tops
      );
    };
    d.onmouseleave = hideTip;
    el.appendChild(d);
  });
}

// 2. Interactive File-Level DSM Matrix
let dsmState = null;
function renderDSM() {
  const lim = parseInt(document.getElementById('dsmLimit').value, 10);
  const ranked = [...DATA.files].sort((a, b) => (b.in_degree + b.out_degree) - (a.in_degree + a.out_degree)).slice(0, lim);
  ranked.sort((a, b) => a.file.localeCompare(b.file));
  const names = ranked.map(f => f.file);
  const idxMap = new Map(names.map((n, i) => [n, i]));
  const edgeMap = new Map();
  DATA.edges.forEach(e => {
    if (idxMap.has(e.from) && idxMap.has(e.to)) edgeMap.set(e.from + '|' + e.to, e);
  });

  const cell = names.length > 60 ? 11 : 15;
  const labelW = 210, labelH = 190;
  const canvas = document.getElementById('dsmCanvas');
  canvas.width = labelW + names.length * cell + 20;
  canvas.height = labelH + names.length * cell + 20;
  const ctx = canvas.getContext('2d');
  ctx.fillStyle = '#090e1c'; ctx.fillRect(0, 0, canvas.width, canvas.height);

  ctx.font = '10px Consolas, monospace';
  names.forEach((n, i) => {
    const shortN = n.length > 28 ? n.slice(0, 27) + '…' : n;
    ctx.fillStyle = '#9db1d4';
    ctx.fillText(shortN, 6, labelH + i * cell + cell - 3);
    ctx.save();
    ctx.translate(labelW + i * cell + cell - 3, labelH - 6);
    ctx.rotate(-Math.PI / 2);
    ctx.fillText(shortN, 0, 0);
    ctx.restore();
    // Diagonal
    ctx.fillStyle = '#1b2644';
    ctx.fillRect(labelW + i * cell + 1, labelH + i * cell + 1, cell - 2, cell - 2);
  });

  DATA.edges.forEach(e => {
    const r = idxMap.get(e.from), c = idxMap.get(e.to);
    if (r === undefined || c === undefined) return;
    ctx.fillStyle = e.bidirectional ? '#f43f5e' : '#38bdf8';
    ctx.globalAlpha = Math.min(1, 0.35 + Math.log1p(e.count) * 0.2);
    ctx.fillRect(labelW + c * cell + 1, labelH + r * cell + 1, cell - 2, cell - 2);
    ctx.globalAlpha = 1;
  });

  dsmState = { names, cell, labelW, labelH, edgeMap };
  canvas.onmousemove = (ev) => {
    const rect = canvas.getBoundingClientRect();
    const mx = ev.clientX - rect.left, my = ev.clientY - rect.top;
    const c = Math.floor((mx - labelW) / cell), r = Math.floor((my - labelH) / cell);
    if (r >= 0 && r < names.length && c >= 0 && c < names.length && r !== c) {
      const e = edgeMap.get(names[r] + '|' + names[c]);
      if (e) {
        showTip(ev,
          '<b>' + e.from + '</b> → <b>' + e.to + '</b> ' + (e.bidirectional ? '<span class="pill cross">bidirectional cycle</span>' : '') +
          '<br/>references: ' + e.count + '<br/>symbols: ' + (e.symbols || []).join(', ')
        );
        return;
      }
    }
    hideTip();
  };
  canvas.onmouseleave = hideTip;
}

// 3. State Writes Table
let stateFilter = 'cross';
function setStateFilter(f) {
  stateFilter = f;
  ['stCrossBtn', 'stAllBtn', 'stVarBtn', 'stFieldBtn', 'stLockBtn'].forEach(id => document.getElementById(id).classList.remove('active'));
  const map = { cross: 'stCrossBtn', all: 'stAllBtn', pkg_var: 'stVarBtn', struct_field: 'stFieldBtn', mutex_lock: 'stLockBtn' };
  document.getElementById(map[f]).classList.add('active');
  renderStateTable();
}
function renderStateTable() {
  const q = (document.getElementById('stSearch').value || '').toLowerCase();
  const rows = (DATA.state_writes || []).filter(w => {
    if (stateFilter === 'cross' && (!w.cross_file || w.state_kind === 'mutex_lock')) return false;
    if ((stateFilter === 'pkg_var' || stateFilter === 'struct_field' || stateFilter === 'mutex_lock') && w.state_kind !== stateFilter) return false;
    if (q && !(w.state_name + ' ' + w.owner_file + ' ' + w.writer_file + ' ' + w.writer_func).toLowerCase().includes(q)) return false;
    return true;
  });
  document.getElementById('stCount').textContent = rows.length + ' matching rows (showing first 400)';
  document.getElementById('stateBody').innerHTML = rows.slice(0, 400).map(w =>
    '<tr><td>' + w.state_kind + '</td><td><b>' + w.state_name + '</b></td><td>' + w.owner_file + '</td><td>' +
    w.writer_file + '</td><td>' + w.writer_func + '</td><td>L' + w.line + '</td><td>' + w.write_op + '</td><td>' +
    (w.cross_file ? '<span class="pill cross">cross-file</span>' : '<span class="pill local">same file</span>') + '</td></tr>'
  ).join('');
}

// 4. Co-Change Table
document.getElementById('coBody').innerHTML = (DATA.co_changes || []).slice(0, 200).map(c =>
  '<tr><td>' + c.file_a + '</td><td>' + c.file_b + '</td><td><b>' + c.co_commits + '</b></td><td>' +
  c.commits_a + ' / ' + c.commits_b + '</td><td>' + c.jaccard + '</td><td>' +
  (c.has_ast_edge ? '<span class="pill local">AST edge exists</span>' : '<span class="pill hidden">no AST edge · hidden coupling</span>') + '</td></tr>'
).join('');

// 5. SCCs, Onion-Peel Detachable List, Wild-Write Targets & Bidirectional Cycles
const peelRows = (DATA.scc_peel || []).slice(0, 25).map(p =>
  '<tr><td><b>' + p.file + '</b></td><td>' + p.loc + '</td><td>' + p.scc_out_edges + ' / ' + p.scc_in_edges +
  '</td><td><span class="pill ' + (p.cut_cost <= 1 ? 'local' : 'hidden') + '">cut ' + p.cut_cost + ' edge(s) (' + p.cut_side + ')</span></td><td>' +
  (p.cut_edges || []).join('<br/>') + '</td></tr>'
).join('');
const wildRows = (DATA.wild_write_targets || []).slice(0, 20).map(w =>
  '<tr><td><b>' + w.state_name + '</b></td><td>' + w.owner_file + '</td><td>' + w.write_sites + ' sites</td><td>' +
  (w.writer_files || []).join(', ') + '</td></tr>'
).join('');
const sccHtml =
  (peelRows ? '<h3 style="font-size:14px;margin:0 0 8px">Onion-peel detachment list (sorted by minimum cut edges; cutting 1-2 edges ejects the file from the largest SCC)</h3><div class="table-scroll" style="max-height:320px;margin-bottom:14px"><table><thead><tr><th>File</th><th>LOC</th><th>In-SCC out/in edges</th><th>Cut cost</th><th>Dependency edges to cut</th></tr></thead><tbody>' + peelRows + '</tbody></table></div>' : '') +
  (wildRows ? '<h3 style="font-size:14px;margin:0 0 8px">Real cross-file wild-write targets (mutex lock acquisitions excluded; sorted by number of writer files)</h3><div class="table-scroll" style="max-height:280px;margin-bottom:14px"><table><thead><tr><th>Shared state</th><th>Owner file</th><th>Wild write sites</th><th>Cross-file writers</th></tr></thead><tbody>' + wildRows + '</tbody></table></div>' : '') +
  (DATA.tarjan_sccs || []).map((comp, i) =>
    '<div style="margin-bottom:12px;padding:10px;border:1px solid var(--border);border-radius:8px;background:#0b1020">' +
    '<div style="font-weight:600;margin-bottom:6px;color:#fb7185">SCC #' + (i + 1) + ' (' + comp.length + ' files form a strongly connected cycle)</div>' +
    '<div style="font-family:Consolas,monospace;font-size:12px;line-height:1.7">' + comp.join(' · ') + '</div></div>'
  ).join('') + '<h3 style="font-size:14px;margin-top:16px">Bidirectional cycle pairs (' + (DATA.bidirectional_pairs || []).length + ')</h3>' +
  '<div style="font-family:Consolas,monospace;font-size:12px;line-height:1.8">' +
  (DATA.bidirectional_pairs || []).map(p => p[0] + ' ⇄ ' + p[1]).join('<br/>') + '</div>';
document.getElementById('sccList').innerHTML = sccHtml;

renderTreemap();
renderStateTable();
</script>
</body>
</html>`, safeJSON)

	return os.WriteFile(outPath, []byte(html), 0o644)
}
