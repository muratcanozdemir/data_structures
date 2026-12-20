# The map

The book as one graph, in three kinds of things. On the left are the
**problems** of running a system, the entries of [Patterns](patterns.md). In the
middle are the **chapters** that answer them. On the right are the
**packages** each chapter is built from, with the small structures furthest
left and the programs you run furthest right. A package always stands to the
right of everything it uses.

Click anything. A problem lights up the chapters that show it and everything
those are made of. A chapter lights up the problems it answers and its
packages. A package lights up what it builds on (blue), what builds on it
(orange), and the chapters and problems that depend on it. Then follow the
buttons in the panel to drill down. Purple packages are built on by five or
more others: look there before writing a helper.

<div id="map-controls">
  <input id="map-search" type="search" placeholder="Find anything" aria-label="Find anything">
  <label><input id="map-pattern" type="checkbox" checked> problems</label>
  <label><input id="map-chapter" type="checkbox" checked> chapters</label>
  <label><input id="map-package" type="checkbox" checked> packages</label>
  <label><input id="map-cmd" type="checkbox" checked> programs (<code>cmd/</code>)</label>
  <label><input id="map-telemetry" type="checkbox"> lines to <code>telemetry</code></label>
</div>
<div id="map-info" aria-live="polite">Pick a problem, a chapter or a package.</div>
<div id="map-legend">
  <span class="k pattern"></span> a problem
  <span class="k chapter"></span> a chapter
  <span class="k lib"></span> a package
  <span class="k shared"></span> built on by five or more
  <span class="k cmd"></span> a program
</div>
<div id="map-wrap"><svg id="map" role="img" aria-label="Problems, chapters and packages of the book, and how they depend on one another"></svg></div>

<noscript>The picture needs JavaScript. The same facts are in the <a href="packages.html">package map</a>, as a table.</noscript>

The page is generated (`make map`): packages from their imports and comments,
problems from [Patterns](patterns.md), chapters from the book's contents. Which
packages each chapter is about is the one thing written by hand, in
`capstone/cmd/pkgmap`. The same facts about packages, as a table, are in the
[package map](packages.md).

<link rel="stylesheet" href="map.css">
<script src="map-data.js"></script>
<script src="map.js"></script>
