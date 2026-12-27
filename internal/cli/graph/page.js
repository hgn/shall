'use strict';
{
const byId = id => document.getElementById(id);
const svg = byId('map');
const view = byId('view');
const tip = byId('tip');
const side = byId('side');
const search = byId('search');
const labelSelect = byId('label');

// Every text of a requirement is shown as text. All markup is built from
// strings, so each value has to pass through esc.
const ENTITIES = {'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'};
const esc = value => String(value).replace(/[&<>"']/g, c => ENTITIES[c]);

// The size of a rectangle of the map and the space between two.
const WIDTH = 120;
const HEIGHT = 42;
const GAP = 4;
// The width of the panel, and the window width below which it is at the bottom.
const PANEL = 390;
const CARD = 270;            // the width of a card of a chain
const NARROW = 760;

const data = JSON.parse(byId('data').textContent);
// The selected requirements come first. The others are only named, or shown in
// a chain. Both are addressed by their index.
const count = data.requirements.length;
const nodes = data.requirements.concat(data.outside.map(o => ({...o, outside: true})));
const index = new Map(nodes.map((n, i) => [n.id, i]));
for (const n of nodes) {
  n.up = [];     // what it builds on
  n.down = [];   // what builds on it
  n.old = [];    // what it replaces
  n.newer = [];  // what replaces it
}
nodes.forEach((n, i) => {
  for (const link of n.links) {
    const j = index.get(link.target);
    if (j === undefined) continue;
    const replaces = link.type === 'replaces';
    n[replaces ? 'old' : 'up'].push([link.type, j]);
    nodes[j][replaces ? 'newer' : 'down'].push([link.type, i]);
  }
});
const selected = nodes.slice(0, count);
for (const n of selected) {
  const c = n.count;
  n.shade = c >= 30 ? 4 : c >= 10 ? 3 : c >= 3 ? 2 : c ? 1 : 0;
  n.haystack = [n.id, n.text, n.formal, n.rationale, ...n.labels].join('\n').toLowerCase();
}

const short = n => n.id.slice(0, data.short);
const groupName = n => n.group || 'no group';
const isShown = j => j < count;

let blocks = [];
let chosen = null;           // the card of the chain that is selected
let extent = {w: 0, h: 0};   // of what is drawn
let elements = [];           // the rectangles, by index
let pinned = -1;             // the selected requirement
let chain = -1;              // the one whose chain is shown
let hovered = -1;
let allLinks = false;
let camera = {x: 0, y: 0, k: 1};
let home = 1;                // the zoom at which all fits

// reach returns all that is connected to i in one direction.
function reach(i, direction) {
  const seen = new Set();
  const queue = [i];
  while (queue.length) {
    for (const [, j] of nodes[queue.pop()][direction]) {
      if (j !== i && !seen.has(j)) {
        seen.add(j);
        queue.push(j);
      }
    }
  }
  return seen;
}

// layout puts the groups into columns. A group takes one or more columns, so
// that no group is much taller than the others.
function layout() {
  const groups = new Map();
  selected.forEach((n, i) => {
    if (!groups.has(n.group)) groups.set(n.group, []);
    groups.get(n.group).push(i);
  });
  const names = [...groups.keys()].sort();
  const column = 2 * (WIDTH + GAP) + 16;
  const availableW = svg.clientWidth - 28;
  const availableH = svg.clientHeight - 74;
  let best = null;
  for (let columns = 1; columns <= 14; columns++) {
    for (const most of [12, 20, 30, 44]) {
      const heights = Array(columns).fill(0);
      const placed = [];
      for (const name of names) {
        const n = groups.get(name).length;
        const span = Math.min(columns, Math.ceil(n / most));
        const w = span * (column + 10) - 10;
        const per = Math.floor((w - 16 + GAP) / (WIDTH + GAP));
        const h = Math.ceil(n / per) * (HEIGHT + GAP) + 36;
        let at = 0;
        let y = Infinity;
        for (let c = 0; c + span <= columns; c++) {
          const top = Math.max(...heights.slice(c, c + span));
          if (top < y) [y, at] = [top, c];
        }
        for (let c = at; c < at + span; c++) heights[c] = y + h + 10;
        placed.push({name, n, per, w, h, x: at * (column + 10), y});
      }
      const w = columns * (column + 10) - 10;
      const h = Math.max(1, Math.max(...heights) - 10);
      const zoom = Math.min(availableW / w, availableH / h);
      if (!best || zoom > best.zoom) best = {zoom, w, h, placed};
    }
  }
  blocks = best.placed;
  extent = {w: best.w, h: best.h};
  for (const block of blocks) {
    groups.get(block.name)
      .sort((a, b) => nodes[b].count - nodes[a].count || (nodes[a].id < nodes[b].id ? -1 : 1))
      .forEach((i, p) => {
        nodes[i].x = block.x + 10 + p % block.per * (WIDTH + GAP);
        nodes[i].y = block.y + 28 + Math.floor(p / block.per) * (HEIGHT + GAP);
      });
  }
}

// wrap breaks a text into at most max lines of width characters.
function wrap(text, width, max) {
  const lines = [];
  let line = '';
  const words = text.split(/\s+/).flatMap(w => w.match(new RegExp(`.{1,${width}}`, 'gu')) || []);
  for (const word of words) {
    if (line && line.length + word.length >= width) {
      lines.push(line);
      line = word;
      if (lines.length === max) {
        lines[max - 1] = lines[max - 1].slice(0, width - 1) + '…';
        return lines;
      }
    } else {
      line = line ? line + ' ' + word : word;
    }
  }
  lines.push(line);
  return lines;
}

const clip = (text, max) => text.length > max ? text.slice(0, max - 1) + '…' : text;

function curve(a, b) {
  const ax = a.x + WIDTH / 2;
  const ay = a.y + HEIGHT / 2;
  const bx = b.x + WIDTH / 2;
  const by = b.y + HEIGHT / 2;
  const dx = (bx - ax) / 2 || 40;
  return `M${ax} ${ay}C${ax + dx} ${ay} ${bx - dx} ${by} ${bx} ${by}`;
}

function tile(n, i) {
  const state = n.status === 'draft' ? 'draft' : n.status === 'active' ? '' : 'gone';
  const far = wrap(n.text, 19, 3)
    .map((l, j) => `<text class="far" x="6" y="${14 + j * 11.8}">${esc(l)}</text>`).join('');
  const links = `↑${n.up.length + n.old.length} ↓${n.down.length + n.newer.length}`;
  const near = wrap(n.text, 33, 3)
    .map((l, j) => `<text class="t" x="5" y="${23.5 + j * 7}">${esc(l)}</text>`).join('');
  return `<g class="n h${n.shade} ${state}" data-i="${i}" transform="translate(${n.x} ${n.y})">` +
    `<rect width="${WIDTH}" height="${HEIGHT}" rx="4"/>${far}<g class="near">` +
    `<text class="id" x="5" y="8.8">${esc(short(n))}</text>` +
    `<text class="m" x="${WIDTH - 5}" y="8.8" text-anchor="end">${links}</text>` +
    `<text class="m" x="5" y="15.5">${esc(clip([n.status, ...n.labels].join(' · '), 40))}</text>` +
    `${near}</g></g>`;
}

function draw() {
  let h = blocks.map(b =>
    `<rect class="blk" x="${b.x}" y="${b.y}" width="${b.w}" height="${b.h}" rx="7"/>` +
    `<text class="gt" x="${b.x + 10}" y="${b.y + 19}" font-size="15">` +
    `${esc(b.name || 'no group')}<tspan class="gn" dx="6">${b.n}</tspan></text>`).join('');
  h += selected.map(tile).join('') + '<g class="lk"></g><g class="all">';
  if (allLinks) {
    for (const n of selected) {
      for (const [, j] of n.up) if (isShown(j)) h += `<path d="${curve(n, nodes[j])}"/>`;
      for (const [, j] of n.old) if (isShown(j)) h += `<path class="r" d="${curve(n, nodes[j])}"/>`;
    }
  }
  view.innerHTML = h + '</g>';
  elements = [...view.querySelectorAll('.n')];
  rest();
}

function apply() {
  view.setAttribute('transform', `translate(${camera.x} ${camera.y}) scale(${camera.k})`);
  svg.classList.toggle('close', camera.k > 1.45);
}

// free is the part of the drawing area that the panel leaves.
function free() {
  let width = svg.clientWidth;
  let height = svg.clientHeight;
  if (!side.hidden) {
    if (window.innerWidth <= NARROW) height -= side.offsetHeight;
    else width -= PANEL;
  }
  return {width, height};
}

// reveal moves the drawing, if necessary, so that a rectangle of it is visible.
function reveal(x, y, w, h) {
  const {width, height} = free();
  // Something larger than the room shows its beginning.
  const shift = (from, size, room) =>
    from < 0 || from + size > room ? Math.max((room - size) / 2, 14) - from : 0;
  camera.x += shift(camera.x + x * camera.k, w * camera.k, width);
  camera.y += shift(camera.y + y * camera.k, h * camera.k, height);
  apply();
}

// fit shows a drawing of the given size in the free space.
function fit(w = extent.w, h = extent.h, min = 0) {
  const pad = 14;
  const {width, height} = free();
  const k = Math.max(min, 0.02, Math.min((width - 2 * pad) / w, (height - pad - 60) / h, 3));
  home = k;
  camera = {k, x: Math.max(pad, (width - w * k) / 2), y: Math.max(pad, (height - 46 - h * k) / 2)};
  apply();
}

const query = () => search.value.trim().toLowerCase();
const filtering = () => query() !== '' || labelSelect.value !== '';

function clearMarks() {
  view.classList.remove('foc');
  for (const e of elements) e.classList.remove('on', 'self', 'up', 'dn', 'up2', 'dn2', 'old');
  const lines = view.querySelector('.lk');
  if (lines) lines.innerHTML = '';
}

const matches = n => (!query() || n.haystack.includes(query())) &&
  (!labelSelect.value || n.labels.includes(labelSelect.value));

// rest is how the map looks while nothing is pointed at.
function rest() {
  if (chain >= 0) return;
  if (!filtering() && pinned >= 0) {
    mark(pinned);
    return;
  }
  clearMarks();
  if (filtering()) {
    view.classList.add('foc');
    elements.forEach((e, i) => e.classList.toggle('on', matches(nodes[i])));
  }
  summary();
}

// mark highlights what i builds on and what builds on it, directly or not.
function mark(i) {
  clearMarks();
  view.classList.add('foc');
  const add = (j, kind) => { if (isShown(j)) elements[j].classList.add('on', kind); };
  let h = '';
  const line = (a, b, kind) => {
    if (isShown(a) && isShown(b)) h += `<path class="${kind}" d="${curve(nodes[a], nodes[b])}"/>`;
  };
  for (const [direction, kind, near, far] of [['up', 'u', 'up', 'up2'], ['down', 'd', 'dn', 'dn2']]) {
    const all = reach(i, direction);
    const direct = new Set(nodes[i][direction].map(l => l[1]));
    all.forEach(j => { if (!direct.has(j)) add(j, far); });
    if (direction === 'up') {
      for (const a of all) for (const [, b] of nodes[a].up) line(a, b, 'u far2');
    }
    direct.forEach(j => { add(j, near); line(i, j, kind); });
  }
  for (const [, j] of [...nodes[i].old, ...nodes[i].newer]) {
    add(j, 'old');
    line(i, j, 'r');
  }
  add(i, 'self');
  view.querySelector('.lk').innerHTML = h;
}

function summary() {
  let links = 0;
  for (const n of selected) links += [...n.up, ...n.old].filter(l => isShown(l[1])).length;
  const plural = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`;
  let text = `${plural(count, 'requirement')}, ${plural(links, 'link')}`;
  if (filtering()) text += `, ${selected.filter(matches).length} found`;
  byId('sum').textContent = text;
}

const tags = n => n.labels.map(l => `<span class="tag">${esc(l)}</span>`).join('');
const head = n => `<div><span class="id">${esc(short(n))}</span> ` +
  `<span class="meta">${esc(groupName(n))}, ${esc(n.status)}</span></div>` +
  `<p class="txt pre">${esc(n.text)}</p>`;

// showTip puts the tip of requirement i next to its rectangle.
function showTip(i) {
  const n = nodes[i];
  const all = reach(i, 'down').size;
  tip.innerHTML = head(n) + tags(n) +
    `<div class="meta"><b class="u">builds on ${n.up.length}</b>, ` +
    `<b class="d">is built on by ${n.down.length}</b>` +
    `${all > n.down.length ? `, ${all} with indirect ones` : ''}</div>`;
  const r = elements[i].getBoundingClientRect();
  const m = svg.getBoundingClientRect();
  tip.style.width = '';
  // A long text gets the whole width instead of running out of the window.
  if (tip.offsetHeight > m.height - 16) tip.style.width = `${m.width - 16}px`;
  const w = tip.offsetWidth;
  const h = tip.offsetHeight;
  let x = r.right - m.left + 12;
  if (x + w > m.width - 8) x = r.left - m.left - w - 12;
  if (x < 8) x = Math.max(8, Math.min(m.width - w - 8, r.left - m.left));
  const y = Math.max(8, Math.min(m.height - h - 8, r.top - m.top - 20));
  tip.style.transform = `translate(${x}px,${y}px)`;
  tip.style.visibility = 'visible';
}

const hideTip = () => { tip.style.visibility = 'hidden'; };

function hover(i, pointerType) {
  if (i === hovered) return;
  hovered = i;
  if (chain >= 0) return;
  if (i >= 0) mark(i);
  else rest();
  if (i < 0 || i === pinned || pointerType === 'touch') hideTip();
  else showTip(i);
}

// entry is one requirement in the lists of the panel.
function entry([type, j]) {
  const n = nodes[j];
  const where = n.missing ? 'does not exist' : n.partner ? `partner ${n.partner}` :
    n.outside ? 'not in the selection' : '';
  const body = `<span class="id">${esc(n.outside ? n.id : short(n))}</span> ` +
    `<span class="meta">${esc(type)}${where ? ', ' + esc(where) : ''}</span><br>` +
    `<span class="pre">${esc(n.text || '')}</span>`;
  return n.outside ? `<li><div>${body}</div></li>` :
    `<li><button data-go="${j}">${body}</button></li>`;
}

function list(title, links, kind) {
  if (!links.length) return '';
  return `<h2 class="${kind}">${title} (${links.length})</h2><ul>${links.map(entry).join('')}</ul>`;
}

const section = (title, text) =>
  text ? `<h2>${title}</h2><div class="pre">${esc(text)}</div>` : '';

// panel shows all fields of requirement i and its links.
function panel(i) {
  const n = nodes[i];
  const fields = n.fields.map(f => `<dt>${esc(f.name)}</dt><dd class="pre">${esc(f.value)}</dd>`);
  const attachments = n.attachments.map(a =>
    `<dt>${esc(a.name)}</dt><dd>${esc(a.type)}, ${a.binding ? 'binding' : 'illustrative'}` +
    `<div class="pre">${esc(a.description)}</div></dd>`);
  side.innerHTML = head(n) + tags(n) +
    section(`Formal (${esc(n.formalLanguage || '')})`, n.formal) +
    section('Rationale', n.rationale) +
    (fields.length ? `<h2>Fields</h2><dl>${fields.join('')}</dl>` : '') +
    (attachments.length ? `<h2>Attachments</h2><dl>${attachments.join('')}</dl>` : '') +
    `<div class="meta" style="margin-top:10px">Last change ${esc(n.modified || 'unknown')}<br>` +
    `<span class="mono">${esc(n.id)}:${esc(n.version)}</span></div>` +
    `<div class="row"><button data-chain>${chain < 0 ? 'Show chain' : 'Back to the map'}</button>` +
    `<button data-close>Close</button></div>` +
    list('Builds on', n.up, 'u') + list('Is built on by', n.down, 'd') +
    list('Replaces', n.old, '') + list('Is replaced by', n.newer, '');
  side.hidden = false;
  side.scrollTop = 0;
}

function select(i) {
  pinned = i;
  hideTip();
  panel(i);
  if (chain >= 0) {
    drawChain(i);
  } else {
    rest();
    reveal(nodes[i].x, nodes[i].y, WIDTH, HEIGHT);
  }
}

// levels places i at 0, what it builds on to the left, by the longest way to
// it, and what builds directly on it at 1.
function levels(i) {
  const order = [];
  const seen = new Set();
  const visit = a => {
    seen.add(a);
    for (const [, b] of nodes[a].up) if (!seen.has(b)) visit(b);
    order.push(a);
  };
  visit(i);
  const level = new Map([[i, 0]]);
  // Every requirement comes before all that it builds on. A cycle, which is an
  // error, must not push a level forever, so a way only leads onwards.
  const position = new Map(order.map((a, p) => [a, p]));
  for (const a of [...order].reverse()) {
    for (const [, b] of nodes[a].up) {
      if (position.get(b) < position.get(a)) {
        level.set(b, Math.min(level.get(b) ?? 0, level.get(a) - 1));
      }
    }
  }
  for (const [, j] of nodes[i].down) if (!level.has(j)) level.set(j, 1);
  return level;
}

function card(j, i, level) {
  const n = nodes[j];
  const kind = j === i ? 's' : level < 0 ? 'up' : 'dn';
  const where = n.missing ? 'does not exist' : n.partner ? `partner ${n.partner}` :
    n.outside ? `${groupName(n)}, not in the selection` : groupName(n);
  const more = level > 0 && n.down.length ? `, ↓${n.down.length}` : '';
  return `<div class="fc ${kind}${n.outside ? ' out' : ''}"${n.outside ? '' : ` data-go="${j}"`}>` +
    `<span class="id">${esc(short(n))}</span> <span class="meta">${esc(where)}${more}</span>` +
    `<p>${esc(n.text || '')}</p></div>`;
}

// heightOf measures a card, so that no part of its text is cut off.
function heightOf(html, width) {
  const measure = byId('measure');
  measure.style.width = `${width}px`;
  measure.innerHTML = html;
  const height = measure.firstElementChild.offsetHeight;
  measure.innerHTML = '';
  return height + 2;
}

// drawChain shows the chain of i alone.
function drawChain(i) {
  chain = i;
  const columns = new Map();
  const level = levels(i);
  level.forEach((l, j) => {
    if (!columns.has(l)) columns.set(l, []);
    columns.get(l).push(j);
  });
  const space = 74;
  const position = new Map();
  let x = 0;
  let tall = 0;
  const split = [...columns.keys()].sort((a, b) => a - b).map(k => {
    const members = columns.get(k);
    const per = k === 1 ? Math.ceil(members.length / 7) : 1;
    const bottom = Array(per).fill(0);
    for (const j of members) {
      const html = card(j, i, k);
      const h = heightOf(html, CARD);
      const p = bottom.indexOf(Math.min(...bottom));
      position.set(j, {x: x + p * (CARD + 14), y: bottom[p], h, k, first: p === 0, html});
      bottom[p] += h + 14;
    }
    const column = {k, members, x, h: Math.max(...bottom) - 14};
    tall = Math.max(tall, column.h);
    x += per * (CARD + 14) - 14 + space;
    return column;
  });
  for (const c of split) {
    for (const j of c.members) position.get(j).y += 30 + (tall - c.h) / 2;
  }

  let lines = '';
  const line = (a, b, kind) => {
    const from = position.get(a);
    const to = position.get(b);
    const x1 = from.x + CARD;
    const y1 = from.y + from.h / 2;
    const y2 = to.y + to.h / 2;
    const m = Math.max(30, (to.x - x1) / 2);
    const curved = `M${x1} ${y1}C${x1 + m} ${y1} ${to.x - m} ${y2} ${to.x} ${y2}`;
    lines += `<path class="${kind}" d="${curved}"/>`;
  };
  position.forEach((p, j) => {
    if (p.k <= 0) {
      for (const [, b] of nodes[j].up) if (position.has(b)) line(b, j, 'u');
    } else if (p.first) {
      line(i, j, 'd');
    }
  });

  const title = c => {
    if (c.k === 0) return 'Selected';
    if (c.k === 1) return `Is built on by ${c.members.length}`;
    return c === split[0] && c.members.every(j => !nodes[j].up.length) ? 'Goal' : 'Builds on';
  };
  let h = `<g class="lk">${lines}</g>` + split.map(c =>
    `<text class="ch" x="${c.x}" y="${(tall - c.h) / 2 + 20}">${title(c)}</text>`).join('');
  position.forEach(p => {
    h += `<foreignObject x="${p.x}" y="${p.y}" width="${CARD}" height="${p.h}">` +
      `${p.html}</foreignObject>`;
  });
  view.classList.remove('foc');
  view.innerHTML = h;
  elements = [];
  extent = {w: x - space, h: tall + 30};
  chosen = position.get(i);
  fitChain();
}

// fitChain shows the chain, and at least the selected card if it is too large.
function fitChain() {
  fit(extent.w, extent.h, 0.35);
  reveal(chosen.x, chosen.y, CARD, chosen.h);
}

function showMap() {
  chain = -1;
  hovered = -1;
  layout();
  draw();
  fit();
}

function close() {
  pinned = -1;
  side.hidden = true;
  if (chain >= 0) showMap();
  else rest();
}

function toggleChain() {
  if (chain < 0) {
    drawChain(pinned);
  } else {
    showMap();
  }
  panel(pinned);
  if (chain >= 0) fitChain();
  else fit();
}

function zoom(factor, x, y) {
  const k = Math.max(home * 0.6, Math.min(8, camera.k * factor));
  const f = k / camera.k;
  camera = {k, x: x - (x - camera.x) * f, y: y - (y - camera.y) * f};
  apply();
}

// Dragging moves the drawing, two fingers enlarge it.
const pointers = new Map();
let start = null;
let moved = false;
const startAt = e => ({x: e.clientX, y: e.clientY, vx: camera.x, vy: camera.y});

svg.addEventListener('pointerdown', e => {
  pointers.set(e.pointerId, e);
  if (pointers.size === 1) moved = false;
  start = startAt(e);
});

svg.addEventListener('pointermove', e => {
  if (!pointers.has(e.pointerId)) {
    const n = e.target.closest('.n');
    hover(n ? +n.dataset.i : -1, e.pointerType);
    return;
  }
  const before = [...pointers.values()];
  pointers.set(e.pointerId, e);
  if (pointers.size === 2) {
    const [a, b] = before;
    const [c, d] = [...pointers.values()];
    const r = svg.getBoundingClientRect();
    const distance = (p, q) => Math.hypot(p.clientX - q.clientX, p.clientY - q.clientY);
    zoom(distance(c, d) / (distance(a, b) || 1),
      (c.clientX + d.clientX) / 2 - r.left, (c.clientY + d.clientY) / 2 - r.top);
    moved = true;
    return;
  }
  const dx = e.clientX - start.x;
  const dy = e.clientY - start.y;
  if (moved || Math.hypot(dx, dy) > 4) {
    moved = true;
    svg.classList.add('drag');
    hideTip();
    camera.x = start.vx + dx;
    camera.y = start.vy + dy;
    apply();
  }
});

function release(e) {
  if (!pointers.delete(e.pointerId)) return;
  svg.classList.remove('drag');
  // The finger that stays goes on from where it is.
  for (const other of pointers.values()) start = startAt(other);
}
addEventListener('pointerup', release);
addEventListener('pointercancel', release);
svg.addEventListener('pointerleave', e => hover(-1, e.pointerType));

svg.addEventListener('click', e => {
  if (moved) return;
  const n = e.target.closest('.n');
  const go = e.target.closest('[data-go]');
  if (n) select(+n.dataset.i);
  else if (go) select(+go.dataset.go);
  else if (pinned >= 0 && chain < 0) close();
});
svg.addEventListener('dblclick', e => {
  const n = e.target.closest('.n');
  if (n) {
    chain = +n.dataset.i;
    select(chain);
  }
});
svg.addEventListener('wheel', e => {
  e.preventDefault();
  const r = svg.getBoundingClientRect();
  hideTip();
  zoom(Math.exp(-e.deltaY * (e.deltaMode ? 0.05 : 0.0016)), e.clientX - r.left, e.clientY - r.top);
}, {passive: false});

side.addEventListener('click', e => {
  const button = e.target.closest('button');
  if (!button) return;
  if (button.dataset.go) select(+button.dataset.go);
  else if ('close' in button.dataset) close();
  else toggleChain();
});
addEventListener('keydown', e => {
  if (e.key !== 'Escape') return;
  if (chain >= 0) toggleChain();
  else close();
});

function filterChanged() {
  if (chain >= 0) {
    showMap();
    panel(pinned);
  } else {
    rest();
  }
}
search.addEventListener('input', filterChanged);
labelSelect.addEventListener('change', filterChanged);
byId('links').addEventListener('click', () => {
  allLinks = !allLinks;
  byId('links').setAttribute('aria-pressed', allLinks);
  if (chain < 0) draw();
});
byId('fit').addEventListener('click', () => {
  if (chain >= 0) toggleChain();
  else fit();
});

let resizing;
addEventListener('resize', () => {
  clearTimeout(resizing);
  resizing = setTimeout(() => {
    if (chain >= 0) {
      fitChain();
    } else {
      layout();
      draw();
      fit();
    }
  }, 150);
});

labelSelect.innerHTML = '<option value="">All labels</option>' +
  [...new Set(selected.flatMap(n => n.labels))].sort()
    .map(l => `<option>${esc(l)}</option>`).join('');
byId('empty').hidden = count > 0;
if (count) showMap();
summary();
}
