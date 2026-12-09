package components

import "encoding/json"

// BrowserJS returns the JavaScript that manages Electron webview elements.
// It initializes webview tags, handles navigation events, and provides
// back/forward/reload/navigate functions via the webview DOM API.
// It also injects browser-mode scrolling, page tools, address, reload, and viewport shortcuts.
func BrowserJS() string {
	input, _ := json.Marshal(voiceInputScript)
	return "window.__libroVoiceInputScript=" + string(input) + ";" + browserScript
}

const browserScript = `
(function(){
window.__libroWebviews = window.__libroWebviews || {};
var ready = {};       // appID -> true when dom-ready has fired
var queued = {};      // appID -> [fn, fn, ...] calls waiting for dom-ready
var initialized = {};
// --- Browser shortcuts script injected into webview guest pages ---
// messageKey and the page tool nonce live only in this closure: the page
// cannot read them, so it cannot fake focus changes or page tool results.
var browserShortcutsSource = function(messageKey){
	if(window.__libroBrowserShortcuts) return false;
	window.__libroBrowserShortcuts = true;
	var pageToolMode = '';
	var pageToolHighlight = null;
	var pageToolOverlay = null;
	var pageToolStart = null;
	var pageToolHovered = null;
	var pageToolPrompt = null;
	var pageToolPending = false;
	var pageToolSession = 0;
	var pageToolFrameSheet = null;
	var pageToolFrameRoots = [];
	var pageToolKeys = {};
	var pageToolHeld = false;
	// Set by Libro when the user starts a page tool; it ends with the tool.
	var pageToolNonce = '';

	function pageToolMessage(kind, payload) {
		try { console.log('__libro:page-tool:' + kind + ':' + JSON.stringify(Object.assign({}, payload, {nonce: pageToolNonce}))); } catch (err) {}
	}
	// The user closed the tool: Libro accepts no more results from this session.
	function pageToolEnd() {
		if (!pageToolNonce) return;
		pageToolMessage('end', {});
		pageToolNonce = '';
	}
	function removePageToolHighlight() {
		if (pageToolHighlight && pageToolHighlight.parentNode) pageToolHighlight.parentNode.removeChild(pageToolHighlight);
		pageToolHighlight = null;
	}
	function pageToolRect(rect, className) {
		if (!rect) return;
		if (!pageToolHighlight) {
			pageToolHighlight = document.createElement('div');
			pageToolHighlight.setAttribute('aria-hidden', 'true');
			pageToolHighlight.setAttribute('popover', 'manual');
			pageToolModalRoot().appendChild(pageToolHighlight);
			pageToolHighlight.showPopover();
		}
		// Clip to the viewport, the part the screenshot can contain. Important
		// inline styles keep page CSS from changing the outline geometry.
		var left = Math.max(0, rect.left), top = Math.max(0, rect.top);
		var width = Math.max(0, Math.min(window.innerWidth, rect.right) - left), height = Math.max(0, Math.min(window.innerHeight, rect.bottom) - top);
		pageToolHighlight.className = className || '';
		pageToolHighlight.style.cssText = ['all:initial', 'display:block', 'position:fixed', 'inset:auto', 'left:' + left + 'px', 'top:' + top + 'px',
			'width:' + width + 'px', 'height:' + height + 'px', 'margin:0', 'padding:0', 'overflow:visible', 'box-sizing:border-box',
			'pointer-events:none', 'z-index:2147483647', 'border:2px solid #2563eb', 'background:rgba(37,99,235,.10)',
			'box-shadow:0 0 0 1px rgba(255,255,255,.8), 0 2px 12px rgba(37,99,235,.18)'].join('!important;') + '!important';
	}
	// Only the most recently opened modal dialog is not inert, and hit
	// testing skips inert content. Dialogs in shadow roots count too.
	function pageToolModalRoot() {
		var modals = [];
		pageToolRoots(document, []).forEach(function(root) { modals.push.apply(modals, root.querySelectorAll('dialog:modal')); });
		for (var i = modals.length - 1; i >= 0; i--) {
			var box = modals[i].getBoundingClientRect();
			var hit = modals[i].getRootNode().elementFromPoint(box.left + box.width / 2, box.top + box.height / 2);
			if (hit && modals[i].contains(hit)) return modals[i];
		}
		return modals[modals.length - 1] || document.documentElement;
	}
	function pageToolSelector(el) {
		if (!el || !el.tagName) return '';
		var parts = [];
		while (el && el.nodeType === 1 && parts.length < 6) {
			var part = el.tagName.toLowerCase();
			if (el.id) part += '#' + String(el.id).replace(/[^a-zA-Z0-9_-]/g, '\\$&');
			else if (el.classList && el.classList.length) part += '.' + Array.prototype.slice.call(el.classList).filter(function(name) { return /^[a-zA-Z0-9_-]+$/.test(name); }).slice(0, 2).join('.');
			parts.unshift(part);
			el = el.parentElement;
		}
		return parts.join(' > ');
	}
	function pageToolElementData(el) {
		if (!el || el.nodeType !== 1) return null;
		var rect = el.getBoundingClientRect ? el.getBoundingClientRect() : null;
		return {
			selector: pageToolSelector(el),
			viewportRect: rect ? pageToolAreaData(rect) : null
		};
	}
	// Exact CSS pixels plus the device pixel ratio, so Libro can crop the
	// device-pixel screenshot to the drawn rectangle at any zoom or display scale.
	function pageToolAreaData(rect) {
		return {x: rect.left, y: rect.top, width: rect.width, height: rect.height, pixelRatio: window.devicePixelRatio};
	}
	// A session argument closes only that capture, so a late result cannot
	// close a newer prompt.
	function pageToolPromptClose(session) {
		if (session && session !== pageToolSession) return;
		pageToolSession++;
		if (pageToolPrompt && pageToolPrompt.parentNode) pageToolPrompt.parentNode.removeChild(pageToolPrompt);
		pageToolPrompt = null;
		pageToolPending = false;
		pageToolSync();
	}
	// Libro captures the screenshot and then opens the prompt; the page stays
	// frozen in between.
	// An element is measured again right before capture, in case the page
	// scrolled or moved it while the outline was being removed.
	function pageToolCapture(payload, el) {
		pageToolPending = true;
		payload.session = ++pageToolSession;
		pageToolSync();
		requestAnimationFrame(function() { requestAnimationFrame(function() {
			if (el && el.isConnected && payload.element) payload.element.viewportRect = pageToolAreaData(el.getBoundingClientRect());
			pageToolMessage('capture-area', payload);
		}); });
	}
	function pageToolFrozen() {
		// A page update can remove the prompt; do not stay frozen without it.
		if (pageToolPrompt && !pageToolPrompt.isConnected) { pageToolPromptClose(); pageToolEnd(); }
		return !!(pageToolMode || pageToolPending || pageToolPrompt || pageToolHeld);
	}
	// The page stays frozen behind a drawing, as it does behind a prompt.
	window.__libroPageToolHold = function(held) { pageToolHeld = !!held; pageToolSync(); };
	window.__libroPageToolFrozen = pageToolFrozen;
	function pageToolRoots(root, roots) {
		roots.push(root);
		root.querySelectorAll('*').forEach(function(el) { if (el.shadowRoot) pageToolRoots(el.shadowRoot, roots); });
		return roots;
	}
	// Frames get their own events, so make them transparent to the pointer
	// and move focus out of them while frozen, including inside shadow roots.
	function pageToolSync() {
		var frozen = pageToolFrozen();
		try {
			if (document.documentElement) {
				if (frozen) document.documentElement.setAttribute('data-libro-page-tool-frozen', '1');
				else document.documentElement.removeAttribute('data-libro-page-tool-frozen');
			}
			if (!pageToolFrameSheet) {
				pageToolFrameSheet = new CSSStyleSheet();
				pageToolFrameSheet.replaceSync('iframe,frame,embed,object{pointer-events:none!important}');
			}
			pageToolFrameRoots.forEach(function(root) {
				root.adoptedStyleSheets = Array.from(root.adoptedStyleSheets).filter(function(sheet) { return sheet !== pageToolFrameSheet; });
			});
			pageToolFrameRoots = frozen ? pageToolRoots(document, []) : [];
			pageToolFrameRoots.forEach(function(root) { root.adoptedStyleSheets = Array.from(root.adoptedStyleSheets).concat(pageToolFrameSheet); });
		} catch (err) {}
		var active = document.activeElement;
		while (active && active.shadowRoot && active.shadowRoot.activeElement) active = active.shadowRoot.activeElement;
		if (frozen && active && /^(IFRAME|FRAME|EMBED|OBJECT)$/.test(active.tagName)) active.blur();
	}
	window.__libroPageToolPromptClose = pageToolPromptClose;
	function pageToolPromptAnchor(payload) {
		var rect = payload && payload.kind === 'element' && payload.element ? payload.element.viewportRect : payload && payload.area;
		if (!rect) return {left: window.innerWidth / 2, top: window.innerHeight / 2, right: window.innerWidth / 2, bottom: window.innerHeight / 2};
		var left = Number(rect.x) || 0;
		var top = Number(rect.y) || 0;
		var width = Math.max(0, Number(rect.width) || 0);
		var height = Math.max(0, Number(rect.height) || 0);
		return {left:left, top:top, right:left + width, bottom:top + height};
	}
	function pageToolPromptOpen(payload, appURL) {
		if (payload && payload.session && (payload.session !== pageToolSession || !pageToolPending)) return;
		pageToolPromptClose();
		var panel = document.createElement('div');
		panel.setAttribute('data-libro-page-tool', '1');
		panel.setAttribute('popover', 'manual');
		panel.setAttribute('role', 'dialog');
		panel.setAttribute('aria-label', payload && payload.kind === 'area' ? 'Describe selected page area' : 'Describe selected page element');
		panel.style.position = 'fixed';
		panel.style.inset = 'auto';
		panel.style.margin = '0';
		panel.style.padding = '0';
		panel.style.border = '0';
		panel.style.background = 'transparent';
		panel.style.overflow = 'visible';
		panel.style.zIndex = '2147483647';
		panel.style.boxSizing = 'border-box';
		panel.style.width = 'min(380px, calc(100vw - 24px))';
		panel.style.maxWidth = 'calc(100vw - 24px)';
		panel.style.fontFamily = '-apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif';
		panel.style.fontSize = '13px';
		panel.style.lineHeight = '1.4';
		var root = panel.attachShadow({mode:'open'});
		var style = document.createElement('style');
		style.textContent = '.card{box-sizing:border-box;padding:12px;border:1px solid #cbd5e1;border-radius:10px;background:#fff;color:#1f2937;box-shadow:0 8px 28px rgba(15,23,42,.24)}' +
			'.header{display:flex;align-items:center;justify-content:space-between;gap:10px;margin-bottom:8px;font-weight:600}' +
			'.close{width:26px;height:26px;padding:0;border:0;border-radius:6px;background:transparent;color:#64748b;font-size:20px;line-height:1;cursor:pointer}' +
			'.close:hover{background:#f1f5f9;color:#1f2937}' +
			'.summary{margin-bottom:8px;color:#64748b;font-size:12px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}' +
			'textarea{display:block;box-sizing:border-box;width:100%;min-height:96px;max-height:240px;resize:vertical;white-space:pre-wrap;overflow-wrap:anywhere;margin:0;padding:9px 10px;border:1px solid #94a3b8;border-radius:7px;background:#fff;color:#1f2937;font:inherit;font-size:16px;line-height:1.45;outline:none}' +
			'textarea:focus{border-color:#2563eb;box-shadow:0 0 0 2px rgba(37,99,235,.18)}' +
			'.attachments{display:flex;flex-wrap:wrap;gap:8px;margin-top:8px}.attachment{position:relative}.attachment img{display:block;width:64px;height:64px;object-fit:cover;border-radius:6px}.attachment button{position:absolute;top:0;right:0;border:0;border-radius:4px;background:#fff;color:#1f2937;cursor:pointer}' +
			'.actions{display:flex;justify-content:flex-end;gap:8px;margin-top:9px}' +
			'button.action{padding:7px 11px;border:1px solid #cbd5e1;border-radius:7px;background:#fff;color:#334155;font:inherit;cursor:pointer}' +
			'button.action.primary{border-color:#2563eb;background:#2563eb;color:#fff}' +
			'button.action:hover{filter:brightness(.97)}' +
			'@media (prefers-color-scheme: dark){.card{border-color:#4b5563;background:#202124;color:#f8fafc;box-shadow:0 8px 28px rgba(0,0,0,.5)}.close{color:#cbd5e1}.close:hover{background:#374151;color:#fff}.summary{color:#cbd5e1}textarea{border-color:#64748b;background:#111827;color:#f8fafc}button.action{border-color:#64748b;background:#374151;color:#f8fafc}}';
		root.appendChild(style);
		var card = document.createElement('div'); card.className = 'card';
		var header = document.createElement('div'); header.className = 'header';
		var title = document.createElement('span'); title.textContent = payload && payload.kind === 'area' ? 'Describe this page area' : 'Describe this element';
		var close = document.createElement('button'); close.type = 'button'; close.className = 'close'; close.textContent = '×'; close.setAttribute('aria-label', 'Close prompt');
		var summary = document.createElement('div'); summary.className = 'summary';
		if (payload && payload.kind === 'area') summary.textContent = 'Selected rectangle · Screenshot attached';
		else if (payload && payload.element) summary.textContent = 'Selected ' + (payload.element.selector || 'element') + (payload.screenshot ? ' · Screenshot attached' : '');
		else summary.textContent = appURL || 'Selected page element';
		var input = document.createElement('textarea'); input.rows = 3; input.placeholder = 'What should the agent do with this?'; input.setAttribute('aria-label', 'Page tool prompt'); input.autocomplete = 'off';
		var images = [];
		var pendingImages = 0;
		var attachments = document.createElement('div'); attachments.className = 'attachments';
		var actions = document.createElement('div'); actions.className = 'actions';
		var cancel = document.createElement('button'); cancel.type = 'button'; cancel.className = 'action'; cancel.textContent = 'Cancel';
		var send = document.createElement('button'); send.type = 'button'; send.className = 'action primary'; send.textContent = 'Send to agent';
		header.append(title, close); actions.append(cancel, send); card.append(header, summary, input, attachments, actions); root.appendChild(card);
		// Popovers paint above page dialogs. Keep the prompt inside the active
		// modal as well, so the browser does not make its input inert.
		pageToolModalRoot().appendChild(panel);
		panel.showPopover();
		pageToolPrompt = panel;
		pageToolSync();
		var anchor = pageToolPromptAnchor(payload);
		function position() {
			if (!panel.parentNode) return;
			var box = panel.getBoundingClientRect();
			var margin = 12;
			var left = Math.max(margin, Math.min(anchor.left, window.innerWidth - box.width - margin));
			var below = anchor.bottom + 10;
			var above = anchor.top - box.height - 10;
			var top = below;
			if (below + box.height > window.innerHeight - margin && above >= margin) top = above;
			top = Math.max(margin, Math.min(top, window.innerHeight - box.height - margin));
			panel.style.left = Math.round(left) + 'px';
			panel.style.top = Math.round(top) + 'px';
		}
		input.addEventListener('paste', function(event) {
			var files = Array.from(event.clipboardData && event.clipboardData.items || []).filter(function(item) { return item.kind === 'file' && item.type.indexOf('image/') === 0; }).map(function(item) { return item.getAsFile(); }).filter(Boolean);
			if (!files.length) return;
			event.preventDefault(); event.stopPropagation();
			files.forEach(function(file) {
				if (images.length + pendingImages >= 8 || file.size > 10 * 1024 * 1024) { summary.textContent = 'Attach up to 8 images, each under 10 MB.'; return; }
				pendingImages++; send.disabled = true;
				var reader = new FileReader();
				reader.onload = function() {
					var attachment = {data: String(reader.result)};
					images.push(attachment);
					var preview = document.createElement('div'); preview.className = 'attachment';
					var image = document.createElement('img'); image.src = attachment.data; image.alt = 'Pasted image';
					var remove = document.createElement('button'); remove.type = 'button'; remove.textContent = '×'; remove.setAttribute('aria-label', 'Remove pasted image');
					remove.onclick = function() { images.splice(images.indexOf(attachment), 1); preview.remove(); input.focus(); };
					preview.append(image, remove); attachments.appendChild(preview); position();
				};
				reader.onerror = function() { summary.textContent = 'Could not read the pasted image. Try again.'; };
				reader.onloadend = function() { pendingImages--; send.disabled = pendingImages > 0; };
				reader.readAsDataURL(file);
			});
		});
		root.addEventListener('keydown', function(event) { if (event.key === 'Escape') { event.preventDefault(); pageToolPromptClose(); pageToolEnd(); } });
		close.onclick = function() { pageToolPromptClose(); pageToolEnd(); };
		cancel.onclick = function() { pageToolPromptClose(); pageToolEnd(); };
		send.onclick = function(event) {
			event.preventDefault();
			if (pendingImages) return;
			var request = String(input.value || '').trim();
			if (!request) { input.focus(); return; }
			pageToolMessage('selection', {kind: payload && payload.kind || 'element', url: appURL || window.location.href, request: request, element: payload && payload.element || null, area: payload && payload.area || null, screenshot: payload && payload.screenshot || '', images: images.map(function(image) { return image.data; })});
		};
		window.__libroPageToolResult = function(sent, error) {
			if (sent) { pageToolPromptClose(); pageToolNonce = ''; }
			else { summary.textContent = error || 'Agent is not ready. Your prompt is saved here; try again.'; input.focus(); }
		};
		input.addEventListener('keydown', function(event) {
			if (event.isComposing) return;
			if (event.ctrlKey && !event.altKey && !event.metaKey && event.key.toLowerCase() === 'j') {
				event.preventDefault();
				input.setRangeText('\n', input.selectionStart, input.selectionEnd, 'end');
				return;
			}
			if (event.key !== 'Enter') return;
			event.preventDefault();
			send.click();
		});
		position();
		requestAnimationFrame(position);
		input.focus();
	}
	window.__libroPageToolPromptOpen = pageToolPromptOpen;
	function pageToolStop(mode) {
		pageToolMode = '';
		pageToolStart = null;
		pageToolHovered = null;
		removePageToolHighlight();
		if (pageToolOverlay && pageToolOverlay.parentNode) pageToolOverlay.parentNode.removeChild(pageToolOverlay);
		pageToolOverlay = null;
		document.documentElement.style.cursor = '';
		pageToolMessage('mode', {mode: '', previous: mode || ''});
		pageToolSync();
	}
	function pageToolSetMode(mode, nonce) {
		if (mode !== 'annotate' && mode !== 'area') mode = '';
		pageToolNonce = mode ? String(nonce || '') : '';
		if (pageToolMode === mode) return;
		if (pageToolMode) pageToolStop(pageToolMode);
		pageToolMode = mode;
		if (mode) {
			document.documentElement.style.cursor = 'crosshair';
			pageToolMessage('mode', {mode: mode});
		}
		pageToolSync();
	}
	window.__libroSetPageToolMode = pageToolSetMode;
	window.__libroGetPageToolMode = function() { return pageToolMode; };
	function pageToolPointerOver(event) {
		if (pageToolMode !== 'annotate') return;
		var el = event.target && event.target.nodeType === 1 ? event.target : event.target && event.target.parentElement;
		if (!el || el === pageToolHighlight || (pageToolOverlay && pageToolOverlay.contains(el))) return;
		pageToolHovered = el;
		try { pageToolRect(el.getBoundingClientRect(), 'libro-page-tool-highlight'); } catch (err) {}
	}
	// Scrolling stays available, so keep the outline on the hovered element.
	function pageToolRefreshHover() {
		if (pageToolMode !== 'annotate' || !pageToolHighlight || !pageToolHovered || !pageToolHovered.isConnected) return;
		pageToolRect(pageToolHovered.getBoundingClientRect(), 'libro-page-tool-highlight');
	}
	window.addEventListener('scroll', pageToolRefreshHover, {capture: true, passive: true});
	window.addEventListener('resize', pageToolRefreshHover);
	function pageToolPointerOut(event) {
		if (pageToolMode !== 'annotate') return;
		if (event.relatedTarget && event.relatedTarget.nodeType === 1) return;
		removePageToolHighlight();
	}
	function pageToolClick(event) {
		if (pageToolMode !== 'annotate') return;
		var el = event.target && event.target.nodeType === 1 ? event.target : event.target && event.target.parentElement;
		if (!el || el === pageToolHighlight || (pageToolOverlay && pageToolOverlay.contains(el))) return;
		var data = pageToolElementData(el);
		pageToolStop('annotate');
		pageToolPromptClose();
		pageToolCapture({kind: 'element', url: window.location.href, element: data}, el);
	}
	function pageToolPointerDown(event) {
		if (pageToolMode !== 'area' || event.button !== 0) return;
		if (pageToolOverlay && pageToolOverlay.contains(event.target)) return;
		pageToolStart = {x: event.clientX, y: event.clientY};
		try { if (event.target.setPointerCapture) event.target.setPointerCapture(event.pointerId); } catch (err) {}
		if (!pageToolOverlay) {
			pageToolOverlay = document.createElement('div');
			pageToolOverlay.setAttribute('aria-hidden', 'true');
			pageToolOverlay.style.position = 'fixed';
			pageToolOverlay.style.inset = '0';
			pageToolOverlay.style.zIndex = '2147483646';
			pageToolOverlay.style.cursor = 'crosshair';
			pageToolOverlay.style.background = 'rgba(37,99,235,.035)';
			pageToolOverlay.style.pointerEvents = 'none';
			document.documentElement.appendChild(pageToolOverlay);
		}
		pageToolRect({left:event.clientX, top:event.clientY, right:event.clientX, bottom:event.clientY, width:0, height:0}, 'libro-page-tool-area');
	}
	// Pointer capture reports positions outside the page while dragging past
	// its edge; keep the rectangle inside the viewport so it matches the capture.
	function pageToolDragRect(event) {
		var x = Math.max(0, Math.min(window.innerWidth, event.clientX)), y = Math.max(0, Math.min(window.innerHeight, event.clientY));
		var left = Math.min(pageToolStart.x, x), top = Math.min(pageToolStart.y, y);
		var right = Math.max(pageToolStart.x, x), bottom = Math.max(pageToolStart.y, y);
		return {left:left, top:top, right:right, bottom:bottom, width:right-left, height:bottom-top};
	}
	function pageToolPointerMove(event) {
		if (pageToolMode !== 'area' || !pageToolStart) return;
		pageToolRect(pageToolDragRect(event), 'libro-page-tool-area');
	}
	function pageToolPointerCancel() {
		if (pageToolMode !== 'area' || !pageToolStart) return;
		pageToolStart = null;
		removePageToolHighlight();
	}
	function pageToolPointerUp(event) {
		if (pageToolMode !== 'area' || !pageToolStart) return;
		var rect = pageToolDragRect(event);
		if (rect.width < 6 || rect.height < 6) { pageToolPointerCancel(); return; }
		var data = pageToolAreaData(rect);
		try { if (event.target.releasePointerCapture) event.target.releasePointerCapture(event.pointerId); } catch (err) {}
		pageToolStop('area');
		pageToolPromptClose();
		pageToolCapture({kind: 'area', url: window.location.href, area: data});
	}
	// While a page tool or its prompt is active, the page is frozen: its own
	// handlers never see input (no link, menu, key, or route changes) and
	// reloads are blocked until the prompt is sent or cancelled.
	var pageToolHandlers = {pointerover: pageToolPointerOver, pointerout: pageToolPointerOut, click: pageToolClick, pointerdown: pageToolPointerDown, pointermove: pageToolPointerMove, pointerup: pageToolPointerUp, pointercancel: pageToolPointerCancel, keydown: pageToolKeydown};
	function pageToolKeydown(event) {
		if (event.key !== 'Escape') { browserKeydown(event); return; }
		if (pageToolMode) pageToolStop(pageToolMode);
		else pageToolPromptClose();
		pageToolEnd();
	}
	function pageToolEvent(event) {
		if (!pageToolFrozen()) {
			// A key pressed while frozen, such as Escape, keeps its release.
			if (event.type === 'keyup' && pageToolKeys[event.code]) { delete pageToolKeys[event.code]; event.stopImmediatePropagation(); }
			return;
		}
		if (event.type === 'keydown') pageToolKeys[event.code] = true;
		if (event.type === 'keyup') delete pageToolKeys[event.code];
		if (event.type === 'focusin' || event.type === 'focusout') setTimeout(syncInputFocus, 0);
		event.stopImmediatePropagation();
		if (pageToolPrompt && event.composedPath().indexOf(pageToolPrompt) >= 0) {
			// Replay prompt events inside its shadow root only, so the page does
			// not see them. Browser defaults such as typing still apply.
			if (['keydown', 'click', 'paste'].indexOf(event.type) < 0) return;
			var init = {};
			for (var key in event) init[key] = event[key];
			init.composed = false;
			var copy = new event.constructor(event.type, init);
			event.composedPath()[0].dispatchEvent(copy);
			if (copy.defaultPrevented) event.preventDefault();
			return;
		}
		if (pageToolHandlers[event.type]) pageToolHandlers[event.type](event);
		// Wheel and touch listeners are passive; scrolling stays available.
		if (event.cancelable && !/^(wheel|touch)/.test(event.type)) event.preventDefault();
	}
	// The webview preload listens before page scripts run; otherwise listen now.
	if (!window.__libroPageToolEarly) {
		window.__libroPageToolEarly = true;
		['pointerover', 'pointerout', 'pointerenter', 'pointerleave', 'pointerdown', 'pointermove', 'pointerup', 'pointercancel', 'gotpointercapture', 'lostpointercapture',
			'mouseover', 'mouseout', 'mouseenter', 'mouseleave', 'mousedown', 'mousemove', 'mouseup',
			'click', 'dblclick', 'auxclick', 'contextmenu', 'dragstart', 'wheel', 'touchstart', 'touchmove', 'touchend', 'touchcancel',
			'keydown', 'keypress', 'keyup', 'beforeinput', 'input', 'paste', 'copy', 'cut',
			'compositionstart', 'compositionupdate', 'compositionend', 'focus', 'blur', 'focusin', 'focusout'].forEach(function(type) {
			window.addEventListener(type, function(event) { if (window.__libroPageToolGuard) window.__libroPageToolGuard(event); }, true);
		});
	}
	window.__libroPageToolGuard = pageToolEvent;
	window.addEventListener('beforeunload', function(event) {
		if (pageToolFrozen()) { event.preventDefault(); event.returnValue = ''; }
	}, true);
	function elementRole(el) {
		if (!el || !el.getAttribute) return '';
		return (el.getAttribute('role') || '').toLowerCase();
	}
	function isEditableElement(el) {
		if (!el) return false;
		if (el.isContentEditable) return true;
		var tag = el.tagName ? el.tagName.toUpperCase() : '';
		if (tag === 'TEXTAREA' || tag === 'SELECT') return true;
		if (tag === 'INPUT') {
			var inputType = ((el.getAttribute && el.getAttribute('type')) || el.type || '').toLowerCase();
			if (!inputType || ['text', 'search', 'email', 'url', 'tel', 'password', 'number'].indexOf(inputType) >= 0) return true;
		}
		if (el.getAttribute) {
			var role = elementRole(el);
			if (role === 'textbox' || role === 'searchbox' || role === 'combobox' || role === 'spinbutton') return true;
		}
		return false;
	}
	function activeEditableElement() {
		var el = document.activeElement;
		while (el && el.shadowRoot && el.shadowRoot.activeElement) {
			el = el.shadowRoot.activeElement;
		}
		if (isEditableElement(el)) return el;
		if (el && typeof el.closest === 'function') {
			var editableParent = el.closest('input, textarea, select, [contenteditable=""], [contenteditable="true"], [role="textbox"], [role="searchbox"], [role="combobox"], [role="spinbutton"]');
			if (editableParent) return editableParent;
		}
		return null;
	}
	function syncInputFocus() {
		if (window.__libroKeyboardPassthrough) {
			console.log('__libro:passthrough:' + messageKey);
			console.log('__libro:inputfocus:' + messageKey);
			return;
		}
		console.log((activeEditableElement() ? '__libro:inputfocus:' : '__libro:inputblur:') + messageKey);
	}
	// Track input focus state — the Electron main process listens for these
	// console messages to decide whether to intercept plain keys (j/k/h/l etc.)
	// or let them through to text input fields.
	document.addEventListener('focusin', syncInputFocus, true);
	document.addEventListener('focusout', function() {
		setTimeout(syncInputFocus, 0);
	}, true);
	document.addEventListener('mousedown', function() {
		setTimeout(syncInputFocus, 0);
	}, true);
	document.addEventListener('selectionchange', syncInputFocus, true);
	window.addEventListener('pageshow', syncInputFocus, true);
	window.addEventListener('load', syncInputFocus, true);
	function browserKeydown(e) {
		if(e.metaKey || e.ctrlKey || e.altKey) return;
		// Insert mode is enforced in the main process (electron/main.js).
		// When in insert mode, all the cases below are skipped because the
		// main process has already short-circuited the matching shortcuts.
		if (window.__libroKeyboardPassthrough || window.__libroBrowserMode === 'insert') return;
		var ae = activeEditableElement();
		if(ae) return;
		var handled = true;
		// Page tool, address, reload, zoom and viewport keys are handled by
		// Libro's main process (electron/main.js) before the page sees them.
		switch(e.key) {
			case 'Escape':
				if (pageToolMode) { pageToolStop(pageToolMode); pageToolEnd(); }
				else handled = false;
				break;
			case 'g': window.scrollTo({top: 0, behavior: 'smooth'}); break;
			case 'G': window.scrollTo({top: document.documentElement.scrollHeight, behavior: 'smooth'}); break;
			case 'j': window.scrollBy({top: 800, behavior: 'smooth'}); break;
			case 'k': window.scrollBy({top: -800, behavior: 'smooth'}); break;
			case 'h': window.scrollBy({left: -480, behavior: 'smooth'}); break;
			case 'l': window.scrollBy({left: 480, behavior: 'smooth'}); break;
			default: handled = false;
		}
		if(handled) { e.preventDefault(); e.stopPropagation(); }
	}
	document.addEventListener('keydown', browserKeydown, true);
	syncInputFocus();
	return true;
};
var pageToolNonces = {}; // appID -> nonce of the page tool session the user started
var pageToolSubmitting = {}; // appID -> nonce currently submitting a selection

function randomToken() {
	var bytes = new Uint8Array(16);
	crypto.getRandomValues(bytes);
	return Array.prototype.map.call(bytes, function(b) { return ('0' + b.toString(16)).slice(-2); }).join('');
}

// execWebviewScript runs Libro's code in Electron's isolated V8 world so page
// scripts cannot read or monkey-patch nonces, message keys or tool functions.
function execWebviewScript(wv, code, options) {
	if (window.libroElectron && window.libroElectron.execWebview && typeof wv.getWebContentsId === 'function') {
		return window.libroElectron.execWebview(wv.getWebContentsId(), code, options || {});
	}
	return Promise.resolve(wv.executeJavaScript(code, !!(options && options.userGesture)));
}

// installBrowserShortcuts runs the guest script in an isolated world with a key
// registered in Electron before execution so even the initial focus state counts.
function installBrowserShortcuts(wv, after, userGesture) {
	var key = randomToken();
	var js = '(function(){var installed=(' + browserShortcutsSource + ')(' + JSON.stringify(key) + ');' + (after || '') + ';return installed;})()';
	return execWebviewScript(wv, js, { userGesture: !!userGesture, messageKey: key });
}

window.__libroOpenConsole = function(appID) {
	var wv = window.__libroWebviews[appID];
	if (!wv || !window.libroElectron || typeof window.libroElectron.openWebviewDevTools !== 'function') return;
	whenReady(appID, function() {
		try {
			var targetId = webviewContentsID(wv);
			if (!targetId) return;
			setDevtoolsPanelVisible(appID, true);
			var bounds = devtoolsPanelBounds(appID);
			if (!bounds) return;
			window.libroElectron.openWebviewDevTools(targetId, bounds, 'console');
			refocusWebview(appID, wv);
		} catch (err) {}
	});
};

window.__libroCloseConsole = function(appID) {
	var wv = window.__libroWebviews[appID];
	if (!wv || !window.libroElectron || typeof window.libroElectron.closeWebviewDevTools !== 'function') return;
	whenReady(appID, function() {
		try {
			var targetId = webviewContentsID(wv);
			if (!targetId) return;
			window.libroElectron.closeWebviewDevTools(targetId);
			setDevtoolsPanelVisible(appID, false);
			refocusWebview(appID, wv);
		} catch (err) {}
	});
};

var devtoolsPanelObservers = {};
var devtoolsPanelSyncers = {};
var browserModeState = {}; // appID -> 'normal' | 'insert'
var pageToolState = {}; // appID -> '' | 'annotate' | 'area' | 'page'
var pageDrawStarts = {}; // appID -> the picture being taken for a drawing
var mobileViewState = {}; // appID -> viewport preview styles and resize observer
var mobileViewportOrientation = {}; // appID -> last sm/md/xl orientation until browser instance closes
var mobileSizes = {
	sm: {width: 412, height: 892},
	md: {width: 640, height: 932},
	xl: {width: 720, height: 1280, tablet: true}
};

function applyBrowserMode(appID, mode) {
	if (!appID) return;
	browserModeState[appID] = mode;
	var container = document.querySelector('[data-app-id="' + appID + '"]');
	if (container) {
		var isSelected = container.className.indexOf('border-blue-500') !== -1 ||
			container.className.indexOf('border-emerald-500') !== -1;
		if (isSelected) {
			if (mode === 'insert') {
				container.className = container.className.replace(/border-blue-500/g, 'border-emerald-500');
			} else {
				container.className = container.className.replace(/border-emerald-500/g, 'border-blue-500');
			}
		}
		var modeButton = container.querySelector('[data-browser-mode-toggle]');
		if (modeButton) {
			var insert = mode === 'insert';
			modeButton.setAttribute('aria-pressed', String(insert));
			modeButton.textContent = insert ? 'Insert' : 'View';
			modeButton.title = insert ? 'Insert mode: keys go to the page. Shift+Esc or click for view mode.' : 'View mode: keys run browser shortcuts. Press I or click to type in the page.';
		}
		var toolbar = container.querySelector('[data-app-toolbar]');
		if (toolbar) {
			// Only restyle the toolbar when the app is the selected one
			// (selected toolbars use bg-blue-600). Unselected toolbars are
			// gray/white and should remain unchanged regardless of mode.
			var toolbarIsSelected = toolbar.className.indexOf('bg-blue-600') !== -1 ||
				toolbar.className.indexOf('bg-emerald-600') !== -1;
			if (toolbarIsSelected) {
				if (mode === 'insert') {
					toolbar.className = toolbar.className
						.replace(/bg-blue-600/g, 'bg-emerald-600')
						.replace(/border-blue-700/g, 'border-emerald-700');
				} else {
					toolbar.className = toolbar.className
						.replace(/bg-emerald-600/g, 'bg-blue-600')
						.replace(/border-emerald-700/g, 'border-blue-700');
				}
			}
		}
	}
	// Mirror the mode flag into the guest page so its own keydown handler
	// short-circuits in insert mode without waiting for a round-trip.
	var wv = window.__libroWebviews[appID];
	if (wv && wv.executeJavaScript) {
		try { wv.executeJavaScript('window.__libroBrowserMode=' + JSON.stringify(mode) + ';'); } catch(err) {}
	}
}

window.__libroSetBrowserModeByWcId = function(wcId, mode) {
	wcId = Number(wcId) || 0;
	if (!wcId) return;
	for (var appID in window.__libroWebviews) {
		var wv = window.__libroWebviews[appID];
		if (!wv) continue;
		var id = 0;
		try { id = Number(wv.getWebContentsId ? wv.getWebContentsId() : 0) || 0; } catch(err) {}
		if (id === wcId) { applyBrowserMode(appID, mode); return; }
	}
};

window.__libroToggleBrowserMode = function(appID) {
	var wv = window.__libroWebviews[appID];
	var targetId = webviewContentsID(wv);
	if (!targetId || !window.libroElectron || typeof window.libroElectron.setBrowserMode !== 'function') return;
	window.libroElectron.setBrowserMode(targetId, browserModeState[appID] === 'insert' ? 'normal' : 'insert');
	refocusWebview(appID, wv);
};

// Re-rendered toolbars start in view mode; show the remembered modes again.
window.__libroApplyBrowserModes = function() {
	for (var appID in browserModeState) applyBrowserMode(appID, browserModeState[appID]);
};

function pageToolButtonState(appID, mode) {
	pageToolState[appID] = mode || '';
	var frame = document.querySelector('[data-app-id="' + appID + '"]');
	if (!frame) return;
	frame.querySelectorAll('[data-page-tool]').forEach(function(button) {
		var active = (button.getAttribute('data-page-tool') || '') === (mode || '');
		button.setAttribute('data-active', String(active));
		button.setAttribute('aria-pressed', String(active));
	});
}

function pageToolWebview(appID) {
	return window.__libroWebviews[appID] || document.querySelector('iframe[data-browser-iframe-app="' + appID + '"]');
}

window.__libroCaptureBrowserVoiceInput = async function(appID) {
	var guest = pageToolWebview(appID);
	if (!guest) return null;
	if (guest.executeJavaScript) {
		var token = await guest.executeJavaScript(window.__libroVoiceInputScript + ';window.libroVoiceInput.capture();');
		if (!token) return null;
		return {available:function(){return guest.isConnected;}, insert:function(text){
			return Promise.resolve(guest.executeJavaScript('window.libroVoiceInput && window.libroVoiceInput.insert(' + JSON.stringify(token) + ',' + JSON.stringify(text) + ');')).then(function(inserted){
				if (inserted && guest.focus) guest.focus();
				return inserted;
			});
		}};
	}
	try {
		var page = guest.contentWindow;
		page.eval(window.__libroVoiceInputScript);
		var token = page.libroVoiceInput.capture();
		return token ? {available:function(){return guest.isConnected && page.libroVoiceInput.available(token);}, insert:function(text){
			var inserted = page.libroVoiceInput.insert(token,text);
			if (inserted && guest.focus) guest.focus();
			return inserted;
		}} : null;
	} catch (_) { return null; }
};

function executePageToolMode(appID, mode) {
	var wv = pageToolWebview(appID);
	if (!wv) return Promise.reject(new Error('Browser page is unavailable.'));
	// Only a tool the user starts gets a nonce; results without it are ignored.
	var nonce = mode ? randomToken() : '';
	if (nonce) pageToolNonces[appID] = nonce;
	else delete pageToolNonces[appID];
	// Install and activate in one execution: a navigation or an early shortcut
	// can run before the normal dom-ready injection has installed the tools.
	var after = 'window.__libroSetPageToolMode(' + JSON.stringify(mode || '') + ',' + JSON.stringify(nonce) + ')';
	if (wv.executeJavaScript) {
		return new Promise(function(resolve, reject) {
			whenReady(appID, function() {
				// A user gesture lets the page's unload guard block reloads.
				try { installBrowserShortcuts(wv, after, true).then(resolve, reject); }
				catch (err) { reject(err); }
			});
		});
	}
	return Promise.reject(new Error('Open Libro desktop to use page tools.'));
}

window.__libroTogglePageTool = function(appID, mode) {
	appID = appID || window.__libroSelectedApp || '';
	if (!appID || !mode) return;
	// The drawing covers the page, so no other page tool can start under it.
	if (pageToolState[appID] === 'page' && mode !== 'page') return;
	var next = pageToolState[appID] === mode ? '' : mode;
	if (next && window.__libroEnsurePageToolAgent && !window.__libroEnsurePageToolAgent(appID, mode)) return;
	if (mode === 'page') {
		if (next) return startPageDrawing(appID);
		if (!pageDrawStarts[appID]) return window.__libroPageDraw.cancel(appID);
		delete pageDrawStarts[appID];
		pageToolButtonState(appID, '');
		return;
	}
	pageToolButtonState(appID, next);
	return executePageToolMode(appID, next).then(function() {
		if (pageToolState[appID] !== next) return;
		var label = next === 'annotate' ? 'Annotate mode' : next === 'area' ? 'Area select mode' : 'Page tool off';
		var hint = next === 'annotate' ? 'Hover and click an element' : next === 'area' ? 'Drag a rectangle over the page' : 'Ready';
		if (window.__libroShowToast) window.__libroShowToast(label, hint, 'info');
	}).catch(function(err) {
		pageToolButtonState(appID, '');
		if (window.__libroShowToast) window.__libroShowToast('Page tool unavailable', err.message || 'Reload the page and try again.', 'error');
	});
};


function holdPage(guest, held) {
	try { execWebviewScript(guest, 'window.__libroPageToolHold&&window.__libroPageToolHold(' + held + ')', { userGesture: true }).catch(function() {}); } catch (err) {}
}

async function takePagePicture(appID, guest) {
	// Marks from another page tool must leave the page before the picture.
	await executePageToolMode(appID, '');
	await execWebviewScript(guest, 'window.__libroPageToolPromptClose();new Promise(function(done){requestAnimationFrame(function(){requestAnimationFrame(done);});setTimeout(done,200);})');
	return window.libroElectron.capturePageArea(guest.getWebContentsId(), {viewport:true});
}

// P: the picture is taken before anything on screen changes, then placed
// exactly over the page.
async function startPageDrawing(appID) {
	var guest = pageToolWebview(appID), start = pageDrawStarts[appID] = {};
	function wanted() { return pageDrawStarts[appID] === start; }
	pageToolButtonState(appID, 'page');
	try {
		if (!guest || !guest.executeJavaScript || !window.libroElectron || !window.libroElectron.capturePageArea) throw new Error('Open Libro desktop to draw on the page.');
		var picture = await Promise.race([takePagePicture(appID, guest), new Promise(function(_, reject) {
			setTimeout(function() { reject(new Error('The page did not respond. Reload it and try again.')); }, 10000);
		})]);
		// The panel may have closed or moved out of view while the picture was taken.
		var opened = wanted() && guest.isConnected && browserIsVisible(guest) && await window.__libroPageDraw.open({appID:appID, guest:guest, picture:picture, url:pageToolURL(appID, {url:guest.getURL()}), wanted:wanted, onClose:function() {
			holdPage(guest, false);
			pageToolButtonState(appID, '');
		}});
		if (opened) holdPage(guest, true);
		else if (wanted()) pageToolButtonState(appID, '');
	} catch (err) {
		if (wanted()) {
			pageToolButtonState(appID, '');
			if (window.__libroShowToast) window.__libroShowToast('Screenshot failed', err.message || 'Reload the page and try again.', 'error');
		}
	}
	if (wanted()) delete pageDrawStarts[appID];
}

function pageToolURL(appID, payload) {
	var url = payload && payload.url ? String(payload.url) : '';
	if (url) return url;
	var input = document.getElementById('urlinput-' + appID);
	return input ? String(input.value || '') : '';
}

function pageToolContext(payload, appID) {
	var url = pageToolURL(appID, payload);
	var lines = [
		'Please make the requested change to the page element or region below.',
		'',
		'Page URL: ' + url
	];
	if (payload && payload.kind === 'element' && payload.element) {
		lines.push('Target element path: ' + (payload.element.selector || '(none)'));
	}
	if (payload && payload.screenshot) lines.push((payload.kind === 'element' ? 'Selected-element screenshot: ' : 'Selected-area screenshot: ') + JSON.stringify(payload.screenshot), 'Open this image and use it with the user request and page URL.');
	if (payload && payload.attachments) payload.attachments.forEach(function(filename) { lines.push('Additional image: ' + JSON.stringify(filename)); });
	return lines.join('\n');
}

function pageToolSessionValid(appID, nonce, guest) {
	return !!nonce && pageToolNonces[appID] === nonce && (!guest || pageToolWebview(appID) === guest);
}

async function receivePageToolMessage(appID, kind, rawPayload) {
	if (!appID) return;
	var payload = {};
	try { payload = JSON.parse(rawPayload || '{}') || {}; } catch (err) { return; }
	// Any page can write to its console; only the isolated tool session the user
	// started knows the nonce.
	var nonce = pageToolNonces[appID];
	if (!nonce || payload.nonce !== nonce) return;
	delete payload.nonce;
	if (kind === 'end') {
		delete pageToolNonces[appID];
		delete pageToolSubmitting[appID];
		return;
	}
	if (kind === 'mode') {
		if (pageToolState[appID] === 'page') return;
		pageToolButtonState(appID, payload.mode || '');
		return;
	}
	if (kind === 'capture-area') {
		var guest = pageToolWebview(appID);
		try {
			if (!guest || !window.libroElectron || !window.libroElectron.capturePageArea) throw new Error('Open Libro desktop to capture page areas.');
			var rect = payload.kind === 'element' ? payload.element && payload.element.viewportRect : payload.area;
			var screenshot = await window.libroElectron.capturePageArea(guest.getWebContentsId(), rect);
			if (!pageToolSessionValid(appID, nonce, guest)) return;
			payload.screenshot = (await window.__libroSavePageToolImages(appID, [screenshot]))[0];
			if (!pageToolSessionValid(appID, nonce, guest)) return;
			await execWebviewScript(guest, 'window.__libroPageToolPromptOpen(' + JSON.stringify(payload) + ', ' + JSON.stringify(payload.url) + ')');
		} catch (err) {
			if (pageToolSessionValid(appID, nonce, guest)) {
				execWebviewScript(guest, 'window.__libroPageToolPromptClose && window.__libroPageToolPromptClose(' + JSON.stringify(payload.session || 0) + ')').catch(function() {});
				if (window.__libroShowToast) window.__libroShowToast('Screenshot failed', err.message || 'Try the annotation again in Libro desktop.', 'error');
			}
		}
		return;
	}
	if (kind === 'selection') {
		if (pageToolSubmitting[appID] === nonce) return;
		pageToolSubmitting[appID] = nonce;
		var guest = pageToolWebview(appID);
		try {
			pageToolButtonState(appID, '');
			var request = String(payload.request || '').trim();
			if (!request) return;
			if ((payload.kind === 'area' || payload.kind === 'element') && !payload.screenshot) return;
			if (payload.images && payload.images.length) {
				try {
					var images = await window.libroElectron.savePageToolImages(guest.getWebContentsId(), payload.images);
					if (!pageToolSessionValid(appID, nonce, guest)) return;
					payload.attachments = await window.__libroSavePageToolImages(appID, images);
				} catch (err) {
					if (pageToolSessionValid(appID, nonce, guest)) {
						await execWebviewScript(guest, 'window.__libroPageToolResult(false, "Could not attach images. Try again.")').catch(function() {});
					}
					return;
				}
			}
			if (!pageToolSessionValid(appID, nonce, guest)) return;
			var targetLabel = payload.kind === 'area' ? 'Page area annotation' : 'HTML element annotation';
			var prompt = '\n\n--- BEGIN ' + targetLabel + ' ---\nUser request: ' + request + '\n\n' + pageToolContext(payload, appID) + '\n--- END ' + targetLabel + ' ---\n\n';
			var sent = window.__libroSendPageToolPrompt && window.__libroSendPageToolPrompt(prompt, !!window.__libroPageToolsAutoExecute);
			if (sent && pageToolNonces[appID] === nonce) delete pageToolNonces[appID];
			if (guest) execWebviewScript(guest, 'window.__libroPageToolResult && window.__libroPageToolResult(' + !!sent + ')').catch(function() {});
			if (window.__libroShowToast) {
				window.__libroShowToast(sent ? (window.__libroPageToolsAutoExecute ? 'Prompt sent to agent' : 'Prompt pasted to agent') : 'No active agent panel', sent ? '' : 'Start or select an agent and try again.', sent ? 'success' : 'error');
			}
		} finally {
			if (pageToolSubmitting[appID] === nonce) delete pageToolSubmitting[appID];
		}
	}
}

function currentAppWidth(appID) {
	var frame = document.querySelector('[data-app-id="' + appID + '"]');
	if (!frame) return '';
	var active = frame.querySelector('[data-size-badges] button.bg-white\\/25, [data-size-badges] button.bg-blue-600');
	if (active) return (active.getAttribute('data-resize-width') || active.textContent || '').trim().toLowerCase();
	var widths = ['xs','sm','md','lg','xl','2xl','3xl','full'];
	for (var i = 0; i < widths.length; i++) {
		var btn = frame.querySelector('[data-resize-width="' + widths[i] + '"]');
		if (btn && (btn.className || '').indexOf('text-white') !== -1) return widths[i];
	}
	return '';
}

function resizeAppForViewport(appID, width) {
	if (!width || !window.__libroResizeApp) return;
	var host = document.querySelector('[data-webview-app="' + appID + '"], iframe[data-browser-iframe-app="' + appID + '"]');
	var sid = host ? (host.getAttribute('data-sid') || '') : '';
	window.__libroResizeApp(appID, width, sid || undefined);
}

function applyMobileView(appID, mode, orientation) {
	var frame = document.querySelector('[data-app-id="' + appID + '"]');
	var content = document.querySelector('[data-app-content="' + appID + '"]');
	var guest = window.libroElectron ? window.__libroWebviews[appID] : getBrowserFallbackFrame(appID);
	if (!frame || !content || !guest) return false;
	var state = mobileViewState[appID];
	if (!state) {
		state = mobileViewState[appID] = {
			mode: 'normal',
			orientation: mobileViewportOrientation[appID] || 'portrait',
			previousFrameStyle: frame.getAttribute('style') || '',
			previousContentStyle: content.getAttribute('style') || '',
			previousWidth: currentAppWidth(appID),
			guest: guest,
			previousGuestStyle: guest.getAttribute('style') || ''
		};
	}
	if (mode === 'normal') {
		mobileViewportOrientation[appID] = state.orientation || mobileViewportOrientation[appID] || 'portrait';
		if (state.observer) state.observer.disconnect();
		if (guest.parentElement) guest.parentElement.removeAttribute('data-browser-viewport');
		guest.setAttribute('style', state.previousGuestStyle);
		frame.setAttribute('style', state.previousFrameStyle || '');
		content.setAttribute('style', state.previousContentStyle || '');
		delete mobileViewState[appID];
		if (window.__libroSettleAppFrame) window.__libroSettleAppFrame(appID);
		return true;
	}
	var size = mobileSizes[mode];
	if (!size) return false;
	state.mode = mode;
	state.orientation = orientation || state.orientation || mobileViewportOrientation[appID] || 'portrait';
	mobileViewportOrientation[appID] = state.orientation;
	var width = state.orientation === 'landscape' ? size.height : size.width;
	var height = state.orientation === 'landscape' ? size.width : size.height;
	// Device bezel drawn as a box shadow, so it scales with the guest.
	var bezel = size.tablet ? 20 : 14, room = 2 * (bezel + 16);
	frame.style.width = (width + room) + 'px';
	frame.style.flex = '0 0 ' + (width + room) + 'px';
	frame.style.maxWidth = '100%';
	frame.style.height = '100%';
	frame.style.maxHeight = '100%';
	frame.style.alignSelf = 'center';
	content.style.overflow = 'hidden';
	// Gray backdrop marks where the previewed page ends.
	guest.parentElement.setAttribute('data-browser-viewport', mode);
	// Scale the guest, not its viewport: responsive layouts keep the selected
	// dimensions while the complete preview fits above any docked DevTools.
	state.fit = function() {
		var host = guest.parentElement;
		if (!host.clientWidth || !host.clientHeight) return;
		var scale = Math.min(1, host.clientWidth / (width + room), host.clientHeight / (height + room));
		guest.style.borderRadius = (size.tablet ? 24 : 40) + 'px';
		guest.style.overflow = 'hidden';
		guest.style.boxShadow = '0 0 0 ' + bezel + 'px #1c1c1e, 0 0 0 ' + (bezel + 2) + 'px #48484a, 0 24px 48px ' + bezel + 'px rgba(0,0,0,.35)';
		guest.style.position = 'absolute';
		guest.style.width = width + 'px';
		guest.style.height = height + 'px';
		guest.style.left = (host.clientWidth - width * scale) / 2 + 'px';
		guest.style.top = (host.clientHeight - height * scale) / 2 + 'px';
		guest.style.transformOrigin = 'top left';
		guest.style.transform = 'scale(' + scale + ')';
	};
	if (!state.observer) {
		state.observer = new ResizeObserver(function() { state.fit(); });
		state.observer.observe(guest.parentElement);
	}
	state.fit();
	if (window.__libroScrollToApp) window.__libroScrollToApp(frame);
	if (window.__libroSettleAppFrame) window.__libroSettleAppFrame(appID);
	return true;
}

window.__libroToggleSelectedBrowserMobile = function(appID) {
	appID = appID || window.__libroSelectedApp || '';
	if (!appID) return;
	var target = document.querySelector('webview[data-webview-app="' + appID + '"], iframe[data-browser-iframe-app="' + appID + '"]');
	if (!target) return;
	var current = (mobileViewState[appID] && mobileViewState[appID].mode) || 'normal';
	var orientation = (mobileViewState[appID] && mobileViewState[appID].orientation) || mobileViewportOrientation[appID] || 'portrait';
	var modes = ['normal', 'sm', 'md', 'xl'];
	var next = modes[(modes.indexOf(current) + 1) % modes.length];
	// Viewport preview sizes are applied locally with inline styles. Avoid also
	// resizing the app through the server, which causes a second layout jump when
	// the server patch arrives.
	setTimeout(function(){
		if (!applyMobileView(appID, next, orientation)) return;
		if (next !== 'normal') {
			setTimeout(function(){
				var state = mobileViewState[appID];
				if (state && state.mode === next) applyMobileView(appID, next, state.orientation || orientation);
			}, 80);
		}
		var wv = window.__libroWebviews[appID];
		if (wv) refocusWebview(appID, wv);
	}, 0);
};

window.__libroRotateSelectedBrowserViewport = function(appID) {
	appID = appID || window.__libroSelectedApp || '';
	var state = appID ? mobileViewState[appID] : null;
	if (!state || !mobileSizes[state.mode]) return;
	var nextOrientation = state.orientation === 'landscape' ? 'portrait' : 'landscape';
	mobileViewportOrientation[appID] = nextOrientation;
	if (!applyMobileView(appID, state.mode, nextOrientation)) return;
	var wv = window.__libroWebviews[appID];
	if (wv) refocusWebview(appID, wv);
};

function injectBrowserShortcuts(wv) {
	try { installBrowserShortcuts(wv).catch(function() {}); } catch(err) {}
}

function refocusWebview(appID, wv) {
	if (!wv) return;
	function attempt() {
		if ((window.__libroSelectedApp || '') !== appID || !browserIsVisible(wv)) return;
		if (document.querySelector('#url-popup:not(.hidden)')) return;
		try { window.focus(); } catch(err) {}
		try { wv.focus(); } catch(err) {}
	}
	attempt();
	setTimeout(attempt, 40);
	setTimeout(attempt, 120);
	setTimeout(attempt, 260);
}

if (window.libroElectron && typeof window.libroElectron.onWebviewDevToolsClosed === 'function' && !window.__libroDevtoolsCloseSyncRegistered) {
	window.__libroDevtoolsCloseSyncRegistered = true;
	window.libroElectron.onWebviewDevToolsClosed(function(targetId) {
		var numericTargetId = Number(targetId) || 0;
		if (!numericTargetId) return;
		var webviews = document.querySelectorAll('webview[data-webview-app]');
		for (var i = 0; i < webviews.length; i++) {
			var wv = webviews[i];
			var webviewId = 0;
			try { webviewId = Number(wv.getWebContentsId ? wv.getWebContentsId() : 0) || 0; } catch (err) {}
			if (webviewId !== numericTargetId) continue;
			var appID = wv.getAttribute('data-webview-app') || '';
			if (appID) {
				setDevtoolsPanelVisible(appID, false);
				refocusWebview(appID, wv);
			}
			break;
		}
	});
}

function whenReady(appID, fn) {
	if (ready[appID]) { fn(); return; }
	if (!queued[appID]) queued[appID] = [];
	queued[appID].push(fn);
}

function currentAppID(wv) {
	return wv ? (wv.getAttribute('data-webview-app') || '') : '';
}

function webviewContentsID(wv) {
	if (!wv) return 0;
	try { return Number(wv.getWebContentsId ? wv.getWebContentsId() : 0) || 0; } catch (err) {}
	return 0;
}

function setDevtoolsPanelVisible(appID, visible) {
	var panel = document.getElementById('devtools-panel-' + appID);
	if (!panel) return;
	if (visible) panel.classList.remove('hidden');
	else panel.classList.add('hidden');
	if (visible) startDevtoolsBoundsSync(appID);
	else stopDevtoolsBoundsSync(appID);
}

function isDevtoolsPanelVisible(appID) {
	var panel = document.getElementById('devtools-panel-' + appID);
	return !!(panel && !panel.classList.contains('hidden') && panel.getClientRects && panel.getClientRects().length);
}

function devtoolsPanelBounds(appID) {
	var panel = document.getElementById('devtools-host-' + appID);
	if (!panel) return null;
	var rect = panel.getBoundingClientRect();
	if (!rect.width || !rect.height) return null;
	var zoomFactor = 1;
	try {
		if (window.libroElectron && typeof window.libroElectron.getZoomFactor === 'function') {
			zoomFactor = Number(window.libroElectron.getZoomFactor()) || 1;
		}
	} catch (err) {}
	if (!zoomFactor || zoomFactor < 0.01) zoomFactor = 1;
	return {
		x: Math.round(rect.left * zoomFactor),
		y: Math.round(rect.top * zoomFactor),
		width: Math.max(1, Math.round(rect.width * zoomFactor)),
		height: Math.max(1, Math.round(rect.height * zoomFactor)),
	};
}

function sameDevtoolsBounds(a, b) {
	return !!(a && b && a.x === b.x && a.y === b.y && a.width === b.width && a.height === b.height);
}

function updateDevtoolsBounds(appID, force) {
	var wv = window.__libroWebviews[appID];
	var targetId = webviewContentsID(wv);
	var bounds = devtoolsPanelBounds(appID);
	if (!targetId || !bounds || !window.libroElectron || typeof window.libroElectron.updateWebviewDevToolsBounds !== 'function') return;
	var syncer = devtoolsPanelSyncers[appID];
	if (!force && syncer && sameDevtoolsBounds(syncer.lastBounds, bounds)) return;
	if (syncer) syncer.lastBounds = bounds;
	window.libroElectron.updateWebviewDevToolsBounds(targetId, bounds);
}

function observeDevtoolsPanel(appID) {
	if (!window.ResizeObserver || devtoolsPanelObservers[appID]) return;
	var panel = document.getElementById('devtools-panel-' + appID);
	if (!panel) return;
	var observer = new ResizeObserver(function() {
		updateDevtoolsBounds(appID);
	});
	observer.observe(panel);
	devtoolsPanelObservers[appID] = observer;
}

// The DevTools view follows its panel on resize, scroll and transition events,
// at most once a frame, instead of measuring the panel on every frame. A slow
// check catches a panel moved by a neighbour that changed width.
function startDevtoolsBoundsSync(appID) {
	var syncer = devtoolsPanelSyncers[appID];
	if (syncer && syncer.running) return;
	syncer = syncer || {};
	syncer.running = true;
	syncer.lastBounds = null;
	devtoolsPanelSyncers[appID] = syncer;
	updateDevtoolsBounds(appID, true);
	syncer.update = function() {
		if (syncer.rafId || !window.requestAnimationFrame) return;
		syncer.rafId = window.requestAnimationFrame(function() {
			syncer.rafId = 0;
			if (syncer.running && isDevtoolsPanelVisible(appID)) updateDevtoolsBounds(appID, false);
		});
	};
	window.addEventListener('resize', syncer.update);
	window.addEventListener('scroll', syncer.update, true);
	document.addEventListener('transitionend', syncer.update, true);
	var host = document.getElementById('devtools-host-' + appID);
	if (window.ResizeObserver && host) {
		syncer.observer = new ResizeObserver(syncer.update);
		syncer.observer.observe(host);
	}
	syncer.timer = setInterval(syncer.update, 1000);
}

function stopDevtoolsBoundsSync(appID) {
	var syncer = devtoolsPanelSyncers[appID];
	if (!syncer) return;
	syncer.running = false;
	syncer.lastBounds = null;
	if (syncer.update) {
		window.removeEventListener('resize', syncer.update);
		window.removeEventListener('scroll', syncer.update, true);
		document.removeEventListener('transitionend', syncer.update, true);
	}
	if (syncer.observer) syncer.observer.disconnect();
	syncer.observer = null;
	clearInterval(syncer.timer);
	if (syncer.rafId && window.cancelAnimationFrame) {
		window.cancelAnimationFrame(syncer.rafId);
	}
	syncer.rafId = 0;
}

function focusIfSelected(appID, wv) {
	if (!appID || !wv) return;
	function attempt() {
		if ((window.__libroSelectedApp || '') !== appID || !browserIsVisible(wv)) return;
		if (document.querySelector('#url-popup:not(.hidden)')) return;
		try { window.focus(); } catch(err) {}
		try { wv.focus(); } catch(err) {}
	}
	attempt();
	setTimeout(attempt, 40);
	setTimeout(attempt, 120);
	setTimeout(attempt, 260);
}

function initWebview(wv) {
	var appID = wv.getAttribute('data-webview-app');
	if (!appID) return;
	if (initialized[appID] && window.__libroWebviews[appID] === wv) return;
	// A replacement must get its own guest and readiness state.
	ready[appID] = false;
	delete queued[appID];
	observeDevtoolsPanel(appID);

	initialized[appID] = true;
	window.__libroWebviews[appID] = wv;
	bindWebviewEvents(wv);
	focusIfSelected(appID, wv);
}

function safeWebviewLoadURL(wv, url) {
	if (!wv || !url) return;
	wv.__libroLastRequestedURL = url;
	// Avoid piling up overlapping Electron <webview>.loadURL calls. Those commonly
	// reject with ERR_ABORTED and can trigger GuestViewManager/MaxListeners noise.
	if (wv.__libroPendingURL === url) return;
	wv.__libroPendingURL = url;
	try {
		if (typeof wv.stop === 'function') wv.stop();
	} catch (err) {}
	try {
		var p = wv.loadURL(url);
		if (p && typeof p.catch === 'function') p.catch(function(err) {
			if (wv.__libroPendingURL === url) wv.__libroPendingURL = '';
			if (err && err.code && err.code !== 'ERR_ABORTED') console.warn('[libro-browser] loadURL failed:', err.code, url);
		});
	} catch (err) {
		wv.__libroPendingURL = '';
		if (err && err.code !== 'ERR_ABORTED') console.warn('[libro-browser] loadURL failed:', err && err.code ? err.code : err, url);
	}
}

function showBrowserError(wv, message, failedURL) {
	wv.__libroPendingURL = '';
	var host = wv.closest('[data-app-content]');
	if (!host) return;
	var previous = host.querySelector('.ws-browser-error'); if (previous) previous.remove();
	var panel = document.createElement('div'); panel.className = 'ws-browser-error'; panel.setAttribute('role', 'alert');
	var title = document.createElement('h2'); title.textContent = 'Could not load this page';
	var detail = document.createElement('p'); detail.textContent = message;
	var retry = document.createElement('button'); retry.className = 'ws-launch'; retry.textContent = 'Retry';
	retry.onclick = function() { panel.remove(); safeWebviewLoadURL(wv, failedURL || wv.__libroLastRequestedURL || wv.getAttribute('src') || 'about:blank'); };
	panel.append(title, detail, retry); host.appendChild(panel);
}

function updateBrowserNavigation(wv) {
	var frame = wv.closest('[data-app-id]'); if (!frame) return;
	try {
		var back = frame.querySelector('button[title="Back"]'); if (back) back.disabled = !wv.canGoBack();
		var forward = frame.querySelector('button[title="Forward"]'); if (forward) forward.disabled = !wv.canGoForward();
	} catch (_) {}
}

function browserIsVisible(wv) {
	var project = wv.closest('[data-workspace-project]');
	return wv.isConnected && (!project || project.dataset.workspaceProject === window.__libroActiveProject) && wv.checkVisibility({checkVisibilityCSS:true});
}

function bindWebviewEvents(wv) {
	if (wv.__libroEventsBound) return;
	wv.__libroEventsBound = true;
	wv.addEventListener('focus', function() {
		if (!browserIsVisible(wv)) return;
		var appID = currentAppID(wv);
		if (appID && window.__libroSelectedApp !== appID && window.libroWorkspace) libroWorkspace.select(appID);
	});

	wv.addEventListener('dom-ready', function() {
		var appID = currentAppID(wv);
		if (!appID) return;
		ready[appID] = true;
		var q = queued[appID];
		if (q) { queued[appID] = null; q.forEach(function(fn){ fn(); }); }
		injectBrowserShortcuts(wv);
		focusIfSelected(appID, wv);
	});

	// Update URL bar on navigation
	wv.addEventListener('did-navigate', function(e) {
		var appID = currentAppID(wv);
		if (!appID) return;
		var inp = document.getElementById('urlinput-' + appID);
		if (inp && e.url) inp.value = e.url;
		updateBrowserNavigation(wv);
		if (e.url && !e.url.startsWith('data:')) __ws.call('app.url.set', {sid:wv.getAttribute('data-sid'), id:appID, url:e.url, observed:true});
		// Full-page navigation discards page JS — reset to normal mode
		applyBrowserMode(appID, 'normal');
		// A drawing stays open over its picture until it is sent or cancelled.
		if (pageToolState[appID] !== 'page') pageToolButtonState(appID, '');
		delete pageToolNonces[appID];
		delete pageToolSubmitting[appID];
	});
	wv.addEventListener('did-navigate-in-page', function(e) {
		if (!e.isMainFrame) return;
		var appID = currentAppID(wv);
		if (!appID) return;
		var inp = document.getElementById('urlinput-' + appID);
		if (inp && e.url) inp.value = e.url;
		updateBrowserNavigation(wv);
		if (e.url && !e.url.startsWith('data:')) __ws.call('app.url.set', {sid:wv.getAttribute('data-sid'), id:appID, url:e.url, observed:true});
	});

	// Re-inject browser shortcuts after full page navigation
	wv.addEventListener('did-finish-load', function() {
		var appID = currentAppID(wv);
		if (!appID) return;
		injectBrowserShortcuts(wv);
	});

	// Page tool results; receivePageToolMessage checks the session nonce.
	wv.addEventListener('console-message', function(e) {
		var appID = currentAppID(wv);
		if (!appID) return;
		var msg = e.message;
		if (msg && msg.indexOf('__libro:page-tool:') === 0) {
			var separator = msg.indexOf(':', '__libro:page-tool:'.length);
			receivePageToolMessage(appID, msg.slice('__libro:page-tool:'.length, separator), msg.slice(separator + 1));
		}
	});

	// Keep failures in host UI: error documents must not replace the requested
	// page, pollute history, or turn subframe failures into full-page failures.
	wv.addEventListener('did-fail-load', function(e) {
		if (e.errorCode === -3 || e.isMainFrame === false) return;
		showBrowserError(wv, e.errorDescription || 'Could not load this page', e.validatedURL);
	});
	wv.addEventListener('render-process-gone', function() {
		ready[currentAppID(wv)] = false;
		showBrowserError(wv, 'The browser process stopped. Reload to reconnect.');
	});
	wv.addEventListener('did-start-loading', function() {
		var frame = wv.closest('[data-app-id]');
		if (frame) { frame.dataset.browserLoading = 'true'; var error = frame.querySelector('.ws-browser-error'); if (error) error.remove(); }
	});
	wv.addEventListener('did-stop-loading', function() {
		wv.__libroPendingURL = '';
		var frame = wv.closest('[data-app-id]');
		if (frame) frame.dataset.browserLoading = 'false';
		updateBrowserNavigation(wv);
	});
	wv.addEventListener('page-title-updated', function(e) {
		var frame = wv.closest('[data-app-id]');
		if (frame && e.title) { frame.dataset.appName = e.title; if (window.libroWorkspace) libroWorkspace.refresh(); }
	});
	// Loading indicator removal (search up to flex-col container)
	var loadingParent = wv.closest('.flex.flex-col') || wv.parentNode;
	var loading = loadingParent && loadingParent.querySelector('[data-webview-loading]');
	if (loading) {
		wv.addEventListener('did-finish-load', function() {
			if (loading.parentNode) loading.remove();
		});
		wv.addEventListener('did-fail-load', function() {
			if (loading.parentNode) loading.remove();
		});
	}

	// Keyboard shortcut interception is handled in the main process
	// (electron/main.js) via webContents before-input-event, which is
	// more reliable than the renderer-side <webview> DOM event.
}

function initAll(root) {
	// Plain browsers expose <webview> as an inert element. Registering it would
	// route navigation into a guest that never becomes ready instead of the iframe.
	if (!window.libroElectron) return;
	if (root.matches && root.matches('webview[data-webview-app]')) initWebview(root);
	if (root.querySelectorAll) root.querySelectorAll('webview[data-webview-app]').forEach(initWebview);
}

initAll(document);

// One observer serves the whole page. Terminal redraws and action scripts never
// add or remove browser panels, so their many changes are dropped unscanned.
function browserPanelMutation(mutation) {
	var target = mutation.target;
	return !(target.closest && target.closest('[data-terminal], #libro-action-effects'));
}
new MutationObserver(function(mutations) {
	mutations = mutations.filter(browserPanelMutation);
	if (!mutations.length) return;
	mutations.forEach(function(mutation) {
		mutation.addedNodes.forEach(function(node) {
			if (node.nodeType === 1 && node.isConnected) initAll(node);
		});
	});
	cleanupRemovedWebviews(mutations);
	mutations.forEach(function(mutation) {
		mutation.addedNodes.forEach(function(node) {
			if (node.nodeType === 1) syncBrowserFallbackFrames(node);
		});
	});
}).observe(document.body, { childList: true, subtree: true });
window.addEventListener('resize', function() {
	Object.keys(window.__libroWebviews).forEach(function(appID) {
		updateDevtoolsBounds(appID);
	});
});

// Clean up only the removed instance, never its replacement.
function cleanupRemovedWebviews(mutations) {
	Object.keys(mobileViewState).forEach(function(appID) {
		var state = mobileViewState[appID];
		if (state.guest.isConnected) return;
		if (state.observer) state.observer.disconnect();
		delete mobileViewState[appID];
	});
	mutations.forEach(function(m) {
		m.removedNodes.forEach(function(node) {
				if (node.nodeType !== 1) return;
				var wvs = node.querySelectorAll ? node.querySelectorAll('webview[data-webview-app]') : [];
				wvs.forEach(function(wv) {
					if (wv.isConnected) return;
					var id = wv.getAttribute('data-webview-app');
					if (id && window.__libroWebviews[id] === wv) {
						if (devtoolsPanelObservers[id]) {
							try { devtoolsPanelObservers[id].disconnect(); } catch (err) {}
							delete devtoolsPanelObservers[id];
						}
						stopDevtoolsBoundsSync(id);
						delete devtoolsPanelSyncers[id];
						delete window.__libroWebviews[id];
						delete initialized[id];
						delete ready[id];
						delete queued[id];
						delete browserModeState[id];
						delete pageDrawStarts[id];
						if (window.__libroPageDraw) window.__libroPageDraw.close(id);
						delete pageToolState[id];
						delete pageToolNonces[id];
						delete pageToolSubmitting[id];
						delete mobileViewState[id];
						delete mobileViewportOrientation[id];
					}
				});
				if (node.tagName === 'WEBVIEW' && node.getAttribute('data-webview-app')) {
					if (node.isConnected) return;
					var id = node.getAttribute('data-webview-app');
					if (window.__libroWebviews[id] !== node) return;
					if (devtoolsPanelObservers[id]) {
						try { devtoolsPanelObservers[id].disconnect(); } catch (err) {}
						delete devtoolsPanelObservers[id];
					}
					stopDevtoolsBoundsSync(id);
					delete devtoolsPanelSyncers[id];
					delete window.__libroWebviews[id];
					delete initialized[id];
					delete ready[id];
					delete queued[id];
					delete browserModeState[id];
					delete pageDrawStarts[id];
					if (window.__libroPageDraw) window.__libroPageDraw.close(id);
					delete pageToolState[id];
					delete pageToolNonces[id];
					delete pageToolSubmitting[id];
					delete mobileViewState[id];
					delete mobileViewportOrientation[id];
				}
			});
		});
	}

function syncBrowserFallbackFrames(root) {
	var scope = root && root.querySelectorAll ? root : document;
	var useElectron = !!window.libroElectron;
	scope.querySelectorAll('webview[data-webview-app]').forEach(function(wv) {
		wv.style.display = useElectron ? 'inline-flex' : 'none';
	});
	scope.querySelectorAll('iframe[data-browser-iframe-app]').forEach(function(frame) {
		frame.style.display = useElectron ? 'none' : 'block';
		if (!useElectron && !frame.hasAttribute('data-browser-url')) loadBrowserFallbackFrame(frame, frame.getAttribute('data-browser-src'));
	});
}

// Most websites refuse to be framed, so a plain browser shows only local
// previews in the panel and opens other sites in a new tab.
function isLocalPreviewURL(url) {
	try {
		var host = new URL(url).hostname.replace(/^\[|\]$/g, '').toLowerCase();
		return /^https?:/i.test(url) && (host === 'localhost' || host.endsWith('.localhost') || host === '0.0.0.0' || host === '::1' || /^127(\.\d{1,3}){3}$/.test(host));
	} catch (_) { return false; }
}

window.__libroIsLocalPreviewURL = isLocalPreviewURL;

function loadBrowserFallbackFrame(frame, url) {
	url = url || 'about:blank';
	var embed = url === 'about:blank' || isLocalPreviewURL(url);
	frame.setAttribute('data-browser-url', url);
	if (embed && url !== 'about:blank') frame.setAttribute('data-browser-local-url', url);
	frame.style.visibility = embed ? '' : 'hidden';
	updateBrowserFallbackUI(frame);
	if (!embed) { frame.setAttribute('src', 'about:blank'); return; }
	browserFrameURL(url).then(function(src) {
		if (frame.getAttribute('data-browser-url') === url) frame.setAttribute('src', src);
	});
}

// Local applications often forbid framing. Libro serves them through a proxy
// on its own port that drops only those headers; Libro's own pages need none.
function browserFrameURL(url) {
	if (!/^http:/i.test(url) || new URL(url).host === location.host) return Promise.resolve(url);
	return fetch('/browser/frame?url=' + encodeURIComponent(url), {headers: {'X-Libro-Session': window.__libroWorkspaceSID}})
		.then(function(res) { return res.ok ? res.json() : {}; })
		.then(function(data) { return data.url || url; }, function() { return url; });
}

function updateBrowserFallbackUI(frame) {
	var appID = frame.getAttribute('data-browser-iframe-app');
	var url = frame.getAttribute('data-browser-url') || 'about:blank';
	var hasURL = url !== 'about:blank';
	var notice = document.querySelector('[data-browser-fallback-notice="' + appID + '"]');
	if (notice) notice.style.display = hasURL ? 'block' : 'none';
	var text = document.querySelector('[data-browser-fallback-text="' + appID + '"]');
	if (text) text.textContent = isLocalPreviewURL(url) ? '' : 'This site opens in a new browser tab. ';
	var link = document.querySelector('[data-browser-external-link="' + appID + '"]');
	if (link) link.setAttribute('href', url);
	var host = frame.closest('[data-app-content]');
	var loading = host && host.querySelector('[data-webview-loading]');
	if (loading && hasURL) loading.remove();
}

function getBrowserFallbackFrame(appID) {
	return document.querySelector('iframe[data-browser-iframe-app="' + appID + '"]');
}

// Libro navigation waits until an open page tool is sent or cancelled, so the
// annotation is not lost. A hung page still navigates after a short wait.
function whenPageToolIdle(wv, navigate) {
	var done = false;
	function go(frozen) {
		if (done) return;
		done = true;
		if (frozen !== true) navigate();
		else if (window.__libroShowToast) window.__libroShowToast('Annotation in progress', 'Send or cancel it first.', 'info');
	}
	if (pageToolState[currentAppID(wv)] === 'page') { go(true); return; }
	setTimeout(go, 1000);
	try {
		Promise.resolve(wv.executeJavaScript('!!(window.__libroPageToolFrozen && window.__libroPageToolFrozen())')).then(go, go);
	} catch (err) { go(); }
}

// Global helpers — safe to call before dom-ready (calls are queued)
window.__libroWvBack = function(appID) {
	var wv = window.__libroWebviews[appID];
	if (wv) {
		whenReady(appID, function() { whenPageToolIdle(wv, function() { if (wv.canGoBack()) wv.goBack(); }); });
		return;
	}
	var frame = getBrowserFallbackFrame(appID);
	if (!frame) return;
	// A site opened in a new tab left the panel hidden; Back returns to the last local preview.
	if (frame.style.visibility === 'hidden') {
		var local = frame.getAttribute('data-browser-local-url');
		if (local) window.__libroNavigateAddress(appID, local);
		return;
	}
	try { frame.contentWindow.history.back(); } catch (e) {}
};
window.__libroWvForward = function(appID) {
	var wv = window.__libroWebviews[appID];
	if (wv) {
		whenReady(appID, function() { whenPageToolIdle(wv, function() { if (wv.canGoForward()) wv.goForward(); }); });
		return;
	}
	var frame = getBrowserFallbackFrame(appID);
	if (!frame || frame.style.visibility === 'hidden') return;
	try { frame.contentWindow.history.forward(); } catch (e) {}
};
window.__libroWvReload = function(appID) {
	var wv = window.__libroWebviews[appID];
	if (wv) {
		whenReady(appID, function() { whenPageToolIdle(wv, function() { wv.reload(); }); });
		return;
	}
	var frame = getBrowserFallbackFrame(appID);
	if (!frame) return;
	try {
		frame.contentWindow.location.reload();
	} catch (e) {
		frame.setAttribute('src', frame.getAttribute('src') || 'about:blank');
	}
};
window.__libroWvZoom = function(appID, step) {
	var wv = window.__libroWebviews[appID];
	if (!wv) return;
	whenReady(appID, function() {
		var level = step === 0 ? 0 : Math.max(-5, Math.min(5, wv.getZoomLevel() + step));
		wv.setZoomLevel(level);
		var preview = mobileViewState[appID];
		if (preview) preview.fit();
	});
};
window.__libroOpenNewTab = function(url) {
	if (url === 'about:blank') url = '';
	// Find the sid from any webview with a data-sid attribute
	var host = document.querySelector('webview[data-sid], iframe[data-browser-iframe-app][data-sid]');
	var sid = host ? host.getAttribute('data-sid') : 'default';
	__ws.call('app.start', {sid: sid, type: 'url', url: url, width: 'lg', side: 'right'});
};
window.__libroWvNavigate = function(appID, url) {
	var wv = window.__libroWebviews[appID];
	if (wv) {
		if (ready[appID]) {
			whenPageToolIdle(wv, function() { safeWebviewLoadURL(wv, url); });
		} else {
			// Not ready yet — set src attribute to trigger initial load
			wv.setAttribute('src', url);
		}
		return;
	}
	var frame = getBrowserFallbackFrame(appID);
	if (frame) loadBrowserFallbackFrame(frame, url);
};

window.__libroNavigateAddress = function(appID, value) {
	var url = String(value || '').trim();
	if (!url) return false;
	if (!/^(https?|file):\/\//i.test(url)) {
		url = (/^(localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\])(:|\/|$)/i.test(url) ? 'http://' : 'https://') + url;
	}
	try { var parsed = new URL(url); if (!['http:', 'https:', 'file:'].includes(parsed.protocol)) return false; url = parsed.href; }
	catch (_) { if (window.__libroShowToast) window.__libroShowToast('Invalid address', 'Enter a valid website or file URL.', 'error'); return false; }
	var host = document.querySelector('[data-webview-app="'+appID+'"], [data-browser-iframe-app="'+appID+'"]');
	if (!host) return false;
	if (!window.libroElectron && !isLocalPreviewURL(url)) window.open(url, '_blank', 'noopener');
	var input = document.getElementById('urlinput-'+appID); if (input) input.value = url;
	if(window.__libroRememberURL)window.__libroRememberURL(url);
	__ws.call('app.url.set', {sid:host.getAttribute('data-sid'), id:appID, url:url});
	return true;
};
syncBrowserFallbackFrames(document);
})();
`
