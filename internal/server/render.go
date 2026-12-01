package server

import (
	"fmt"
	"html"
	"os"
	"path/filepath"
	"sort"
	"strings"

	pbconfig "github.com/arpitbhayani/pagebox/internal/config"
	"github.com/arpitbhayani/pagebox/internal/index"
	"github.com/arpitbhayani/pagebox/internal/storage"
)

// GenerateIndexHTML generates the static HTML for index.html.
func GenerateIndexHTML(cfg pbconfig.Config, idx *index.Store) string {
	entries := idx.List()

	// Filter out index.html, robots.txt, and any ignored/system files so they are not shown on UI
	filtered := make([]index.Entry, 0, len(entries))
	for _, e := range entries {
		if index.IsIgnoredDoc(e.ID, e.Key) {
			continue
		}
		filtered = append(filtered, e)
	}
	entries = filtered

	for i := range entries {
		if entries[i].State == index.StateCached && entries[i].Key != "" {
			p := filepath.Join(cfg.DocsDir, filepath.FromSlash(entries[i].Key))
			if fi, err := os.Stat(p); err != nil || fi.IsDir() {
				entries[i].State = index.StatePlaceholder
			}
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		tI := entries[i].Timestamp(cfg.DocsDir)
		tJ := entries[j].Timestamp(cfg.DocsDir)
		if !tI.Equal(tJ) {
			return tI.After(tJ)
		}
		return entries[i].ID < entries[j].ID
	})

	var cachedCount, staleCount, dirtyCount, divergedCount, placeholderCount, newCount int
	for _, e := range entries {
		switch e.State {
		case index.StateCached:
			cachedCount++
		case index.StateStale:
			staleCount++
		case index.StateDirty:
			dirtyCount++
		case index.StateDiverged:
			divergedCount++
		case index.StatePlaceholder:
			placeholderCount++
		case index.StateNew:
			newCount++
		}
	}

	tree := buildFileTree(entries, cfg.DocsDir)
	var rows strings.Builder
	renderTreeRows(tree, &rows)

	portInfo := ""
	if cfg.Port > 0 {
		portInfo = fmt.Sprintf(`<span class="pb-pill pb-mono-pill">:port %d</span>`, cfg.Port)
	}

	docsDirInfo := ""
	if cfg.DocsDir != "" {
		docsDirInfo = fmt.Sprintf(`<span class="pb-pill pb-mono-pill">%s</span>`, html.EscapeString(cfg.DocsDir))
	}

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>/pagebox</title>
<link rel="icon" type="image/png" href="https://github.com/user-attachments/assets/3ed0b526-191c-40be-ba63-7ce6a32188f4">
<link rel="apple-touch-icon" href="https://github.com/user-attachments/assets/3ed0b526-191c-40be-ba63-7ce6a32188f4">
<link rel="preconnect" href="https://fonts.googleapis.com">
<link rel="preconnect" href="https://fonts.gstatic.com" crossorigin>
<link href="https://fonts.googleapis.com/css2?family=Assistant:wght@300;400;500;600;700&family=IBM+Plex+Mono:wght@400;500;600&family=Lora:ital,wght@1,400;1,500&display=swap" rel="stylesheet">
<style>
%s
</style>
</head>
<body>
<div class="pb-layout">
	<!-- Navbar -->
	<header class="pb-navbar">
		<div class="pb-nav-inner">
			<div class="pb-brand-group">
				<a href="/" class="pb-brand">
					<img src="https://github.com/user-attachments/assets/3ed0b526-191c-40be-ba63-7ce6a32188f4" alt="pagebox" class="pb-brand-icon">
					<span class="pb-brand-symbol">/</span>pagebox
				</a>
			</div>
			<div class="pb-nav-tools">
				<span class="pb-doc-counter">%d documents</span>
			</div>
		</div>
	</header>

	<!-- Main Content -->
	<main class="pb-main">
		<!-- Stats / Telemetry -->
		<section class="pb-hero">
			<div class="pb-telemetry-row">
				<span class="pb-pill pb-pill-cached"><span class="pb-pill-dot"></span>%d cached</span>
				%s
				%s
				%s
				%s
				%s
				%s
				%s
			</div>
		</section>

		<!-- Search & Filter Controls -->
		<section class="pb-controls-panel">
			<div class="pb-search-box">
				<span class="pb-search-icon">›</span>
				<input type="text" id="search-input" class="pb-search-input" placeholder="Search documents... (press /)" autocomplete="off" spellcheck="false">
				<kbd class="pb-kbd">/</kbd>
			</div>
			<div class="pb-filter-tabs">
				<button type="button" class="pb-filter-btn active" data-filter="all">All <span class="pb-filter-count">(%d)</span></button>
				<button type="button" class="pb-filter-btn" data-filter="cached">Cached <span class="pb-filter-count">(%d)</span></button>
				%s
				%s
				%s
			</div>
		</section>

		<!-- Data Table -->
		<div class="pb-table-container">
			<table class="pb-table">
				<thead>
					<tr>
						<th class="pb-th-doc">Document</th>
						<th class="pb-th-state">State</th>
						<th class="pb-th-size">Size</th>
						<th class="pb-th-time">Last Synced</th>
						<th class="pb-th-action"></th>
					</tr>
				</thead>
				<tbody id="doc-tbody">
					%s
				</tbody>
			</table>
			<div id="empty-state" class="pb-empty-box" style="display: %s;">
				<div class="pb-empty-glyph">∅</div>
				<div class="pb-empty-title">No documents found</div>
				<div class="pb-empty-hint">Try adjusting your search query or clear the active filter.</div>
			</div>
		</div>
	</main>

	<!-- Restrained Editorial Footer -->
	<footer class="pb-footer">
		<div class="pb-footer-inner">
			<span>/pagebox · local-first document sync</span>
			<span>explicit pull · push on change</span>
		</div>
	</footer>
</div>

<script>
(function() {
	// Filter, search and collapsible folder tree
	var searchInput = document.getElementById('search-input');
	var filterBtns = document.querySelectorAll('.pb-filter-btn');
	var tbody = document.getElementById('doc-tbody');
	var folderRows = tbody.querySelectorAll('.pb-tr-folder');
	var fileRows = tbody.querySelectorAll('.pb-tr-file');
	var emptyState = document.getElementById('empty-state');

	var activeFilter = 'all';
	// Folders start collapsed; only the ones the user opened are remembered.
	var STORE_KEY = 'pagebox-expanded-folders';
	var expanded = new Set();
	try {
		JSON.parse(localStorage.getItem(STORE_KEY) || '[]').forEach(function(p) { expanded.add(p); });
	} catch (_) {}

	function isCollapsed(path) { return !expanded.has(path); }

	function saveExpanded() {
		try { localStorage.setItem(STORE_KEY, JSON.stringify(Array.from(expanded))); } catch (_) {}
	}

	// True when any ancestor folder (starting at the given parent path) is collapsed
	function hiddenByAncestor(parentPath) {
		if (!parentPath) return false;
		var parts = parentPath.split('/');
		var cur = '';
		for (var i = 0; i < parts.length; i++) {
			cur = cur ? (cur + '/' + parts[i]) : parts[i];
			if (isCollapsed(cur)) return true;
		}
		return false;
	}

	function applyFilters() {
		var term = (searchInput ? searchInput.value : '').toLowerCase().trim();
		var searching = !!term || activeFilter !== 'all';
		var visibleCount = 0;
		var matchedFolders = new Set();

		// While searching or filtering, matches are always shown, so collapsed folders are ignored.
		fileRows.forEach(function(row) {
			var text = (row.getAttribute('data-text') || '').toLowerCase();
			var state = (row.getAttribute('data-state') || '').toLowerCase();
			var parent = row.getAttribute('data-parent-folder') || '';

			var matches = (activeFilter === 'all' || state === activeFilter) &&
				(!term || text.indexOf(term) !== -1);
			var show = matches && (searching || !hiddenByAncestor(parent));

			row.style.display = show ? '' : 'none';
			if (matches) {
				visibleCount++;
				if (parent) {
					var parts = parent.split('/');
					var acc = '';
					for (var i = 0; i < parts.length; i++) {
						acc = acc ? (acc + '/' + parts[i]) : parts[i];
						matchedFolders.add(acc);
					}
				}
			}
		});

		folderRows.forEach(function(fRow) {
			var path = fRow.getAttribute('data-folder-path');
			var parent = fRow.getAttribute('data-parent-folder') || '';
			var show = searching ? matchedFolders.has(path) : !hiddenByAncestor(parent);
			fRow.style.display = show ? '' : 'none';

			var open = searching ? true : !isCollapsed(path);
			fRow.setAttribute('data-expanded', open ? 'true' : 'false');
			fRow.setAttribute('aria-expanded', open ? 'true' : 'false');
			var caret = fRow.querySelector('.pb-folder-caret');
			if (caret) caret.textContent = open ? '▾' : '▸';
		});

		emptyState.style.display = (visibleCount === 0 && searching) ? 'block' : 'none';
	}

	function toggleFolder(fRow) {
		var path = fRow.getAttribute('data-folder-path');
		if (isCollapsed(path)) {
			expanded.add(path);
		} else {
			expanded.delete(path);
		}
		saveExpanded();
		applyFilters();
	}

	folderRows.forEach(function(fRow) {
		fRow.addEventListener('click', function(e) {
			if (e.target.closest('.pb-copy-path-btn')) return;
			toggleFolder(fRow);
		});
		fRow.addEventListener('keydown', function(e) {
			if (e.target.closest('.pb-copy-path-btn')) return;
			var path = fRow.getAttribute('data-folder-path');
			if (e.key === 'Enter' || e.key === ' ') {
				e.preventDefault();
				toggleFolder(fRow);
			} else if (e.key === 'ArrowRight' && isCollapsed(path)) {
				e.preventDefault();
				toggleFolder(fRow);
			} else if (e.key === 'ArrowLeft' && !isCollapsed(path)) {
				e.preventDefault();
				toggleFolder(fRow);
			}
		});
	});

	if (searchInput) {
		searchInput.addEventListener('input', applyFilters);
	}

	filterBtns.forEach(function(btn) {
		btn.addEventListener('click', function() {
			filterBtns.forEach(function(b) { b.classList.remove('active'); });
			btn.classList.add('active');
			activeFilter = btn.getAttribute('data-filter');
			applyFilters();
		});
	});

	// Keyboard shortcuts
	window.addEventListener('keydown', function(e) {
		if (e.key === '/' && document.activeElement !== searchInput) {
			e.preventDefault();
			if (searchInput) {
				searchInput.focus();
				searchInput.select();
			}
		} else if (e.key === 'Escape' && document.activeElement === searchInput) {
			searchInput.value = '';
			searchInput.blur();
			applyFilters();
		} else if (e.key === 'Enter' && document.activeElement === searchInput) {
			for (var i = 0; i < fileRows.length; i++) {
				if (fileRows[i].style.display !== 'none') {
					var link = fileRows[i].querySelector('.pb-doc-link');
					if (link) {
						window.location.href = link.href;
						break;
					}
				}
			}
		}
	});

	// Copy a document or folder path, as accepted by 'pagebox rm' and 'pagebox mv'
	function copyText(text) {
		if (navigator.clipboard && window.isSecureContext) {
			return navigator.clipboard.writeText(text);
		}
		return new Promise(function(resolve, reject) {
			var ta = document.createElement('textarea');
			ta.value = text;
			ta.style.position = 'fixed';
			ta.style.opacity = '0';
			document.body.appendChild(ta);
			ta.select();
			var ok = false;
			try { ok = document.execCommand('copy'); } catch (_) {}
			document.body.removeChild(ta);
			ok ? resolve() : reject(new Error('copy failed'));
		});
	}

	tbody.addEventListener('click', function(e) {
		var btn = e.target.closest('.pb-copy-path-btn');
		if (!btn) return;
		e.preventDefault();
		e.stopPropagation();
		var label = btn.querySelector('.pb-copy-path-label');
		var original = label ? label.textContent : '';
		copyText(btn.getAttribute('data-path')).then(function() {
			btn.classList.add('copied');
			if (label) label.textContent = 'Copied!';
		}).catch(function() {
			if (label) label.textContent = 'Failed';
		}).then(function() {
			setTimeout(function() {
				btn.classList.remove('copied');
				if (label) label.textContent = original;
			}, 1500);
		});
	});

	// Lazy load placeholder documents when clicked from index
	tbody.addEventListener('click', function(e) {
		var link = e.target.closest('.pb-doc-link, .pb-action-btn');
		if (!link) return;

		var row = link.closest('.pb-tr-file');
		if (!row) return;

		var state = (row.getAttribute('data-state') || '').toLowerCase();
		var id = row.getAttribute('data-id');

		if (state === 'placeholder') {
			e.preventDefault();
			var actionBtn = row.querySelector('.pb-action-btn');
			var docLink = row.querySelector('.pb-doc-link');
			if (actionBtn) {
				actionBtn.textContent = 'Loading...';
				actionBtn.style.opacity = '0.7';
				actionBtn.style.pointerEvents = 'none';
			}
			if (docLink) {
				docLink.style.opacity = '0.7';
			}

			fetch('/_pagebox/api/fetch?id=' + encodeURIComponent(id), {
				method: 'POST'
			})
			.then(function(res) {
				if (!res.ok) throw new Error('Fetch failed');
				return res.json();
			})
			.then(function() {
				window.location.href = '/' + encodeURIComponent(id);
			})
			.catch(function() {
				window.location.href = '/' + encodeURIComponent(id);
			});
		}
	});

	applyFilters();
})();
</script>
</body>
</html>`,
		sharedCSS(),
		len(entries),
		cachedCount,
		renderOptionalPill(staleCount, "stale", "stale"),
		renderOptionalPill(dirtyCount, "dirty", "local edits"),
		renderOptionalPill(divergedCount, "diverged", "diverged"),
		renderOptionalPill(placeholderCount, "placeholder", "remote"),
		renderOptionalPill(newCount, "new", "new"),
		portInfo,
		docsDirInfo,
		len(entries),
		cachedCount,
		renderOptionalFilterTab(staleCount, "stale", "Stale"),
		renderOptionalFilterTab(dirtyCount, "dirty", "Local"),
		renderOptionalFilterTab(placeholderCount, "placeholder", "Remote"),
		rows.String(),
		emptyDisplay(len(entries)),
	)
}

// RobotsTxtContent is the robots.txt content disallowing all web crawlers, AI agents, and scrapers.
const RobotsTxtContent = "User-agent: *\nDisallow: /\n"

// WriteRobotsFile writes robots.txt to cfg.DocsDir if it does not exist or needs update.
func WriteRobotsFile(cfg pbconfig.Config) error {
	if cfg.DocsDir == "" {
		return fmt.Errorf("docs directory not configured")
	}

	if err := os.MkdirAll(cfg.DocsDir, 0755); err != nil {
		return err
	}

	robotsPath := filepath.Join(cfg.DocsDir, "robots.txt")
	tmpPath := filepath.Join(cfg.DocsDir, fmt.Sprintf(".robots.txt.tmp-%d", os.Getpid()))

	if err := os.WriteFile(tmpPath, []byte(RobotsTxtContent), 0644); err != nil {
		return err
	}

	return os.Rename(tmpPath, robotsPath)
}

// WriteIndexFile writes the rendered index.html atomically to cfg.DocsDir.
func WriteIndexFile(cfg pbconfig.Config, idx *index.Store) error {
	if cfg.DocsDir == "" {
		return fmt.Errorf("docs directory not configured")
	}

	if err := os.MkdirAll(cfg.DocsDir, 0755); err != nil {
		return err
	}

	htmlContent := GenerateIndexHTML(cfg, idx)
	indexPath := filepath.Join(cfg.DocsDir, "index.html")
	tmpPath := filepath.Join(cfg.DocsDir, fmt.Sprintf(".index.html.tmp-%d", os.Getpid()))

	if err := os.WriteFile(tmpPath, []byte(htmlContent), 0644); err != nil {
		return err
	}

	return os.Rename(tmpPath, indexPath)
}

func init() {
	storage.RenderMarkdown = RenderMarkdownStandalone
}
