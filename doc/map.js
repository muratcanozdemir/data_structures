// Draws the book as one graph (map-data.js): problems (patterns), the chapters
// that answer them, and the packages those chapters are built from. Click
// anything to see what it connects to; click what is listed to follow it.
(function () {
  var svg = document.getElementById('map');
  if (!svg || typeof capstonePackages === 'undefined') return;
  var NS = 'http://www.w3.org/2000/svg', ROW = 20, TOP = 34, LEFT = 20;
  var WIDTH = { pattern: 340, chapter: 270, package: 150 };

  // ---- nodes and links -----------------------------------------------------
  var nodes = {}, order = [];
  function add(n) { nodes[n.id] = n; order.push(n.id); n.out = []; n.in = []; return n; }
  function link(a, b) { nodes[a].out.push(b); nodes[b].in.push(a); }

  capstonePackages.forEach(function (p) {
    if (p.name === 'cmd') return;
    add({ id: 'k:' + p.name, kind: 'package', label: p.name, doc: p.doc });
  });
  capstonePackages.forEach(function (p) {
    p.uses.forEach(function (u) { if (nodes['k:' + u]) link('k:' + p.name, 'k:' + u); });
  });
  capstoneChapters.forEach(function (c) {
    if (!c.roots.length) return;
    var n = add({ id: 'c:' + c.file, kind: 'chapter', label: c.title, doc: c.section, file: c.file });
    c.roots.forEach(function (r) { link(n.id, 'k:' + r); });
  });
  capstonePatterns.forEach(function (p) {
    var n = add({ id: 'p:' + p.anchor, kind: 'pattern', label: p.title, doc: p.group, anchor: p.anchor });
    p.chapters.forEach(function (c) { if (nodes['c:' + c]) link(n.id, 'c:' + c); });
    p.packages.forEach(function (k) { if (nodes['k:' + k]) link(n.id, 'k:' + k); });
  });
  var ids = order.slice();

  function isCmd(n) { return n.kind === 'package' && n.label.indexOf('cmd/') === 0; }
  function isShared(n) { return n.kind === 'package' && n.in.length >= 5; }
  function cls(n) { return isCmd(n) ? 'cmd' : isShared(n) ? 'shared' : n.kind; }

  // A package's depth is the longest chain of packages beneath it.
  var depth = {};
  function depthOf(id) {
    if (depth[id] === undefined) {
      depth[id] = 0;
      depth[id] = nodes[id].out.reduce(function (d, o) {
        return nodes[o].kind === 'package' ? Math.max(d, depthOf(o) + 1) : d;
      }, 0);
    }
    return depth[id];
  }
  ids.forEach(function (id) { if (nodes[id].kind === 'package') depthOf(id); });

  // ---- reachability --------------------------------------------------------
  // walk follows links from the start, only through nodes of the given kinds.
  function walk(start, dir, kinds) {
    var seen = {}, stack = start.slice();
    start.forEach(function (s) { seen[s] = true; });
    while (stack.length) {
      nodes[stack.pop()][dir].forEach(function (m) {
        if (!seen[m] && kinds.indexOf(nodes[m].kind) >= 0) { seen[m] = true; stack.push(m); }
      });
    }
    return seen;
  }
  var PK = ['package'];

  // focus says what to light up for a node: a set of nodes, and the edges
  // between them with a colour each.
  function focus(id) {
    var n = nodes[id], set = {}, edges = [];
    function mark(s) { Object.keys(s).forEach(function (k) { set[k] = true; }); }
    function packageEdges(s, cls) {
      Object.keys(s).forEach(function (a) {
        if (nodes[a].kind !== 'package') return;
        nodes[a].out.forEach(function (b) { if (s[b]) edges.push([a, b, cls]); });
      });
    }
    if (n.kind === 'package') {
      var uses = walk([id], 'out', PK), users = walk([id], 'in', PK);
      mark(uses); mark(users);
      packageEdges(uses, 'up'); packageEdges(users, 'down');
      // the chapters built on it, and the problems they answer
      Object.keys(users).forEach(function (u) {
        nodes[u].in.forEach(function (c) {
          if (nodes[c].kind === 'package') return;
          set[c] = true; edges.push([c, u, 'link']);
          if (nodes[c].kind === 'chapter') nodes[c].in.forEach(function (p) {
            set[p] = true; edges.push([p, c, 'link']);
          });
        });
      });
    } else {
      var chapters = n.kind === 'chapter' ? [id] : n.out.filter(function (o) { return nodes[o].kind === 'chapter'; });
      var patterns = n.kind === 'chapter' ? n.in : [id];
      var roots = [];
      chapters.forEach(function (c) {
        set[c] = true;
        nodes[c].out.forEach(function (r) { roots.push(r); edges.push([c, r, 'link']); });
      });
      if (n.kind === 'pattern') n.out.forEach(function (o) {
        if (nodes[o].kind === 'package') roots.push(o);
      });
      patterns.forEach(function (p) {
        set[p] = true;
        nodes[p].out.forEach(function (o) { if (set[o] || nodes[o].kind === 'package') edges.push([p, o, 'link']); });
      });
      var uses = walk(roots, 'out', PK);
      mark(uses); packageEdges(uses, 'up');
      patterns.forEach(function (p) { nodes[p].out.forEach(function (o) { if (nodes[o].kind === 'chapter' && !set[o]) delete set[o]; }); });
    }
    set[id] = true;
    // keep only edges between lit nodes
    edges = edges.filter(function (e) { return set[e[0]] && set[e[1]]; });
    return { set: set, edges: edges };
  }

  // ---- drawing -------------------------------------------------------------
  function el(name, attrs, parent) {
    var e = document.createElementNS(NS, name);
    for (var k in attrs) e.setAttribute(k, attrs[k]);
    if (parent) parent.appendChild(e);
    return e;
  }
  var controls = {};
  ['pattern', 'chapter', 'package', 'cmd', 'telemetry'].forEach(function (k) { controls[k] = document.getElementById('map-' + k); });
  var search = document.getElementById('map-search');
  var info = document.getElementById('map-info');
  var selected = null, pos = {}, nodeEl = {}, edgeLayer, nodeLayer;

  function shown(n) {
    if (isCmd(n)) return controls.cmd.checked && controls.package.checked;
    return controls[n.kind].checked;
  }

  function layout() {
    var cols = [], heads = [];
    function put(i, id, head) { (cols[i] = cols[i] || []).push(id); heads[i] = head; }
    var last = 0;
    ids.forEach(function (id) { if (nodes[id].kind === 'package' && !isCmd(nodes[id])) last = Math.max(last, depth[id]); });
    ids.filter(function (id) { return shown(nodes[id]); }).forEach(function (id) {
      var n = nodes[id];
      if (n.kind === 'pattern') put(0, id, 'a problem');
      else if (n.kind === 'chapter') put(1, id, 'a chapter');
      else if (isCmd(n)) put(2 + last + 1, id, 'programs');
      else put(2 + depth[id], id, depth[id] === 0 ? 'stands alone' : 'builds on ' + depth[id] + ' level' + (depth[id] > 1 ? 's' : ''));
    });
    pos = {};
    var x = LEFT, rows = 0, xs = [];
    cols.forEach(function (list, i) {
      if (!list) return;
      xs[i] = x;
      rows = Math.max(rows, list.length);
      list.forEach(function (id, j) { pos[id] = { x: x, y: TOP + j * ROW }; });
      x += i === 0 ? WIDTH.pattern : i === 1 ? WIDTH.chapter : WIDTH.package;
    });
    var w = x + LEFT, h = TOP + rows * ROW + 10;
    svg.setAttribute('viewBox', '0 0 ' + w + ' ' + h);
    svg.style.height = h + 'px';
    svg.style.minWidth = w + 'px';
    svg.innerHTML = '';
    cols.forEach(function (list, i) {
      if (!list) return;
      el('text', { x: xs[i] - 6, y: 16, class: 'head' }, svg).textContent = heads[i];
    });
    edgeLayer = el('g', {}, svg);
    nodeLayer = el('g', {}, svg);
    nodeEl = {};
    Object.keys(pos).forEach(function (id) {
      var n = nodes[id], g = el('g', { class: 'node ' + cls(n) }, nodeLayer);
      var r = n.kind === 'package' ? 3.5 + Math.min(n.in.length, 30) / 6 : 4.5;
      if (n.kind === 'package') el('circle', { cx: pos[id].x, cy: pos[id].y, r: r }, g);
      else el('rect', { x: pos[id].x - r, y: pos[id].y - r, width: 2 * r, height: 2 * r, rx: n.kind === 'chapter' ? 1 : 4.5 }, g);
      el('text', { x: pos[id].x + r + 4, y: pos[id].y + 4 }, g).textContent = n.label;
      el('title', {}, g).textContent = n.doc;
      g.addEventListener('click', function (e) { e.stopPropagation(); select(id === selected ? null : id); });
      nodeEl[id] = g;
    });
    render();
  }

  function edge(a, b, c) {
    if (!pos[a] || !pos[b]) return;
    var x1 = pos[a].x, y1 = pos[a].y, x2 = pos[b].x, y2 = pos[b].y, mx = (x1 + x2) / 2;
    el('path', { d: 'M' + x1 + ',' + y1 + ' C' + mx + ',' + y1 + ' ' + mx + ',' + y2 + ' ' + x2 + ',' + y2, class: 'edge ' + c }, edgeLayer);
  }

  function render() {
    edgeLayer.innerHTML = '';
    var query = search.value.trim().toLowerCase();
    var f = selected ? focus(selected) : null;
    Object.keys(pos).forEach(function (id) {
      var g = nodeEl[id], on = !f || f.set[id];
      g.classList.toggle('dim', !on);
      g.classList.toggle('sel', id === selected);
      g.classList.toggle('hit', !!query && nodes[id].label.toLowerCase().indexOf(query) >= 0);
    });
    if (f) { f.edges.forEach(function (e) { edge(e[0], e[1], e[2]); }); return; }
    ids.forEach(function (a) {
      nodes[a].out.forEach(function (b) {
        if (!controls.telemetry.checked && b === 'k:telemetry') return;
        edge(a, b, 'faint');
      });
    });
  }

  // ---- the panel -----------------------------------------------------------
  var KIND = { pattern: 'Problem', chapter: 'Chapter', package: 'Package' };
  function chips(title, list) {
    if (!list.length) return;
    var p = document.createElement('div');
    p.className = 'chips';
    p.appendChild(document.createTextNode(title + ' '));
    list.forEach(function (id) {
      var b = document.createElement('button');
      b.type = 'button';
      b.className = 'chip ' + cls(nodes[id]);
      b.textContent = nodes[id].label;
      b.addEventListener('click', function () { select(id); });
      p.appendChild(b);
    });
    info.appendChild(p);
  }
  function byLabel(list) { return list.slice().sort(function (a, b) { return nodes[a].label < nodes[b].label ? -1 : 1; }); }

  function select(id) {
    selected = id;
    if (id && !pos[id]) {   // follow a link to something hidden: show its kind
      var k = isCmd(nodes[id]) ? 'cmd' : nodes[id].kind;
      controls[k].checked = true;
      if (k === 'cmd') controls.package.checked = true;
      layout();
    }
    info.innerHTML = '';
    if (!id) { info.textContent = 'Pick a problem, a chapter or a package.'; return render(); }
    var n = nodes[id], b = document.createElement('strong');
    b.textContent = KIND[n.kind] + ' ' + n.label;
    info.appendChild(b);
    var text = n.kind === 'package' ? ' — ' + n.doc : n.kind === 'chapter' ? ' — in ' + n.doc + '. ' : ' — ' + n.doc + '. ';
    info.appendChild(document.createTextNode(text));
    if (n.kind === 'chapter') {
      var a = document.createElement('a');
      a.href = n.file.replace(/\.md$/, '.html'); a.textContent = 'Read the chapter';
      info.appendChild(a);
    }
    if (n.kind === 'pattern') {
      var a2 = document.createElement('a');
      a2.href = 'patterns.html#' + n.anchor; a2.textContent = 'What it guarantees and where it stops';
      info.appendChild(a2);
    }
    var kind = function (list, k) { return list.filter(function (x) { return nodes[x].kind === k; }); };
    if (n.kind === 'pattern') {
      chips('Shown in:', byLabel(kind(n.out, 'chapter')));
      chips('Built from:', byLabel(kind(n.out, 'package')));
    } else if (n.kind === 'chapter') {
      chips('Answers:', byLabel(n.in));
      chips('Built from:', byLabel(n.out));
    } else {
      chips('Builds on:', byLabel(kind(n.out, 'package')));
      chips('Built on by:', byLabel(kind(n.in, 'package')));
      chips('Chapters:', byLabel(kind(n.in, 'chapter')));
      chips('Problems:', byLabel(kind(n.in, 'pattern')));
    }
    render();
  }

  ['pattern', 'chapter', 'package', 'cmd'].forEach(function (k) { controls[k].addEventListener('change', layout); });
  controls.telemetry.addEventListener('change', render);
  search.addEventListener('input', function () {
    var q = search.value.trim().toLowerCase();
    if (q) {
      var m = Object.keys(pos).filter(function (id) { return nodes[id].label.toLowerCase().indexOf(q) >= 0; });
      if (m.length === 1) return select(m[0]);
    }
    render();
  });
  svg.addEventListener('click', function () { select(null); });
  layout();
  select(null);
  // map.html#sqldb, #c:raft.md or #p:keep-copies-that-agree opens with that picked.
  var want = decodeURIComponent(location.hash.slice(1));
  [want, 'k:' + want].forEach(function (id) { if (nodes[id]) select(id); });
})();
